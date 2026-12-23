package siteinfo

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/nativephp"
	nodePkg "github.com/geodro/lerd/internal/node"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
)

// EnrichFlag controls which enrichment steps run during site loading.
type EnrichFlag uint32

const (
	EnrichFramework       EnrichFlag = 1 << iota // framework label + version
	EnrichVersions                               // live PHP/Node detection from disk
	EnrichWorkers                                // worker status via podman
	EnrichFPM                                    // FPM container running check
	EnrichGit                                    // worktrees + main branch
	EnrichServices                               // .env + .lerd.yaml service detection
	EnrichDomainConflicts                        // conflicting domain check
	EnrichLogs                                   // app log file detection
	EnrichFavicon                                // favicon detection
	EnrichStripe                                 // stripe secret check

	EnrichCLI = EnrichFramework | EnrichGit
	EnrichMCP = EnrichFramework | EnrichWorkers
	EnrichUI  = EnrichFramework | EnrichVersions | EnrichWorkers |
		EnrichFPM | EnrichGit | EnrichServices |
		EnrichDomainConflicts | EnrichLogs | EnrichFavicon | EnrichStripe
)

// WorkerInfo describes a framework worker and its runtime state.
//
// Failing means systemd reports the unit failed. Unreachable is a distinct
// state: the unit is active (its process is up) but its declared server is not
// accepting connections — a vite dev server that died under npm. The two are
// kept apart so a surface never labels an active unit "failed" (which would
// attach a misleading last-log line); they are mutually exclusive.
type WorkerInfo struct {
	Name        string
	Label       string
	Running     bool
	Failing     bool
	Unreachable bool
}

// InstanceInfo describes one instance of a site: the domain it answers on, its
// database on a database server, and the workers it runs, each its own unit.
type InstanceInfo struct {
	Name   string
	Domain string
	// Domains is every domain it answers on, set when there is more than one.
	Domains  []string
	Database string
	Workers  []WorkerInfo
}

// WorktreeInfo describes a git worktree associated with a site.
// PHP/NodeVersion are the effective values (override or inherited);
// the *Override flags say which it is so callers can render an "inherited" hint.
type WorktreeInfo struct {
	Branch              string
	GitBranch           string
	Domain              string
	Path                string
	PHPVersion          string
	NodeVersion         string
	PHPVersionOverride  bool
	NodeVersionOverride bool
	FrameworkVersion    string
	FrameworkLabel      string
	DBIsolated          bool
	DBDatabase          string
	// HasDatabase says the worktree's checkout points at a database.
	HasDatabase bool
	// LANPort, when non-zero, means a per-worktree reverse proxy is
	// listening on 0.0.0.0:LANPort. Independent of the parent's LAN port.
	LANPort int
	// Per-worktree worker state (lerd-<wname>-<site>-<wtBase>).
	// queue/schedule/reverb/horizon are excluded; those bind to the parent.
	FrameworkWorkers []WorkerInfo
	// InstanceWorkers maps each instance to the state of its worktree copy of
	// every worker the worktree runs per instance (lerd-<w>-<site>-<inst>-<wtBase>).
	InstanceWorkers map[string][]WorkerInfo
	// InstancesLeftOut says the worktree serves none of the site's instances,
	// since a unit it would run for them is another's.
	InstancesLeftOut bool
	// IdleSuspended names the worktree's workers the idle engine stopped, so a
	// row can read "suspended" instead of "stopped".
	IdleSuspended []string
}

// ConflictingDomain describes a domain declared in .lerd.yaml that is owned
// by a different site on this machine.
type ConflictingDomain struct {
	Domain  string
	OwnedBy string
}

