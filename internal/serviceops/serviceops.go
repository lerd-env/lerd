// Package serviceops contains the shared business logic for installing,
// starting, stopping, and removing lerd services. The CLI commands and the
// MCP tools both call into here so they enforce identical preset gating,
// dependency cascades, and dynamic_env regeneration.
package serviceops

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/freeport"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/imgledger"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/registry"
)

func init() {
	// discover_family lists only running members so admin UIs do not offer
	// offline hosts. Container state is the source of truth: unit status can
	// lag (especially on launchd) and would omit a just-started engine or keep
	// a just-stopped one in the host list.
	config.ServiceRunning = func(name string) bool {
		ok, _ := podman.ContainerRunning("lerd-" + name)
		return ok
	}
	// The dependency host rewrite prefers a running satisfier so RedisInsight /
	// mongo-express wire to the engine actually up when both redis and valkey exist.
	config.ResolveDepHost = func(dep string) string {
		name := resolveDependency(dep, "", true)
		if name == "" {
			name = ResolveDependency(dep)
		}
		if name == "" {
			return ""
		}
		return "lerd-" + name
	}
}

// IsBuiltin reports whether name is a built-in (default-preset) lerd service.
// Kept as a passthrough so callers don't have to import config.
func IsBuiltin(name string) bool { return config.IsDefaultPreset(name) }

// ServiceInstalled is the single source of truth for install state (issue #678):
// the quadlet for built-in default presets (no YAML by design), the services/
// YAML for custom services so it agrees with the services list, not the quadlet.
func ServiceInstalled(name string) bool {
	if config.IsDefaultPreset(name) {
		return podman.QuadletInstalled("lerd-" + name)
	}
	return config.CustomServiceExists(name)
}

// ServiceOrphaned reports whether a lerd-managed service unit exists with no
// installed service behind it, e.g. one an older install restored from a site's
// .lerd.yaml without its definition. Such a unit may run, but nothing manages it.
func ServiceOrphaned(name string) bool {
	if name == "" || ServiceInstalled(name) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(config.QuadletDir(), "lerd-"+name+".container"))
	return err == nil && strings.Contains(string(data), podman.CustomServiceQuadletMarker)
}

// UnitInstalledFn reports whether the platform container unit is installed.
// Defaults to the .container check; the CLI overrides it with the platform-aware
// services.Mgr.ContainerUnitInstalled (launchd plist on macOS) for reconcile.
var UnitInstalledFn = func(unit string) bool { return podman.QuadletInstalled(unit) }

// PortAvailable reports whether a TCP port is free to bind on both loopback
// stacks. It is the exported form of the guard's own bindability test (now the
// shared freeport.Bindable), used by the `lerd service port` pre-flight so the
// CLI and the guard agree on what "free" means — a plain dial test would miss a
// port reserved only on ::1.
func PortAvailable(port int) bool { return freeport.Bindable(port) }

// OnPublishedPortShift, if set, is invoked when the port-ownership guard moves a
// service's published port to avoid a host server (service name, new port). The
// CLI wires this to regenerate host-proxy sites' .env so their loopback DB target
// follows the moved port; it stays nil in pure serviceops tests (which don't
// import package cli). The MCP server shares the binary, so the CLI init sets it
// there too — that is fine: the env refresh is still the right thing to do, and
// the MCP server repoints os.Stdout at stderr so its output can't corrupt the
// protocol. Fired from the guard so any quadlet-write path (install, start,
// reinstall, `service port --reset`) refreshes followers, not just the explicit
// `lerd service port` command.
var OnPublishedPortShift func(service string, newPort int)

// shiftHookMu guards OnPublishedPortShift and shiftSuppressN. SetPublishedPort
// runs in the long-lived lerd-ui process where HTTP handlers are concurrent, so
// the hook must never be read or mutated without the lock, and suppression uses
// a counter rather than nil-swapping the global (a nil-swap could race two
// callers and leave the hook permanently nil for the process).
var (
	shiftHookMu    sync.Mutex
	shiftSuppressN int
)

// suppressPublishedPortShift silences the guard's own shift-fire for the caller's
// quadlet write (which fires it once itself with the final port) and returns the
// restore func. Overlapping windows are counted, so one caller exiting doesn't
// unsuppress another still mid-write.
func suppressPublishedPortShift() func() {
	shiftHookMu.Lock()
	shiftSuppressN++
	shiftHookMu.Unlock()
	return func() {
		shiftHookMu.Lock()
		shiftSuppressN--
		shiftHookMu.Unlock()
	}
}

// firePublishedPortShift invokes the hook from the guard unless a caller has
// suppressed it, reading both under the lock so a concurrent SetPublishedPort
// can't race the func value.
func firePublishedPortShift(service string, newPort int) {
	shiftHookMu.Lock()
	hook := OnPublishedPortShift
	suppressed := shiftSuppressN > 0
	shiftHookMu.Unlock()
	if hook != nil && !suppressed {
		hook(service, newPort)
	}
}

// firePublishedPortShiftForced invokes the hook ignoring suppression, for the
// deliberate end-of-change fire in SetPublishedPort.
func firePublishedPortShiftForced(service string, newPort int) {
	shiftHookMu.Lock()
	hook := OnPublishedPortShift
	shiftHookMu.Unlock()
	if hook != nil {
		hook(service, newPort)
	}
}

// ensureUnitStatus is the seam the port guard reads unit state through, so tests
// can decide it instead of inheriting whatever the developer happens to be running.
var ensureUnitStatus = podman.UnitStatus

// guardRecordedPorts re-tests a port a service is already recorded on, moving it
// when something else took it while the service was down. Not on macOS: the VM
// can hold a service's own port after it stops, so the test moved services off
// their own ports and left sites behind. There a recorded port sticks.
var guardRecordedPorts = !platform.Current.UsesMachineVM

// unitActive reports whether a service's own systemd unit is currently up.
func unitActive(name string) bool {
	status, _ := ensureUnitStatus("lerd-" + name)
	return status == "active" || status == "activating"
}

// ensureContainerRunning is the seam the port guard reads container state
// through, so tests decide it instead of inheriting the live runtime.
var ensureContainerRunning = podman.ContainerRunningKnown

// holdsItsPort reports whether a service is itself the owner of the port it
// publishes, which is what stops the guard from treating its own listener as a
// foreign one (see maybeShiftPublishedPort). The unit being up is not enough:
// a unit that cannot bind is restarted by systemd and reads as "activating"
// throughout, so the unit state alone would name a service that cannot start as
// the owner of the port it cannot bind, and the guard would never move it.
//
// A podman that cannot be asked (the VM restarting or stalled) still forwards
// the ports it held, so the bind test fails on the service's own port. Not
// knowing is no evidence of a foreign owner, and guessing moved every service.
func holdsItsPort(name string) bool {
	running, known := ensureContainerRunning("lerd-" + name)
	if !known {
		return true
	}
	return unitActive(name) && running
}

// maybeShiftPublishedPort decides whether a service whose primary host port is
// `primary` should be moved to a free port, returning the new port or 0 to keep
// the default. Port availability is the ONLY signal — lerd never inspects host
// files, sockets, or binaries to decide. A port is only reclaimed while the
// service is down (active == false): a running service holds its own port, and
// counting that as a collision would shuffle a healthy service on every quadlet
// rewrite (family regeneration, config edit, update). The next free port skips
// anything another lerd service already publishes (reserved), even when stopped,
// so two units don't collide at boot. Returns 0 when the port is fine, the
// service is up, or no free port exists.
func maybeShiftPublishedPort(name string, primary int, active bool) int {
	if primary <= 0 || active {
		return 0
	}
	// Keep the port when it is free to bind AND no other installed lerd service
	// already claims it. Since #704 every family member defaults to the family's
	// canonical port, so two stopped siblings both bind-test free — the claim
	// check is what shifts the later one so they can't collide at boot. A phantom
	// default preset that isn't installed doesn't claim its port, so a single
	// database of any family still lands on the canonical.
	if freeport.Bindable(primary) && !portClaimedByOtherInstalled(name, primary) {
		return 0
	}
	reserved := lerdReservedPorts()
	return freeport.FirstFree(primary+1, func(p int) bool {
		return reserved[p] || !freeport.Bindable(p)
	})
}

