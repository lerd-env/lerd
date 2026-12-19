package linker

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

// fpmImageExists is a seam so tests can decide a version's image is present
// without a podman image tree. It answers "can this version serve a request",
// which writing a quadlet does not: several paths write one for a version whose
// image was never built.
var fpmImageExists = podman.FPMImageExists

// fpmRunning reports whether a version's FPM is up. An image alone is not enough:
// removing a version keeps its image, and a stopped FPM has nothing to exec into.
var fpmRunning = func(version string) bool {
	status, _ := podman.UnitStatus(podman.FPMUnitName(version))
	return status == "active"
}

// Deps are the side effects a link needs that live above this package. A nil
// field means the caller cannot do that thing, and the step is skipped.
type Deps struct {
	// EnsureFPMQuadlet builds a PHP version's image and unit.
	EnsureFPMQuadlet func(version string) error
	// EnsureNode installs the Node version the site needs when it is missing.
	EnsureNode func(site config.Site, r Reporter) error
	// EnsureRuntime offers to install the language runtime a dev-server site's
	// framework needs when the host lacks it. It never fails the link.
	EnsureRuntime func(site config.Site, prompt Prompter, r Reporter)
	// ReconcileRuntimeQuadlets clears a per-site FrankenPHP or custom-FPM unit
	// the site no longer uses.
	ReconcileRuntimeQuadlets func(site config.Site)
	// StartHostProxyWorker supervises a host-proxy site's dev command.
	StartHostProxyWorker func(site config.Site, proxy *config.ProxyConfig)
	// SyncIDEDataSource points a JetBrains project at the site's database and
	// reports whether it wrote anything.
	SyncIDEDataSource func(siteRoot string) bool
}

// Result is what a link did.
type Result struct {
	Plan *Plan
	// Site is the registration as written, which can differ from the plan's
	// when a newly installed PHP version was accepted.
	Site config.Site
	// WroteIDEDataSource records that a JetBrains data source was written.
	WroteIDEDataSource bool
}

// Registered reports whether a site was actually registered.
func (r *Result) Registered() bool { return r.Plan != nil && r.Plan.Registered() }

// Apply carries out a plan: it registers the site, provisions the runtime that
// serves it, and performs the project writes the policy allows. A plan that
// skips registers nothing and returns without error.
func Apply(plan *Plan, p Policy, d Deps, r Reporter) (*Result, error) {
	if r == nil {
		r = NopReporter{}
	}
	res := &Result{Plan: plan, Site: plan.Site}
	if !plan.Registered() {
		return res, nil
	}

	for _, dropped := range plan.DroppedDomains {
		if existing, err := config.IsDomainUsed(dropped); err == nil && existing != nil {
			r.Warn("domain %q already used by site %q — skipped", dropped, existing.Name)
			continue
		}
		r.Warn("domain %q is reserved — skipped", dropped)
	}
	if plan.FrankenPHPDeclined {
		r.Line(fmt.Sprintf("FrankenPHP has no PHP %s image; linking as FPM instead", plan.Site.PHPVersion))
	}
	if err := webserver.RefuseContainerSite(plan.Site); err != nil {
		return res, err
	}
	if err := offerBetterPHP(plan, p, d, r); err != nil {
		return res, err
	}
	if plan.Mode == ModeHostProxy {
		if err := gateProxyCommand(plan, p, r); err != nil {
			return res, err
		}
	}

	// Before anything is registered: the watcher acts on a registered site at
	// once, starting its worktrees and workers on a version still being built.
	if err := ensureServableFPMImage(plan, plan.Site, p, d, r); err != nil {
		return res, err
	}

	if d.EnsureNode != nil {
		if err := d.EnsureNode(plan.Site, r); err != nil {
			return res, err
		}
	}
	if plan.Mode == ModeHostProxy && d.EnsureRuntime != nil {
		d.EnsureRuntime(plan.Site, p.Prompt, r)
	}

	// Carry a re-link's HTTPS over and drop registrations the rename stranded.
	// Resolve already read the secured half; this is the removal.
	siteops.CleanupRelink(plan.Dir, plan.Site.Name)

	site := plan.Site
	if err := config.AddSite(site); err != nil {
		return res, fmt.Errorf("registering site: %w", err)
	}
	res.Site = site

	if d.ReconcileRuntimeQuadlets != nil {
		d.ReconcileRuntimeQuadlets(site)
	}
	if p.ProjectWrites {
		cfg, _ := config.LoadGlobal()
		syncDomains(plan, site, p, cfg.DNS.TLD)
		ExcludeLocalOverride(plan.Dir)
		// A custom-FPM site takes its version from the Containerfile and a
		// proxied site has none, so neither has a version the file should pin.
		if !site.IsCustomContainer() && !site.IsHostProxy() {
			_ = config.SyncProjectFrameworkVersion(site.Framework, plan.Dir)
			pinProjectPHPVersion(plan.Dir, site.PHPVersion)
		}
	}

	if err := provision(plan, site, p, d, r); err != nil {
		return res, err
	}

	if plan.Mode == ModeHostProxy && p.RepoCommands && d.StartHostProxyWorker != nil {
		d.StartHostProxyWorker(site, plan.Proxy)
	}
	if d.SyncIDEDataSource != nil {
		res.WroteIDEDataSource = d.SyncIDEDataSource(site.Path)
	}
	plugins.Emit(plugins.EventSiteLinked, plugins.SitePayload(&site))
	return res, nil
}