// EnrichedSite is the superset of site information needed by all surfaces.
type EnrichedSite struct {
	// ExternalDB names the external database service the site chose, whose name
	// says nothing about what it is.
	ExternalDB string
	// Base fields from config.Site
	Name          string
	Domains       []string
	Path          string
	PHPVersion    string
	NodeVersion   string
	Secured       bool
	Paused        bool
	PausedWorkers []string
	PublicDir     string
	AppURL        string
	// AutoSnapshot is the site's automatic-snapshot override: "on", "off", or
	// empty to follow the global policy.
	AutoSnapshot string

	// Framework
	FrameworkName    string
	FrameworkLabel   string
	FrameworkVersion string
	// FrameworkPHPMin/Max are the framework's supported PHP range, so the UI and
	// TUI can disable out-of-range versions. Empty when the version was guessed
	// (clamped), since the range then belongs to a different version.
	FrameworkPHPMin string
	FrameworkPHPMax string

	// UsesPHP reports whether the site is actually a PHP project (composer.json
	// or .php files present) served by the shared FPM image or FrankenPHP.
	// Static sites and custom containers are false, so the UI can hide the PHP
	// version dropdown, Tinker, Xdebug, dumps and the FPM logs tab.
	UsesPHP bool

	// Runtime status
	FPMRunning bool

	// Well-known workers
	HasQueueWorker    bool
	QueueRunning      bool
	QueueFailing      bool
	HasScheduleWorker bool
	ScheduleRunning   bool
	ScheduleFailing   bool
	HasReverb         bool
	ReverbRunning     bool
	ReverbFailing     bool
	HasHorizon        bool
	HorizonRunning    bool
	HorizonFailing    bool
	// StripeSecretSet is true when the listener can sign in, through a .env
	// secret or a saved Stripe CLI project.
	StripeSecretSet   bool
	StripeRunning     bool
	StripeWebhookPath string
	// StripeSecretEnvKey is the .env key the Stripe secret was resolved from.
	StripeSecretEnvKey string
	// StripeProjectName is the Stripe CLI login the listener signs in with.
	StripeProjectName string
	// StripeThinEvents are the thin events the listener forwards, to
	// StripeThinPath when set and to the webhook path alone otherwise.
	StripeThinEvents []string
	StripeThinPath   string

	// Custom framework workers
	FrameworkWorkers []WorkerInfo
	// PluginProcesses are the plugin processes run for the site, which the
	// plugin starts and stops.
	PluginProcesses []WorkerInfo

	// WorkerOptions maps a worker name to the values its definition lets a
	// project change (a tune_command placeholder each), paired with what this
	// project committed. Only workers that declare tunables appear.
	WorkerOptions map[string][]config.WorkerTuneOption

	// Idle suspension — IdleSuspendedWorkers names the parent-site workers the
	// idle engine gracefully stopped (queue, schedule, vite, …) so a row can
	// show "suspended" rather than a misleading "stopped". WorktreeIdleSuspended
	// is the same, keyed by each worktree's unit slug, consumed by enrichGit.
	IdleSuspendedWorkers  []string
	WorktreeIdleSuspended map[string][]string

	// Grouping — Group is the group key (the main site's name); GroupSubdomain
	// is the label a secondary occupies on the main's base domain.
	Group          string
	GroupSubdomain string
	GroupSharedDB  bool
	// Project names the project whose root .lerd.yaml sets the site's group.
	Project string
	// OverviewCards are the plugins whose card the site's Overview shows.
	OverviewCards []string
	// HiddenTabs are the plugins whose tab the site hides.
	HiddenTabs []string
	// HasDatabase says the site points at a database, for plugin tabs shown
	// only where there is one.
	HasDatabase bool
	// HasServerDatabase says that database is on a server, so it can be copied.
	HasServerDatabase bool
	// Databases are the ones the site points at, for plugins that open them.
	Databases []config.DBTarget

	// Git
	Branch    string
	Worktrees []WorktreeInfo

	// Instances are the site's instances, sorted by name. instanceNames are the
	// ones declared, whose units the worker states fold in. instanceWorkers maps
	// a worker run once per instance to the instances whose values allow it.
	Instances       []InstanceInfo
	instanceNames   []string
	instanceWorkers map[string][]config.Instance

	// Domain conflicts
	ConflictingDomains []ConflictingDomain

	// Services
	Services []string
	// DeclaredServices is the subset of Services listed in .lerd.yaml, the
	// only ones the dashboard can remove. The rest come from the env file or
	// from the services the last `lerd env` recorded for the site.
	DeclaredServices []string
	// SuggestedServices are presets the site's packages suggest that it neither
	// uses nor had dismissed, for the dashboard to offer.
	SuggestedServices []config.ServiceSuggestion

	// Custom container
	ContainerPort  int
	ContainerSSL   bool
	ContainerImage string
	// ContainerBuildFailed means the last build of the site's own image failed,
	// so it still serves the image built before.
	ContainerBuildFailed bool

	// Host proxy — non-zero HostPort means nginx proxies the domain to a dev
	// server lerd supervises on the host (the "app" worker).
	HostPort    int
	HostSSL     bool
	HostCommand string

	// Runtime — "" / "fpm" is the shared PHP-FPM image; "frankenphp" is the
	// per-site dunglas/frankenphp container. RuntimeWorker toggles worker mode
	// when running under frankenphp.
	Runtime       string
	RuntimeWorker bool

	// LAN sharing
	LANPort int
	// InstanceLANPorts are the LAN ports of the site's shared instances, by
	// config.CheckoutKey.
	InstanceLANPorts map[string]int

	// App metadata
	HasAppLogs bool
	HasFavicon bool
	// AppName is the project's app_name from .lerd.yaml, else the Laravel APP_NAME
	// from .env, or "" when neither is set or APP_NAME is the stock "Laravel", so
	// a surface can title a site without burying it under identical defaults.
	AppName string

	// Version change tracking (for write-back by caller)
	PHPVersionChanged   bool
	NodeVersionChanged  bool
	OriginalPHPVersion  string
	OriginalNodeVersion string
}

// PrimaryDomain returns the first domain or empty string.
func (e *EnrichedSite) PrimaryDomain() string {
	if len(e.Domains) > 0 {
		return e.Domains[0]
	}
	return ""
}

// IsProxyOnly mirrors config.Site.IsProxyOnly on the enriched view: a host-proxy
// site with no supervised dev command, so lerd runs nothing for it.
func (e *EnrichedSite) IsProxyOnly() bool {
	return e.HostPort > 0 && e.HostCommand == ""
}

// KnownServices returns the built-in service names used for auto-detection.
// Backed by config.DefaultPresetNames so adding/removing a default preset
// flows through automatically.
func KnownServices() []string { return config.DefaultPresetNames() }

// faviconCandidates lists file names to probe when looking for a site's favicon.
var faviconCandidates = []string{
	"favicon.ico",
	"favicon.svg",
	"favicon.png",
}

// Swappable function variables for testing without podman/systemd.
// unitStatusFn routes through a batched systemctl cache so loading 25 sites
// no longer fans out into 125+ subprocesses per /api/sites request.
var (
	unitStatusFn       = unitStatusCached
	containerRunningFn = siteContainerRunning
	nativeRuntimeFn    = func() bool {
		cfg, err := config.LoadGlobal()
		return err == nil && cfg.PHPRuntimeMode() == config.PHPRuntimeNative
	}
	nativePoolRunningFn = nativephp.Loaded
)

// LoadAll loads all non-ignored sites and enriches them according to flags.
func LoadAll(flags EnrichFlag) ([]EnrichedSite, error) {
	reg, err := config.LoadSites()
	if err != nil {
		return nil, err
	}

	// Filter ignored sites first so we know the final length up front and
	// can write straight into the result slice from goroutines.
	visible := reg.Sites[:0:0]
	for _, s := range reg.Sites {
		if s.Ignored {
			continue
		}
		visible = append(visible, s)
	}

	result := make([]EnrichedSite, len(visible))
	if len(visible) == 0 {
		return []EnrichedSite{}, nil
	}

	// Per-site enrichment fans out to many independent subprocesses
	// (systemctl is-active, podman ps, git status, …). Sequential calls
	// dominated /api/sites latency at ~750ms for 25 sites; parallelising
	// across sites cuts that proportionally and prevents the UI's 5s
	// polling loop from piling up against the browser's per-host
	// HTTP/1.1 connection limit.
	declared := sync.OnceValue(declaredSiteProcesses) // one manifest read for the whole list
	var wg sync.WaitGroup
	wg.Add(len(visible))
	for i := range visible {
		i := i
		go func() {
			defer wg.Done()
			result[i] = enrich(visible[i], flags, declared)
		}()
	}
	wg.Wait()
	return result, nil
}