// notePortShift tells the user a service moved off a port it could not bind and
// how to put it somewhere else. Stderr, never stdout: this path runs in-process
// inside the MCP stdio server, which reserves stdout for the JSON-RPC stream.
func notePortShift(name string, from, to int) {
	fmt.Fprintf(os.Stderr, "Note: 127.0.0.1:%d is in use; publishing lerd-%s on 127.0.0.1:%d instead.\n", from, name, to)
	fmt.Fprintf(os.Stderr, "      (override with: lerd service port %s <port>)\n", name)
}

// portClaimedByOtherInstalled reports whether host port p is held by an INSTALLED
// lerd service other than self — the trigger for #704's canonical-port sharing.
// Install state gates it (via ServiceInstalled) so a seeded-but-never-installed
// default preset never blocks a single-instance install from the canonical port,
// while a genuinely installed sibling does force the shift. Effective ports come
// from cfg.Services (default presets + published-port overrides) and, for customs
// whose ports live only in their YAML, from ListCustomServices.
func portClaimedByOtherInstalled(self string, p int) bool {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		return false
	}
	// serviceEffectiveHostPorts includes a multi-port service's un-overridden
	// secondary defaults (mailpit's 8025, rustfs' 9001), which HostPorts() omits,
	// so a stopped sibling still reserves them and two units can't collide at boot.
	claims := func(name string, sc config.ServiceConfig) bool {
		for _, hp := range serviceEffectiveHostPorts(name, sc) {
			if hp == p {
				return true
			}
		}
		return false
	}
	seen := map[string]bool{}
	for name, sc := range cfg.Services {
		if name == self || !ServiceInstalled(name) {
			continue
		}
		seen[name] = true
		if claims(name, sc) {
			return true
		}
	}
	customs, err := config.ListCustomServices()
	if err != nil {
		return false
	}
	for _, c := range customs {
		if c.Name == self || seen[c.Name] || !ServiceInstalled(c.Name) {
			continue // seen entries were fully covered by the cfg.Services loop
		}
		if claims(c.Name, cfg.Services[c.Name]) { // zero config when unconfigured
			return true
		}
	}
	return false
}

// lerdReservedPorts collects the host ports already claimed by lerd's own services
// so the port-ownership guard never auto-picks a port another lerd service will
// bind. It delegates to config.ReservedHostPorts, the single shared definition the
// host-proxy dev-server allocator consumes too: configured services' effective
// ports, every bundled preset's defaults, and installed customs. A preset default
// matters even for a STOPPED service — nothing is listening, so freeport.Bindable()
// would report it free, and handing it out would collide when both units start at
// boot (the failure this guard exists to prevent).
func lerdReservedPorts() map[int]bool {
	return config.ReservedHostPorts()
}

// persistPublishedPort records port as service name's published port in global
// config, returning an error on any load/save failure. The port-ownership guard
// calls this BEFORE writing the quadlet so it can fail closed: if the choice can't
// be persisted, erroring is safer than writing a quadlet on the host-owned default
// port, which systemd's boot autostart would then bind and take the host server down.
func persistPublishedPort(name string, port int) error {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		return fmt.Errorf("loading global config: %w", err)
	}
	entry := cfg.Services[name]
	entry.PublishedPort = port
	cfg.Services[name] = entry
	if err := config.SaveGlobal(cfg); err != nil {
		return fmt.Errorf("saving published port %d for %s: %w", port, name, err)
	}
	return nil
}

// persistPublishedPortFor records port as the host override for the mapping whose
// container-internal port is containerPort, the secondary-port analogue of
// persistPublishedPort. Used by the port-ownership guard when it shifts a
// non-primary published port off a host-owned default. Fails closed like its
// primary sibling so the quadlet never publishes a port the config doesn't record.
func persistPublishedPortFor(name string, containerPort, port int) error {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		return fmt.Errorf("loading global config: %w", err)
	}
	entry := cfg.Services[name]
	if entry.PublishedPorts == nil {
		entry.PublishedPorts = map[int]int{}
	}
	entry.PublishedPorts[containerPort] = port
	cfg.Services[name] = entry
	if err := config.SaveGlobal(cfg); err != nil {
		return fmt.Errorf("saving published port %d for %s container port %d: %w", port, name, containerPort, err)
	}
	return nil
}

// WithURLPort returns rawURL with its host port set to port, preserving scheme,
// userinfo, host, and path. Used to keep a service's developer-facing connection
// URL in sync after its published port is overridden. Returns the input unchanged
// when it is empty, unparseable, or has no host.
func WithURLPort(rawURL string, port int) string {
	if rawURL == "" || port <= 0 {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return rawURL
	}
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	return u.String()
}

// WithDashboardPort re-ports a dashboard URL to follow a published-port move of
// whichever mapping it is served on. It matches the URL's host port against the
// service's default port mappings, resolves that mapping's effective host port
// (per-port override, then primary override, then default), and rewrites the URL
// to it. A dashboard on the primary (meilisearch's 7700) follows a primary move;
// one on a secondary (mailpit's 8025 UI, rustfs' 9001 console) follows only a
// move of that secondary, and stays put otherwise. Proxied same-origin paths
// (/_svc/<name>/) have no host and pass through unchanged.
func WithDashboardPort(rawURL string, defaultPorts []string, cfg config.ServiceConfig) string {
	if rawURL == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return rawURL
	}
	dashHost, _ := strconv.Atoi(u.Port())
	if dashHost <= 0 {
		return rawURL
	}
	for i, spec := range defaultPorts {
		if podman.PrimaryHostPort([]string{spec}) != dashHost {
			continue
		}
		eff := cfg.HostPortFor(podman.ContainerPort(spec), dashHost, i == 0)
		return WithURLPort(rawURL, eff)
	}
	return rawURL
}

// PhaseEvent is one step of the streaming preset-install flow.
type PhaseEvent struct {
	Phase   string `json:"phase"`
	Image   string `json:"image,omitempty"`
	Message string `json:"message,omitempty"`
	Dep     string `json:"dep,omitempty"`
	State   string `json:"state,omitempty"`
	Unit    string `json:"unit,omitempty"`
	// Bytes is the estimated download size of Image, read from the registry
	// manifest before the pull starts. 0 when the registry did not answer.
	Bytes int64 `json:"bytes,omitempty"`
}

// discloseImagePull announces a pull with the size it is about to download,
// so no service operation commits to bytes the user never saw coming.
func discloseImagePull(image string, emit func(PhaseEvent)) {
	bytes, _ := imagepull.Size(image)
	emit(PhaseEvent{Phase: "pulling_image", Image: image, Bytes: bytes})
}

// InstallPresetStreaming runs the full install flow and emits a PhaseEvent
// at every step. The image is pulled before the service is registered (config
// + quadlet) so a failed pull never leaves a registered-but-broken service
// behind; pulling here also turns the hidden on-demand pull latency into
// visible progress in the UI. Registration precedes the dependency-start loop
// so a dependency that fails to start still leaves the service installed on
// disk; this matters for reinstall, which has already removed the prior copy.
func InstallPresetStreaming(name, version string, emit func(PhaseEvent)) (*config.CustomService, error) {
	if err := refuseWhileMachineParked(name); err != nil {
		return nil, err
	}
	return installPresetOnImage(name, version, "", emit)
}

// refuseWhileMachineParked closes the container service store while auto-stop
// keeps the Podman Machine stopped, rather than a new install booting it again.
func refuseWhileMachineParked(name string) error {
	// On Apple's runtime services never run in the Podman Machine.
	if podman.MachineParked == nil || !podman.MachineParked() || appleServicesFn() {
		return nil
	}
	return fmt.Errorf("%s runs in a container, and auto-stop keeps the Podman Machine stopped while no container is installed and unpaused; run `lerd machine auto-stop off` to add container services again", name)
}

