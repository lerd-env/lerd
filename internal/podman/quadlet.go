package podman

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/systemd"
)

// quadletReloadPending records that systemd is owed a reload, after a failed
// one or a DeferDaemonReload. The next DaemonReloadIfNeeded call forces it
// even when nothing else changed, so systemd's cache does not stay stale.
var quadletReloadPending atomic.Bool

// DeferDaemonReload owes systemd a reload for a unit change nothing needs to
// see before the next one, such as a quadlet's boot arming, which the
// generator rereads at boot anyway. The next DaemonReloadIfNeeded settles it.
func DeferDaemonReload() { quadletReloadPending.Store(true) }

// DaemonReloadIfNeeded reloads systemd when the caller wrote new quadlet
// content (changed=true) or when a previous reload failed and was never
// retried. Failures set a sticky flag so the next caller forces the
// retry; success clears it.
func DaemonReloadIfNeeded(changed bool) error {
	if !changed && !quadletReloadPending.Load() {
		return nil
	}
	if err := DaemonReloadFn(); err != nil {
		quadletReloadPending.Store(true)
		return err
	}
	quadletReloadPending.Store(false)
	return nil
}

// WriteQuadlet writes a Podman quadlet container unit file. Before writing
// it applies the current LAN bind policy centrally. Nginx follows
// cfg.LAN.Exposed. Lerd-managed services require both cfg.LAN.Exposed and
// cfg.LAN.ServicesExposed. Other containers stay loopback-bound.
func WriteQuadlet(name, content string) error {
	_, err := WriteQuadletDiff(name, content)
	return err
}

// WriteQuadletDiff writes a quadlet like WriteQuadlet, but also reports
// whether the on-disk file actually changed. Callers can use this to
// daemon-reload + restart only the units that need it (e.g. lerd install
// rewriting binds from 0.0.0.0 to 127.0.0.1 when migrating to a build
// where lan:expose defaults to off — without a restart the running
// container would silently keep its old bind).
func WriteQuadletDiff(name, content string) (changed bool, err error) {
	dir := config.QuadletDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false, err
	}
	lanExposed := false
	servicesExposed := false
	autostartDisabled := false
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
		lanExposed = cfg.LAN.Exposed
		servicesExposed = cfg.LAN.ServicesExposed
		autostartDisabled = cfg.Autostart.Disabled
	}
	content = BindQuadletForLAN(name, content, lanExposed, servicesExposed)
	content = applyIPv6BindPolicy(content)
	// A service idle-suspend holds asleep stays off the boot target until it wakes.
	if svc := strings.TrimPrefix(name, "lerd-"); svc != name && config.ServiceIsIdleSuspended(svc) {
		autostartDisabled = true
	}
	content = StripInstallSection(content, autostartDisabled)
	// Centralised platform image rewrite + podman-run flags so every quadlet
	// writer emits identical units. On Apple Silicon PlatformImage swaps
	// postgis/postgis for the multi-arch imresamu/postgis (runs native, no
	// Rosetta); mysql:5.7 keeps the --platform=linux/amd64 pin.
	if svc := strings.TrimPrefix(name, "lerd-"); svc != name {
		if img := CurrentImage(content); img != "" {
			if rewritten := PlatformImage(img); rewritten != img {
				content = ApplyImage(content, rewritten)
				img = rewritten
			}
			if arg := PlatformPodmanArgs(svc, img); arg != "" {
				content = InjectPodmanArgs(content, arg)
			}
		}
	}
	path := filepath.Join(dir, name+".container")
	fileChanged := true
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		fileChanged = false
	}
	if fileChanged {
		config.GuardRealWrite(path)
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return false, err
		}
	}
	// Always sync the platform unit (e.g. macOS launchd plist) so it stays
	// consistent with the .container file — even if the file didn't change,
	// the plist may be stale (e.g. after a config change like LAN exposure).
	if AfterQuadletWriteFn != nil {
		if err := AfterQuadletWriteFn(name, content); err != nil {
			return fileChanged, err
		}
	}
	return fileChanged, nil
}

// QuadletInstalled returns true if a quadlet .container file exists for the given unit name.
func QuadletInstalled(name string) bool {
	path := filepath.Join(config.QuadletDir(), name+".container")
	_, err := os.Stat(path)
	return err == nil
}