// Enrich populates an EnrichedSite from a config.Site according to the given flags.
func Enrich(s config.Site, flags EnrichFlag) EnrichedSite {
	return enrich(s, flags, declaredSiteProcesses)
}

func enrich(s config.Site, flags EnrichFlag, declared func() []string) EnrichedSite {
	e := EnrichedSite{
		Name:                  s.Name,
		Domains:               s.Domains,
		Path:                  s.Path,
		PHPVersion:            s.PHPVersion,
		NodeVersion:           s.NodeVersion,
		Secured:               s.Secured,
		Paused:                s.Paused,
		PausedWorkers:         s.PausedWorkers,
		PublicDir:             s.PublicDir,
		AppURL:                s.AppURL,
		AutoSnapshot:          s.AutoSnapshot,
		LANPort:               s.LANPort,
		ContainerPort:         s.ContainerPort,
		ContainerSSL:          s.ContainerSSL,
		ContainerImage:        containerImage(s),
		ContainerBuildFailed:  (s.IsCustomContainer() || s.IsCustomFPM()) && podman.CustomBuildFailed(s.Name),
		HostPort:              s.HostPort,
		HostSSL:               s.HostSSL,
		HostCommand:           s.HostCommand,
		Runtime:               s.Runtime,
		RuntimeWorker:         s.RuntimeWorker,
		FrameworkName:         s.Framework,
		Group:                 s.Group,
		GroupSubdomain:        s.GroupSubdomain,
		GroupSharedDB:         s.GroupSharedDB,
		Project:               s.Project,
		OverviewCards:         s.OverviewCards,
		HiddenTabs:            s.HiddenTabs,
		HasDatabase:           config.HasDatabase(s.Path),
		Databases:             config.SiteDatabases(s.Path),
		IdleSuspendedWorkers:  s.IdleSuspendedWorkers,
		WorktreeIdleSuspended: s.WorktreeIdleSuspended,
		OriginalPHPVersion:    s.PHPVersion,
		OriginalNodeVersion:   s.NodeVersion,
	}

	e.UsesPHP = phpPkg.SiteUsesPHP(s)

	var fw *config.Framework
	var hasFw bool

	if flags&EnrichFramework != 0 || flags&EnrichWorkers != 0 || flags&EnrichLogs != 0 || flags&EnrichFavicon != 0 {
		// The registry holds a copy of the name, written once when the site was
		// linked and never revisited, so a site registered while its definition
		// could not resolve carries nothing. The project itself is the committed
		// truth, so ask it rather than reading the site as frameworkless.
		if e.FrameworkName == "" {
			if name, ok := config.DetectFrameworkForDir(s.Path); ok {
				e.FrameworkName = name
			}
		}
		fw, hasFw = config.GetFrameworkForDir(e.FrameworkName, s.Path)
		if hasFw {
			// The version reported is the one the project runs, whichever
			// definition lerd had to borrow to serve it. The PHP range is a
			// separate question: it holds unless the definition predates the
			// project so far that its ceiling would be wrong.
			e.FrameworkVersion = frameworkVersionOf(fw)
			if !fw.VersionGuessed {
				e.FrameworkPHPMin = fw.PHP.Min
				e.FrameworkPHPMax = fw.PHP.Max
			}
		}
	}

	if flags&EnrichFramework != 0 {
		e.FrameworkLabel = frameworkLabel(e.FrameworkName, s.Path, fw, hasFw)
		e.AppName = AppName(e.FrameworkName, s.Path)
	}

	if flags&EnrichVersions != 0 {
		e.enrichVersions(s, fw, hasFw)
	}

	if flags&EnrichFPM != 0 {
		e.enrichFPM()
	}

	if flags&EnrichStripe != 0 {
		e.enrichStripe()
	}

	if flags&EnrichWorkers != 0 {
		e.instanceNames = config.DeclaredInstanceNames(s.Path)
		if hasFw {
			e.instanceWorkers = workersPerInstance(s, fw)
		}
		e.enrichWorkers(fw, hasFw)
		e.enrichInstances(s, fw)
		e.PluginProcesses = sitePluginProcesses(e.Name, e.IdleSuspendedWorkers, declared())
	}

	if flags&EnrichGit != 0 {
		e.enrichGit()
		if svc := config.ExternalDBServiceFor(e.Path); svc != nil {
			e.ExternalDB = svc.Name
		}
	}

	if flags&EnrichServices != 0 {
		e.enrichServices()
		// The registry record has to land before either suggestion pass, or a
		// service the env reaches only as 127.0.0.1 stays on offer.
		e.addWiredServices(s)
		if hasFw {
			filled := rolesFilledBy(e.Services)
			e.SuggestedServices = suggestedServices(fw.PackageServices, e.Services, s.DismissedServices, filled, func(name string) bool {
				return podman.QuadletInstalled("lerd-" + name)
			})
			answered := slices.Concat(e.Services, s.DismissedServices)
			for _, sg := range e.SuggestedServices {
				answered = append(answered, sg.Name)
			}
			envFile, envFormat := config.EnvFileFor(s.Path)
			env := envfile.Values(filepath.Join(s.Path, envFile), envFormat)
			e.SuggestedServices = append(e.SuggestedServices,
				envSuggestedServices(fw.Env.Services, env, answered, filled)...)
		}
	}

	if flags&EnrichDomainConflicts != 0 {
		e.enrichDomainConflicts()
	}

	if flags&EnrichLogs != 0 {
		e.enrichLogs(fw, hasFw)
	}

	if flags&EnrichFavicon != 0 {
		e.HasFavicon = DetectFavicon(s.Path, s.PublicDir, e.FrameworkName, fw, hasFw) != ""
	}

	return e
}