// refuseFirstStart is the refusal a never-installed built-in gets while parked.
// It reads config only, so a GET such as a download estimate may call it.
func refuseFirstStart(name string) error {
	if IsBuiltin(name) && !ServiceInstalled(name) {
		return refuseWhileMachineParked(name)
	}
	return nil
}

// WakeForStart refuses a first install while parked, then wakes a VM auto-stop
// left down so an image check sees the real store. An external server needs no VM.
func WakeForStart(name string) (release func(), err error) {
	if err := refuseFirstStart(name); err != nil {
		return nil, err
	}
	if svc, err := config.LoadCustomService(name); err == nil && svc.External != nil {
		return func() {}, nil
	}
	if podman.MachineWake == nil || appleServicesFn() {
		return func() {}, nil
	}
	return podman.MachineWake("lerd-" + name)
}

// appleServicesFn is config.AppleContainers behind a seam for tests.
var appleServicesFn = config.AppleContainers

// installPresetOnImage is InstallPresetStreaming on a given image, so a
// reinstall puts back the patch release the service ran, not the preset's tag.
func installPresetOnImage(name, version, image string, emit func(PhaseEvent)) (*config.CustomService, error) {
	svc, err := resolvePresetOnImage(name, version, image)
	if err != nil {
		return nil, err
	}

	if svc.Image != "" && !podman.ImageExists(svc.Image) {
		discloseImagePull(svc.Image, emit)
		pullErr := podman.PullImageWithProgress(svc.Image, func(line string) {
			emit(PhaseEvent{Phase: "pulling_image", Message: line})
		})
		if pullErr != nil {
			return nil, pullErr
		}
	}

	emit(PhaseEvent{Phase: "installing_config"})
	if err := registerPreset(svc); err != nil {
		return nil, err
	}

	for _, dep := range svc.DependsOn {
		emit(PhaseEvent{Phase: "starting_deps", Dep: dep, State: "starting"})
		resolved, err := EnsureDependencyRunning(dep)
		if err != nil {
			return svc, fmt.Errorf("starting dependency %q: %w", dep, err)
		}
		emit(PhaseEvent{Phase: "starting_deps", Dep: resolved, State: "ready"})
	}

	unit := "lerd-" + svc.Name
	emit(PhaseEvent{Phase: "starting_unit", Unit: unit})
	// StartService rewrites the quadlet after deps, starts the unit, and
	// regenerates discover_family consumers — same path as CLI/UI/MCP start.
	if err := StartService(svc.Name); err != nil {
		return svc, err
	}

	emit(PhaseEvent{Phase: "waiting_ready", Unit: unit})
	if err := waitReadyFn(svc.Name, 60*time.Second); err != nil {
		return svc, err
	}

	// A service installed after its sites were linked comes up empty, and
	// nothing else would ever create the databases and buckets those sites
	// already point at. Best-effort: one unprovisionable site must not fail an
	// install that otherwise succeeded.
	if err := installReprovFn(svc.Name, emit); err != nil {
		emit(PhaseEvent{Phase: "reprovisioning_failed", Message: err.Error()})
	}
	// A service that needs a domain needs it from the moment it exists, not from
	// the next start: the first thing the user does with a fresh object store is
	// point an app at it, and a URL signed before the name exists is already
	// wrong.
	for _, adopted := range AdoptDefaultServiceDomains() {
		emit(PhaseEvent{Phase: "domain_adopted", Message: adopted + ": " + config.ServiceDomain(adopted)})
	}
	syncDashboardVhost()
	return svc, nil
}

// installReprovFn is the seam InstallPresetStreaming uses to recreate per-site
// state on the freshly installed service; swapped in tests.
var installReprovFn = ReprovisionLinkedSites

// InstallPresetByName materialises a bundled preset as a custom service.
// version selects a tag for multi-version presets; empty falls back to the
// preset's DefaultVersion. It resolves and registers in one shot; callers that
// need to pull the image before registering (so a failed pull leaves nothing
// behind) should use resolvePresetForInstall + registerPreset instead.
func InstallPresetByName(name, version string) (*config.CustomService, error) {
	if err := refuseWhileMachineParked(name); err != nil {
		return nil, err
	}
	svc, err := resolvePresetForInstall(name, version)
	if err != nil {
		return nil, err
	}
	if err := registerPreset(svc); err != nil {
		return nil, err
	}
	// Same reason as the streaming path: the name has to exist before anything
	// signs a URL against it.
	AdoptDefaultServiceDomains()
	syncDashboardVhost()
	return svc, nil
}

// resolvePresetOnImage resolves like an install, then swaps in image when one
// is given.
func resolvePresetOnImage(name, version, image string) (*config.CustomService, error) {
	svc, err := resolvePresetForInstall(name, version)
	if err != nil || image == "" {
		return svc, err
	}
	svc.Image = image
	return svc, nil
}

// resolvePresetForInstall loads and validates a preset into a CustomService
// without writing anything to disk. Separating resolution from registration
// lets the streaming install pull the image first and bail before any state is
// written when the pull fails.
func resolvePresetForInstall(name, version string) (*config.CustomService, error) {
	// EnsurePreset, not LoadPreset: an install is the deliberate entry point that
	// may fetch a store-only preset (or refresh a stale cached one) before we
	// materialise it. Built-ins resolve locally with no network touch.
	preset, err := config.EnsurePreset(name)
	if err != nil {
		return nil, err
	}
	if version != "" && len(preset.Versions) == 0 {
		return nil, fmt.Errorf("preset %q does not declare versions", name)
	}
	svc, err := preset.Resolve(version)
	if err != nil {
		return nil, err
	}
	// A resolved built-in name (the canonical version of a default preset, e.g. a
	// removed redis being reinstalled) is recreated through its default quadlet by
	// registerPreset rather than saved as a custom service that would shadow the
	// built-in; a fully-installed one is idempotently re-materialised.
	if IsBuiltin(svc.Name) {
		return svc, nil
	}
	// Only a fully-installed service (YAML and unit both present) blocks install.
	// A partial remnant (YAML-only after an interrupted install, or a quadlet-only
	// orphan) is healed by letting registerPreset rewrite both here.
	if config.CustomServiceExists(svc.Name) && UnitInstalledFn("lerd-"+svc.Name) {
		return nil, fmt.Errorf("custom service %q already exists; remove it first with: lerd service remove %s", svc.Name, svc.Name)
	}
	if missing := MissingPresetDependencies(svc); len(missing) > 0 {
		return nil, fmt.Errorf("preset %q requires service(s) %s to be installed first", svc.Name, strings.Join(missing, ", "))
	}
	return svc, nil
}

// registerPreset persists a resolved preset: it saves the YAML config, writes
// the quadlet, and regenerates family consumers. Run only after any required
// image pull has succeeded.
func registerPreset(svc *config.CustomService) error {
	// Installing on purpose undoes a removal.
	_ = config.SetServiceRemoved(svc.Name, false)
	// A canonical built-in is a removed default preset being reinstalled: recreate
	// its default quadlet instead of persisting a custom-service YAML that would
	// collide with the built-in of the same name.
	if IsBuiltin(svc.Name) {
		return EnsureDefaultPresetQuadlet(svc.Name)
	}
	if err := config.SaveCustomService(svc); err != nil {
		return fmt.Errorf("saving service config: %w", err)
	}
	if err := EnsureCustomServiceQuadlet(svc); err != nil {
		return fmt.Errorf("writing quadlet: %w", err)
	}
	if svc.Family != "" {
		RegenerateFamilyConsumers(svc.Family)
	}
	return nil
}

// MissingPresetDependencies returns declared dependencies that ResolveDependency
// cannot satisfy, or that are only met by a drop-in the consumer cannot bind
// (no discover_family covering it and no pinned lerd-<dep> host to rewrite).
// Each entry is the dependency name, with known drop-in alternatives listed
// when the store or the consumer's admin_for declares any.
func MissingPresetDependencies(svc *config.CustomService) []string {
	var missing []string
	for _, dep := range svc.DependsOn {
		resolved := ResolveDependency(dep)
		if resolved == "" || (resolved != dep && !consumerCanUseDropIn(svc, dep, resolved)) {
			missing = append(missing, missingDepLabel(dep, svc))
		}
	}
	return missing
}

