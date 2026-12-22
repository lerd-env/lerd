package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Site represents a single registered Lerd site.
type Site struct {
	Name        string   `yaml:"-"`
	Domains     []string `yaml:"-"`
	Path        string   `yaml:"path"`
	PHPVersion  string   `yaml:"php_version"`
	NodeVersion string   `yaml:"node_version"`
	Secured     bool     `yaml:"secured"`
	// SecuredBeforeDNSOff records that the site was on HTTPS when lerd DNS was
	// last disabled, so re-enabling can restore it even for a site with no
	// .lerd.yaml to carry the intent. Cleared once HTTPS is restored.
	SecuredBeforeDNSOff bool     `yaml:"secured_before_dns_off,omitempty"`
	Ignored             bool     `yaml:"ignored,omitempty"`
	Paused              bool     `yaml:"paused,omitempty"`
	PausedWorkers       []string `yaml:"paused_workers,omitempty"`
	// Pinned excludes the site from idle-suspend: its workers stay running even
	// when the global idle policy is on, so a site you want always-warm never
	// sleeps.
	Pinned bool `yaml:"pinned,omitempty"`
	// AutoSnapshot overrides the global automatic-snapshot policy for this site:
	// "on" always snapshots it, "off" never does, and the empty default follows
	// the global config. See AutoSnapshotCovers.
	AutoSnapshot string `yaml:"auto_snapshot,omitempty"`
	Framework    string `yaml:"framework,omitempty"`
	PublicDir    string `yaml:"public_dir,omitempty"`
	// AppURL, when set, is the per-machine override for APP_URL in the
	// project's env file. Lower priority than ProjectConfig.AppURL (which is
	// committed to the repo) and higher priority than the default generator
	// (`<scheme>://<primary-domain>`). Use this for personal customizations
	// you don't want to share via .lerd.yaml.
	AppURL string `yaml:"app_url,omitempty"`
	// LANPort, when non-zero, means a host-level reverse proxy is (or should
	// be) listening on 0.0.0.0:LANPort, forwarding to the site with the Host
	// header rewritten. LAN devices can reach the site at <lanIP>:LANPort
	// without any DNS configuration.
	LANPort int `yaml:"lan_port,omitempty"`
	// PublicPort, when non-zero, means a public share is (or should be) running:
	// a host-level Host-rewriting proxy on 0.0.0.0:PublicPort that the user's own
	// reverse proxy points "<site>.<base>" at. Same mechanism as LANPort, but
	// reached through the user's proxy rather than by LAN IP. Stable so the
	// user's proxy config stays valid.
	PublicPort int `yaml:"public_port,omitempty"`
	// WorktreePublicPorts pins each worktree's public-share port, keyed by branch,
	// the worktree twin of PublicPort.
	WorktreePublicPorts map[string]int `yaml:"worktree_public_ports,omitempty"`
	// DevServerPort, when non-zero, is the host port the site's dev server is
	// pinned to. It has to be stable and known ahead of time, because the
	// site's vhost proxies to it and the tool would otherwise drift to the
	// next free port whenever several sites run at once.
	DevServerPort int `yaml:"dev_server_port,omitempty"`
	// ContainerPort, when non-zero, means this site uses a per-project custom
	// container instead of the shared PHP-FPM image. The value is the port the
	// app listens on inside the container; nginx reverse-proxies to it.
	ContainerPort int `yaml:"container_port,omitempty"`
	// ContainerSSL, when true, means the app inside the custom container serves
	// TLS on its port; nginx will proxy_pass via HTTPS with ssl_verify off.
	ContainerSSL bool `yaml:"container_ssl,omitempty"`
	// Runtime is "fpm" (default) or "frankenphp". When "frankenphp" the site
	// runs a per-site dunglas/frankenphp:php<version> container and nginx
	// reverse-proxies to it on port 8000.
	Runtime string `yaml:"runtime,omitempty"`
	// RuntimeWorker toggles FrankenPHP worker mode when Runtime=="frankenphp".
	RuntimeWorker bool `yaml:"runtime_worker,omitempty"`
	// HostPort, when non-zero, means this site is a host-proxy site: it has no
	// container, and nginx reverse-proxies the domain to a process running on
	// the host (the dev server) listening on this port.
	HostPort int `yaml:"host_port,omitempty"`
	// HostPortMovedFrom is the declared port HostPort stands in for while another
	// process holds it. Kept here because .lerd.yaml is committed.
	HostPortMovedFrom int `yaml:"host_port_moved_from,omitempty"`
	// HostSSL, when true, means the host process serves TLS on its port; nginx
	// proxies via HTTPS with ssl_verify off.
	HostSSL bool `yaml:"host_ssl,omitempty"`
	// HostCommand is the dev command lerd supervises for a host-proxy site
	// (e.g. "npm run start:dev"). Empty means proxy-only: the user runs the
	// server themselves and lerd only wires the proxy.
	HostCommand string `yaml:"host_command,omitempty"`
	// ApprovedCommands holds exact command strings the user has consented to run
	// on the host for this site (project-origin custom host workers and commands).
	// Keyed by the exact string so a changed command re-prompts.
	ApprovedCommands []string `yaml:"approved_commands,omitempty"`
	// PinnedCommands holds this user's pin choices for the site's commands, keyed
	// by command name. An entry overrides the `pinned:` default the framework or
	// .lerd.yaml declared, so a preference stays personal instead of becoming a
	// diff every teammate carries.
	PinnedCommands map[string]bool `yaml:"pinned_commands,omitempty"`
	// DismissedServices are service suggestions this user turned down for the
	// site, kept here rather than in .lerd.yaml since the choice is personal.
	DismissedServices []string `yaml:"dismissed_services,omitempty"`
	// DeclinedServices were taken off the site from its Overview. Their env keys
	// stay behind at the project's example values, so `lerd env` would detect
	// and rewire them without this record; adding one back clears it.
	DeclinedServices []string `yaml:"declined_services,omitempty"`
	// WiredServices are the services the last `lerd env` wired into the site's
	// env. A loopback runtime rewrites the host to 127.0.0.1, so the env alone
	// no longer says which service the site is on.
	WiredServices []string `yaml:"wired_services,omitempty"`
	// PagePlugins are the installed plugins whose page script the user switched
	// on for this site's pages. Off unless listed here.
	PagePlugins []string `yaml:"page_plugins,omitempty"`
	// OverviewCards are the installed plugins whose card the user switched on
	// for this site's Overview. Off unless listed here.
	OverviewCards []string `yaml:"overview_cards,omitempty"`
	// HiddenTabs are the installed plugins whose site tab the user switched
	// off for this site. On unless listed here.
	HiddenTabs []string `yaml:"hidden_tabs,omitempty"`
	// BrowserLogs holds the site's browser logs settings when the project
	// has no .lerd.yaml to carry them.
	BrowserLogs *BrowserLogs `yaml:"browser_logs,omitempty"`
	// Group is the group key shared by a main site and its secondaries. It is
	// set to the main site's name. Empty when the site is not grouped.
	Group string `yaml:"group,omitempty"`
	// GroupSubdomain is the subdomain label a secondary occupies on the group
	// main's base domain (e.g. "admin" -> admin.<main-domain>). Empty on the
	// main site; non-empty identifies a secondary.
	GroupSubdomain string `yaml:"group_subdomain,omitempty"`
	// GroupSharedDB, when true on a secondary, means the site shares the group
	// main's database instead of its own: DB_DATABASE in its .env is kept in
	// sync with the main's database name.
	GroupSharedDB bool `yaml:"group_shared_db,omitempty"`
	// Project names the project whose root .lerd.yaml lists this site as one
	// of its apps, and owns its group membership and domain.
	Project string `yaml:"project,omitempty"`
	// IdleSuspendedWorkers records the workers the idle engine gracefully
	// stopped while the site was quiet, so activity can resume them. Kept
	// distinct from PausedWorkers (manual `lerd pause`) so an automatic suspend
	// and a manual pause never clobber each other's restore list. Idle-suspend
	// itself is configured globally (config.yaml idle_suspend), not per site.
	IdleSuspendedWorkers []string `yaml:"idle_suspended_workers,omitempty"`

	// WorkerPorts holds the port lerd allocated for each worker whose proxy
	// asked for a pinned one, keyed by worker name. The vhost proxies to it and
	// the worker unit is handed it, so both sides agree without the project
	// having to name a port anywhere.
	WorkerPorts map[string]int `yaml:"worker_ports,omitempty"`
	// FrankenPHPHostPort is the loopback port a FrankenPHP site's container is
	// published on, so an nginx on the host can reach it without its name.
	FrankenPHPHostPort int `yaml:"frankenphp_host_port,omitempty"`
	// WorktreeDevPorts pins each worktree's dev server to its own host
	// port, keyed by the worktree's directory base like the idle map. A
	// worktree runs its own dev server, so it cannot share the parent's pin.
	WorktreeDevPorts map[string]int `yaml:"worktree_dev_server_ports,omitempty"`
	// WorktreeHostPorts records a host-proxy worktree's dev server port, keyed
	// by the worktree's directory base, for a worktree with no .env to hold it.
	WorktreeHostPorts map[string]int `yaml:"worktree_host_proxy_ports,omitempty"`
	// WorktreeHostStarted lists the worktrees, by directory base, whose dev
	// server lerd has started once, so the boot pass starts only the others.
	WorktreeHostStarted []string `yaml:"worktree_host_proxy_started,omitempty"`

	// WorktreeIdleSuspended records, per git worktree (keyed by the worktree's
	// unit-slug base), the workers the idle engine stopped while that worktree was
	// quiet. Each worktree idles on its own timer, independent of the main site
	// and of the other worktrees, so its suspended set is tracked separately.
	WorktreeIdleSuspended map[string][]string `yaml:"worktree_idle_suspended,omitempty"`

	// PausedWorktreeWorkers records, per worktree unit-slug base, the workers a
	// pause stopped there, for unpause to restart alongside PausedWorkers.
	PausedWorktreeWorkers map[string][]string `yaml:"paused_worktree_workers,omitempty"`
}