// PersistVersionChanges writes back detected Node version changes to the site
// registry. PHP is left to the watcher, which moves the vhost with it: writing it
// here alone made the watcher see no change and nginx kept the old version.
func PersistVersionChanges(sites []EnrichedSite) error {
	for _, e := range sites {
		if !e.NodeVersionChanged {
			continue
		}
		s, err := config.FindSite(e.Name)
		if err != nil {
			continue
		}
		s.NodeVersion = e.NodeVersion
		if err := config.AddSite(*s); err != nil {
			return err
		}
	}
	return nil
}

// containerImage returns the base image from the Containerfile for custom
// container sites (e.g. "node:20-alpine"). Returns "" for PHP sites.
func containerImage(s config.Site) string {
	if s.ContainerPort == 0 {
		return ""
	}
	proj, err := config.LoadProjectConfig(s.Path)
	if err != nil {
		return ""
	}
	return podman.ContainerBaseImage(s.Path, proj.Container)
}

func (e *EnrichedSite) enrichVersions(s config.Site, fw *config.Framework, hasFw bool) {
	// Custom container and host-proxy sites don't use PHP/Node version detection.
	if s.IsCustomContainer() || s.IsHostProxy() {
		return
	}

	// A custom-FPM site's PHP comes from its Containerfile and a paused site's may be
	// uninstalled, so neither is re-detected: the result is persisted and would drift
	// from the image, or move the site before it resumes. Node still applies.
	if !s.IsCustomFPM() && !s.Paused {
		phpMin, phpMax := "", ""
		// A guessed framework targets a different version than the project, so its
		// PHP range must not constrain detection, or a Laravel 6 project pinned to
		// 7.4 would be bumped to the Laravel 10 minimum on every snapshot.
		if hasFw && !fw.VersionGuessed {
			phpMin, phpMax = fw.PHP.Min, fw.PHP.Max
		}
		detected := phpPkg.DetectVersionKeeping(s.Path, phpMin, phpMax, s.PHPVersion)
		if detected != s.PHPVersion {
			e.PHPVersion = detected
			e.PHPVersionChanged = true
		}
	}

	if nodeDetected, err := nodePkg.DetectVersion(s.Path); err == nil && nodeDetected != "" {
		if nodeDetected != s.NodeVersion {
			e.NodeVersion = nodeDetected
			e.NodeVersionChanged = true
		}
	}
	if strings.Trim(e.NodeVersion, "0123456789") != "" {
		e.NodeVersion = ""
	}
}

func (e *EnrichedSite) enrichFPM() {
	if e.HostPort > 0 {
		// Host-proxy sites have no container. When lerd supervises the dev
		// server, "running" reflects that worker unit. Proxy-only sites have no
		// worker, so their liveness is whether the user's own dev server is
		// listening on the proxied port.
		if e.HostCommand == "" {
			e.FPMRunning = proxyPortListening(e.HostPort)
			return
		}
		// Match the activating-state handling used for worker rows.
		st, _ := unitStatusFn(config.HostProxyWorkerUnit(e.Name))
		e.FPMRunning = st == "active" || st == "activating"
		return
	}
	if e.ContainerPort > 0 {
		e.FPMRunning, _ = containerRunningFn("lerd-custom-" + e.Name)
		return
	}
	if e.Runtime == "frankenphp" {
		e.FPMRunning, _ = containerRunningFn("lerd-fp-" + e.Name)
		return
	}
	if e.Runtime == "fpm-custom" {
		e.FPMRunning, _ = containerRunningFn(podman.CustomFPMContainerName(e.Name))
		return
	}
	if e.PHPVersion == "" {
		return
	}
	// Under the native runtime a plain FPM site is served by the version's host
	// pool, and the container it used to look for does not exist. This runs per
	// site on every poll, so it reads the pool's job rather than dialling its
	// port: a dial is handed to a child and resets the ondemand idle timer.
	if nativeRuntimeFn() {
		e.FPMRunning = nativePoolRunningFn(e.PHPVersion)
		return
	}
	short := strings.ReplaceAll(e.PHPVersion, ".", "")
	e.FPMRunning, _ = containerRunningFn("lerd-php" + short + "-fpm")
}

func (e *EnrichedSite) enrichStripe() {
	key, val := config.ResolveStripeSecret(e.Path)
	if val != "" {
		e.StripeSecretEnvKey = key
	}
	e.StripeProjectName = config.StripeProjectName(e.Path)
	if val == "" && e.StripeProjectName == "" {
		return
	}
	e.StripeSecretSet = true
	e.StripeWebhookPath = config.StripeWebhookPath(e.Path)
	e.StripeThinEvents, e.StripeThinPath = config.StripeThinSettings(e.Path)
	status, _ := unitStatusFn("lerd-stripe-" + e.Name)
	e.StripeRunning = status == "active"
}