// consumerCanUseDropIn reports whether svc can wire a non-literal satisfier for
// dep: discover_family that names dep or the satisfier's family, or a pinned
// lerd-<dep> host that RewriteDependencyHosts can retarget. Without one of those,
// RedisInsight-on-Valkey (and similar) would install green and then time out
// talking to a hardcoded lerd-redis host.
func consumerCanUseDropIn(svc *config.CustomService, dep, resolved string) bool {
	if svc == nil {
		return false
	}
	if pinsDependencyHost(svc, dep) {
		return true
	}
	families := consumerDiscoverFamilies(svc)
	if len(families) == 0 {
		return false
	}
	resolvedFam := ServiceFamily(resolved)
	for _, fam := range families {
		if fam == dep || (resolvedFam != "" && fam == resolvedFam) {
			return true
		}
	}
	return false
}

// ResolveDependency returns an installed service that meets dep: the named
// service itself, or any installed service whose family or env_role is dep.
// Prefers the literal name when installed; among drop-ins prefers same-family
// members over env_role substitutes, then sorted name. Empty when nothing
// installed satisfies dep.
func ResolveDependency(dep string) string {
	return resolveDependency(dep, "", false)
}

// resolveDependency is ResolveDependency with an optional installed service
// excluded and an optional running-only filter (stop-cascade asks "would this
// dep still be met by something up without me?").
func resolveDependency(dep, exclude string, runningOnly bool) string {
	if ServiceInstalled(dep) && dep != exclude && (!runningOnly || serviceIsRunning(dep)) {
		return dep
	}
	var family, role []string
	seen := map[string]bool{}
	consider := func(name string) {
		if name == "" || name == dep || name == exclude || seen[name] || !ServiceInstalled(name) {
			return
		}
		if runningOnly && !serviceIsRunning(name) {
			return
		}
		seen[name] = true
		switch {
		case depFamilyMatch(name, dep):
			family = append(family, name)
		case depRoleMatch(name, dep):
			role = append(role, name)
		}
	}
	if customs, err := config.ListCustomServices(); err == nil {
		for _, svc := range customs {
			consider(svc.Name)
		}
	}
	for _, name := range config.DefaultPresetNames() {
		consider(name)
	}
	sort.Strings(family)
	sort.Strings(role)
	if len(family) > 0 {
		return family[0]
	}
	if len(role) > 0 {
		return role[0]
	}
	return ""
}

func serviceIsRunning(name string) bool {
	// No seam (unit tests): treat installed as running so cascade tests that
	// omit ServiceRunning keep working. Production always sets the seam.
	if config.ServiceRunning == nil {
		return true
	}
	return config.ServiceRunning(name)
}

// EnsureDependencyRunning resolves dep to an installed satisfier and starts it.
func EnsureDependencyRunning(dep string) (string, error) {
	name := ResolveDependency(dep)
	if name == "" {
		return "", fmt.Errorf("%s not installed", missingDepLabel(dep, nil))
	}
	if err := EnsureServiceRunning(name); err != nil {
		return name, err
	}
	if err := ensureDefaultDatabase(name); err != nil {
		return name, err
	}
	return name, nil
}

// DependencyDisplayName is the short name to show for dep in CLI/TUI/UI: the
// preset the installed satisfier came from (mariadb for mariadb-11-8), the
// satisfier's own name when it has no preset, or dep when nothing is installed.
// Prefers a running satisfier so the dashboard does not show phpMyAdmin hanging
// off a grey mysql chip while MariaDB is the engine actually serving it.
func DependencyDisplayName(dep string) string {
	resolved := resolveDependency(dep, "", true)
	if resolved == "" {
		resolved = ResolveDependency(dep)
	}
	if resolved == "" {
		return dep
	}
	if svc, err := config.LoadCustomService(resolved); err == nil && svc.Preset != "" {
		return svc.Preset
	}
	return resolved
}

// DependencyDisplayNames maps each declared depends_on entry through
// DependencyDisplayName.
func DependencyDisplayNames(deps []string) []string {
	if len(deps) == 0 {
		return nil
	}
	out := make([]string, len(deps))
	for i, dep := range deps {
		out[i] = DependencyDisplayName(dep)
	}
	return out
}

func serviceSatisfiesDep(name, dep string) bool {
	return depFamilyMatch(name, dep) || depRoleMatch(name, dep)
}

func depFamilyMatch(name, dep string) bool {
	if svc, err := config.LoadCustomService(name); err == nil {
		return config.FamilyOf(svc) == dep
	}
	return config.FamilyOfName(name) == dep
}

func depRoleMatch(name, dep string) bool {
	if svc, err := config.LoadCustomService(name); err == nil {
		return config.EnvRoleOf(svc) == dep
	}
	if p, err := config.LoadPreset(name); err == nil {
		return p.EnvRole == dep
	}
	return false
}

// ListStoreDropIns, when set, returns store-index preset names that declare
// family or env_role matching dep. Wired from cli so serviceops does not import
// store. Nil keeps dropInPresets on the local preset list only.
var ListStoreDropIns func(dep string) []string

// missingDepLabel is dep, plus drop-in alternatives from local presets, the
// store index, and the consumer's admin_for list (so phpMyAdmin can name
// mariadb before that preset has been cached locally).
func missingDepLabel(dep string, consumer *config.CustomService) string {
	alts := dropInPresets(dep, consumer)
	if len(alts) == 0 {
		return dep
	}
	return dep + " (or " + strings.Join(alts, ", ") + ")"
}

func dropInPresets(dep string, consumer *config.CustomService) []string {
	seen := map[string]bool{dep: true}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	if metas, err := config.ListPresets(); err == nil {
		for _, m := range metas {
			p, err := config.LoadPreset(m.Name)
			if err != nil {
				continue
			}
			if p.Family == dep || p.EnvRole == dep {
				add(p.Name)
			}
		}
	}
	if ListStoreDropIns != nil {
		for _, name := range ListStoreDropIns(dep) {
			add(name)
		}
	}
	if consumer != nil {
		for _, name := range consumer.AdminFor {
			add(name)
		}
	}
	sort.Strings(out)
	return out
}

// EnsureDefaultPresetQuadlet writes the quadlet for a default-preset service
// (mysql, postgres, redis, ...) by resolving the canonical CustomService from
// its YAML preset, layering the user's image / extra-port overrides from
// global config, applying the platform-specific image override last (matching
// the legacy "platform override wins" semantics), and finally writing through
// the shared custom-service quadlet writer.
//
// This replaces the older embedded-template flow (cli.ensureServiceQuadlet)
// so default services and add-on presets share one code path.
func EnsureDefaultPresetQuadlet(name string) error {
	return EnsureDefaultPresetQuadletPinned(name, "")
}

// EnsureDefaultPresetQuadletPinned is the reinstall-aware sibling of
// EnsureDefaultPresetQuadlet. When pinnedImage is non-empty, it is used as
// the source-of-truth for the Image= line, taking precedence over both the
// preset.Image fallback and the on-disk preserved image. Reinstall captures
// the on-disk image *before* RemoveService deletes the quadlet, then passes
// it here so the fresh install pins the same tag the user was running —
// otherwise the rolling preset.Image bump that the v1.19.0-beta.6 fix was
// designed to prevent fires on every reinstall.
//
// Callers outside the reinstall path should use EnsureDefaultPresetQuadlet
// (which passes pinnedImage="").
func EnsureDefaultPresetQuadletPinned(name, pinnedImage string) error {
	if keepsUnitWithoutDefinition(name) {
		return nil
	}
	svc, err := resolveDefaultPresetService(name, pinnedImage)
	if err != nil {
		return err
	}
	return EnsureCustomServiceQuadlet(svc)
}

// keepsUnitWithoutDefinition reports an installed default service whose definition
// is not cached yet: its unit is all lerd has to run it by, so it stays as it is.
func keepsUnitWithoutDefinition(name string) bool {
	return config.IsDefaultPreset(name) && !config.PresetExists(name) && podman.QuadletInstalled("lerd-"+name)
}

