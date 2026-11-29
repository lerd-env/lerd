package ui

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/geodro/lerd/internal/eventbus"
)

// publishAfter wraps a mutating HTTP handler so that every successful
// invocation publishes the listed event kinds. The bus debounces bursty
// calls into a single websocket broadcast, so passing multiple kinds is
// cheap. Publish is called after the handler returns regardless of whether
// the response status was 2xx — lerd-ui actions either succeed and change
// state or fail and write an error body; in both cases the cached snapshot
// needs to be re-read, so the broadcast is harmless on failure.
//
// Snapshot invalidation runs synchronously before publish so that a client
// making a follow-up GET right after the mutation always reads fresh data.
// The publish then drives the WS broadcast asynchronously as before.
func publishAfter(h http.HandlerFunc, kinds ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r)
		if r.Method == http.MethodGet || r.Method == http.MethodOptions {
			return
		}
		for _, k := range kinds {
			snapshots.Invalidate(k)
		}
		for _, k := range kinds {
			eventbus.Default.Publish(k)
		}
	}
}

// wsBroker is the in-process fan-out target for snapshot updates. It holds a
// set of per-connection channels that handleWS drains. The eventbus
// subscriber goroutine invalidates the snapshot cache, rebuilds the affected
// kinds, and then pushes the fresh bytes onto each broker channel.
//
// A second layer on top of eventbus is necessary because eventbus only
// carries "what kind changed"; the broker carries the rebuilt JSON bytes
// that the websocket handler writes to the socket.
type wsBroker struct {
	mu    sync.Mutex
	peers map[chan wsMessage]struct{}
}

// wsMessage is what the broker ships to each websocket writer goroutine.
// Kinds names which snapshots changed; Sites/Services/Status hold the fresh
// JSON bytes for only the kinds in Kinds. Notification is an ephemeral
// kind-agnostic payload (see broadcastNotification) that bypasses the
// snapshot/eventbus pipeline because it carries the full body inline.
type wsMessage struct {
	Kinds            []string
	Sites            []byte
	Services         []byte
	Status           []byte
	UnhealthyWorkers []byte
	DumpsStatus      []byte
	DevtoolsStatus   []byte
	ProfilerStatus   []byte
	Notification     []byte
	Theme            []byte
}

var broker = &wsBroker{peers: make(map[chan wsMessage]struct{})}

func (b *wsBroker) add() chan wsMessage {
	ch := make(chan wsMessage, 8)
	b.mu.Lock()
	b.peers[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *wsBroker) remove(ch chan wsMessage) {
	b.mu.Lock()
	if _, ok := b.peers[ch]; ok {
		delete(b.peers, ch)
		close(ch)
	}
	b.mu.Unlock()
}

// hasPeers reports whether at least one websocket client is currently
// subscribed. Used to skip snapshot rebuild work when the broadcast would go
// to nobody.
func (b *wsBroker) hasPeers() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.peers) > 0
}

// broadcastNotification ships a kind-agnostic notification payload to every
// connected peer. The payload is the entire content (no snapshot rebuild),
// and the message carries a single "notification" kind tag so the writer
// emits it as a `notification` frame the frontend dispatcher then routes by
// the payload's own `kind` field (mail, worker_failed, op_done, …).
func (b *wsBroker) broadcastNotification(payload []byte) {
	b.broadcast(wsMessage{Kinds: []string{"notification"}, Notification: payload})
}

// broadcastTheme tells every open dashboard which theme the config now holds,
// so a switch on one device repaints the others rather than waiting for their
// next load. It rides the same inline path as a notification: the payload is
// one string, and rebuilding a snapshot to carry it would be all cost.
func (b *wsBroker) broadcastTheme(id string) {
	payload, err := json.Marshal(id)
	if err != nil {
		return
	}
	b.broadcast(wsMessage{Kinds: []string{"theme"}, Theme: payload})
}