// BindQuadletForLAN applies the LAN policy for one quadlet. Nginx serves sites,
// while CustomServiceQuadletMarker identifies default and custom managed
// services. Site and worker containers do not publish directly to the LAN.
func BindQuadletForLAN(name, content string, lanExposed, servicesExposed bool) string {
	exposed := lanExposed && (name == WebServerUnit ||
		(servicesExposed && strings.Contains(content, CustomServiceQuadletMarker)))
	return BindForLAN(content, exposed)
}

// ContainerPublishesLANFn probes whether a running container currently
// publishes any port beyond loopback. It reports (lanBound, known); known is
// false when the container is absent, stopped, or podman can't be reached.
// Swappable in tests.
var ContainerPublishesLANFn = containerPublishesLAN

func containerPublishesLAN(name string) (bool, bool) {
	out, err := Run("ps", "--filter", "name=^"+name+"$", "--format", "{{.Ports}}")
	if err != nil {
		return false, false
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return false, false
	}
	return portsPublishToLAN(trimmed), true
}

// portsPublishToLAN parses podman's port column ("127.0.0.1:3306->3306/tcp,
// :::8025->8025/tcp, 9000/tcp") and reports whether any published binding
// listens beyond loopback. Entries without "->" are container-only ports.
func portsPublishToLAN(ports string) bool {
	for _, entry := range strings.Split(ports, ",") {
		entry = strings.TrimSpace(entry)
		hostSide, _, found := strings.Cut(entry, "->")
		if !found {
			continue
		}
		colon := strings.LastIndex(hostSide, ":")
		if colon < 0 {
			// No host IP at all means podman published on every interface.
			return true
		}
		ip := net.ParseIP(strings.Trim(hostSide[:colon], "[]"))
		if ip == nil || !ip.IsLoopback() {
			return true
		}
	}
	return false
}

// RebindInstalledQuadletsForLAN reapplies the current LAN policy to every
// installed lerd container, preserving each unit's image, ports, volumes and
// custom settings. It returns the units that need restarting: those whose file
// it rewrote, plus those whose running container still publishes on the wrong
// side of the policy. That second group is what makes the operation heal
// itself — a container left LAN-bound by an earlier toggle that failed part way
// is picked up on the next run even though its file already reads correctly.
func RebindInstalledQuadletsForLAN() ([]string, error) {
	lanExposed := false
	servicesExposed := false
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
		lanExposed = cfg.LAN.Exposed
		servicesExposed = cfg.LAN.ServicesExposed
	}
	paths, err := filepath.Glob(filepath.Join(config.QuadletDir(), "lerd-*.container"))
	if err != nil {
		return nil, err
	}

	restart := make([]string, 0, len(paths))
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", filepath.Base(path), err)
		}
		name := strings.TrimSuffix(filepath.Base(path), ".container")
		updated := applyIPv6BindPolicy(BindQuadletForLAN(name, string(content), lanExposed, servicesExposed))
		if string(content) != updated {
			config.GuardRealWrite(path)
			if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
				return nil, fmt.Errorf("rewriting %s: %w", filepath.Base(path), err)
			}
			if AfterQuadletWriteFn != nil {
				if err := AfterQuadletWriteFn(name, updated); err != nil {
					return nil, fmt.Errorf("syncing %s: %w", name, err)
				}
			}
			restart = append(restart, name)
			continue
		}
		if lanBound, known := ContainerPublishesLANFn(name); known && lanBound != quadletWantsLAN(updated) {
			restart = append(restart, name)
		}
	}
	return restart, nil
}

// HealIPv6Binds reapplies the IPv6 bind policy to every installed quadlet and
// returns the units it rewrote. A host that loses ::1 after install (a VPN
// client disabling IPv6, a reboot with ipv6.disable=1) leaves stale [::1]
// publish lines behind, and rootlessport treats a bind it cannot satisfy as
// fatal, so those units never start again until the file is fixed (#1634).
func HealIPv6Binds() ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(config.QuadletDir(), "lerd-*.container"))
	if err != nil {
		return nil, err
	}
	healed := make([]string, 0, len(paths))
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", filepath.Base(path), err)
		}
		updated := applyIPv6BindPolicy(string(content))
		if updated == string(content) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(path), ".container")
		config.GuardRealWrite(path)
		if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
			return nil, fmt.Errorf("rewriting %s: %w", filepath.Base(path), err)
		}
		if AfterQuadletWriteFn != nil {
			if err := AfterQuadletWriteFn(name, updated); err != nil {
				return nil, fmt.Errorf("syncing %s: %w", name, err)
			}
		}
		healed = append(healed, name)
	}
	return healed, nil
}

