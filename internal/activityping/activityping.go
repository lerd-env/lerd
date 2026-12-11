// Package activityping is the host-side client for the lerd-watcher's control
// socket: it keeps a worked-on site awake under idle-suspend, toggles the
// feature, and hands the watcher state the CLI changed.
package activityping

import (
	"net"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// Site records activity for the named site so a terminal php/composer/npm run
// keeps it awake (and wakes it if asleep). No-op on an empty name.
func Site(name string) {
	if name == "" {
		return
	}
	send("activity " + name)
}

// Forget tells the watcher a site was unlinked, so it drops the site's in-memory
// request-timing and idle-activity state and stops re-emitting it into the state
// files a later save tick would otherwise rewrite. No-op on an empty name.
func Forget(name string) {
	if name == "" {
		return
	}
	send("forget " + name)
}

// InstancesApplied tells the watcher lerd applies the site's named instance
// itself, so the watcher's own apply of the edit leaves that instance alone.
// No-op on an empty site or instance.
func InstancesApplied(site, instance string) {
	if site == "" || instance == "" {
		return
	}
	send("instances " + site + " " + instance)
}

// Enable tells the watcher idle-suspend was turned on, so it spins up the engine,
// access feed, and source watcher at once rather than on the next boot.
func Enable() {
	send("enable")
}

// Disable tells the watcher idle-suspend was turned off, so it resumes every
// suspended worker and tears the session down immediately.
func Disable() {
	send("disable")
}

// send writes one best-effort datagram to the control socket and ignores every
// failure. A missing socket fails the dial almost instantly; the write deadline
// caps a hung send so a caller is never held up.
func send(msg string) {
	conn, err := net.Dial("unixgram", config.ControlSocketPath())
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = conn.Write([]byte(msg))
}