// IsGroupMain returns true when the site owns a group's base domain: it has a
// group key but no subdomain of its own.
func (s *Site) IsGroupMain() bool {
	return s.Group != "" && s.GroupSubdomain == ""
}

// IsGroupSecondary returns true when the site occupies a subdomain of its
// group main's base domain.
func (s *Site) IsGroupSecondary() bool {
	return s.Group != "" && s.GroupSubdomain != ""
}

// IsCustomContainer returns true when the site uses a per-project custom
// container instead of the shared PHP-FPM image.
func (s *Site) IsCustomContainer() bool {
	return s.ContainerPort > 0
}

// IsFrankenPHP returns true when the site is served by a per-site
// dunglas/frankenphp container instead of the shared PHP-FPM image.
func (s *Site) IsFrankenPHP() bool {
	return s.Runtime == "frankenphp"
}

// IsNative returns true when the site is served by a PHP-FPM running on the
// host instead of in a container. nginx still speaks fastcgi to it, so the site
// stays an FPM site in every other respect.
//
// The runtime is an install-wide setting, not a per-site one: the FPM container
// is shared by every site on a PHP version, so half of them cannot be moved off
// it. LoadGlobal is mtime-cached, which keeps this cheap enough for the vhost
// and worker loops that call it per site.
func (s *Site) IsNative() bool {
	cfg, err := LoadGlobal()
	if err != nil {
		return false
	}
	return s.ServedNatively(cfg.PHPRuntimeMode())
}

// IsCustomFPM returns true when the site is a PHP project served by fastcgi
// from its own per-site image, built from a Containerfile (a container: config
// with no port). It is a normal PHP-FPM site whose container is per-site.
func (s *Site) IsCustomFPM() bool {
	return s.Runtime == "fpm-custom"
}

// IsHostProxy returns true when the site is a host-proxy site: nginx
// reverse-proxies the domain to a host process instead of a container.
func (s *Site) IsHostProxy() bool {
	return s.HostPort > 0
}

// WiredOverLoopback reports whether lerd env's record ties the site to the
// service: only on 127.0.0.1, where the env cannot name the container, and
// never once declined; a container site is matched by its env alone.
func (s *Site) WiredOverLoopback(name string) bool {
	if !slices.Contains(s.WiredServices, name) || slices.Contains(s.DeclinedServices, name) {
		return false
	}
	return s.IsHostProxy() || s.IsNative()
}

// ServesWorkerSubdomains reports whether the site's own vhost is the FPM one,
// the only shape that serves workers on their own subdomain.
func (s *Site) ServesWorkerSubdomains() bool {
	return !s.IsHostProxy() && !s.IsCustomContainer() && !s.IsFrankenPHP()
}

// IsProxyOnly returns true when the site is a host-proxy site lerd runs nothing
// for: nginx forwards to a dev server the user starts themselves, so there is no
// supervised process to stop.
func (s *Site) IsProxyOnly() bool {
	return s.IsHostProxy() && s.HostCommand == ""
}