// quadletWantsLAN reports whether the given quadlet content publishes beyond
// loopback, i.e. what the running container should look like.
func quadletWantsLAN(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "PublishPort=") {
			continue
		}
		value := strings.TrimPrefix(trimmed, "PublishPort=")
		colon := strings.Index(value, ":")
		if colon < 0 {
			continue
		}
		ip := net.ParseIP(strings.Trim(value[:colon], "[]"))
		if strings.HasPrefix(value, "[") {
			if end := strings.Index(value, "]"); end > 0 {
				ip = net.ParseIP(value[1:end])
			}
		}
		if ip == nil || !ip.IsLoopback() {
			return true
		}
	}
	return false
}

// ListManagedServiceNames returns the service names (lerd- prefix and .container
// suffix stripped) of every quadlet carrying CustomServiceQuadletMarker. Used by
// ReconcileServices to find orphans without misclassifying site/worker quadlets.
func ListManagedServiceNames() []string {
	entries, err := filepath.Glob(filepath.Join(config.QuadletDir(), "lerd-*.container"))
	if err != nil {
		return nil
	}
	var names []string
	for _, p := range entries {
		data, err := os.ReadFile(p)
		if err != nil || !bytes.Contains(data, []byte(CustomServiceQuadletMarker)) {
			continue
		}
		base := strings.TrimSuffix(filepath.Base(p), ".container")
		names = append(names, strings.TrimPrefix(base, "lerd-"))
	}
	return names
}

// RemoveQuadlet removes a Podman quadlet container unit file. On macOS it
// also removes the launchd plist that AfterQuadletWriteFn keeps in sync, so
// callers don't leave an orphan agent in ~/Library/LaunchAgents/.
func RemoveQuadlet(name string) error {
	path := filepath.Join(config.QuadletDir(), name+".container")
	config.GuardRealWrite(path)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if RemoveContainerUnitFn != nil {
		if err := RemoveContainerUnitFn(name); err != nil {
			return err
		}
	}
	return nil
}

// RemoveContainer removes a stopped Podman container by name, ignoring errors
// if the container does not exist.
func RemoveContainer(name string) {
	_ = execCommand(PodmanBin(), "rm", "-f", name).Run()
}

// AfterQuadletWriteFn, if non-nil, is called by WriteQuadletDiff after
// writing the .container file. On macOS it is set to the launchd plist
// writer so both formats stay in sync (the .container file is the
// canonical source of truth; the plist is the live runtime unit).
var AfterQuadletWriteFn func(name, content string) error

// UnitLifecycleManager starts, stops, restarts and queries service units.
type UnitLifecycleManager interface {
	Start(name string) error
	Stop(name string) error
	Restart(name string) error
	UnitStatus(name string) (string, error)
	AllUnitStates() map[string]string
}

// UnitLifecycle routes StartUnit/StopUnit/RestartUnit/UnitStatus through the
// platform's manager, set on macOS so they reach launchd instead of systemctl.
// Nil on Linux, where the systemctl fallback is used, and assigned directly by
// tests that install a stub.
var UnitLifecycle UnitLifecycleManager

// platformUnitLifecycle is the manager a platform init() installs (launchd on
// macOS). It is the real system rather than a test stub, so the under-test guard
// below has to tell the two apart: keying only on nil left macOS unguarded.
var platformUnitLifecycle UnitLifecycleManager

// UsePlatformUnitLifecycle installs the platform's real unit manager. Only a
// platform init() calls it; a test assigns UnitLifecycle directly, which is what
// keeps its stub distinguishable from the real launchd.
func UsePlatformUnitLifecycle(m UnitLifecycleManager) {
	UnitLifecycle, platformUnitLifecycle = m, m
}

// DaemonReload runs the equivalent of systemctl --user daemon-reload.
// On Linux it goes through systemd DBus. On macOS the DBus stub returns
// a sentinel and we fall through to the historical shell-out so launchd
// users still get the legacy path (a no-op for non-systemd systems).
func DaemonReload() error {
	// A test's quadlets live in a temp dir the real manager never reads, so a
	// reload from a test has nothing to pick up and only disturbs the host.
	if config.UnderTest() {
		return nil
	}
	if err := systemd.DBusDaemonReload(); err == nil {
		return nil
	}
	cmd := exec.Command("systemctl", "--user", "daemon-reload")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("daemon-reload failed: %w\n%s", err, out)
	}
	return nil
}

