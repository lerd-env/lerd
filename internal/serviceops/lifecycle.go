package serviceops

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
)

// StartService is the shared start path for CLI, UI, TUI (via CLI), and MCP:
// ensure the quadlet, bring depends_on satisfiers up for customs, start the
// unit (retrying briefly for quadlet generator lag), mark it manually started,
// start reverse dependents, and regenerate dynamic_env consumers.
func StartService(name string) error {
	unit := "lerd-" + name
	if IsBuiltin(name) {
		wasInstalled := ServiceInstalled(name)
		if !wasInstalled {
			if err := refuseWhileMachineParked(name); err != nil {
				return err
			}
		}
		if err := EnsureDefaultPresetQuadlet(name); err != nil {
			return err
		}
		if err := pullStartImage(name); err != nil {
			// A first start that cannot fetch its image leaves nothing behind.
			if !wasInstalled {
				_ = podman.RemoveQuadlet(unit)
				_ = podman.DaemonReloadFn()
			}
			return err
		}
	} else {
		svc, err := config.LoadCustomService(name)
		if err != nil {
			return notInstalledError(name)
		}
		// Someone else runs an external server; there is nothing here to start.
		if svc.External != nil {
			return nil
		}
		if err := StartDependencies(svc); err != nil {
			return err
		}
		for _, engine := range sleepingBackers(svc) {
			if err := WakeService(engine); err != nil {
				feedback.Warn("could not wake %s for %s: %v", engine, name, err)
			}
		}
		if err := EnsureCustomServiceQuadlet(svc); err != nil {
			return err
		}
		if err := pullStartImage(name); err != nil {
			return err
		}
	}
	if err := resumeStart(name, func() error { return startUnitRetry(unit) }); err != nil {
		return err
	}
	_ = config.SetServicePaused(name, false)
	_ = config.SetServiceManuallyStarted(name, true)
	_ = config.SetServiceRemoved(name, false)

	// Bring up admin UIs (and similar) that declare a depends_on this service
	// can satisfy — family / env_role aware, not literal name only.
	for _, dep := range dependentsOf(name) {
		if err := EnsureServiceRunning(dep); err != nil {
			feedback.Warn("could not start dependent service %s: %v", dep, err)
		}
	}
	regenConsumersFn(name)
	// Starting is where the port guard shifts a service off a port something
	// else took while it was down, and where a service installed since the last
	// start first needs its dashboard served.
	syncDashboardVhost()
	plugins.Emit(plugins.EventServiceStarted, map[string]string{"service": name})
	return nil
}

// WakeService starts a service whose unit is already installed exactly as it
// was, dependencies first, and waits until it is ready. It skips the quadlet
// refresh EnsureServiceRunning does, which can ask a registry for a newer tag
// and hold a waiting request for seconds; a service woken from idle-suspend
// has an unchanged unit. Anything not installed goes the full way.
func WakeService(name string) error {
	return wakeService(name, map[string]bool{})
}

func wakeService(name string, seen map[string]bool) error {
	if seen[name] {
		return nil
	}
	seen[name] = true
	unit := "lerd-" + name
	if !podman.QuadletInstalled(unit) {
		return EnsureServiceRunning(name)
	}
	if svc, err := config.LoadCustomService(name); err == nil {
		for _, dep := range svc.DependsOn {
			if key := ResolveDependency(dep); key != "" {
				if err := wakeService(key, seen); err != nil {
					return fmt.Errorf("starting dependency %q for %q: %w", dep, name, err)
				}
			}
		}
		// An admin tool is no use with its engines asleep, nor mailpit with the
		// spamassassin it scores mail through.
		for _, engine := range sleepingBackers(svc) {
			if err := wakeService(engine, seen); err != nil {
				return fmt.Errorf("waking %q for %q: %w", engine, name, err)
			}
		}
	}
	return resume(name, func() error {
		if err := wakeStartUnit(unit); err != nil {
			return err
		}
		// A dependency the user had stopped is running again now, so it is no
		// longer paused.
		_ = config.SetServicePaused(name, false)
		return awaitReady(name, unit, 60*time.Second)
	})
}