// provision writes the vhost and runtime units for the site's mode, then issues
// its certificate. The certificate is a separate step from the runtime so
// mkcert's work gets its own line rather than being buried in the runtime's.
func provision(plan *Plan, site config.Site, p Policy, d Deps, r Reporter) error {
	label, detail := provisionLabels(plan, site, r)

	unsecured := site
	unsecured.Secured = false
	// A proxied site has no runtime to provision, so its finisher writes the
	// vhost without a step of its own.
	if label == "" {
		if err := finish(plan, unsecured, p); err != nil {
			return err
		}
	} else {
		step := r.Step(label)
		if err := finish(plan, unsecured, p); err != nil {
			step.Fail(err)
			return err
		}
		step.OK(detail)
	}

	if !site.Secured {
		return nil
	}
	cert := r.Step("generating certificate")
	if err := certs.SecureSite(site); err != nil {
		cert.Fail(err)
		return err
	}
	// SecureSite swaps the vhost to HTTPS on disk without reloading nginx, and
	// the finisher above only reloaded the plain-HTTP config, so without this
	// the site keeps serving the deleted HTTP vhost from nginx's memory. Retry:
	// a concurrent cert reissue can briefly race the swap.
	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		cert.Fail(err)
		return err
	}
	cert.OK("trusted")
	return nil
}

// finish runs the siteops finisher for the plan's serving mode. Only the shared
// FPM runtime can defer its publish; the other modes provision a per-site
// container, which a batch has no way to hoist.
func finish(plan *Plan, site config.Site, p Policy) error {
	switch plan.Mode {
	case ModeCustomContainer:
		return siteops.FinishCustomLink(site, plan.Project.Container)
	case ModeHostProxy:
		return siteops.FinishHostProxyLink(site)
	case ModeCustomFPM:
		return siteops.FinishCustomFPMLink(site, plan.Project.Container)
	case ModeFrankenPHP:
		return siteops.FinishFrankenPHPLink(site)
	default:
		if p.DeferPublish {
			return siteops.FinishSiteOnly(site, site.PHPVersion)
		}
		return siteops.FinishLink(site, site.PHPVersion)
	}
}

// ensureServableFPMImage makes sure the shared FPM a link needs is built and up;
// other modes build their own image later. Where builds are withheld it only warns;
// a failure stops the link, since setup would go on with no PHP to run.
func ensureServableFPMImage(plan *Plan, site config.Site, p Policy, d Deps, r Reporter) error {
	if plan.Mode != ModeFPM {
		return nil
	}
	built := fpmImageExists(site.PHPVersion)
	if built && fpmRunning(site.PHPVersion) {
		return nil
	}
	// Without a builder, naming the command keeps it honest rather than silently
	// registering a 502.
	if !built && (!p.ImageBuild || d.EnsureFPMQuadlet == nil) {
		r.Warn("PHP %s is not built, so %s will answer 502 until you run 'lerd php:rebuild %s'",
			site.PHPVersion, site.Name, site.PHPVersion)
		return nil
	}
	if d.EnsureFPMQuadlet == nil {
		return nil
	}
	label := "building PHP " + site.PHPVersion + " image (first use)"
	if built {
		label = "starting PHP " + site.PHPVersion
	}
	step := r.Step(label)
	if err := d.EnsureFPMQuadlet(site.PHPVersion); err != nil {
		step.Fail(err)
		return fmt.Errorf("bringing up PHP %s, which %s needs: %w", site.PHPVersion, site.Name, err)
	}
	step.OK("")
	return nil
}

// provisionLabels names the provisioning step and its result for a mode.
func provisionLabels(plan *Plan, site config.Site, r Reporter) (label, detail string) {
	switch plan.Mode {
	case ModeCustomContainer, ModeHostProxy:
		return "", ""
	case ModeCustomFPM:
		return "building custom FPM image", "php " + r.Val(site.PHPVersion) + " · nginx vhost written"
	case ModeFrankenPHP:
		return "provisioning FrankenPHP runtime", phpNodeDetail(site, r)
	default:
		return "provisioning PHP-FPM runtime", phpNodeDetail(site, r)
	}
}