// HostProxyWorkerName is the worker name of a host-proxy site's supervised
// dev server. There is exactly one per site.
const HostProxyWorkerName = "app"

// StripeWorkerName is the Stripe webhook listener, run through its own unit
// (lerd-stripe-<site>) rather than declared by any framework.
const StripeWorkerName = "stripe"

// IsBuiltinWorker reports whether name is a lerd-managed worker that lives
// outside a framework's worker definitions: the Stripe listener and the
// host-proxy dev server. A validator checking a site's workers against its
// framework must treat these as valid rather than undefined, the same way the
// running-worker collector and the orphan scan already special-case them.
func IsBuiltinWorker(name string) bool {
	return name == StripeWorkerName || name == HostProxyWorkerName
}

// WorkerUnit names the unit a site's worker runs as, lerd-<worker>-<site>, with
// the slug of a worktree's checkout directory after it for a worktree's worker.
func WorkerUnit(worker, site, worktree string) string {
	unit := "lerd-" + worker + "-" + site
	if worktree == "" {
		return unit
	}
	return unit + "-" + WorktreeUnitSlug(worktree)
}

// InstanceWorkerUnit names the unit an instance's worker runs as,
// lerd-<worker>-<site>-<instance>.
func InstanceWorkerUnit(worker, site, instance string) string {
	return WorkerUnit(worker, site, "") + "-" + instance
}

// WorktreeInstanceWorkerUnit names the unit an instance's worker runs as in a
// worktree, lerd-<worker>-<site>-<instance>-<slug>, the slug last as WorkerUnit puts it.
func WorktreeInstanceWorkerUnit(worker, site, instance, worktree string) string {
	return InstanceWorkerUnit(worker, site, instance) + "-" + WorktreeUnitSlug(worktree)
}

// SplitInstanceWorkerUnit reads a unit name without its "lerd-" back into the
// worker and instance InstanceWorkerUnit built it from, for one of instances.
func SplitInstanceWorkerUnit(body, site string, instances []string) (worker, instance string, ok bool) {
	for _, inst := range instances {
		if w, found := strings.CutSuffix(body, "-"+site+"-"+inst); found && w != "" {
			return w, inst, true
		}
	}
	return "", "", false
}

// HostProxyWorkerUnit returns the worker unit name for a host-proxy site's dev
// server (lerd-app-<site>). Single source of truth for the cli (which starts
// and stops it) and siteinfo (which reports its health).
func HostProxyWorkerUnit(siteName string) string {
	return WorkerUnit(HostProxyWorkerName, siteName, "")
}

// PrimaryDomain returns the first (primary) domain for the site.
func (s *Site) PrimaryDomain() string {
	if len(s.Domains) > 0 {
		return s.Domains[0]
	}
	return ""
}

// HasDomain returns true if the site has the given domain.
func (s *Site) HasDomain(domain string) bool {
	for _, d := range s.Domains {
		if d == domain {
			return true
		}
	}
	return false
}

// siteYAML is the on-disk YAML representation of a Site, supporting both the
// legacy single "domain" field and the new "domains" array.
type siteYAML struct {
	Name                  string              `yaml:"name"`
	Domain                string              `yaml:"domain,omitempty"`  // legacy single domain
	Domains               []string            `yaml:"domains,omitempty"` // new multi-domain
	Path                  string              `yaml:"path"`
	PHPVersion            string              `yaml:"php_version"`
	NodeVersion           string              `yaml:"node_version"`
	Secured               bool                `yaml:"secured"`
	SecuredBeforeDNSOff   bool                `yaml:"secured_before_dns_off,omitempty"`
	Ignored               bool                `yaml:"ignored,omitempty"`
	Paused                bool                `yaml:"paused,omitempty"`
	PausedWorkers         []string            `yaml:"paused_workers,omitempty"`
	Pinned                bool                `yaml:"pinned,omitempty"`
	AutoSnapshot          string              `yaml:"auto_snapshot,omitempty"`
	Framework             string              `yaml:"framework,omitempty"`
	PublicDir             string              `yaml:"public_dir,omitempty"`
	AppURL                string              `yaml:"app_url,omitempty"`
	LANPort               int                 `yaml:"lan_port,omitempty"`
	PublicPort            int                 `yaml:"public_port,omitempty"`
	WorktreePublicPorts   map[string]int      `yaml:"worktree_public_ports,omitempty"`
	DevServerPort         int                 `yaml:"dev_server_port,omitempty"`
	WorkerPorts           map[string]int      `yaml:"worker_ports,omitempty"`
	FrankenPHPHostPort    int                 `yaml:"frankenphp_host_port,omitempty"`
	WorktreeDevPorts      map[string]int      `yaml:"worktree_dev_server_ports,omitempty"`
	WorktreeHostPorts     map[string]int      `yaml:"worktree_host_proxy_ports,omitempty"`
	WorktreeHostStarted   []string            `yaml:"worktree_host_proxy_started,omitempty"`
	ContainerPort         int                 `yaml:"container_port,omitempty"`
	ContainerSSL          bool                `yaml:"container_ssl,omitempty"`
	Runtime               string              `yaml:"runtime,omitempty"`
	RuntimeWorker         bool                `yaml:"runtime_worker,omitempty"`
	HostPort              int                 `yaml:"host_port,omitempty"`
	HostPortMovedFrom     int                 `yaml:"host_port_moved_from,omitempty"`
	HostSSL               bool                `yaml:"host_ssl,omitempty"`
	HostCommand           string              `yaml:"host_command,omitempty"`
	ApprovedCommands      []string            `yaml:"approved_commands,omitempty"`
	PinnedCommands        map[string]bool     `yaml:"pinned_commands,omitempty"`
	DismissedServices     []string            `yaml:"dismissed_services,omitempty"`
	DeclinedServices      []string            `yaml:"declined_services,omitempty"`
	WiredServices         []string            `yaml:"wired_services,omitempty"`
	PagePlugins           []string            `yaml:"page_plugins,omitempty"`
	OverviewCards         []string            `yaml:"overview_cards,omitempty"`
	HiddenTabs            []string            `yaml:"hidden_tabs,omitempty"`
	BrowserLogs           *BrowserLogs        `yaml:"browser_logs,omitempty"`
	Group                 string              `yaml:"group,omitempty"`
	GroupSubdomain        string              `yaml:"group_subdomain,omitempty"`
	GroupSharedDB         bool                `yaml:"group_shared_db,omitempty"`
	Project               string              `yaml:"project,omitempty"`
	IdleSuspendedWorkers  []string            `yaml:"idle_suspended_workers,omitempty"`
	WorktreeIdleSuspended map[string][]string `yaml:"worktree_idle_suspended,omitempty"`
	PausedWorktreeWorkers map[string][]string `yaml:"paused_worktree_workers,omitempty"`
}