func (e *EnrichedSite) enrichWorkers(fw *config.Framework, hasFw bool) {
	// Custom container sites without a framework get their workers from
	// .lerd.yaml custom_workers. Build a synthetic framework so the rest
	// of the function works uniformly.
	if !hasFw && e.ContainerPort > 0 {
		if proj, err := config.LoadProjectConfig(e.Path); err == nil && len(proj.CustomWorkers) > 0 {
			fw = &config.Framework{Workers: proj.CustomWorkers}
			hasFw = true
		}
	}

	// A host-proxy site's dev server is the site's main process, not a togglable
	// worker: its lifecycle follows the site (start/pause), and its health is
	// surfaced via FPMRunning in enrichFPM. So it is deliberately NOT listed as
	// a worker row here, otherwise the dashboard would offer a stop control that
	// just 502s the site.

	if !hasFw || fw.Workers == nil {
		return
	}

	// Build suppressed set from running workers with ConflictsWith.
	suppressed := make(map[string]bool)
	for wn, wDef := range fw.Workers {
		if len(wDef.ConflictsWith) == 0 {
			continue
		}
		if e.workerStatus(wn, "") == "active" {
			for _, c := range wDef.ConflictsWith {
				// Each instance's rules settle the conflict for its own copy.
				if len(e.instanceWorkers[c]) == 0 {
					suppressed[c] = true
				}
			}
		}
	}

	// An app with instances offers a worker one of them runs, even where the
	// checkout's .env rules it out.
	offered := func(name string) bool {
		return fw.HasWorker(name, e.Path) || len(e.instanceWorkers[name]) > 0
	}

	// Well-known workers
	if offered("queue") && !suppressed["queue"] {
		e.HasQueueWorker = true
		status := e.workerStatus("queue", "")
		e.QueueRunning = status == "active" || status == "activating"
		e.QueueFailing = status == "failed"
	}
	if offered("schedule") && !suppressed["schedule"] {
		e.HasScheduleWorker = true
		status := e.workerStatus("schedule", "")
		// Timer-driven scheduler: .service is static between firings.
		if status != "active" && status != "activating" {
			if e.workerStatus("schedule", ".timer") == "active" {
				status = "active"
			}
		}
		e.ScheduleRunning = status == "active" || status == "activating"
		e.ScheduleFailing = status == "failed"
	}
	if offered("reverb") && !suppressed["reverb"] {
		e.HasReverb = true
		status := e.workerStatus("reverb", "")
		e.ReverbRunning = status == "active" || status == "activating"
		e.ReverbFailing = status == "failed"
	}
	if offered("horizon") && !suppressed["horizon"] {
		e.HasHorizon = true
		status := e.workerStatus("horizon", "")
		e.HorizonRunning = status == "active" || status == "activating"
		e.HorizonFailing = status == "failed"
		// Horizon manages queues, but an instance off Redis still runs its own.
		if len(e.instanceWorkers["queue"]) == 0 {
			e.HasQueueWorker = false
		}
	}

	// The knobs each worker offers, for the surfaces that let a project change
	// them. Includes the well-known workers above, which are the ones that
	// mostly declare a tune_command.
	for wname, wDef := range fw.Workers {
		opts := config.WorkerTuneOptions(e.Path, wname, wDef)
		if len(opts) == 0 {
			continue
		}
		if e.WorkerOptions == nil {
			e.WorkerOptions = map[string][]config.WorkerTuneOption{}
		}
		e.WorkerOptions[wname] = opts
	}

	// Custom framework workers. per_worktree workers still surface on the
	// parent so the toggle and log tab stay available when the check rule
	// matches at the parent path (e.g. node_modules/vite). enrichWorktreeWorkers
	// reports per-worktree unit state separately on each worktree row.
	names := make([]string, 0, len(fw.Workers))
	for n := range fw.Workers {
		if HasOwnControl(n) {
			continue
		}
		if !offered(n) || suppressed[n] {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	meta := AllUnitMeta()
	for _, wname := range names {
		w := fw.Workers[wname]
		unit := config.WorkerUnit(wname, e.Name, "")
		serviceState := e.workerStatus(wname, "")
		timerState := ""
		if w.Schedule != "" {
			timerState = e.workerStatus(wname, ".timer")
		}
		running, failing := workerLiveness(w.Schedule, serviceState, timerState)
		label := w.Label
		if label == "" {
			label = wname
		}
		unreachable := false
		// A worker whose process is up but whose server isn't accepting is
		// unhealthy, not running (a vite dev server that died under npm). Probe
		// only "active" (a still-activating server may not have bound yet). It is
		// unreachable, not failed: systemd still calls the unit active.
		if serviceState == "active" && w.Health != nil {
			if reachable, probed := WorkerServerReachable(e.Path, w.Health, meta[unit].ActiveEnter); probed && !reachable {
				running = false
				unreachable = true
			}
		}
		e.FrameworkWorkers = append(e.FrameworkWorkers, WorkerInfo{
			Name:        wname,
			Label:       label,
			Running:     running,
			Failing:     failing,
			Unreachable: unreachable,
		})
	}
}

// workerStatus is the state of the main checkout's unit of a worker, suffix
// naming its timer; each instance's copy is reported on its own instance.
func (e *EnrichedSite) workerStatus(name, suffix string) string {
	status, _ := unitStatusFn(config.WorkerUnit(name, e.Name, "") + suffix)
	return status
}

// enrichInstances lists the site's instances, each with the state of its own
// copy of every worker the site runs once per instance and its values allow.
func (e *EnrichedSite) enrichInstances(s config.Site, fw *config.Framework) {
	insts, _ := s.Instances()
	runs := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(e.instanceWorkers)) {
		for _, inst := range e.instanceWorkers[name] {
			runs[inst.Name] = append(runs[inst.Name], name)
		}
	}
	if len(insts) > 0 {
		e.InstanceLANPorts = map[string]int{}
		shares, _ := config.WorktreeLANsForSite(s.Name)
		for _, share := range shares {
			if _, instance := config.SplitCheckoutKey(share.Branch); instance != "" {
				e.InstanceLANPorts[share.Branch] = share.Port
			}
		}
	}
	_, e.HasServerDatabase = config.DBTargetFor(s.Path)
	for _, inst := range insts {
		info := InstanceInfo{Name: inst.Name, Domain: inst.PrimaryDomain()}
		if len(inst.Domains) > 1 {
			info.Domains = inst.Domains
		}
		if e.HasServerDatabase {
			info.Database = s.InstanceDatabase(inst)
		} else {
			info.Database = s.InstanceSQLiteFile(inst)
		}
		for _, name := range runs[inst.Name] {
			w := fw.Workers[name]
			unit := config.InstanceWorkerUnit(name, s.Name, inst.Name)
			service, _ := unitStatusFn(unit)
			timer := ""
			if w.Schedule != "" {
				timer, _ = unitStatusFn(unit + ".timer")
			}
			running, failing := workerLiveness(w.Schedule, service, timer)
			label := cmp.Or(w.Label, name)
			info.Workers = append(info.Workers, WorkerInfo{Name: name, Label: label, Running: running, Failing: failing})
		}
		e.Instances = append(e.Instances, info)
	}
}

// workersPerInstance maps each worker the site runs once per instance to the
// instances whose values allow it.
func workersPerInstance(s config.Site, fw *config.Framework) map[string][]config.Instance {
	out := map[string][]config.Instance{}
	for name, w := range fw.Workers {
		if on, ok := s.InstancesOfferingWorker(name, w); ok {
			out[name] = on
		}
	}
	return out
}

// RunsPerInstance reports whether the site's instances run the worker, each as
// its own unit, so the site has no unit of its own for it.
func (e *EnrichedSite) RunsPerInstance(worker string) bool {
	return slices.ContainsFunc(e.Instances, func(i InstanceInfo) bool {
		return slices.ContainsFunc(i.Workers, func(w WorkerInfo) bool { return w.Name == worker })
	})
}

// workerLiveness maps a worker's unit states to what a UI should show. A daemon
// is alive when its service is. A scheduled worker is a Type=oneshot triggered
// by a .timer, so its service is inactive between ticks and the timer carries
// the liveness; a failed last run still surfaces.
func workerLiveness(schedule, serviceState, timerState string) (running, failing bool) {
	failing = serviceState == "failed"
	if schedule != "" {
		return timerState == "active" || timerState == "activating", failing
	}
	return serviceState == "active" || serviceState == "activating", failing
}

// enrichWorktreeWorkers returns running state for every framework worker that
// applies at the worktree. per_worktree only decides which ones start on their
// own; the rest are offered stopped, for a branch that needs its own queue.
func enrichWorktreeWorkers(siteName, wtPath string, fw *config.Framework) []WorkerInfo {
	if fw == nil || fw.Workers == nil {
		return nil
	}
	wtBase := config.WorktreeUnitSlug(filepath.Base(wtPath))
	names := make([]string, 0, len(fw.Workers))
	for n, wDef := range fw.Workers {
		if !wDef.RunsInWorktree() {
			continue
		}
		if wDef.Check != nil && !config.MatchesRule(wtPath, *wDef.Check) {
			continue
		}
		if wDef.ExcludeCheck != nil && config.MatchesRule(wtPath, *wDef.ExcludeCheck) {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]WorkerInfo, 0, len(names))
	for _, wname := range names {
		w := fw.Workers[wname]
		unit := config.WorkerUnit(wname, siteName, wtBase)
		serviceState, _ := unitStatusFn(unit)
		timerState := ""
		if w.Schedule != "" {
			timerState, _ = unitStatusFn(unit + ".timer")
		}
		running, failing := workerLiveness(w.Schedule, serviceState, timerState)
		label := w.Label
		if label == "" {
			label = wname
		}
		unreachable := false
		// Same server-reachability check as enrichWorkers, against this worktree's
		// own checkout where its dev server writes the URL file. Active-but-unbound
		// is unreachable, not failed.
		if serviceState == "active" && w.Health != nil {
			if reachable, probed := WorkerServerReachable(wtPath, w.Health, AllUnitMeta()[unit].ActiveEnter); probed && !reachable {
				running = false
				unreachable = true
			}
		}
		out = append(out, WorkerInfo{
			Name:        wname,
			Label:       label,
			Running:     running,
			Failing:     failing,
			Unreachable: unreachable,
		})
	}
	return out
}

// enrichWorktreeInstanceWorkers lists each instance's worktree copies of workers,
// and keeps out of workers one run per instance that no instance runs there,
// as in a left out worktree, since the worktree has no unit of its own for it.
func enrichWorktreeInstanceWorkers(s config.Site, wtPath string, fw *config.Framework, workers []WorkerInfo, leftOut bool) ([]WorkerInfo, map[string][]WorkerInfo) {
	out := map[string][]WorkerInfo{}
	var kept []WorkerInfo
	for _, wi := range workers {
		w := fw.Workers[wi.Name]
		insts, ok := s.WorktreeWorkerInstances(wi.Name, w)
		if !ok {
			kept = append(kept, wi)
			continue
		}
		if leftOut || len(insts) == 0 {
			continue
		}
		kept = append(kept, wi)
		for _, inst := range insts {
			unit := config.WorktreeInstanceWorkerUnit(wi.Name, s.Name, inst.Name, filepath.Base(wtPath))
			service, _ := unitStatusFn(unit)
			timer := ""
			if w.Schedule != "" {
				timer, _ = unitStatusFn(unit + ".timer")
			}
			running, failing := workerLiveness(w.Schedule, service, timer)
			out[inst.Name] = append(out[inst.Name], WorkerInfo{Name: wi.Name, Label: wi.Label, Running: running, Failing: failing})
		}
	}
	if len(out) == 0 {
		out = nil
	}
	return kept, out
}

func (e *EnrichedSite) enrichGit() {
	e.Branch = gitpkg.MainBranch(e.Path)
	if wts, err := gitpkg.DetectWorktrees(e.Path, e.PrimaryDomain()); err == nil {
		var site *config.Site
		if len(wts) > 0 {
			site, _ = config.FindSite(e.Name)
		}
		for _, wt := range wts {
			info := WorktreeInfo{
				Branch:      wt.Branch,
				GitBranch:   wt.GitBranch,
				Domain:      wt.Domain,
				Path:        wt.Path,
				PHPVersion:  e.PHPVersion,
				NodeVersion: e.NodeVersion,
			}
			if cfg, err := config.LoadProjectConfig(wt.Path); err == nil && cfg != nil {
				if cfg.PHPVersion != "" {
					info.PHPVersion = cfg.PHPVersion
					info.PHPVersionOverride = true
				}
				if cfg.NodeVersion != "" {
					info.NodeVersion = cfg.NodeVersion
					info.NodeVersionOverride = true
				}
				info.DBIsolated = cfg.DBIsolated
			}
			wtBinding := config.DBEnvBindingFor(wt.Path)
			info.DBDatabase = wtBinding.Database(envfile.Reader(filepath.Join(wt.Path, wtBinding.File), wtBinding.Format))
			info.HasDatabase = config.HasDatabase(wt.Path)
			if entry, ok, err := config.FindWorktreeLAN(e.Name, wt.Branch); err == nil && ok {
				info.LANPort = entry.Port
			}
			if site != nil {
				info.InstancesLeftOut = site.WorktreeInstanceClash(wt.Path).Taken()
			}
			if fw, ok := config.GetFrameworkForDir(e.FrameworkName, wt.Path); ok {
				info.FrameworkVersion = frameworkVersionOf(fw)
				info.FrameworkLabel = frameworkLabel(e.FrameworkName, wt.Path, fw, true)
				info.FrameworkWorkers = enrichWorktreeWorkers(e.Name, wt.Path, fw)
				if site != nil {
					info.FrameworkWorkers, info.InstanceWorkers = enrichWorktreeInstanceWorkers(*site, wt.Path, fw, info.FrameworkWorkers, info.InstancesLeftOut)
				}
			} else {
				info.FrameworkLabel = e.FrameworkLabel
			}
			if e.WorktreeIdleSuspended != nil {
				wtBase := config.WorktreeUnitSlug(filepath.Base(wt.Path))
				info.IdleSuspended = e.WorktreeIdleSuspended[wtBase]
			}
			e.Worktrees = append(e.Worktrees, info)
		}
	}
}

func (e *EnrichedSite) enrichServices() {
	proj, projErr := config.LoadProjectConfig(e.Path)
	svcSet := make(map[string]bool)

	if projErr == nil && proj != nil {
		for _, ps := range proj.Services {
			// A project already carrying sqlite in its services list is not
			// carrying a service: it has no preset, no container and nothing to
			// install, so a surface rendering it can only offer to install
			// something that cannot exist. Projects written before lerd stopped
			// recording it keep the entry, so it is ignored here rather than
			// only at the source.
			if ps.Name == "" || ps.Name == "sqlite" || svcSet[ps.Name] {
				continue
			}
			e.Services = append(e.Services, ps.Name)
			svcSet[ps.Name] = true
		}
		e.DeclaredServices = slices.Clone(e.Services)
	}

	envFile, _ := config.EnvFileFor(e.Path)
	envData, err := os.ReadFile(filepath.Join(e.Path, envFile))
	if err != nil {
		return
	}
	envStr := string(envData)
	for _, svcName := range KnownServices() {
		if svcSet[svcName] || !config.EnvUsesService(envStr, svcName) {
			continue
		}
		// Skip a referenced-but-uninstalled default preset so a removed service
		// (quadlet gone) stops ghosting on sites whose .env still points at it.
		if !podman.QuadletInstalled("lerd-" + svcName) {
			continue
		}
		e.Services = append(e.Services, svcName)
		svcSet[svcName] = true
	}
	if customs, err := config.ListCustomServices(); err == nil {
		for _, cs := range customs {
			if !svcSet[cs.Name] && config.EnvUsesService(envStr, cs.Name) {
				e.Services = append(e.Services, cs.Name)
				svcSet[cs.Name] = true
			}
		}
	}
}

// addWiredServices adds installed services the last `lerd env` recorded, since a
// loopback env cannot name them. This is usage, not a .lerd.yaml declaration,
// and a declined service stays off.
func (e *EnrichedSite) addWiredServices(s config.Site) {
	if len(s.WiredServices) == 0 {
		return
	}
	have := make(map[string]bool, len(e.Services))
	for _, name := range e.Services {
		have[name] = true
	}
	for _, name := range s.WiredServices {
		if name == "" || name == "sqlite" || have[name] || !s.WiredOverLoopback(name) {
			continue
		}
		// Stopped is still installed: the quadlet file is the signal, not a
		// running container. Custom services use the same lerd-<name> unit.
		if !podman.QuadletInstalled("lerd-" + name) {
			continue
		}
		e.Services = append(e.Services, name)
		have[name] = true
	}
}

// suggestedServices is what the site's packages put forward. A dismissed
// service counts as an answer for its package, so turning down redis does not
// bring valkey up in its place, and so does a role filled by a drop-in picked
// from the add menu, valkey for redis.
func suggestedServices(suggested []config.ServiceSuggestion, have, dismissed []string, filled, installed func(string) bool) []config.ServiceSuggestion {
	answered := func(name string) bool {
		return slices.Contains(have, name) || slices.Contains(dismissed, name) || filled(name)
	}
	return config.PickPackageSuggestions(suggested, answered, installed)
}

// envSuggestedServices offers the framework services whose detect rules match
// the env file, so a service taken off a site stays one click from coming back.
// Only rules naming a present key count: an absent-key rule says nothing about
// what the project wants. skip holds names already used, dismissed or offered.
func envSuggestedServices(defs map[string]config.FrameworkServiceDef, env map[string]string, skip []string, covered func(string) bool) []config.ServiceSuggestion {
	var out []config.ServiceSuggestion
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		if slices.Contains(skip, name) || covered(name) {
			continue
		}
		for _, rule := range defs[name].Detect {
			if rule.Absent || rule.Key == "" || !config.DetectRulesMatch([]config.FrameworkServiceDetect{rule}, env) {
				continue
			}
			out = append(out, config.ServiceSuggestion{Name: name, Reason: "The env file sets " + rule.Key})
			break
		}
	}
	return out
}