// ensureDefaultPresetQuadletDiff re-renders an installed default service's unit
// on the image it already runs, so a refresh never doubles as an upgrade, and
// reports whether the unit on disk changed.
func ensureDefaultPresetQuadletDiff(name string) (bool, error) {
	if keepsUnitWithoutDefinition(name) {
		return false, nil
	}
	installed := podman.InstalledImage("lerd-" + name)
	if installed == "" {
		return false, nil
	}
	svc, err := resolveDefaultPresetService(name, installed)
	if err != nil {
		return false, err
	}
	return ensureCustomServiceQuadletDiff(svc)
}

// resolveDefaultPresetService builds the CustomService a default preset renders
// to, with the image pins, platform override and version corrections already
// applied. Split out of EnsureDefaultPresetQuadletPinned so the dynamic_env
// consumer scan can resolve a default the same way the install path does,
// instead of handing the shared preset cache to a resolver that writes to it.
func resolveDefaultPresetService(name, pinnedImage string) (*config.CustomService, error) {
	if !config.IsDefaultPreset(name) {
		return nil, fmt.Errorf("not a default preset: %q", name)
	}
	p, err := config.LoadPreset(name)
	if err != nil {
		return nil, err
	}
	canonicalPin := ""
	pinnedUserImage := ""
	if cfg, loadErr := config.LoadGlobal(); loadErr == nil {
		if svcCfg, ok := cfg.Services[name]; ok {
			canonicalPin = svcCfg.CanonicalVersion
			pinnedUserImage = svcCfg.Image
		}
	}
	// The published-port override, the extra published ports, and the generic
	// port-availability guard are all applied once, downstream, in
	// EnsureCustomServiceQuadlet (the choke point every service quadlet passes
	// through), so this preset path just resolves the default ports and hands the
	// service off.
	hasUserPin := pinnedUserImage != ""
	// Backfill for pre-existing installs that pre-date this feature: if no
	// pin is recorded but a container is running, derive the major from the
	// installed image tag and pin against the matching version.
	if canonicalPin == "" && len(p.Versions) > 0 {
		var probe string
		if hasUserPin {
			probe = pinnedUserImage
		} else {
			probe = podman.InstalledImage("lerd-" + name)
		}
		if probe != "" {
			canonicalPin = matchVersionByImageTag(probe, p.Versions)
		}
	}
	var svc *config.CustomService
	if canonicalPin != "" && len(p.Versions) > 0 {
		svc, err = p.ResolvePinned(canonicalPin)
	} else {
		svc, err = p.Resolve("")
	}
	if err != nil {
		return nil, err
	}
	if hasUserPin {
		svc.Image = pinnedUserImage
	}
	preservedExisting := false
	if pinnedImage != "" {
		// Reinstall path: preserve the user's pre-remove tag verbatim. Skip
		// the strategy / track_latest blocks below so a reinstall really
		// reinstalls "the same thing", not "the same thing + an upgrade".
		svc.Image = pinnedImage
		preservedExisting = true
	} else if !hasUserPin {
		// Honor the on-disk image when the preset's update_strategy says we
		// shouldn't auto-jump to a newer line. Without this, the install rewrite
		// (`lerd update` → `install --from-update` → this function) silently bumps
		// users from their installed minor (e.g. meilisearch v1.7.x) to whatever
		// the new preset.Image declares (v1.42), bypassing the per-service
		// migration UX that `lerd service update` enforces. Rolling-strategy
		// services (mailpit, rustfs, gotenberg) intentionally fall through to the
		// preset image and the track_latest block below.
		strategy := registry.Strategy(p.UpdateStrategy)
		if strategy == registry.StrategyPatch || strategy == registry.StrategyMinor || strategy == registry.StrategyNone {
			if installed := podman.InstalledImage("lerd-" + name); installed != "" {
				svc.Image = installed
				preservedExisting = true
				if strategy != registry.StrategyNone {
					if newer, _ := registry.MaybeNewerTag(installed, strategy); newer != nil {
						if at := strings.LastIndex(svc.Image, ":"); at > 0 {
							svc.Image = svc.Image[:at] + ":" + newer.Name
						}
					}
				}
			}
		}
	}
	// track_latest: when there's no user pin and we did not preserve an
	// existing on-disk image, query the registry for the actual newest tag
	// in the current major + variant line. The YAML preset.Image stays as a
	// fallback when the registry is unreachable.
	if !hasUserPin && !preservedExisting && p.TrackLatest {
		if latest, _ := registry.NewestStable(svc.Image, p.AllowMajorUpgrade); latest != nil {
			if at := strings.LastIndex(svc.Image, ":"); at > 0 {
				svc.Image = svc.Image[:at] + ":" + latest.Name
			}
		}
	}
	// The data dir is the last word on which server can open it. A cluster
	// outlives both the quadlet InstalledImage reads back and the config entry
	// describing it, so every pin derived above can name an older version than
	// the files, which then refuses to start. Runs last so it corrects the
	// strategy, track_latest and reinstall branches alike. An explicit user
	// image is deliberate and stays authoritative; doctor reports that mismatch.
	if !hasUserPin {
		if tag := dataDirVersionTag(name, p); tag != "" && tag != matchVersionByImageTag(svc.Image, p.Versions) {
			if corrected, resolveErr := p.ResolvePinned(tag); resolveErr == nil {
				svc = corrected
				canonicalPin = tag
			}
		}
	}
	// First-install / backfill pin: persist the canonical tag so future YAML
	// canonical flips don't silently major-jump this install.
	if canonicalPin == "" && len(p.Versions) > 0 {
		canonicalPin = p.CanonicalTag()
	}
	if canonicalPin != "" {
		if cfg, _ := config.LoadGlobal(); cfg != nil {
			entry := cfg.Services[name]
			if entry.CanonicalVersion != canonicalPin {
				entry.CanonicalVersion = canonicalPin
				cfg.Services[name] = entry
				_ = config.SaveGlobal(cfg)
			}
		}
	}
	p.ApplyPlatformOverride(svc, runtime.GOOS)
	return svc, nil
}

// dataDirVersionTag reports the preset version tag that wrote the service's
// data dir, read from the marker file the preset declares. Empty when the
// preset declares no marker, the data dir is absent, or its contents match no
// version the preset offers.
func dataDirVersionTag(name string, p *config.Preset) string {
	if p.DataVersionFile == "" || len(p.Versions) == 0 {
		return ""
	}
	raw, err := podman.ReadUnshared(filepath.Join(config.DataSubDir(name), p.DataVersionFile))
	if err != nil {
		return ""
	}
	return matchVersionByTagString(strings.TrimSpace(string(raw)), p.Versions)
}

// matchVersionByImageTag picks the longest version tag that is a prefix of
// the installed image's tag. Lets backfill recognise postgis:16.5-3.5-alpine
// as version "16" and mysql:8.4.9 as version "8.4".
func matchVersionByImageTag(image string, versions []config.PresetVersion) string {
	// Exact full-image match first: presets whose image tag isn't derived from
	// the version string (e.g. timescaledb's …/timescaledb:latest-pg17 for
	// version "17") can only be recovered this way. Without it the tag heuristic
	// below returns "", and canonical-pin sync silently flips the major on update.
	for _, v := range versions {
		if v.Image != "" && image == v.Image {
			return v.Tag
		}
	}
	at := strings.LastIndex(image, ":")
	if at < 0 {
		return ""
	}
	return matchVersionByTagString(image[at+1:], versions)
}

// matchVersionByTagString picks the longest preset version tag that the given
// version string starts a component of. Shared by image-tag matching and the
// data-dir marker so "18-3.6-alpine" and a PG_VERSION of "18" resolve alike,
// and a mariadb_upgrade_info of "11.8.8-MariaDB" resolves to "11.8" over "11".
func matchVersionByTagString(tag string, versions []config.PresetVersion) string {
	if tag == "" {
		return ""
	}
	best := ""
	for _, v := range versions {
		if tag == v.Tag || strings.HasPrefix(tag, v.Tag+".") || strings.HasPrefix(tag, v.Tag+"-") {
			if len(v.Tag) > len(best) {
				best = v.Tag
			}
		}
	}
	return best
}