func (s Site) toYAML() siteYAML {
	return siteYAML{
		Name:                  s.Name,
		Domains:               s.Domains,
		Path:                  s.Path,
		PHPVersion:            s.PHPVersion,
		NodeVersion:           s.NodeVersion,
		Secured:               s.Secured,
		SecuredBeforeDNSOff:   s.SecuredBeforeDNSOff,
		Ignored:               s.Ignored,
		Paused:                s.Paused,
		PausedWorkers:         s.PausedWorkers,
		Pinned:                s.Pinned,
		AutoSnapshot:          s.AutoSnapshot,
		Framework:             s.Framework,
		PublicDir:             s.PublicDir,
		AppURL:                s.AppURL,
		LANPort:               s.LANPort,
		PublicPort:            s.PublicPort,
		WorktreePublicPorts:   s.WorktreePublicPorts,
		DevServerPort:         s.DevServerPort,
		WorkerPorts:           s.WorkerPorts,
		FrankenPHPHostPort:    s.FrankenPHPHostPort,
		WorktreeDevPorts:      s.WorktreeDevPorts,
		WorktreeHostPorts:     s.WorktreeHostPorts,
		WorktreeHostStarted:   s.WorktreeHostStarted,
		ContainerPort:         s.ContainerPort,
		ContainerSSL:          s.ContainerSSL,
		Runtime:               s.Runtime,
		RuntimeWorker:         s.RuntimeWorker,
		HostPort:              s.HostPort,
		HostPortMovedFrom:     s.HostPortMovedFrom,
		HostSSL:               s.HostSSL,
		HostCommand:           s.HostCommand,
		ApprovedCommands:      s.ApprovedCommands,
		PinnedCommands:        s.PinnedCommands,
		DismissedServices:     s.DismissedServices,
		DeclinedServices:      s.DeclinedServices,
		WiredServices:         s.WiredServices,
		PagePlugins:           s.PagePlugins,
		OverviewCards:         s.OverviewCards,
		HiddenTabs:            s.HiddenTabs,
		BrowserLogs:           s.BrowserLogs,
		Group:                 s.Group,
		GroupSubdomain:        s.GroupSubdomain,
		GroupSharedDB:         s.GroupSharedDB,
		Project:               s.Project,
		IdleSuspendedWorkers:  s.IdleSuspendedWorkers,
		WorktreeIdleSuspended: s.WorktreeIdleSuspended,
		PausedWorktreeWorkers: s.PausedWorktreeWorkers,
	}
}

func (sy siteYAML) toSite() Site {
	domains := sy.Domains
	if len(domains) == 0 && sy.Domain != "" {
		domains = []string{sy.Domain}
	}
	return Site{
		Name:                  sy.Name,
		Domains:               domains,
		Path:                  sy.Path,
		PHPVersion:            sy.PHPVersion,
		NodeVersion:           sy.NodeVersion,
		Secured:               sy.Secured,
		SecuredBeforeDNSOff:   sy.SecuredBeforeDNSOff,
		Ignored:               sy.Ignored,
		Paused:                sy.Paused,
		PausedWorkers:         sy.PausedWorkers,
		Pinned:                sy.Pinned,
		AutoSnapshot:          sy.AutoSnapshot,
		Framework:             sy.Framework,
		PublicDir:             sy.PublicDir,
		AppURL:                sy.AppURL,
		LANPort:               sy.LANPort,
		PublicPort:            sy.PublicPort,
		WorktreePublicPorts:   sy.WorktreePublicPorts,
		DevServerPort:         sy.DevServerPort,
		WorkerPorts:           sy.WorkerPorts,
		FrankenPHPHostPort:    sy.FrankenPHPHostPort,
		WorktreeDevPorts:      sy.WorktreeDevPorts,
		WorktreeHostPorts:     sy.WorktreeHostPorts,
		WorktreeHostStarted:   sy.WorktreeHostStarted,
		ContainerPort:         sy.ContainerPort,
		ContainerSSL:          sy.ContainerSSL,
		Runtime:               sy.Runtime,
		RuntimeWorker:         sy.RuntimeWorker,
		HostPort:              sy.HostPort,
		HostPortMovedFrom:     sy.HostPortMovedFrom,
		HostSSL:               sy.HostSSL,
		HostCommand:           sy.HostCommand,
		ApprovedCommands:      sy.ApprovedCommands,
		PinnedCommands:        sy.PinnedCommands,
		DismissedServices:     sy.DismissedServices,
		DeclinedServices:      sy.DeclinedServices,
		WiredServices:         sy.WiredServices,
		PagePlugins:           sy.PagePlugins,
		OverviewCards:         sy.OverviewCards,
		HiddenTabs:            sy.HiddenTabs,
		BrowserLogs:           sy.BrowserLogs,
		Group:                 sy.Group,
		GroupSubdomain:        sy.GroupSubdomain,
		GroupSharedDB:         sy.GroupSharedDB,
		Project:               sy.Project,
		IdleSuspendedWorkers:  sy.IdleSuspendedWorkers,
		WorktreeIdleSuspended: sy.WorktreeIdleSuspended,
		PausedWorktreeWorkers: sy.PausedWorktreeWorkers,
	}
}

// SiteRegistry holds all registered sites.
type SiteRegistry struct {
	Sites []Site
}

type siteRegistryYAML struct {
	Sites []siteYAML `yaml:"sites"`
}

// sitesCache memoises the parsed registry keyed on sites.yaml's mtime+size.
// The daemon's snapshot path used to re-read and re-parse sites.yaml once per
// snapshot rebuild via LoadAll; with many sites this dominated the YAML parse
// cost. The cache returns a freshly-allocated registry so callers can mutate
// the slice without poisoning the cached value.
var (
	sitesCacheMu sync.Mutex
	sitesCache   *SiteRegistry
	sitesCacheAt time.Time
	sitesCacheSz int64
)

// siteWriteMu serializes every read-modify-write of the registry (AddSite,
// RemoveSite, ReorderSites, IgnoreSite). Each does LoadSites -> mutate ->
// SaveSites; without one lock spanning the whole sequence, concurrent writers
// (the idle engine's goroutines, a CLI pin/pause, a worker toggle) interleave
// and clobber each other, which let one site's worker list bleed onto another.
var siteWriteMu sync.Mutex

