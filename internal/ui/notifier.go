package ui

import (
	"fmt"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/desktopnotify"
	"github.com/geodro/lerd/internal/push"
)

// notifyAppName is the app_name native notifications are posted under.
const notifyAppName = "Lerd"

type sink int

const (
	sinkOff sink = iota
	sinkBrowser
	sinkNative
)

// notifySink resolves where a notification goes. Native is only chosen when the
// config selects it and a daemon is actually present, so an unsupported host
// transparently falls back to the browser sink instead of dropping alerts. The
// support probe is a function because it costs a D-Bus round trip: an eagerly
// evaluated argument would run it for every delivery, including notifications
// switched off entirely and the browser sink that never touches the bus.
func notifySink(cfg *config.GlobalConfig, nativeSupported func() bool) sink {
	if cfg == nil || !cfg.IsNotificationsEnabled() {
		return sinkOff
	}
	if notifyTarget(cfg) == config.NotifyTargetNative && nativeSupported() {
		return sinkNative
	}
	return sinkBrowser
}

// notifyTarget is the sink in effect: the one the user chose, or native while a
// desktop app listens and none was chosen, since raising them is what it is for.
func notifyTarget(cfg *config.GlobalConfig) string {
	if cfg.Notifications.Target == "" && desktopApps.listening() {
		return config.NotifyTargetNative
	}
	return cfg.NotificationTarget()
}

// nativeRequest maps a notification to a native desktop request, using the
// pre-resolved English Title/Body since the daemon has no page locale.
func nativeRequest(n push.Notification) desktopnotify.Request {
	return desktopnotify.Request{
		AppName: notifyAppName,
		// Icon left empty so the emitter uses the bundled lerd logo.
		Summary: n.Title,
		Body:    n.Body,
		Urgency: desktopnotify.UrgencyFromString(n.Urgency),
		Route:   n.URL,
	}
}

// dispatchNotification is the single choke point for emitting notifications.
// Drops everything when the global notifier toggle is off (lerd notify off /
// tray). The target setting then picks the browser sink (WebSocket + Web Push,
// per-device prefs applying downstream) or the native desktop sink.
// emitDesktopNotification is the seam the test main replaces, so no test can
// raise a real notification on the desktop of whoever is running the suite.
// desktopSupported goes with it: the probe answers for the machine running the
// tests, so leaving it live would make which branch a test exercises depend on
// whether that machine has a notification daemon at all.
var (
	emitDesktopNotification = desktopnotify.Emit
	desktopSupported        = desktopnotify.Supported
)

// alwaysRaised names the kinds that reach the desktop even while a dashboard
// window has focus. The focus rule exists because the dashboard is already
// showing whatever the notification would say, which holds for a captured mail
// or a finished operation sitting on screen. It does not hold for a message: it
// went to a real person, off a machine that cannot take it back and usually for
// money, and the developer watching a different tab of the dashboard has no
// sign of it at all. The test notification is raised for its own reason, being
// the proof that the desktop path works.
func alwaysRaised(kind string) bool {
	return kind == "test" || kind == "message"
}

func dispatchNotification(n push.Notification) {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return
	}
	// A dashboard window with focus is already showing the user whatever the
	// notification would tell them, so nothing is raised on the desktop while
	// one is open. The event still rides the websocket to the page. The test
	// notification is the exception: its whole job is to prove the desktop path
	// works, and it is always sent from the settings panel, which has focus.
	focused := uiWindowFocused() && !alwaysRaised(n.Kind)
	// A desktop app listening can raise a notification even where lerd has no
	// emitter of its own.
	nativeSupported := func() bool { return desktopApps.listening() || desktopSupported() }
	sink := notifySink(cfg, nativeSupported)
	if sink == sinkOff {
		return
	}
	// Recorded before any page hears it, so the bell holds it whether or not a
	// dashboard is open.
	payload, err := recordNotification(n)
	if err != nil {
		return
	}
	switch sink {
	case sinkNative:
		// Every open page gets the event either way, so the notification centre
		// holds what the desktop showed while the user was away as well as what
		// it was asked not to show.
		broker.broadcastNotification(payload)
		if focused {
			return
		}
		// The test notification is a manual action, not a real category, so it
		// always fires; real categories honour the server-side kind prefs.
		if n.Kind != "test" && !cfg.NativeKindEnabled(n.Kind) {
			return
		}
		req := nativeRequest(n)
		if desktopApps.deliver(req) {
			return
		}
		if _, err := emitDesktopNotification(req); err != nil {
			fmt.Printf("[notifier] native notify failed: %v\n", err)
		}
	default:
		broker.broadcastNotification(payload)
		if focused {
			// Web Push exists to reach a page that isn't there to listen; a
			// focused one just received the frame above.
			return
		}
		go func() {
			if err := push.Send(n); err != nil {
				fmt.Printf("[notifier] push send failed: %v\n", err)
			}
		}()
	}
}