// rolesFilledBy reports whether a framework service role is already served by
// one of the site's services, directly or as a drop-in: postgres-pgvector
// fills postgres, mariadb fills mysql.
func rolesFilledBy(services []string) func(string) bool {
	filled := map[string]bool{}
	for _, name := range services {
		filled[name] = true
		filled[config.FamilyOfName(name)] = true
		if svc, err := config.LoadCustomService(name); err == nil && svc != nil {
			filled[svc.Preset] = true
			filled[config.EnvRoleOf(svc)] = true
		}
		if p, err := config.LoadPreset(name); err == nil {
			filled[p.EnvRole] = true
		}
	}
	return func(role string) bool { return filled[role] }
}

func (e *EnrichedSite) enrichDomainConflicts() {
	proj, err := config.LoadProjectConfig(e.Path)
	if err != nil || proj == nil || len(proj.Domains) == 0 {
		return
	}

	gcfg, _ := config.LoadGlobal()
	tld := ""
	if gcfg != nil {
		tld = gcfg.DNS.TLD
	}

	registered := make(map[string]bool, len(e.Domains))
	for _, d := range e.Domains {
		registered[d] = true
	}

	for _, declared := range proj.Domains {
		full := strings.ToLower(declared)
		if tld != "" {
			full = full + "." + tld
		}
		if registered[full] {
			continue
		}
		owner := ""
		if owning, _ := config.IsDomainUsed(full); owning != nil && !config.SamePath(owning.Path, e.Path) {
			owner = owning.Name
		}
		e.ConflictingDomains = append(e.ConflictingDomains, ConflictingDomain{
			Domain:  full,
			OwnedBy: owner,
		})
	}
}

