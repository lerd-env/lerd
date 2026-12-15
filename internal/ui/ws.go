package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/geodro/lerd/internal/eventbus"
	"github.com/geodro/lerd/internal/podman"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
)

var (
	visibleClients atomic.Int32
	sessionIdle    atomic.Bool
)

// Focus is a lease each dashboard window renews while it has focus, not a flag
// it sets once. A flag outlives the window that set it: a second tab, a window
// on another screen, or every page reconnecting at once after lerd-ui
// restarted each claimed focus, and only the socket the client was holding
// ever took the claim back, so a claim from a page nobody was looking at
// silenced every desktop notification until the read deadline reaped the
// connection a minute and a quarter later. A lease that is not renewed simply
// runs out.
const focusLeaseTTL = 25 * time.Second

var (
	focusMu     sync.Mutex
	focusLeases = map[uint64]time.Time{}
	focusSeq    atomic.Uint64
)

// noteFocus records or clears one connection's claim on focus. The claim is
// good for focusLeaseTTL and the page renews it while it still holds focus.
func noteFocus(conn uint64, focused bool) {
	focusMu.Lock()
	if focused {
		focusLeases[conn] = time.Now().Add(focusLeaseTTL)
	} else {
		delete(focusLeases, conn)
	}
	focusMu.Unlock()
	recomputeInterval()
}

// dropFocus releases a connection's claim when it goes away.
func dropFocus(conn uint64) {
	focusMu.Lock()
	delete(focusLeases, conn)
	focusMu.Unlock()
	recomputeInterval()
}

const (
	intervalFocused      = 15 * time.Second
	intervalIdle         = 60 * time.Second
	idleWatcherCheckTick = 30 * time.Second

	// wsPingInterval is how often the server probes a connected client with
	// a ping frame. Browsers reply within milliseconds; if no pong (or any
	// frame) arrives within wsReadTimeout, the read deadline trips and the
	// reader goroutine exits, releasing the connection. This is the only
	// reliable mechanism for cleaning up half-open sockets after a tab
	// suspend, kernel TCP timeout, or browser-side connection orphan.
	wsPingInterval = 30 * time.Second
	wsReadTimeout  = 75 * time.Second
)

// wsWriteTimeout bounds a single outbound frame write. Without it a peer that
// stops reading (suspended tab, half-open TCP) wedges conn.Write forever while
// holding the write lock, so the ping/pump goroutines never observe cancel and
// the handler's deferred join leaks. A var so tests can shorten it.
var wsWriteTimeout = 10 * time.Second

// chooseInterval returns the cache poll cadence. Fast cadence needs a tab
// shown and focused in an active desktop session: one left open behind
// another window, or on a locked laptop, drops to idle.
func chooseInterval(visible int32, focused, idle bool) time.Duration {
	if visible > 0 && focused && !idle {
		return intervalFocused
	}
	return intervalIdle
}

func recomputeInterval() {
	podman.Cache.SetInterval(chooseInterval(visibleClients.Load(), uiWindowFocused(), sessionIdle.Load()))
}

// uiWindowFocused reports whether any dashboard window holds a live claim on
// focus. Expired claims are dropped as they are found, so a page that stopped
// renewing stops suppressing whether or not its socket has been reaped yet.
func uiWindowFocused() bool {
	now := time.Now()
	focusMu.Lock()
	defer focusMu.Unlock()
	live := false
	for conn, until := range focusLeases {
		if until.After(now) {
			live = true
			continue
		}
		delete(focusLeases, conn)
	}
	return live
}

func noteVisibility(visible bool) {
	if visible {
		visibleClients.Add(1)
	} else if visibleClients.Add(-1) < 0 {
		visibleClients.Store(0)
	}
	recomputeInterval()
}