// broadcastThemeList tells every open dashboard that the set of themes on offer
// changed, so it refetches the list. It carries no payload: the colours behind
// an id can change without the id doing so, which is what a desktop theme swap
// looks like from here, and the list is one request away.
func (b *wsBroker) broadcastThemeList() {
	b.broadcast(wsMessage{Kinds: []string{"theme_list"}})
}

// broadcastPlugins tells every open dashboard the catalog was read again, so
// its update badge and buttons follow even with notifications switched off.
func (b *wsBroker) broadcastPlugins() {
	b.broadcast(wsMessage{Kinds: []string{"plugins"}})
}

// broadcastSetup tells every open dashboard the first-run checklist moved on.
// It carries no payload; the state is one settings request away.
func (b *wsBroker) broadcastSetup() {
	b.broadcast(wsMessage{Kinds: []string{"setup"}})
}

// broadcastStreamingOn tells every open dashboard to hide its private sites now,
// from what it already holds, rather than after the snapshot rebuild that
// follows. That rebuild is the source of truth; this only closes the gap.
func (b *wsBroker) broadcastStreamingOn() {
	b.broadcast(wsMessage{Kinds: []string{"streaming_on"}})
}

// broadcastNotificationHistory tells every open dashboard the bell's list
// changed (read, cleared, or a page recorded a failure), so it loads it again.
func (b *wsBroker) broadcastNotificationHistory() {
	b.broadcast(wsMessage{Kinds: []string{"notification_history"}})
}

// broadcastNotifyTarget tells every open dashboard the notification sink may
// have changed, so it asks again rather than keep raising popups of its own
// beside a desktop app that now raises them.
func (b *wsBroker) broadcastNotifyTarget() {
	b.broadcast(wsMessage{Kinds: []string{"notify_target"}})
}

func (b *wsBroker) broadcast(msg wsMessage) {
	b.mu.Lock()
	var drop []chan wsMessage
	for ch := range b.peers {
		select {
		case ch <- msg:
		default:
			drop = append(drop, ch)
		}
	}
	for _, ch := range drop {
		delete(b.peers, ch)
		close(ch)
	}
	b.mu.Unlock()
}

// runSnapshotInvalidator subscribes to the eventbus, invalidates the matching
// snapshot kinds, and ships the rebuilt bytes to the websocket broker. When
// no UI tab is open (visibleClients == 0) the rebuild is skipped — the next
// HTTP poll from the tray will rebuild lazily, which avoids burning CPU on
// snapshot work nobody is going to receive over the websocket.
func runSnapshotInvalidator() {
	sub := eventbus.Default.Subscribe()
	for evt := range sub.C {
		// Always invalidate so the next read sees fresh data; only rebuild
		// proactively when at least one websocket client will actually
		// receive the broadcast.
		for _, k := range evt.Kinds {
			snapshots.Invalidate(k)
		}
		if !broker.hasPeers() {
			continue
		}
		msg := wsMessage{Kinds: evt.Kinds}
		for _, k := range evt.Kinds {
			switch k {
			case eventbus.KindSites:
				msg.Sites = snapshots.sites.fresh()
				// Worker health rides the same KindSites cycle: it's
				// derived from the same unit-state cache, and the only
				// signals that can change it (unit lifecycle ops, the
				// periodic health-watcher) all publish KindSites.
				msg.UnhealthyWorkers = snapshots.unhealthy.fresh()
			case eventbus.KindServices:
				msg.Services = snapshots.services.fresh()
				notifyOnServiceUpdates(msg.Services)
			case eventbus.KindStatus:
				msg.Status = snapshots.status.fresh()
				notifyOnPHPBaseUpdates(msg.Status)
				notifyOnNginxUpdate(msg.Status)
				notifyOnToolUpdates(msg.Status)
			case eventbus.KindDumpsStatus:
				msg.DumpsStatus = buildDumpsStatusJSON()
			case eventbus.KindDevtoolsStatus:
				msg.DevtoolsStatus = buildDevtoolsStatusJSON()
			case eventbus.KindProfilerStatus:
				msg.ProfilerStatus = buildProfilerStatusJSON()
			}
		}
		broker.broadcast(msg)
	}
}