// AdministeredServices returns the installed services an admin tool's
// admin_for names, matched by service name or by family, so phpMyAdmin
// covers a mariadb-11-8 as well as mysql.
func AdministeredServices(tool *config.CustomService) []string {
	if tool == nil || len(tool.AdminFor) == 0 {
		return nil
	}
	var out []string
	for _, name := range installedServiceNames() {
		if name == tool.Name {
			continue
		}
		family := config.FamilyOfName(name)
		for _, target := range tool.AdminFor {
			if target == name || (family != "" && target == family) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// AdminToolsFor is AdministeredServices the other way round: the installed
// admin tools that administer name.
func AdminToolsFor(name string) []string {
	customs, err := config.ListCustomServices()
	if err != nil {
		return nil
	}
	var out []string
	for _, tool := range customs {
		for _, n := range AdministeredServices(tool) {
			if n == name {
				out = append(out, tool.Name)
				break
			}
		}
	}
	return out
}

// DiscoveringConsumers returns the installed services that find name through
// their dynamic_env (mailpit scoring mail with spamassassin, phpMyAdmin listing
// every mysql), so what keeps them awake keeps name awake too.
func DiscoveringConsumers(name string) []string {
	family := ServiceFamily(name)
	var out []string
	for _, c := range dynamicEnvConsumers() {
		if c.Name == name || !ServiceInstalled(c.Name) {
			continue
		}
		for _, f := range consumerDiscoverFamilies(c) {
			if f == name || (family != "" && f == family) {
				out = append(out, c.Name)
				break
			}
		}
	}
	return out
}

// discoveredServices is DiscoveringConsumers the other way round: the installed
// services svc finds through its dynamic_env.
func discoveredServices(svc *config.CustomService) []string {
	families := map[string]bool{}
	for _, f := range consumerDiscoverFamilies(svc) {
		families[f] = true
	}
	if len(families) == 0 {
		return nil
	}
	var out []string
	for _, n := range installedServiceNames() {
		if n != svc.Name && (families[n] || families[ServiceFamily(n)]) {
			out = append(out, n)
		}
	}
	return out
}

// sleepingBackers is the part of what svc administers or discovers that
// idle-suspend put to sleep. A stopped or paused one is the user's choice and
// stays down.
func sleepingBackers(svc *config.CustomService) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range append(AdministeredServices(svc), discoveredServices(svc)...) {
		if !seen[n] && config.ServiceIsIdleSuspended(n) {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

func installedServiceNames() []string {
	var out []string
	for _, n := range config.DefaultPresetNames() {
		if ServiceInstalled(n) {
			out = append(out, n)
		}
	}
	if customs, err := config.ListCustomServices(); err == nil {
		for _, c := range customs {
			out = append(out, c.Name)
		}
	}
	return out
}

// DashboardAnswers reports whether a dashboard serves HTTP yet. A running unit
// is not enough: rootless podman accepts connections on the published port
// before the app inside listens, so only a real response counts.
func DashboardAnswers(target string) bool {
	client := http.Client{
		Timeout:       time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(target)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
}

// WaitDashboard polls DashboardAnswers until the dashboard serves or max runs out.
func WaitDashboard(target string, max time.Duration) bool {
	deadline := time.Now().Add(max)
	for !DashboardAnswers(target) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

// dataWake is the seam wakeForData wakes a service through.
var dataWake = WakeService

// wakeForData brings back a service idle-suspend put to sleep before something
// reaches into it (a database list, dump, restore, bucket operation), so every
// caller works on a sleeping engine the same as on a running one. A service
// the user stopped is left alone and the caller gets its usual error.
func wakeForData(service string) error {
	if !config.ServiceIsIdleSuspended(service) || serviceIsRunning(service) {
		return nil
	}
	return dataWake(service)
}

// WakeSiteServices wakes, and waits for, every service idle-suspend put to
// sleep that the site at path uses. For callers that run the app's code
// straight away (an MCP artisan call) and cannot count on the watcher's wake,
// which answers the same activity in the background. A service the user
// stopped is left alone.
func WakeSiteServices(path string) error {
	var firstErr error
	for _, svc := range config.IdleSuspendedServices() {
		for _, site := range config.SitesUsingService(svc) {
			if !config.SamePath(site.Path, path) {
				continue
			}
			if err := wakeForData(svc); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("waking %s: %w", svc, err)
			}
			break
		}
	}
	return firstErr
}

// wakeStartUnit is the seam WakeService starts a unit through.
var wakeStartUnit = startUnitRetry

// RequireKnownService refuses a name lerd has nothing installed under, so a
// typo is never reported as stopped or removed. A leftover quadlet still counts.
func RequireKnownService(name string) error {
	if IsBuiltin(name) || config.CustomServiceExists(name) || podman.QuadletInstalled("lerd-"+name) {
		return nil
	}
	return notInstalledError(name)
}

// RequireRemovable is RequireKnownService for a remove. One that wipes data also
// takes a service lerd removed whose data it kept, which is what --purge is for.
func RequireRemovable(name string, removeData bool) error {
	err := RequireKnownService(name)
	if err != nil && removeData && config.ServiceIsRemoved(name) {
		if info, statErr := os.Stat(config.DataSubDir(name)); statErr == nil && info.IsDir() {
			return nil
		}
	}
	return err
}

// notInstalledError names how to install a store preset, or calls the name unknown.
func notInstalledError(name string) error {
	if config.PresetExists(name) {
		return fmt.Errorf("service %q is not installed; install it with 'lerd service preset %s'", name, name)
	}
	return fmt.Errorf("unknown service %q", name)
}

// StopService is the shared stop path for CLI, UI, TUI (via CLI), and MCP:
// cascade-stop dependents when no other running satisfier remains, stop name,
// mark it paused, and regenerate dynamic_env consumers.
func StopService(name string) error {
	if err := RequireKnownService(name); err != nil {
		return err
	}
	if err := StopWithDependents(name); err != nil {
		return err
	}
	_ = config.SetServicePaused(name, true)
	_ = config.SetServiceManuallyStarted(name, false)
	// A user stop outranks idle-suspend, which would otherwise wake it again.
	SetIdleSuspended([]string{name}, false)
	RegenerateDynamicEnvConsumersForService(name)
	plugins.Emit(plugins.EventServiceStopped, map[string]string{"service": name})
	return nil
}

// RestartService is the shared restart path for CLI, UI, TUI (via CLI), and MCP:
// refresh the quadlet (so dynamic_env and file mounts land), restart the
// unit, clear paused, and regenerate dynamic_env consumers.
func RestartService(name string) error {
	unit := "lerd-" + name
	if err := refreshServiceQuadlet(name); err != nil {
		feedback.Warn("regenerating quadlet for %s failed: %v; restarting with the existing one", name, err)
	}
	if err := podman.RestartUnit(unit); err != nil {
		return err
	}
	_ = config.SetServicePaused(name, false)
	_ = config.SetServiceManuallyStarted(name, true)
	RegenerateDynamicEnvConsumersForService(name)
	syncDashboardVhost()
	return nil
}

func refreshServiceQuadlet(name string) error {
	if IsBuiltin(name) {
		return EnsureDefaultPresetQuadlet(name)
	}
	svc, err := config.LoadCustomService(name)
	if err != nil {
		return err
	}
	return EnsureCustomServiceQuadlet(svc)
}

// startUnitRetry starts a unit, retrying briefly when the generator has not
// published the unit yet after a daemon-reload (UI and install share this).
func startUnitRetry(unit string) error {
	var err error
	for attempt := range 5 {
		err = podman.StartUnit(unit)
		if err == nil || !strings.Contains(err.Error(), "not found") {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 300 * time.Millisecond)
	}
	return err
}

// Seams so tests can drive a missing image without podman or a registry.
var (
	imageExistsFn = podman.ImageExists
	imageSizeFn   = imagepull.Size
	pullImageFn   = func(img string) error { return podman.PullImageTo(img, os.Stdout) }
)

// StartImage is the image starting name runs: the one its unit or config
// records, or for a built-in not installed yet, the one installing it writes.
func StartImage(name string) string {
	if current, _ := serviceImageRefs(name); current != "" {
		return current
	}
	if IsBuiltin(name) {
		if svc, err := resolveDefaultPresetService(name, ""); err == nil {
			return svc.Image
		}
	}
	return ""
}

// pullStartImage fetches a missing image before the unit starts. Left to the
// start, podman pulls it silently, with no size and no way to say no.
func pullStartImage(name string) error {
	img := StartImage(name)
	if img == "" {
		return nil
	}
	// A VM auto-stop left down knows no image, so it boots before the check.
	if podman.MachineWake != nil {
		release, err := podman.MachineWake("lerd-" + name)
		if err != nil {
			return err
		}
		defer release()
	}
	if imageExistsFn(img) {
		return nil
	}
	bytes, _ := imageSizeFn(img)
	fmt.Printf("  Pulling %s%s for %s\n", img, imagepull.Note(bytes), name)
	return pullImageFn(img)
}