func invalidateSitesCache() {
	sitesCacheMu.Lock()
	sitesCache = nil
	sitesCacheAt = time.Time{}
	sitesCacheSz = 0
	sitesCacheMu.Unlock()
}

// loadSitesFresh reads sites.yaml from disk without the cache, which a
// read-modify-write under lockSites needs: a stale hit there undoes a save.
func loadSitesFresh() (*SiteRegistry, error) {
	data, err := os.ReadFile(SitesFile())
	if err != nil {
		if os.IsNotExist(err) {
			return &SiteRegistry{}, nil
		}
		return nil, err
	}
	return decodeSiteRegistry(data)
}

// LoadSites reads sites.yaml, returning an empty registry if the file does not exist.
func LoadSites() (*SiteRegistry, error) {
	path := SitesFile()
	info, statErr := os.Stat(path)

	sitesCacheMu.Lock()
	if sitesCache != nil && statErr == nil &&
		sitesCacheAt.Equal(info.ModTime()) && sitesCacheSz == info.Size() {
		out := cloneSiteRegistry(sitesCache)
		sitesCacheMu.Unlock()
		return out, nil
	}
	sitesCacheMu.Unlock()

	reg, err := loadSitesFresh()
	if err != nil {
		return nil, err
	}

	if statErr == nil {
		sitesCacheMu.Lock()
		sitesCache = cloneSiteRegistry(reg)
		sitesCacheAt = info.ModTime()
		sitesCacheSz = info.Size()
		sitesCacheMu.Unlock()
	}
	return reg, nil
}

// decodeSiteRegistry parses sites.yaml bytes, shared by the live file and the
// rolling backups so both go through one schema.
func decodeSiteRegistry(data []byte) (*SiteRegistry, error) {
	var raw siteRegistryYAML
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	reg := &SiteRegistry{Sites: make([]Site, len(raw.Sites))}
	for i, sy := range raw.Sites {
		reg.Sites[i] = sy.toSite()
	}
	return reg, nil
}

func cloneSiteRegistry(in *SiteRegistry) *SiteRegistry {
	if in == nil {
		return &SiteRegistry{}
	}
	out := &SiteRegistry{Sites: make([]Site, len(in.Sites))}
	for i, s := range in.Sites {
		cp := s
		if s.Domains != nil {
			cp.Domains = append([]string(nil), s.Domains...)
		}
		if s.PausedWorkers != nil {
			cp.PausedWorkers = append([]string(nil), s.PausedWorkers...)
		}
		if s.IdleSuspendedWorkers != nil {
			cp.IdleSuspendedWorkers = append([]string(nil), s.IdleSuspendedWorkers...)
		}
		if s.DismissedServices != nil {
			cp.DismissedServices = append([]string(nil), s.DismissedServices...)
		}
		if s.DeclinedServices != nil {
			cp.DeclinedServices = append([]string(nil), s.DeclinedServices...)
		}
		if s.WiredServices != nil {
			cp.WiredServices = append([]string(nil), s.WiredServices...)
		}
		if s.PagePlugins != nil {
			cp.PagePlugins = append([]string(nil), s.PagePlugins...)
		}
		if s.OverviewCards != nil {
			cp.OverviewCards = append([]string(nil), s.OverviewCards...)
		}
		if s.HiddenTabs != nil {
			cp.HiddenTabs = append([]string(nil), s.HiddenTabs...)
		}
		if s.WorktreeHostStarted != nil {
			cp.WorktreeHostStarted = append([]string(nil), s.WorktreeHostStarted...)
		}
		if s.BrowserLogs != nil {
			cp.BrowserLogs = s.BrowserLogs.clone()
		}
		cp.WorktreeIdleSuspended = cloneWorkerMap(s.WorktreeIdleSuspended)
		cp.PausedWorktreeWorkers = cloneWorkerMap(s.PausedWorktreeWorkers)
		if s.WorktreePublicPorts != nil {
			cp.WorktreePublicPorts = make(map[string]int, len(s.WorktreePublicPorts))
			for k, v := range s.WorktreePublicPorts {
				cp.WorktreePublicPorts[k] = v
			}
		}
		out.Sites[i] = cp
	}
	return out
}

// SaveSites writes the registry to sites.yaml.
func SaveSites(reg *SiteRegistry) error {
	if err := os.MkdirAll(DataDir(), 0755); err != nil {
		return err
	}

	raw := siteRegistryYAML{Sites: make([]siteYAML, len(reg.Sites))}
	for i, s := range reg.Sites {
		raw.Sites[i] = s.toYAML()
	}

	data, err := yaml.Marshal(raw)
	if err != nil {
		return err
	}
	backupSitesFile(data)
	if err := writeFileAtomic(SitesFile(), data, 0644); err != nil {
		return err
	}
	invalidateSitesCache()
	return nil
}

// writeFileAtomic writes data to path through a uniquely named temp file in the
// same directory followed by a rename. The rename is atomic on the same
// filesystem, so a crash, a restart mid-write, or a second concurrent writer can
// never leave sites.yaml half-written or interleaved; a reader always sees a
// complete file and the last full write wins. A unique temp name (rather than a
// fixed path.tmp) keeps two concurrent writers from clobbering each other's temp.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	guardRealWrite(path)
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// domainForbidden are the characters a domain may never carry: what nginx, a
// path or a quoted string gives a meaning to, as a domain is written into files,
// and what the shell does, as framework commands expand {{domain}} for sh -c.
const domainForbidden = "{};#\n\r\x00 \t/\\'\"$`()|&<>"

// StripDomainForbidden drops the characters AddSite refuses in a domain, for a
// name lerd derives from a folder rather than one the user typed.
func StripDomainForbidden(name string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(domainForbidden, r) {
			return -1
		}
		return r
	}, name)
}