// StartUnit starts a service unit. On Linux it first clears any lingering
// failed state from a previous run so that units which hit Restart=
// rate-limit (e.g. workers that raced container readiness in a buggy
// upgrade) recover automatically on the next `lerd start` instead of
// staying stuck in `failed`.
// AfterUnitChange is fired after every successful StartUnit / StopUnit /
// RestartUnit call. lerd-ui wires this at startup to invalidate the
// systemctl unit cache and publish "sites"/"services" events to the
// eventbus so every browser tab updates in real time — regardless of
// whether the mutation came from an HTTP handler, the CLI, the MCP
// server, or the file watcher. Nil by default so unit tests and binaries
// that don't run the UI don't pay the cost.
var AfterUnitChange func(name string)

// UnitOpDebug controls whether unit-lifecycle calls log a one-line caller
// trace. Defaults to off; set LERD_UNIT_OP_DEBUG=1 to enable when chasing
// a "who keeps stopping FPM?" cascade. Cheap when off — runtime.Caller is
// only invoked when the flag is set.
var UnitOpDebug = os.Getenv("LERD_UNIT_OP_DEBUG") == "1"

func notifyUnitChange(name string) {
	InvalidateUnitStatusCache(name)
	dropRunningMemo()
	if AfterUnitChange != nil {
		AfterUnitChange(name)
	}
}

func logUnitOp(action, unit string) {
	if !UnitOpDebug {
		return
	}
	caller := unitOpCaller()
	fmt.Fprintf(os.Stderr, "[lerd] unit-op action=%s unit=%s caller=%s\n", action, unit, caller)
}

// unitOpCaller returns the closest frame outside the podman package — that's
// the lerd-internal site that asked for the unit op. Falls back to "?" if
// the stack walk fails.
func unitOpCaller() string {
	pc := make([]uintptr, 16)
	n := runtime.Callers(3, pc)
	frames := runtime.CallersFrames(pc[:n])
	for {
		frame, more := frames.Next()
		if !strings.Contains(frame.Function, "geodro/lerd/internal/podman") {
			return fmt.Sprintf("%s (%s:%d)", frame.Function, filepath.Base(frame.File), frame.Line)
		}
		if !more {
			return frame.Function
		}
	}
}

// errNoRealSystemd is what the unit lifecycle returns when a test drives it with
// no stub installed. Falling through to the real user bus would start, stop and
// enable units on the machine running the suite, which it has already done once.
var errNoRealSystemd = errors.New("podman: refusing the real systemd from a test; set podman.UnitLifecycle")

// realSystemdBlocked reports whether this call must not reach the real user bus.
func realSystemdBlocked() bool {
	if !config.UnderTest() {
		return false
	}
	return UnitLifecycle == nil || UnitLifecycle == platformUnitLifecycle
}

func StartUnit(name string) error {
	logUnitOp("start", name)
	if realSystemdBlocked() {
		return errNoRealSystemd
	}
	if UnitLifecycle != nil {
		err := UnitLifecycle.Start(name)
		if err == nil {
			notifyUnitChange(name)
		}
		return err
	}
	if err := systemd.DBusStartUnit(name); err != nil {
		return err
	}
	notifyUnitChange(name)
	return nil
}

// WatcherUnit is the lerd daemon that runs the shutdown teardown when the OS
// signals a logout. It is the one unit whose stop is ambiguous: launchd and
// systemd both deliver a plain SIGTERM whether the machine is powering off or
// lerd is merely restarting the watcher during an install or an update.
const WatcherUnit = "lerd-watcher"

// MarkManagedWatcherStop tells the watcher that the stop it is about to receive
// came from lerd, not from the OS, so it exits without tearing the environment
// down. Called from the unit funnels below rather than from each caller, so a
// new path that stops the watcher inherits the guard instead of having to know.
func MarkManagedWatcherStop(name string) {
	if name == WatcherUnit {
		_ = config.MarkWatcherManagedStop()
	}
}

// StopUnit stops a service unit.
func StopUnit(name string) error {
	logUnitOp("stop", name)
	MarkManagedWatcherStop(name)
	if realSystemdBlocked() {
		return errNoRealSystemd
	}
	if UnitLifecycle != nil {
		err := UnitLifecycle.Stop(name)
		if err == nil {
			notifyUnitChange(name)
		}
		return err
	}
	if err := systemd.DBusStopUnit(name); err != nil {
		return err
	}
	notifyUnitChange(name)
	return nil
}