func (e *EnrichedSite) enrichLogs(fw *config.Framework, hasFw bool) {
	e.HasAppLogs = hasLogFiles(hasFw, fw, e.Path)
}

// frameworkVersionOf is the version a site runs, which is the project's own
// whenever it differs from the definition serving it. A WordPress 7 site read
// "WordPress 6" because the borrowed definition's version was reported instead,
// and a definition is borrowed in both directions: below the oldest published
// one and past the newest.
func frameworkVersionOf(fw *config.Framework) string {
	if fw == nil {
		return ""
	}
	if fw.DetectedVersion != "" {
		return fw.DetectedVersion
	}
	return fw.Version
}

func frameworkLabel(name, path string, fw *config.Framework, hasFw bool) string {
	if name == "" {
		return ""
	}
	if hasFw {
		if v := frameworkVersionOf(fw); v != "" {
			return fw.Label + " " + v
		}
		return fw.Label
	}
	return name
}

// appNameCacheEntry caches a site's resolved APP_NAME against its .env mod time
// and size, so the dashboard poll (which runs LaravelAppName for every Laravel
// site every few seconds) only opens and parses the file when it actually
// changes. Pairing size with mod time matches the config caches and catches a
// same-second edit that leaves the mod time unchanged.
type appNameCacheEntry struct {
	mod  time.Time
	size int64
	name string
}