// AddSite appends or updates a site in the registry.
func AddSite(site Site) error {
	// A site name flows into systemd unit file names and bodies (Description=,
	// --env=LERD_SITE=, lerd-stripe-<name>, ...). Refuse newline/NUL (which
	// would inject a unit directive) and slash (which would escape the unit
	// path), closing the injection even for callers that bypass SiteNameAndDomain.
	if ContainsUnitInjectionChars(site.Name) || strings.ContainsRune(site.Name, '/') {
		return fmt.Errorf("invalid site name %q: must not contain newline, NUL, or slash", site.Name)
	}
	// A domain is written into the vhost's server_name, and a project's
	// .lerd.yaml supplies the list. The vhost generator refuses these too; this
	// is the registry side, so a bad domain is rejected when the site is linked
	// rather than when nginx is next rendered.
	for _, d := range site.Domains {
		if i := strings.IndexAny(d, domainForbidden); i >= 0 {
			return fmt.Errorf("invalid domain %q: must not contain %q", d, string(d[i]))
		}
	}
	// Store the resolved path so two spellings of one directory (on ostree hosts
	// /home is a symlink to /var/home, and os.Getwd can return either) register
	// and de-duplicate as a single site rather than two (#930).
	site.Path = CanonicalPath(site.Path)
	// The filesystem root can never be a site: lerd bind-mounts a site's path into
	// its containers, and mounting / over a container's own rootfs shadows its
	// entrypoint so it cannot start (issue #884).
	if filepath.Clean(site.Path) == "/" {
		return fmt.Errorf("invalid site path %q: lerd would bind-mount / into every container and shadow its rootfs", site.Path)
	}
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}

	for i, s := range reg.Sites {
		if s.Name == site.Name {
			// Claimed after the caller loaded the site, so its copy may predate it.
			// Off FrankenPHP the port is given back, or it stays taken for good.
			switch {
			case !site.IsFrankenPHP():
				site.FrankenPHPHostPort = 0
			case site.FrankenPHPHostPort == 0:
				site.FrankenPHPHostPort = s.FrankenPHPHostPort
			}
			reg.Sites[i] = site
			return SaveSites(reg)
		}
	}

	reg.Sites = append(reg.Sites, site)
	return SaveSites(reg)
}

// CommandApproved reports whether the user has consented to run command on the
// host for this site (see ApprovedCommands).
func (s Site) CommandApproved(command string) bool {
	for _, c := range s.ApprovedCommands {
		if c == command {
			return true
		}
	}
	return false
}

// HostCommandAllowed reports whether a project-supplied host command may run for
// a site without prompting. disabled is true when the global switch refuses all
// project host commands; otherwise allowed is true when the global skip is set or
// the user already approved this exact command for the site.
func HostCommandAllowed(siteName, command string) (allowed, disabled bool) {
	gcfg, _ := LoadGlobal()
	if gcfg.HostCommands.Disabled {
		return false, true
	}
	if gcfg.HostCommands.SkipConfirmation {
		return true, false
	}
	site, _ := FindSite(siteName)
	return site != nil && site.CommandApproved(command), false
}

// ApproveSiteCommand records that the user consented to run command on the host
// for the named site, so future runs and boot restore don't re-prompt. No-op if
// already recorded or the site is unknown.
func ApproveSiteCommand(siteName, command string) error {
	if command == "" {
		return nil
	}
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != siteName {
			continue
		}
		if reg.Sites[i].CommandApproved(command) {
			return nil
		}
		reg.Sites[i].ApprovedCommands = append(reg.Sites[i].ApprovedCommands, command)
		return SaveSites(reg)
	}
	return nil
}

// RemoveSite removes a site by name from the registry.
func RemoveSite(name string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}

	filtered := reg.Sites[:0]
	for _, s := range reg.Sites {
		if s.Name != name {
			filtered = append(filtered, s)
		}
	}
	reg.Sites = filtered
	return SaveSites(reg)
}

// ReorderSites permutes the registry so its sites follow the given order of
// names. Names that don't match a site are ignored, and any site whose name is
// absent from order is kept and appended after the ordered ones in its original
// relative position, so paused sites and grouped secondaries are never dropped.
func ReorderSites(order []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}

	byName := make(map[string]int, len(reg.Sites))
	for i, s := range reg.Sites {
		byName[s.Name] = i
	}

	out := make([]Site, 0, len(reg.Sites))
	placed := make([]bool, len(reg.Sites))
	for _, name := range order {
		if i, ok := byName[name]; ok && !placed[i] {
			out = append(out, reg.Sites[i])
			placed[i] = true
		}
	}
	for i, s := range reg.Sites {
		if !placed[i] {
			out = append(out, s)
		}
	}

	reg.Sites = out
	return SaveSites(reg)
}