// ResetFailedUnit clears a unit's failed / start-rate-limit state so a
// following RestartUnit recovers a crash-looped worker instead of being
// refused. Linux only: DBusRestartUnit does not reset-failed the way
// DBusStartUnit does. On macOS launchd has no separate failed state (the
// bootstrap path replaces the job), so this is a no-op. Best-effort.
func ResetFailedUnit(name string) {
	if UnitLifecycle != nil || realSystemdBlocked() {
		return
	}
	_ = systemd.DBusResetFailed(name)
}

// RestartUnit restarts a service unit.
func RestartUnit(name string) error {
	logUnitOp("restart", name)
	MarkManagedWatcherStop(name)
	if realSystemdBlocked() {
		return errNoRealSystemd
	}
	if UnitLifecycle != nil {
		err := UnitLifecycle.Restart(name)
		if err == nil {
			notifyUnitChange(name)
			return awaitFPMIfNeeded(name)
		}
		return err
	}
	if err := systemd.DBusRestartUnit(name); err != nil {
		return err
	}
	notifyUnitChange(name)
	return awaitFPMIfNeeded(name)
}

// awaitFPMIfNeeded holds a PHP pool's restart open until the new container is
// accepting. systemd reports its job done as soon as the container is created,
// which is well before php-fpm binds its port, and the restart also moves the
// container to a new address on the lerd network that nginx has yet to
// re-resolve. Returning at the job result made the command print a tick over a
// site that then answered 502 or 504 for up to a minute. Only FPM units wait;
// nothing else here is behind nginx in the same way.
func awaitFPMIfNeeded(unit string) error {
	// A test drives an injected lifecycle with no container behind it, so the
	// probe would shell out to podman and spend the whole timeout finding
	// nothing. awaitFPM itself is covered directly in its own test.
	if config.UnderTest() {
		return nil
	}
	return awaitFPM(unit)
}

// awaitFPM is awaitFPMIfNeeded without the test guard: it waits for a restarted
// pool to accept, then clears the address nginx resolved for it before the
// restart. Non-FPM units pass straight through.
func awaitFPM(unit string) error {
	if !isFPMUnit(unit) {
		return nil
	}
	if err := waitFPMAccepting(unit, fpmRestartReadyTimeout); err != nil {
		return err
	}
	// The pool answers, but nginx is still holding the address the container had
	// before the restart. Clear it here, while the command is still running, so
	// the first request after it returns reaches the new container.
	dropNginxUpstreamCache()
	return nil
}

// mysqlReadyArgs probes lerd-mysql over IPv4 loopback TCP, never the Unix
// socket (its path differs across mysql/mariadb images). Container-internal
// 127.0.0.1 holds on macOS and IPv6-only host networks too.
var mysqlReadyArgs = []string{"mysqladmin", "ping", "-h127.0.0.1", "-P3306", "-uroot", "-plerd", "--silent"}

// mariadbReadyArgs mirrors mysqlReadyArgs but calls mariadb-admin. The
// mariadb:11 image dropped the legacy mysqladmin symlink, so probing it with
// mysqladmin can never succeed and WaitReady would time out on every poll.
// mariadb-admin is present in every mariadb version lerd ships (10.5+).
var mariadbReadyArgs = []string{"mariadb-admin", "ping", "-h127.0.0.1", "-P3306", "-uroot", "-plerd", "--silent"}

// readyFamily strips known version suffixes ("mariadb-10-11" →
// "mariadb", "mysql-8.0" → "mysql", "postgres-16" → "postgres") so
// WaitReady's family-aware probes apply to versioned preset names too.
// Without this, the auto-rollback path in serviceops only catches
// catastrophic failures for the bare-name presets — versioned ones
// fall through to the systemd-active probe which can report "active"
// for a few seconds even when the container is crashlooping.
// rustfsProbeAddr is the host address WaitReady dials to test rustfs readiness.
// rustfs is probed over TCP from the host rather than via podman exec (the image
// ships no shell), so the probe must follow the port rustfs is actually published
// on. HostPorts() is the registry's effective primary: the PublishedPort override
// the port-ownership guard sets when a host server owns 9000, else the preset
// default seeded into Port. Without this the dial targets a port nothing is on and
// WaitReady burns its full timeout on every php/composer call. Empty (rustfs not
// configured, so not something WaitReady is starting) resolves to nothing to dial.
func rustfsProbeAddr(svc config.ServiceConfig) string {
	hp := svc.HostPorts()
	if len(hp) == 0 {
		return ""
	}
	return fmt.Sprintf("localhost:%d", hp[0])
}