// appNameCache is keyed by site path. sync.Map suits the read-mostly,
// concurrent access from LoadAll's per-site goroutines; a racing double-read on
// a changed .env just recomputes the same value, which is harmless.
var appNameCache sync.Map

// AppName is the name a surface titles a site by: the project's own app_name
// from .lerd.yaml when set, otherwise the Laravel APP_NAME, otherwise "".
func AppName(frameworkName, sitePath string) string {
	if sitePath != "" {
		if proj, err := config.LoadProjectConfig(sitePath); err == nil {
			if name := strings.TrimSpace(proj.AppName); name != "" {
				return name
			}
		}
	}
	return LaravelAppName(frameworkName, sitePath)
}

// LaravelAppName reads APP_NAME from a Laravel project's .env so a surface can
// label a site by its application name instead of just the URL. Returns "" for
// non-Laravel projects, a missing .env or APP_NAME, and the stock "Laravel"
// default, which keeps the label purely additive: uncustomised sites stay
// titled by their scannable domain rather than a wall of identical names.
//
// The result is cached against the .env's mod time, so a steady-state dashboard
// poll costs one stat per site rather than an open-and-parse of the whole file.
func LaravelAppName(frameworkName, sitePath string) string {
	if frameworkName != "laravel" || sitePath == "" {
		return ""
	}
	envPath := filepath.Join(sitePath, ".env")
	fi, err := os.Stat(envPath)
	if err != nil {
		appNameCache.Delete(sitePath)
		return ""
	}
	mod, size := fi.ModTime(), fi.Size()
	if v, ok := appNameCache.Load(sitePath); ok {
		if e := v.(appNameCacheEntry); e.mod.Equal(mod) && e.size == size {
			return e.name
		}
	}
	name := envfile.ReadKey(envPath, "APP_NAME")
	if strings.EqualFold(name, "Laravel") {
		name = ""
	}
	appNameCache.Store(sitePath, appNameCacheEntry{mod: mod, size: size, name: name})
	return name
}

func hasLogFiles(hasFw bool, fw *config.Framework, projectPath string) bool {
	if !hasFw || len(fw.Logs) == 0 {
		return false
	}
	for _, src := range fw.Logs {
		matches, _ := filepath.Glob(filepath.Join(projectPath, src.Path))
		if len(matches) > 0 {
			return true
		}
	}
	return false
}

// DetectFavicon returns the absolute path of the first favicon file found in
// the site's public directory, or empty string if none found.
// When fw/hasFw are not available, pass nil/false and the function will look
// them up from the framework name.
func DetectFavicon(sitePath, publicDir, framework string, fw *config.Framework, hasFw bool) string {
	if fw == nil && framework != "" {
		fw, hasFw = config.GetFrameworkForDir(framework, sitePath)
	}
	if publicDir == "" {
		if hasFw && fw.PublicDir != "" {
			publicDir = fw.PublicDir
		} else {
			publicDir = config.DetectPublicDir(sitePath)
		}
	}
	base := sitePath
	if publicDir != "." {
		base = filepath.Join(sitePath, publicDir)
	}
	if hasFw && fw.Favicon != "" {
		p := filepath.Join(base, fw.Favicon)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	for _, name := range faviconCandidates {
		p := filepath.Join(base, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

// HasOwnControl reports whether the dashboard shows the worker with its own
// control rather than as a row of FrameworkWorkers.
func HasOwnControl(name string) bool {
	switch name {
	case "queue", "schedule", "reverb", "horizon":
		return true
	}
	return false
}

// siteContainerRunning reads podman's cache, which sees podman's containers
// only, so a site container on Apple's runtime is asked of Apple instead.
func siteContainerRunning(name string) (bool, error) {
	if podman.AppleUnitFn(name) {
		return podman.ContainerRunning(name)
	}
	return podman.Cache.Running(name), nil
}