// startIdleWatcher polls systemd-logind every 30s and recomputes the cache
// interval when the session transitions between idle/locked and active.
// On non-Linux SessionIsIdleOrLocked is a stub that always returns false,
// so the interval stays driven by visibility alone.
func startIdleWatcher(ctx context.Context) {
	go func() {
		t := time.NewTicker(idleWatcherCheckTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// Recomputed on every tick, not only when idle flips, since a
				// focus lease that ran out says nothing when it goes.
				sessionIdle.Store(lerdSystemd.SessionIsIdleOrLocked())
				recomputeInterval()
			}
		}
	}()
}

// handleWS upgrades the HTTP connection to a websocket and streams snapshot
// updates to the client. The initial frame carries a full snapshot of sites,
// services, and status so the browser can render immediately. Subsequent
// frames carry only the kinds that changed.
func handleWS(w http.ResponseWriter, r *http.Request) {
	ws, err := wsUpgrade(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The socket is closed by the reader-coordinating cleanup below, once the
	// reader goroutine exists; until then there is no return path that leaves it
	// open, so there is nothing to defer here.

	// All frame writes funnel through these helpers: the reader goroutine
	// writes pong/close frames while the main loop writes snapshots and pings,
	// and the hand-rolled wsConn is not write-safe.
	var writeMu sync.Mutex
	sendText := func(b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.WriteText(b)
	}
	sendPing := func() error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.WritePing(nil)
	}
	sendPong := func(b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.WritePong(b)
	}
	sendClose := func() error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.WriteClose()
	}

	ch := broker.add()
	defer broker.remove(ch)
	// Plugin terminals live as long as some dashboard window does.
	dashboardOpened()
	defer dashboardClosed()

	// Force-refresh the container cache and invalidate all snapshot kinds so
	// the first frame always reflects current container state, not a cached
	// value from before lerd start ran. PollNow blocks until the podman ps
	// completes, so the snapshot below is guaranteed to use fresh data even
	// when multiple connections arrive simultaneously.
	podman.Cache.PollNow()
	snapshots.Invalidate(eventbus.KindSites)
	snapshots.Invalidate(eventbus.KindServices)
	snapshots.Invalidate(eventbus.KindStatus)

	// connVisible tracks whether THIS connection is currently counted as
	// visible. Only the reader goroutine writes connVisible/connFocused; the
	// cleanup below reads them only after closing the socket and waiting for the
	// reader to exit, so there is no data race and no lost decrement.
	connVisible := true
	noteVisibility(true)
	// Focus starts false: a freshly opened connection has not told us yet, and
	// assuming focus would silence desktop notifications for a window that is
	// merely open. The client sends its state right after the socket opens.
	connFocused := false
	connID := focusSeq.Add(1)
	defer dropFocus(connID)

	// The site whose request list this page shows, owned by the main loop; the
	// reader hands it over through watchReq.
	var requests requestsWatch
	defer requests.stop()
	watchReq := make(chan [3]string, 1)

	// Reader goroutine: handle ping/pong/close/visibility frames. The read
	// deadline is reset before every frame; if the client falls silent
	// (suspended tab, half-open TCP), ReadFrame returns a timeout error and
	// the goroutine exits, which triggers the deferred cleanup below. Started
	// before the initial snapshot so every return path can join it.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if err := ws.SetReadDeadline(time.Now().Add(wsReadTimeout)); err != nil {
				return
			}
			op, payload, err := ws.ReadFrame()
			if err != nil {
				return
			}
			switch op {
			case wsOpPing:
				if err := sendPong(payload); err != nil {
					return
				}
			case wsOpPong:
				// Client responded to our ping; loop body resets the deadline.
			case wsOpClose:
				_ = sendClose()
				return
			case wsOpText:
				var msg struct {
					Type     string `json:"type"`
					Visible  bool   `json:"visible"`
					Focused  bool   `json:"focused"`
					Domain   string `json:"domain"`
					Branch   string `json:"branch"`
					Instance string `json:"instance"`
				}
				if json.Unmarshal(payload, &msg) != nil {
					continue
				}
				switch {
				case msg.Type == "visibility" && msg.Visible != connVisible:
					noteVisibility(msg.Visible)
					connVisible = msg.Visible
				// A renewal repeats what the connection already said, so the
				// state is recorded on every focus frame rather than only on a
				// change: the lease is what expires, not the flag.
				case msg.Type == "focus":
					noteFocus(connID, msg.Focused)
					connFocused = msg.Focused
				// Only the latest site counts, so an older one still queued
				// is replaced rather than waited on.
				case msg.Type == "requests":
					select {
					case <-watchReq:
					default:
					}
					watchReq <- [3]string{msg.Domain, msg.Branch, msg.Instance}
				}
			}
		}
	}()

	// Close the socket to unblock the reader's ReadFrame, wait for it to exit,
	// then decrement. Closing first is what guarantees the reader is done
	// touching connVisible/connFocused before this reads them, on every return
	// path (broker channel closed, a failed write, a ping error), not only the
	// main loop's done branch.
	defer func() {
		ws.Close()
		<-done
		if connVisible {
			noteVisibility(false)
		}
		if connFocused {
			dropFocus(connID)
		}
	}()

	// Initial snapshot: assemble one JSON object containing all kinds.
	initial := assembleSnapshot(
		snapshots.Sites(),
		snapshots.Services(),
		snapshots.Status(),
		snapshots.UnhealthyWorkers(),
		buildDumpsStatusJSON(),
		buildDevtoolsStatusJSON(),
		buildProfilerStatusJSON(),
		nil,
		nil,
		[]string{"snapshot"},
	)
	if err := sendText(initial); err != nil {
		return
	}

	pingTicker := time.NewTicker(wsPingInterval)
	defer pingTicker.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			frame := assembleSnapshot(msg.Sites, msg.Services, msg.Status, msg.UnhealthyWorkers, msg.DumpsStatus, msg.DevtoolsStatus, msg.ProfilerStatus, msg.Notification, msg.Theme, msg.Kinds)
			if err := sendText(frame); err != nil {
				return
			}
		case want := <-watchReq:
			if frame := requests.watch(want[0], want[1], want[2]); frame != nil {
				if err := sendText(frame); err != nil {
					return
				}
			}
		case <-requests.events():
			if frame, ok := requests.changed(); ok {
				if err := sendText(frame); err != nil {
					return
				}
			}
		case <-pingTicker.C:
			if err := sendPing(); err != nil {
				return
			}
		case <-done:
			return
		}
	}
}