// rustfsReady asks rustfs's readiness endpoint rather than dialling the port:
// the port accepts connections, and /health answers 200, a moment before the
// server can serve, and a request landing then gets "server context is not
// ready".
func rustfsReady(addr string) bool {
	return addr != "" && answersOK("http://"+addr+"/minio/health/ready")
}

// declaredReadyURL is where a service's ready_path is asked, on the host port it
// is published on now, or empty when it declares none.
func declaredReadyURL(service string) string {
	svc, err := config.LoadCustomService(service)
	if err != nil || svc.ReadyPath == "" {
		return ""
	}
	ports := config.HostPortsFor(service)
	if len(ports) == 0 {
		return ""
	}
	return fmt.Sprintf("http://localhost:%d%s", ports[0], svc.ReadyPath)
}

func answersOK(url string) bool {
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func readyFamily(service string) string {
	for _, fam := range []string{"mariadb", "mysql", "postgres", "redis", "rustfs"} {
		if service == fam || strings.HasPrefix(service, fam+"-") {
			return fam
		}
	}
	return service
}

// WaitReady polls until the named service is ready or timeout is reached. The
// databases are pinged inside their container; others are asked at their
// ready_path, or without one only waited for until the unit is "active".
func WaitReady(service string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	unit := "lerd-" + service
	family := readyFamily(service)

	var probe func() bool
	switch family {
	case "mysql":
		args := append([]string{"exec", unit}, mysqlReadyArgs...)
		probe = func() bool {
			return execCommand(PodmanBin(), args...).Run() == nil
		}
	case "mariadb":
		args := append([]string{"exec", unit}, mariadbReadyArgs...)
		probe = func() bool {
			return execCommand(PodmanBin(), args...).Run() == nil
		}
	case "postgres":
		probe = func() bool {
			cmd := execCommand(PodmanBin(), "exec", unit,
				"pg_isready", "-U", "postgres")
			return cmd.Run() == nil
		}
	case "redis":
		probe = func() bool {
			cmd := execCommand(PodmanBin(), "exec", unit,
				"redis-cli", "ping")
			return cmd.Run() == nil
		}
	case "rustfs":
		addr := rustfsProbeAddr(config.ServiceConfigFor(service))
		probe = func() bool { return rustfsReady(addr) }
	default:
		if url := declaredReadyURL(service); url != "" {
			probe = func() bool { return answersOK(url) }
			break
		}
		probe = func() bool {
			status, _ := UnitStatus(unit)
			return status == "active"
		}
	}

	for time.Now().Before(deadline) {
		if probe() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("%s did not become ready within %s", service, timeout)
}

// unitStatusCache memoises DBusActiveState calls for a short window so
// dashboard snapshot rebuilds don't issue 100+ DBus round-trips per refresh.
// 2 seconds is short enough that a unit toggle in lerd-ui (which runs the
// AfterUnitChange hook anyway) is reflected promptly, while long enough to
// absorb burst rebuilds during systemd state-change storms.
const unitStatusCacheTTL = 2 * time.Second

type unitStatusEntry struct {
	state string
	at    time.Time
}

var (
	unitStatusCacheMu sync.Mutex
	unitStatusCache   = map[string]unitStatusEntry{}
)

// InvalidateUnitStatusCache drops the cached DBus state for name. Called from
// AfterUnitChange so explicit mutations are visible to the next snapshot
// rebuild without waiting for the TTL.
func InvalidateUnitStatusCache(name string) {
	unitStatusCacheMu.Lock()
	delete(unitStatusCache, name)
	unitStatusCacheMu.Unlock()
}

// UnitStatus returns the active state of a service unit.
func UnitStatus(name string) (string, error) {
	if UnitLifecycle != nil {
		return UnitLifecycle.UnitStatus(name)
	}

	unitStatusCacheMu.Lock()
	if entry, ok := unitStatusCache[name]; ok && time.Since(entry.at) < unitStatusCacheTTL {
		state := entry.state
		unitStatusCacheMu.Unlock()
		return state, nil
	}
	unitStatusCacheMu.Unlock()

	state := systemd.DBusActiveState(name)
	if state == "" {
		state = "unknown"
	}

	unitStatusCacheMu.Lock()
	unitStatusCache[name] = unitStatusEntry{state: state, at: time.Now()}
	unitStatusCacheMu.Unlock()

	return state, nil
}