// EnsureCustomServiceQuadlet writes the quadlet for a custom service and
// reloads systemd only when the file actually changed on disk. Materialises
// any declared file mounts and resolves dynamic_env directives so the
// rendered quadlet has the computed values.
func EnsureCustomServiceQuadlet(svc *config.CustomService) error {
	_, err := ensureCustomServiceQuadletDiff(svc)
	return err
}

// ensureCustomServiceQuadletDiff is EnsureCustomServiceQuadlet and also reports
// whether the on-disk unit changed, so family-consumer regen can skip a bounce
// when discover_family resolved to the same host list.
func ensureCustomServiceQuadletDiff(svc *config.CustomService) (bool, error) {
	if svc.External != nil {
		return false, nil
	}
	// Generic port-ownership guard — the single place every service quadlet
	// (DB presets, redis, meilisearch, custom) passes through. When this service
	// is down and the host port it would publish can't be bound, shift to the next
	// free port and persist it. Port availability is the ONLY signal: lerd never
	// inspects host files, sockets, or binaries. Persist FIRST, failing closed, so
	// the quadlet never publishes a port the config doesn't record.
	pp := config.ServicePublishedPort(svc.Name)
	// The one exception: another installed service already publishes the recorded
	// port. A removed service keeps its config entry, so its port can be handed on
	// while it is gone and then reclaimed by a reinstall — sticking to it here would
	// put two units on one port at boot. Drop the stale record and guard again.
	if pp > 0 && portClaimedByOtherInstalled(svc.Name, pp) {
		if err := persistPublishedPort(svc.Name, 0); err != nil {
			return false, fmt.Errorf("clearing lerd-%s off already-published port %d: %w", svc.Name, pp, err)
		}
		pp = 0
	}
	shifted := false
	primary := pp
	if primary == 0 {
		primary = podman.PrimaryHostPort(svc.Ports)
	}
	if pp == 0 || guardRecordedPorts {
		if free := maybeShiftPublishedPort(svc.Name, primary, holdsItsPort(svc.Name)); free > 0 {
			if err := persistPublishedPort(svc.Name, free); err != nil {
				return false, fmt.Errorf("shifting lerd-%s off in-use port %d: %w", svc.Name, primary, err)
			}
			pp = free // use the just-persisted value directly — no second config read to diverge
			notePortShift(svc.Name, primary, free)
			// Host-proxy sites reach this service over the published loopback port,
			// so their .env must follow the shift. The CLI registers the refresh hook.
			firePublishedPortShift(svc.Name, free)
			shifted = true
		}
	}
	// Apply the recorded published port (guard-shifted or set via `lerd service
	// port`) to the primary host mapping and the connection URL, leaving the
	// container-internal port — and every bridge/env reference to it — untouched.
	// 0 means "use the preset/version default", a no-op for the unmoved majority.
	if pp > 0 {
		svc.Ports = podman.SetPrimaryHostPort(svc.Ports, pp)
		svc.ConnectionURL = WithURLPort(svc.ConnectionURL, pp)
	}
	// Secondary published ports (mailpit's UI, rustfs' console): apply any recorded
	// per-port override, then run the same ownership guard the primary gets on the
	// rest — an unoverridden secondary whose default host port is taken shifts to a
	// free port and persists, so a multi-port service can't fail to bind at boot.
	overrides := config.ServicePublishedPorts(svc.Name)
	for i, spec := range svc.Ports {
		if i == 0 {
			continue // primary handled above
		}
		cport := podman.ContainerPort(spec)
		if cport == 0 {
			continue
		}
		host := podman.PrimaryHostPort([]string{spec})
		if hport, ok := overrides[cport]; ok && hport > 0 {
			if !guardRecordedPorts {
				svc.Ports = podman.SetHostPortForContainerPort(svc.Ports, cport, hport)
				continue
			}
			host = hport
		}
		if free := maybeShiftPublishedPort(svc.Name, host, holdsItsPort(svc.Name)); free > 0 && free != host {
			if err := persistPublishedPortFor(svc.Name, cport, free); err != nil {
				return false, fmt.Errorf("shifting lerd-%s off in-use port %d: %w", svc.Name, host, err)
			}
			notePortShift(svc.Name, host, free)
			host = free
			shifted = true
		}
		if host > 0 && host != podman.PrimaryHostPort([]string{spec}) {
			svc.Ports = podman.SetHostPortForContainerPort(svc.Ports, cport, host)
		}
	}
	if shifted {
		// lerd's own vhost names the mount of every dashboard served at a path of
		// its own, and a service that just moved may be one the file predates.
		syncDashboardVhost()
		followPublishedPort(svc.Name)
	}
	// Extra published ports (set via `lerd service expose` / the Web UI ports
	// modal) apply to any bundled preset, not just default-stack ones. Appended
	// here at the shared choke point — after the primary-port guard reads the
	// unpolluted mapping — so the preset and materialised-preset paths behave
	// identically.
	if extra := config.ServiceExtraPorts(svc.Name); len(extra) > 0 {
		svc.Ports = append(svc.Ports, extra...)
	}
	if svc.DataDir != "" {
		if err := config.EnsureServiceDataDir(svc.Name); err != nil {
			return false, fmt.Errorf("creating data directory for %s: %w", svc.Name, err)
		}
	}
	if err := config.MaterializeServiceFiles(svc); err != nil {
		return false, err
	}
	if err := config.MaterializeServiceTuning(svc); err != nil {
		return false, err
	}
	if err := config.ResolveDynamicEnv(svc); err != nil {
		return false, err
	}
	// Retarget a pinned dependency host (RI_REDIS_HOST=lerd-redis) to the
	// drop-in that actually satisfies it (lerd-valkey), driven by depends_on so
	// the store YAML stays parseable by binaries that predate this.
	config.RewriteDependencyHosts(svc)
	// Re-validate post dynamic_env and for inline services that skip
	// SaveCustomService: this is the choke point every quadlet passes through.
	if err := config.ValidateCustomService(svc); err != nil {
		return false, err
	}
	// Before the quadlet exists, not after: podman creates a directory at a
	// missing Volume source, and on macOS WriteQuadletDiff itself pre-creates
	// bind-mount parents, so the hosts mount has to be a regular file already.
	if err := podman.EnsureServiceHostsFile(svc.ShareHosts); err != nil {
		return false, fmt.Errorf("ensuring hosts mount source for %s: %w", svc.Name, err)
	}
	content := podman.GenerateCustomQuadlet(svc)
	quadletName := "lerd-" + svc.Name
	changed, err := podman.WriteQuadletDiff(quadletName, content)
	if err != nil {
		return false, fmt.Errorf("writing unit for %s: %w", svc.Name, err)
	}
	// Record the image lerd is installing so cleanup can reclaim it later even
	// though podman, not lerd, pulls the bytes when the quadlet first starts.
	// Without this the pull ledger only sees images pulled through lerd's own
	// pull path, and cleanup's managed tier cannot tell this is lerd's to reap.
	if svc.Image != "" {
		imgledger.Record(svc.Image)
	}
	return changed, podman.DaemonReloadIfNeeded(changed)
}