// assembleSnapshot builds a JSON object containing only the fields whose
// payload bytes are non-empty so clients can treat missing keys as
// "unchanged". The first kind names the frame type when there is exactly
// one; mixed updates fall back to "snapshot".
func assembleSnapshot(sites, services, status, unhealthy, dumpsStatus, devtoolsStatus, profilerStatus, notification, theme []byte, kinds []string) []byte {
	var buf bytes.Buffer
	buf.WriteString(`{"type":"`)
	if len(kinds) == 1 {
		buf.WriteString(kinds[0])
	} else {
		buf.WriteString("snapshot")
	}
	buf.WriteByte('"')
	if len(sites) > 0 {
		buf.WriteString(`,"sites":`)
		buf.Write(sites)
	}
	if len(services) > 0 {
		buf.WriteString(`,"services":`)
		buf.Write(services)
	}
	if len(status) > 0 {
		buf.WriteString(`,"status":`)
		buf.Write(status)
	}
	if len(unhealthy) > 0 {
		buf.WriteString(`,"unhealthy_workers":`)
		buf.Write(unhealthy)
	}
	if len(dumpsStatus) > 0 {
		buf.WriteString(`,"dumps_status":`)
		buf.Write(dumpsStatus)
	}
	if len(devtoolsStatus) > 0 {
		buf.WriteString(`,"devtools_status":`)
		buf.Write(devtoolsStatus)
	}
	if len(profilerStatus) > 0 {
		buf.WriteString(`,"profiler_status":`)
		buf.Write(profilerStatus)
	}
	if len(notification) > 0 {
		buf.WriteString(`,"notification":`)
		buf.Write(notification)
	}
	if len(theme) > 0 {
		buf.WriteString(`,"theme":`)
		buf.Write(theme)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}