// IgnoreSite marks a site as ignored (used for parked sites that have been unlinked).
func IgnoreSite(name string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}

	for i, s := range reg.Sites {
		if s.Name == name {
			reg.Sites[i].Ignored = true
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// SetSiteIdleSuspendedWorkers atomically updates just a site's idle-suspended
// worker list. It reloads the record under the write lock and rewrites only that
// field, so a stale full-record write (FindSite -> mutate -> AddSite) can't clobber
// a concurrent change to another field like Paused or Pinned.
func SetSiteIdleSuspendedWorkers(name string, workers []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			reg.Sites[i].IdleSuspendedWorkers = workers
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// SetSitePaused updates only a site's pause state under the write lock, so the
// registry writes a pause or unpause makes along the way, such as a worktree's
// port claim, are kept.
func SetSitePaused(name string, paused bool, workers []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			reg.Sites[i].Paused = paused
			reg.Sites[i].PausedWorkers = workers
			if !paused {
				reg.Sites[i].PausedWorktreeWorkers = nil
			}
			if paused {
				// The pause takes over workers idle-suspend put to sleep, otherwise
				// turning idle off would wake them on a paused site.
				takeIdleIntoPause(&reg.Sites[i])
			}
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// HandIdleWorkersToPause moves a paused site's idle sleep lists into its paused
// workers, for lists an older lerd left behind when it paused the site. A site
// that is not paused is left alone.
func HandIdleWorkersToPause(name string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			if !reg.Sites[i].Paused {
				return nil
			}
			takeIdleIntoPause(&reg.Sites[i])
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// AddPausedWorkers adds workers to what unpause restarts on a paused site: the
// main checkout's when wtBase is empty, else that worktree's. A site that is not
// paused is left alone.
func AddPausedWorkers(name, wtBase string, workers []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			if !reg.Sites[i].Paused {
				return nil
			}
			if wtBase == "" {
				addPausedWorkers(&reg.Sites[i], workers)
			} else {
				addPausedWorktreeWorkers(&reg.Sites[i], wtBase, workers)
			}
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

func addPausedWorkers(s *Site, workers []string) {
	s.PausedWorkers = appendMissing(s.PausedWorkers, workers)
}

func addPausedWorktreeWorkers(s *Site, wtBase string, workers []string) {
	if len(workers) == 0 {
		return
	}
	if s.PausedWorktreeWorkers == nil {
		s.PausedWorktreeWorkers = map[string][]string{}
	}
	s.PausedWorktreeWorkers[wtBase] = appendMissing(s.PausedWorktreeWorkers[wtBase], workers)
}

func appendMissing(list, add []string) []string {
	for _, w := range add {
		if !slices.Contains(list, w) {
			list = append(list, w)
		}
	}
	return list
}

func cloneWorkerMap(m map[string][]string) map[string][]string {
	if m == nil {
		return nil
	}
	cp := make(map[string][]string, len(m))
	for k, v := range m {
		cp[k] = append([]string(nil), v...)
	}
	return cp
}

// takeIdleIntoPause moves every sleep list, the main checkout's and each
// worktree's, into what unpause restarts.
func takeIdleIntoPause(s *Site) {
	addPausedWorkers(s, s.IdleSuspendedWorkers)
	for wtBase, workers := range s.WorktreeIdleSuspended {
		addPausedWorktreeWorkers(s, wtBase, workers)
	}
	s.IdleSuspendedWorkers = nil
	s.WorktreeIdleSuspended = nil
}

// SetSitePinned atomically updates just a site's idle-suspend pin flag. Like
// SetSiteIdleSuspendedWorkers it rewrites only that field under the write lock, so
// `lerd idle pin/unpin` can't clobber a concurrent SetSiteIdleSuspendedWorkers
// write the idle engine makes for the same site.
func SetSitePinned(name string, pinned bool) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			reg.Sites[i].Pinned = pinned
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// SetSiteCommandPinned atomically records the user's pin choice for one of the
// site's commands, the same single-field rewrite under the write lock the other
// registry mutators do.
func SetSiteCommandPinned(name, command string, pinned bool) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		if reg.Sites[i].PinnedCommands == nil {
			reg.Sites[i].PinnedCommands = map[string]bool{}
		}
		reg.Sites[i].PinnedCommands[command] = pinned
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// DismissSiteService records that the user turned down the suggestion of
// service for the site, under the same write lock as the other mutators.
func DismissSiteService(name, service string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		if slices.Contains(reg.Sites[i].DismissedServices, service) {
			return nil
		}
		reg.Sites[i].DismissedServices = append(reg.Sites[i].DismissedServices, service)
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// DeclinesService reports whether service was taken off the site and not
// added back, so env detection leaves its leftover keys alone.
func (s *Site) DeclinesService(service string) bool {
	return slices.Contains(s.DeclinedServices, service)
}

// SetSiteServiceDeclined records or lifts the removal of service from the site,
// under the same write lock as the other mutators. Lifting it on a site the
// registry does not hold has nothing to lift.
func SetSiteServiceDeclined(name, service string, declined bool) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		list := slices.DeleteFunc(reg.Sites[i].DeclinedServices, func(v string) bool { return v == service })
		if declined {
			list = append(list, service)
		}
		reg.Sites[i].DeclinedServices = list
		return SaveSites(reg)
	}
	if !declined {
		return nil
	}
	return fmt.Errorf("site %q not found", name)
}

// SetSiteWiredServices replaces the record of the services `lerd env` wired into
// the site, under the same write lock as the other mutators.
func SetSiteWiredServices(name string, services []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		reg.Sites[i].WiredServices = services
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// SetSitePagePlugin switches a plugin's page script on or off for a site.
func SetSitePagePlugin(name, plugin string, on bool) error {
	return setSitePluginSwitch(name, plugin, on, func(s *Site) *[]string { return &s.PagePlugins })
}

// SetSiteOverviewCard switches a plugin's card on or off for a site's Overview.
func SetSiteOverviewCard(name, plugin string, on bool) error {
	return setSitePluginSwitch(name, plugin, on, func(s *Site) *[]string { return &s.OverviewCards })
}

// SetSiteTabHidden hides a plugin's tab on a site, or shows it again.
func SetSiteTabHidden(name, plugin string, hidden bool) error {
	return setSitePluginSwitch(name, plugin, hidden, func(s *Site) *[]string { return &s.HiddenTabs })
}

// setSitePluginSwitch adds plugin to, or drops it from, the list field picks
// out on the named site, listing it once and leaving no empty list behind.
func setSitePluginSwitch(name, plugin string, on bool, field func(*Site) *[]string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		f := field(&reg.Sites[i])
		list := slices.DeleteFunc(slices.Clone(*f), func(p string) bool { return p == plugin })
		if on {
			list = append(list, plugin)
		}
		if len(list) == 0 {
			list = nil
		}
		*f = list
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// SetWorktreeIdleSuspendedWorkers atomically updates a single worktree's
// idle-suspended worker list (keyed by the worktree's unit-slug base). Passing an
// empty list clears that worktree's entry, and clearing the last entry drops the
// map, so a resumed worktree leaves no residue in sites.yaml. Uses the same write
// lock as the other registry mutators.
func SetWorktreeIdleSuspendedWorkers(name, wtBase string, workers []string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		m := reg.Sites[i].WorktreeIdleSuspended
		if len(workers) == 0 {
			delete(m, wtBase)
			if len(m) == 0 {
				reg.Sites[i].WorktreeIdleSuspended = nil
			}
		} else {
			if m == nil {
				m = map[string][]string{}
				reg.Sites[i].WorktreeIdleSuspended = m
			}
			m[wtBase] = workers
		}
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// ClaimWorktreeHostPort returns the host-proxy port recorded for a worktree, or
// records the one pick returns. It holds the registry lock throughout, so two
// worktrees claiming at once never get the same port.
func ClaimWorktreeHostPort(name, wtBase string, pick func() int) (int, error) {
	unlock, err := lockSites()
	if err != nil {
		return 0, err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return 0, err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		if p := reg.Sites[i].WorktreeHostPorts[wtBase]; p > 0 {
			return p, nil
		}
		port := pick()
		if reg.Sites[i].WorktreeHostPorts == nil {
			reg.Sites[i].WorktreeHostPorts = map[string]int{}
		}
		reg.Sites[i].WorktreeHostPorts[wtBase] = port
		return port, SaveSites(reg)
	}
	return 0, fmt.Errorf("site %q not found", name)
}

// HeldHostPorts lists the host ports the site has claimed, running or not.
func (s Site) HeldHostPorts() []int {
	var ports []int
	for _, p := range []int{s.HostPort, s.DevServerPort, s.FrankenPHPHostPort} {
		if p > 0 {
			ports = append(ports, p)
		}
	}
	for _, m := range []map[string]int{s.WorktreeHostPorts, s.WorktreeDevPorts, s.WorkerPorts} {
		for _, p := range m {
			if p > 0 {
				ports = append(ports, p)
			}
		}
	}
	return ports
}

// ClaimFrankenPHPHostPort returns the loopback port recorded for a FrankenPHP
// site, or records the one pick returns, under the registry lock so two sites
// never get the same port. pick is handed the ports other sites already hold.
func ClaimFrankenPHPHostPort(name string, pick func(taken map[int]bool) int) (int, error) {
	unlock, err := lockSites()
	if err != nil {
		return 0, err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	idx := -1
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			idx = i
			continue
		}
		// A stopped dev server or worker still owns its port, which a bind check cannot see.
		for _, p := range reg.Sites[i].HeldHostPorts() {
			taken[p] = true
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("site %q not found", name)
	}
	if p := reg.Sites[idx].FrankenPHPHostPort; p > 0 {
		return p, nil
	}
	port := pick(taken)
	if port <= 0 {
		return 0, fmt.Errorf("no free loopback port for %s", name)
	}
	reg.Sites[idx].FrankenPHPHostPort = port
	return port, SaveSites(reg)
}

// SetSiteHostPort records the port a host-proxy site's dev server runs on, and
// the declared port it stands in for (0 when it is the declared one).
func SetSiteHostPort(name string, port, movedFrom int) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name == name {
			reg.Sites[i].HostPort, reg.Sites[i].HostPortMovedFrom = port, movedFrom
			return SaveSites(reg)
		}
	}
	return fmt.Errorf("site %q not found", name)
}

// MarkWorktreeHostStarted records that lerd has started the worktree's dev
// server, so a later boot pass leaves it to the user once it is down.
func MarkWorktreeHostStarted(name, wtBase string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		if slices.Contains(reg.Sites[i].WorktreeHostStarted, wtBase) {
			return nil
		}
		reg.Sites[i].WorktreeHostStarted = append(reg.Sites[i].WorktreeHostStarted, wtBase)
		return SaveSites(reg)
	}
	return fmt.Errorf("site %q not found", name)
}

// ReleaseWorktreeHostPort forgets a removed worktree's host-proxy port and its
// started mark, so the port stops being reserved and a new worktree of the same
// name counts as never started.
func ReleaseWorktreeHostPort(name, wtBase string) error {
	unlock, err := lockSites()
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := loadSitesFresh()
	if err != nil {
		return err
	}
	for i := range reg.Sites {
		if reg.Sites[i].Name != name {
			continue
		}
		_, claimed := reg.Sites[i].WorktreeHostPorts[wtBase]
		started := slices.Contains(reg.Sites[i].WorktreeHostStarted, wtBase)
		if !claimed && !started {
			return nil
		}
		delete(reg.Sites[i].WorktreeHostPorts, wtBase)
		if len(reg.Sites[i].WorktreeHostPorts) == 0 {
			reg.Sites[i].WorktreeHostPorts = nil
		}
		reg.Sites[i].WorktreeHostStarted = slices.DeleteFunc(reg.Sites[i].WorktreeHostStarted, func(b string) bool { return b == wtBase })
		if len(reg.Sites[i].WorktreeHostStarted) == 0 {
			reg.Sites[i].WorktreeHostStarted = nil
		}
		return SaveSites(reg)
	}
	return nil
}

// FindSite returns the site with the given name, or an error if not found.
func FindSite(name string) (*Site, error) {
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}

	for _, s := range reg.Sites {
		if s.Name == name {
			s := s
			return &s, nil
		}
	}
	return nil, fmt.Errorf("site %q not found", name)
}

// FindSiteByRef looks up a site by its internal name first, then by any of its
// domains, so a caller can pass either identifier.
func FindSiteByRef(ref string) (*Site, error) {
	if s, err := FindSite(ref); err == nil {
		return s, nil
	}
	return FindSiteByDomain(ref)
}

// ResolveSiteRef maps a site reference that may be a name or any of the site's
// domains to the canonical site name. An unknown reference is returned unchanged,
// so callers still surface their own "not found" error rather than a rewrite.
func ResolveSiteRef(ref string) string {
	if ref == "" {
		return ""
	}
	if s, err := FindSiteByRef(ref); err == nil {
		return s.Name
	}
	return ref
}

// FindSiteByPath returns the site whose path matches, or an error if not found.
func FindSiteByPath(path string) (*Site, error) {
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}

	for _, s := range reg.Sites {
		if SamePath(s.Path, path) {
			s := s
			return &s, nil
		}
	}
	return nil, fmt.Errorf("site with path %q not found", path)
}

// SamePath reports whether two paths name the same directory. Identity is asked
// of the filesystem rather than derived from the strings, because resolving
// symlinks only folds together the spellings that go through a link: a
// case-insensitive volume, which is the macOS default, spells one directory many
// ways and CanonicalPath keeps each of them. Comparing those as strings is what
// let one project register as two sites.
//
// Falls back to the canonical strings when either path cannot be stat'd, so a
// registry entry whose directory has since been deleted still matches itself.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if fa, err := os.Stat(a); err == nil {
		if fb, err := os.Stat(b); err == nil {
			return os.SameFile(fa, fb)
		}
	}
	return CanonicalPath(a) == CanonicalPath(b)
}

// CanonicalPath resolves symlinks in p so two spellings of the same directory
// compare equal. On ostree hosts /home is a symlink to /var/home, so os.Getwd
// can hand back either form for one project, which otherwise registers and
// lists twice (#930). Falls back to a cleaned path when the target can't be
// resolved, e.g. it no longer exists, so callers always get a usable value.
func CanonicalPath(p string) string {
	if p == "" {
		return p
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

// FindSiteByDomain returns the site that has the given domain (checks all domains),
// or an error if not found.
func FindSiteByDomain(domain string) (*Site, error) {
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}

	for _, s := range reg.Sites {
		if s.HasDomain(domain) {
			s := s
			return &s, nil
		}
	}
	return nil, fmt.Errorf("site with domain %q not found", domain)
}

// IsDomainUsed checks if any site already uses this domain.
// Returns the site that uses it, or nil if the domain is free.
//
// The check is strict: a domain may only belong to one site, regardless of
// TLS scheme. Two sites cannot share the same domain even if one runs on
// HTTPS and the other on HTTP — DNS and browser caches don't reliably
// disambiguate by scheme, and the resulting setup is fragile.
func IsDomainUsed(domain string) (*Site, error) {
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}

	for _, s := range reg.Sites {
		if s.HasDomain(domain) {
			s := s
			return &s, nil
		}
	}
	return nil, nil
}