// EnsureServiceRunning brings a service and its depends_on up for env/link/db and
// waits until it is ready. Unlike StartService it neither marks it manually started
// nor starts reverse dependents, but a cold start does refresh discover_family consumers.
func EnsureServiceRunning(name string) error {
	if externalServiceFor(name) != nil {
		return nil
	}
	unit := "lerd-" + name
	// A site still naming a service the user removed must not bring it back.
	if config.ServiceIsRemoved(name) {
		return fmt.Errorf("%s was removed with `lerd service remove`; install it again to use it", name)
	}
	status, _ := podman.UnitStatus(unit)
	if status == "active" {
		// A running service is not paused, whatever started it; a stale pause
		// would make the next lerd start skip it while a site still needs it.
		_ = config.SetServicePaused(name, false)
		// Probing readiness costs a container exec, a third of a second under
		// WSL, on every php or composer run; once a run has answered, it stays
		// ready until the service starts again under a new activation id.
		if id := activationIDFn(unit); id != "" && readyActivation(name) == id {
			return nil
		}
		return resume(name, func() error { return awaitActive(name, unit) })
	}
	if IsBuiltin(name) {
		// A link naming a service never installed must not reopen the store.
		if !ServiceInstalled(name) {
			if err := refuseWhileMachineParked(name); err != nil {
				return err
			}
		}
		if err := EnsureDefaultPresetQuadlet(name); err != nil {
			return err
		}
	} else {
		svc, err := config.LoadCustomService(name)
		if err != nil {
			if config.PresetExists(name) {
				return fmt.Errorf("service %q is not installed; install it with 'lerd service preset %s'", name, name)
			}
			return fmt.Errorf("custom service %q not found: %w", name, err)
		}
		if err := StartDependencies(svc); err != nil {
			return err
		}
		if err := EnsureCustomServiceQuadlet(svc); err != nil {
			return err
		}
	}
	started := false
	err := resume(name, func() error {
		// Another caller may have started it while this one set up its unit.
		podman.InvalidateUnitStatusCache(unit)
		if status, _ := podman.UnitStatus(unit); status == "active" {
			return awaitActive(name, unit)
		}
		if err := pullStartImage(name); err != nil {
			return err
		}
		if err := startUnitRetry(unit); err != nil {
			return err
		}
		started = true
		_ = config.SetServicePaused(name, false)
		return awaitReady(name, unit, 60*time.Second)
	})
	if err != nil {
		return err
	}
	// A site's link or env can be what first starts a database, and Adminer and
	// pgAdmin only list the members of a family that are running. Outside the
	// resume, which holds only this service's lock.
	if started {
		regenConsumersFn(name)
	}
	return nil
}

// awaitActive waits for a service that is already up to answer its probe.
func awaitActive(name, unit string) error {
	if id := activationIDFn(unit); id != "" && readyActivation(name) == id {
		return nil
	}
	if err := awaitReady(name, unit, 30*time.Second); err != nil {
		return fmt.Errorf("%s is active but not yet ready: %w", name, err)
	}
	return nil
}

// awaitReady probes a started service and remembers the run that answered.
// The activation id is read before probing, so a restart in between cannot
// mark a run ready that never answered.
func awaitReady(name, unit string, timeout time.Duration) error {
	id := activationIDFn(unit)
	if err := waitReadyFn(name, timeout); err != nil {
		return err
	}
	rememberReady(name, id)
	return nil
}

// activationIDFn names the current run of a service's unit, so a probe that
// answered is not repeated within it; per platform, a seam for tests.
var activationIDFn = activationID

// regenConsumersFn refreshes the admin UIs that list a service's family after
// a start; a seam for tests.
var regenConsumersFn = RegenerateDynamicEnvConsumersForService

func readyFile(name string) string {
	return filepath.Join(config.DataDir(), "service-ready", name)
}

// readyActivation is the activation id of the service's last run that answered
// its readiness probe.
func readyActivation(name string) string {
	b, _ := os.ReadFile(readyFile(name))
	return strings.TrimSpace(string(b))
}

func rememberReady(name, id string) {
	if id == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(readyFile(name)), 0o755); err == nil {
		_ = os.WriteFile(readyFile(name), []byte(id+"\n"), 0o644)
	}
}

// StartDependencies ensures every entry in svc.DependsOn is up and ready
// before the parent is started. Each entry is resolved to an installed
// satisfier (literal name, same family, or env_role drop-in) first.
func StartDependencies(svc *config.CustomService) error {
	if svc == nil {
		return nil
	}
	for _, dep := range svc.DependsOn {
		if _, err := EnsureDependencyRunning(dep); err != nil {
			return fmt.Errorf("starting dependency %q for %q: %w", dep, svc.Name, err)
		}
	}
	return nil
}

// StopWithDependents stops custom services that declare a depends_on entry
// name can satisfy, but only when nothing else still running would satisfy
// that entry once name is gone. Otherwise the dependent stays up and the
// caller's family-consumer regen refreshes it. Then stops name itself.
//
// Returns the first stop error encountered. Unit status can lag (especially on
// launchd); ContainerRunning is checked the same way RegenerateFamilyConsumers
// does, and StopUnit is always attempted when either signal says the unit is
// up so a lagging "inactive" reading cannot report a silent success.
func StopWithDependents(name string) error {
	return stopWithDependents(name, map[string]bool{})
}