// offerBetterPHP offers to install a PHP version that suits the framework
// better than the one the plan settled on, and adopts it when the offer is
// taken. A caller with no prompt reports the clamp instead of asking.
func offerBetterPHP(plan *Plan, p Policy, d Deps, r Reporter) error {
	if plan.PHPMin == "" && plan.PHPMax == "" {
		return nil
	}
	// A pin that was moved is reported whatever happens next: the file says one
	// version and the site runs another, and only the link knows why.
	if plan.PHPPinned != "" {
		r.Line(fmt.Sprintf("PHP %s is pinned in %s and %s supports %s–%s, so this site runs on %s",
			plan.PHPPinned, plan.PHPPinnedIn, plan.FrameworkLabel, plan.PHPMin, plan.PHPMax, plan.Site.PHPVersion))
	}
	if plan.PHPSuggestion == "" || p.Prompt == nil || d.EnsureFPMQuadlet == nil {
		// The pin line above already named the version and the range.
		if plan.PHPPinned == "" {
			r.Line(fmt.Sprintf("Using PHP %s (%s supports %s–%s)",
				plan.Site.PHPVersion, plan.FrameworkLabel, plan.PHPMin, plan.PHPMax))
		}
		return nil
	}

	q := fmt.Sprintf("Using PHP %s (best installed in range %s–%s). Install PHP %s?",
		plan.Site.PHPVersion, plan.PHPMin, plan.PHPMax, plan.PHPSuggestion)
	if !p.Prompt.Confirm(q, true) {
		return nil
	}
	step := r.Step("installing PHP " + plan.PHPSuggestion)
	if err := d.EnsureFPMQuadlet(plan.PHPSuggestion); err != nil {
		step.Fail(err)
		return nil // the site links on the version it already has
	}
	step.OK("")
	plan.Site.PHPVersion = plan.PHPSuggestion
	return nil
}

// gateProxyCommand enforces consent before lerd supervises a repository's dev
// command on the host. A policy that forbids repo commands refuses outright; a
// caller with a prompt asks; anything else needs prior approval, --yes, or the
// global skip switch.
func gateProxyCommand(plan *Plan, p Policy, r Reporter) error {
	command := plan.ProxyCommand
	if command == "" {
		return nil // proxy-only: lerd supervises nothing
	}
	if !p.RepoCommands {
		r.Warn("not starting the dev command for %s: this context does not run repository commands", plan.Site.Name)
		plan.Site.HostCommand = ""
		return nil
	}

	gcfg, _ := config.LoadGlobal()
	approved := p.AssumeYes
	known := false
	if existing, err := config.FindSite(plan.Site.Name); err == nil && existing.HostCommand == command {
		approved, known = true, true
	}
	if plan.Site.Path != "" && p.ApprovedCommands[plan.Site.Path] == command {
		approved, known = true, true
	}
	proceed, ask, reason := HostProxyGate(command, gcfg.HostProxy.Disabled, gcfg.HostProxy.SkipConfirmation, approved, p.Prompt != nil)
	if proceed {
		// Consent given out of band (--yes, or a click in the dashboard) approves
		// a command the user has not been shown. Name it, so the thing lerd is
		// about to run on the host appears in the output either way.
		if !known && command != "" {
			r.Line(fmt.Sprintf("supervising this dev-server command on your host, outside any container:\n\n  %s", command))
		}
		return nil
	}
	if !ask {
		return fmt.Errorf("host-proxy %s: %s", plan.Site.Name, reason)
	}
	r.Line(fmt.Sprintf("lerd supervises this dev-server command on your host, outside any container:\n\n  %s", command))
	if !p.Prompt.Confirm(fmt.Sprintf("Start and auto-restart it for %s?", plan.Site.Name), false) {
		return fmt.Errorf("host-proxy setup declined for %s", plan.Site.Name)
	}
	return nil
}

// phpNodeDetail is the result line shared by the two PHP runtimes.
func phpNodeDetail(site config.Site, r Reporter) string {
	return "php " + r.Val(site.PHPVersion) + " · node " + r.Val(site.NodeVersion) + " · nginx vhost written"
}

// syncDomains writes the site's domains back into .lerd.yaml when the project
// declares its own or the user asked for a name. The domain a link derives from
// the directory needs no record, and writing it only dirtied the committed file.
func syncDomains(plan *Plan, site config.Site, p Policy, tld string) {
	declared := plan.Project != nil && len(plan.Project.Domains) > 0
	if !declared && p.Name == "" {
		return
	}
	_ = config.SyncProjectDomains(plan.Dir, site.Domains, tld)
}

// ExcludeLocalOverride keeps a hand-written .lerd.local.yaml out of git status,
// as lerd's own writes of it already do. A missing file or a directory outside
// a repository is left alone.
func ExcludeLocalOverride(dir string) {
	if _, err := os.Stat(filepath.Join(dir, config.LocalOverrideFile)); err != nil {
		return
	}
	_ = gitpkg.ExcludeLocalOverride(dir)
}

// pinProjectPHPVersion writes the served version into .php-version unless the
// untracked .lerd.local.yaml owns it: that pin is this machine's alone, and
// writing it into a committed file would leak it into the repository.
func pinProjectPHPVersion(dir, version string) {
	if owned, _ := config.LocalOverrideOwns(dir, "php_version"); owned {
		return
	}
	_ = siteops.PinPHPVersionFile(dir, version)
}