// stopWithDependents carries the set already visited. A dependent is matched by
// family and env_role, not just by literal name, so a service whose own family
// satisfies one of its own depends_on entries is its own dependent, and two that
// satisfy each other form a loop. Without this the cascade recurses until the
// stack gives out.
func stopWithDependents(name string, seen map[string]bool) error {
	if seen[name] {
		return nil
	}
	seen[name] = true

	var firstErr error
	for _, dep := range dependentsOf(name) {
		if seen[dep] || !dependentNeedsCascade(dep, name) {
			continue
		}
		if err := stopWithDependents(dep, seen); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	unit := "lerd-" + name
	status, _ := podman.UnitStatus(unit)
	up := status == "active" || status == "activating"
	if !up {
		up, _ = podman.ContainerRunning(unit)
	}
	if !up {
		return firstErr
	}
	// Show the service name (not the lerd- unit) in the shared feedback
	// vocabulary, so `lerd unlink`/`lerd stop` read as "stopping meilisearch"
	// rather than the old "Stopping lerd-meilisearch...".
	step := feedback.Start("stopping " + name)
	if err := podman.StopUnit(unit); err != nil {
		step.Fail(err)
		if firstErr == nil {
			firstErr = err
		}
		return firstErr
	}
	step.OK("")
	return firstErr
}

// DependentsOf is dependentsOf for callers outside the package.
func DependentsOf(name string) []string { return dependentsOf(name) }

// dependentsOf returns installed custom services for which name can satisfy
// some depends_on entry (literal, family, or env_role), whether or not it is
// the current ResolveDependency pick.
func dependentsOf(name string) []string {
	customs, err := config.ListCustomServices()
	if err != nil {
		return nil
	}
	var out []string
	for _, svc := range customs {
		for _, dep := range svc.DependsOn {
			if name == dep || serviceSatisfiesDep(name, dep) {
				out = append(out, svc.Name)
				break
			}
		}
	}
	return out
}

// dependentNeedsCascade reports whether stopping `stopping` would leave
// dependent with no running satisfier for a depends_on entry that stopping
// can meet. Installed-but-stopped engines do not count.
func dependentNeedsCascade(dependent, stopping string) bool {
	svc, err := config.LoadCustomService(dependent)
	if err != nil {
		return true
	}
	for _, dep := range svc.DependsOn {
		if stopping != dep && !serviceSatisfiesDep(stopping, dep) {
			continue
		}
		if resolveDependency(dep, stopping, true) == "" {
			return true
		}
	}
	return false
}

// ServiceFamily returns the family of a service by name. Honours the
// explicit Family field on a custom service first, falls back to
// config.InferFamily for built-ins and pattern-matched alternates.
func ServiceFamily(name string) string { return config.FamilyOfName(name) }

// waitReadyFn is podman.WaitReady; tests stub it so RefreshDiscoverFamilyConsumers
// does not need a live engine.
var waitReadyFn = waitReadyFirstStart

// RegenerateFamilyConsumersForService wraps RegenerateFamilyConsumers. When
// name is up it waits until ready first so discover_family includes this
// member; when name is down it waits until the unit is inactive so the member
// is omitted. Without those waits, consumers are rewritten with a stale host list.
func RegenerateFamilyConsumersForService(name string) {
	RegenerateDynamicEnvConsumersForService(name)
}

// RegenerateDynamicEnvConsumersForService regenerates discover_family and
// pinned-dependency-host consumers after name starts or stops.
func RegenerateDynamicEnvConsumersForService(name string) {
	unit := "lerd-" + name
	status, _ := podman.UnitStatus(unit)
	switch status {
	case "active", "activating":
		_ = waitReadyFn(name, 60*time.Second)
	default:
		running, _ := podman.ContainerRunning(unit)
		if running {
			_ = waitReadyFn(name, 60*time.Second)
		} else {
			waitUntilInactive(unit, 30*time.Second)
		}
	}
	if fam := ServiceFamily(name); fam != "" {
		RegenerateFamilyConsumers(fam)
	}
	RegenerateDependencyHostConsumers(name)
}

// RefreshDiscoverFamilyConsumers waits for running family members that any
// installed discover_family consumer cares about, then rewrites those
// consumers and every pinned-dependency-host consumer. Bulk start (lerd start / install)
// brings engines and admin UIs up together via StartUnit and never hits
// RegenerateDynamicEnvConsumersForService, so without this pass phpMyAdmin can
// start with an empty PMA_HOSTS written during pre-start reconcile when no
// engine was up yet, and RedisInsight can keep a stale RI_REDIS_HOST.
func RefreshDiscoverFamilyConsumers() {
	customs := dynamicEnvConsumers()
	seen := map[string]bool{}
	var families []string
	for _, c := range customs {
		for _, fam := range consumerDiscoverFamilies(c) {
			if seen[fam] {
				continue
			}
			seen[fam] = true
			families = append(families, fam)
		}
	}
	sort.Strings(families)
	for _, fam := range families {
		waitFamilyMembersReady(fam)
	}
	for _, fam := range families {
		RegenerateFamilyConsumers(fam)
	}
	for _, c := range customs {
		if !consumesDependencyHost(c) {
			continue
		}
		bounceConsumerIfChanged(c, "updated dependency hosts")
	}
}

// RegenerateDependencyHostConsumers rewrites installed customs that pin a
// dependency host name can satisfy, so RedisInsight picks up lerd-valkey when
// Valkey starts (or drops it when the last redis-role engine stops).
func RegenerateDependencyHostConsumers(name string) {
	customs := dynamicEnvConsumers()
	for _, c := range customs {
		if !consumesDependencyHostSatisfiedBy(c, name) {
			continue
		}
		bounceConsumerIfChanged(c, "updated dependency hosts")
	}
}

func consumesDependencyHost(svc *config.CustomService) bool {
	return eachDependencyHost(svc, func(string) bool { return true })
}

func pinsDependencyHost(svc *config.CustomService, dep string) bool {
	return eachDependencyHost(svc, func(name string) bool { return name == dep })
}

func consumesDependencyHostSatisfiedBy(svc *config.CustomService, name string) bool {
	return eachDependencyHost(svc, func(dep string) bool {
		return name == dep || serviceSatisfiesDep(name, dep)
	})
}

// eachDependencyHost calls fn with each depends_on entry whose canonical host
// lerd-<dep> the preset pins somewhere in its environment (so
// RewriteDependencyHosts will retarget it). Returns true on the first fn hit.
func eachDependencyHost(svc *config.CustomService, fn func(dep string) bool) bool {
	if svc == nil {
		return false
	}
	for _, dep := range svc.DependsOn {
		canonical := "lerd-" + dep
		pinned := false
		for _, v := range svc.Environment {
			if strings.Contains(v, canonical) {
				pinned = true
				break
			}
		}
		if pinned && fn(dep) {
			return true
		}
	}
	return false
}

func bounceConsumerIfChanged(c *config.CustomService, reason string) {
	changed, err := ensureCustomServiceQuadletDiff(c)
	if err != nil {
		fmt.Printf("  [WARN] regenerating %s quadlet: %v\n", c.Name, err)
		return
	}
	if !changed {
		return
	}
	unit := "lerd-" + c.Name
	status, _ := podman.UnitStatus(unit)
	up := status == "active" || status == "activating"
	if !up {
		up, _ = podman.ContainerRunning(unit)
	}
	if !up {
		return
	}
	fmt.Printf("  Restarting %s to pick up %s...\n", unit, reason)
	if err := podman.StopUnit(unit); err != nil {
		fmt.Printf("  [WARN] stopping %s: %v\n", unit, err)
	}
	podman.RemoveContainer(unit)
	if err := podman.StartUnit(unit); err != nil {
		fmt.Printf("  [WARN] starting %s: %v\n", unit, err)
	}
}

// waitFamilyMembersReady waits on every family member that is active,
// activating, or whose container is already up so discover_family can see it.
func waitFamilyMembersReady(family string) {
	for _, host := range config.ServicesInFamily(family) {
		name := strings.TrimPrefix(host, "lerd-")
		unit := "lerd-" + name
		status, _ := podman.UnitStatus(unit)
		running, _ := podman.ContainerRunning(unit)
		if status != "active" && status != "activating" && !running {
			continue
		}
		_ = waitReadyFn(name, 60*time.Second)
	}
}

// waitUntilInactive polls until the unit is not active/activating and its
// container is gone, so a just-stopped engine is omitted from discover_family.
func waitUntilInactive(unit string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, _ := podman.UnitStatus(unit)
		running, _ := podman.ContainerRunning(unit)
		if st != "active" && st != "activating" && !running {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// RegenerateFamilyConsumers re-renders the quadlet of any installed custom
// service whose dynamic_env references the named family. Active consumers are
// bounced only when the rendered unit changed, so a bulk start that already
// has the right host list does not restart phpMyAdmin on every lerd start.
func RegenerateFamilyConsumers(family string) {
	customs := dynamicEnvConsumers()
	for _, c := range customs {
		if !consumesFamily(c, family) {
			continue
		}
		bounceConsumerIfChanged(c, "updated "+family+" family members")
	}
}

// dynamicEnvConsumers returns every service whose quadlet is computed from what
// other services are running: the installed presets, plus any default-stack
// preset that declares a family directive of its own (mailpit's spam endpoint).
// Defaults are resolved through the install path rather than the preset cache,
// which hands out a shared Environment map that resolution would write into.
func dynamicEnvConsumers() []*config.CustomService {
	customs, err := config.ListCustomServices()
	if err != nil {
		customs = nil
	}
	installed := map[string]bool{}
	for _, c := range customs {
		installed[c.Name] = true
	}
	for _, name := range config.DefaultPresetNames() {
		// A removed or never-installed default has no unit to refresh, and
		// writing one installs it.
		if installed[name] || config.ServiceIsRemoved(name) || !ServiceInstalled(name) {
			continue
		}
		meta, err := config.DefaultPresetMeta(name)
		if err != nil || (len(meta.DynamicEnv) == 0 && len(meta.ExpandEnv) == 0) {
			continue
		}
		svc, err := resolveDefaultPresetService(name, "")
		if err != nil {
			continue
		}
		customs = append(customs, svc)
	}
	return customs
}

func consumesFamily(svc *config.CustomService, family string) bool {
	for _, fam := range consumerDiscoverFamilies(svc) {
		if fam == family {
			return true
		}
	}
	return false
}

// consumerDiscoverFamilies returns every family svc reads through a dynamic_env
// family directive or an expand_env set, so a preset wired only with expand_env
// (RedisInsight) counts as a consumer just like a discover_family one (phpMyAdmin).
func consumerDiscoverFamilies(svc *config.CustomService) []string {
	if svc == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	addFamilies := func(list string) {
		for _, fam := range strings.Split(list, ",") {
			fam = strings.TrimSpace(fam)
			if fam == "" || seen[fam] {
				continue
			}
			seen[fam] = true
			out = append(out, fam)
		}
	}
	for _, directive := range svc.DynamicEnv {
		parts := strings.SplitN(directive, ":", 2)
		if len(parts) != 2 {
			continue
		}
		list := parts[1]
		switch parts[0] {
		case "discover_family":
		case "repeat_family", "discover_first":
			// The family list comes ahead of "=<value>".
			eq := strings.Index(list, "=")
			if eq < 0 {
				continue
			}
			list = list[:eq]
		default:
			continue
		}
		addFamilies(list)
	}
	for _, spec := range svc.ExpandEnv {
		if eq := strings.Index(spec, "="); eq >= 0 {
			addFamilies(spec[:eq])
		}
	}
	return out
}
