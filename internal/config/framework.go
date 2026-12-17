package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/envfile"
	"gopkg.in/yaml.v3"
)

// FrameworkFetchFunc is a callback that fetches a framework definition from the
// store and saves it locally. It is called when GetFrameworkForDir cannot find a
// local definition for the detected version. The store package registers this at
// startup to avoid a circular import.
type FrameworkFetchFunc func(name, version string) (*Framework, error)

// frameworkFetchHook is set by the store package via RegisterFrameworkFetchHook.
var frameworkFetchHook FrameworkFetchFunc

// RegisterFrameworkFetchHook sets the callback used to auto-fetch missing
// framework definitions from the store.
func RegisterFrameworkFetchHook(fn FrameworkFetchFunc) {
	frameworkFetchHook = fn
}

// Framework describes a PHP project framework type.
type Framework struct {
	Name  string `yaml:"name"`
	Label string `yaml:"label"`
	// Version is the framework major version this definition targets (e.g. "11", "7").
	Version string `yaml:"version,omitempty"`
	// DetectedVersion is the project's real major version when it differs from
	// Version because no exact definition existed and we clamped to the nearest
	// available one. Runtime only, never serialized.
	DetectedVersion string `yaml:"-"`
	// VersionGuessed is true when Version was clamped to a borrowed definition
	// because the detected version had none of its own (Laravel 6 served by the
	// Laravel 10 definition); callers must not clamp PHP to its range.
	VersionGuessed bool `yaml:"-"`
	// PHP defines the supported PHP version range for this framework version.
	// Color is the brand tint the dashboard paints the framework mark and label
	// with, a plain hex literal; anything else is dropped rather than reaching
	// the page as CSS. Declared per version file since that is the only YAML a
	// framework has, but it describes the family, so every version repeats it.
	Color string `yaml:"color,omitempty"`
	// BasedOn names the framework this one is built on, whose detect rules a
	// project of this one matches too; detection prefers this one over it.
	BasedOn   string          `yaml:"based_on,omitempty"`
	PHP       FrameworkPHP    `yaml:"php,omitempty"`
	Detect    []FrameworkRule `yaml:"detect,omitempty"`
	PublicDir string          `yaml:"public_dir"`
	// DevServer says the project is served by its own dev server on the host
	// rather than by PHP. It is what init offers; .lerd.yaml's proxy: decides.
	DevServer *FrameworkDevServer `yaml:"dev_server,omitempty"`
	// SourceDirs overrides which project directories the activity watcher treats
	// as source for idle-suspend (a save there keeps the site awake). When empty,
	// config.DefaultSourceDirs applies. Paths are relative to the project root.
	SourceDirs []string                   `yaml:"source_dirs,omitempty"`
	Env        FrameworkEnvConf           `yaml:"env,omitempty"`
	Composer   string                     `yaml:"composer,omitempty"` // auto | true | false
	NPM        string                     `yaml:"npm,omitempty"`      // auto | true | false
	Workers    map[string]FrameworkWorker `yaml:"workers,omitempty"`
	Setup      []FrameworkSetupCmd        `yaml:"setup,omitempty"`
	// Install is the command that installs a fresh project. It is a block of its
	// own rather than a setup step: an older binary ignores it, where a step would
	// be run as plain argv, or offered on a project that is already installed.
	Install *FrameworkInstall `yaml:"install,omitempty"`
	// SuggestServices are service presets the setup wizard offers for this
	// framework, unticked, whether or not they are installed yet.
	SuggestServices []ServiceSuggestion `yaml:"suggest_services,omitempty"`
	// PackageServices are the suggest_services of the composer packages merged
	// onto this definition. The wizard ticks these: the project requiring the
	// package is evidence it uses them.
	PackageServices []ServiceSuggestion `yaml:"-"`
	// Worktree declares what a worktree needs beyond the seeded env file.
	Worktree *FrameworkWorktree `yaml:"worktree,omitempty"`
	// InstanceEnv is set on every instance of an app, with {{instance}} for its
	// name, so state the app writes to disk, such as a config cache, is its own.
	InstanceEnv map[string]string `yaml:"instance_env,omitempty"`
	// Commands are on-demand actions surfaced in the dashboard "Run command"
	// dropdown. See FrameworkCommand for the schema. Projects extend or
	// override this list in .lerd.yaml; use ResolveCommands to merge.
	Commands []FrameworkCommand `yaml:"commands,omitempty"`
	// VendorBinArgs are arguments lerd puts in front of a composer binary run
	// through the vendor/bin fallback, keyed by the binary's name. wp-cli
	// refuses to start as root and lerd's containers are root, so WordPress
	// declares --allow-root here rather than making every user type it.
	VendorBinArgs map[string][]string `yaml:"vendor_bin_args,omitempty" json:"vendor_bin_args,omitempty"`
	// VendorBinTools names the lerd tool standing in for a composer binary the
	// project lacks, keyed by the binary's name, so lerd wp works without
	// composer. Version and checksum come from lerd's tools manifest.
	VendorBinTools map[string]string `yaml:"vendor_bin_tools,omitempty" json:"vendor_bin_tools,omitempty"`
	// HostCommands names the console commands that must run on the host rather
	// than in the container, and the binary that runs them. See HostCommand.
	HostCommands []HostCommand `yaml:"host_commands,omitempty"`
	// CacheCommand is the console subcommand that clears the framework's
	// compiled caches, run through Console the way key generation is. lerd runs it after rewriting a project's connection: a
	// framework caches the container definitions built from that configuration,
	// and one built against the old database survives the swap and answers every
	// request with an error about an entity type it can no longer find. A
	// framework declaring none is left alone.
	CacheCommand string `yaml:"cache_command,omitempty"`
	// Test is how the framework runs a project's tests, ahead of whatever the
	// project's test packages declare.
	Test *TestRunner `yaml:"test,omitempty" json:"test,omitempty"`
	// Notifications turns off warnings that cannot apply to this framework.
	Notifications *FrameworkNotifications `yaml:"notifications,omitempty"`
	// Console is the console command to run (without 'php' prefix).
	// Example: "artisan", "bin/console"
	Console string `yaml:"console,omitempty"`
	// Tinker, when set, defines how to run an interactive PHP REPL for
	// this framework (the in-browser Tinker tab + `lerd tinker` CLI).
	// Absent → fall back to plain `php` execution.
	Tinker *FrameworkTinker `yaml:"tinker,omitempty"`
	// Create is the scaffold command used by "lerd new". The target directory is appended automatically.
	// Example: "composer create-project --no-install --no-plugins --no-scripts laravel/laravel"
	Create string `yaml:"create,omitempty"`
	// Logs defines where application log files live for this framework.
	Logs []FrameworkLogSource `yaml:"logs,omitempty"`
	// Favicon is the path to the favicon file relative to the public directory.
	// When set, detectFavicon checks this path in addition to the standard candidates.
	// Example: "core/misc/favicon.ico" for Drupal.
	Favicon string `yaml:"favicon,omitempty"`
	// FrankenPHP, when set, tells lerd how to start a FrankenPHP container
	// for this framework. When absent, lerd falls back to the generic
	// `frankenphp php-server -r <public>/` entrypoint.
	FrankenPHP *FrameworkFrankenPHP `yaml:"frankenphp,omitempty"`
	// Doctor, when set, declares framework-specific health checks the site
	// doctor runs in addition to the universal defaults (env, dependency, and
	// audit checks every framework gets). See FrameworkDoctor.
	Doctor *FrameworkDoctor `yaml:"doctor,omitempty"`

	// Devtools declares where the lerd_devtools extension should observe this
	// framework for the Debug window, so a framework's queue can be reported
	// without any Go code knowing its name.
	Devtools *FrameworkDevtools `yaml:"devtools,omitempty"`
	// Nginx, when set, declares extra server-block config the framework needs
	// (Magento's /setup, /static, and /media handling). See FrameworkNginx.
	Nginx *FrameworkNginx `yaml:"nginx,omitempty"`
	// FrontController makes index.php the only script nginx hands to PHP: a
	// URL naming any other .php file is rewritten onto it, for apps whose
	// router owns those paths (GLPI 11). Plain data, so a project may set it.
	FrontController bool `yaml:"front_controller,omitempty"`
	// Requires names the service presets the framework cannot run without
	// (Magento 2.4 has no MySQL catalog search engine, so it needs opensearch).
	// Link installs and starts them; the doctor reports one that goes missing.
	Requires []string `yaml:"requires,omitempty"`
}

// FrameworkDevtools declares engine-level capture seams. Jobs are one method
// per entry that runs a queued job, which the extension observes and reports as
// processing then processed or failed. Captures are the seams whose kind is
// declared per entry, for a library whose own call is the event (a ray() sent
// to a debug app that is not running here).
type FrameworkDevtools struct {
	Jobs     []DevtoolsSeam `yaml:"jobs,omitempty"`
	Captures []DevtoolsSeam `yaml:"captures,omitempty"`
}

// DevtoolsSeam is one observed method. Exactly one of Class, Implements or
// Extends selects which classes it applies to, and Name says where the job's
// name comes from: "this" or "arg:N", each optionally with a ".method:getHook"
// or ".prop:queue" accessor. An object with no accessor yields its class.
type DevtoolsSeam struct {
	// Kind is what the collector should make of the call, for a capture seam.
	// Job seams leave it empty: the list they are declared in says what they are.
	Kind       string `yaml:"kind,omitempty"`
	Class      string `yaml:"class,omitempty"`
	Implements string `yaml:"implements,omitempty"`
	Extends    string `yaml:"extends,omitempty"`
	Method     string `yaml:"method"`
	Name       string `yaml:"name,omitempty"`
}

// Target is the class, interface or parent this seam matches on, with the kind
// of match it is: "class", "implements" or "extends".
func (s DevtoolsSeam) Target() (kind, name string) {
	switch {
	case s.Implements != "":
		return "implements", s.Implements
	case s.Extends != "":
		return "extends", s.Extends
	default:
		return "class", s.Class
	}
}

// FrameworkNginx carries a raw nginx block spliced into the site's server block
// ahead of lerd's generic `location /` and `location ~ \.php$`, so a framework
// can claim paths those would otherwise swallow.
type FrameworkNginx struct {
	// Snippet is nginx config with three placeholders expanded before render:
	// {{root}} (project root), {{public}} (document root), {{fpm}} (FPM container).
	Snippet string `yaml:"snippet"`
	// FastCGIParams are added to the site's PHP location, so PHP sees them as
	// server variables. Values take the {{root}} and {{public}} placeholders.
	FastCGIParams map[string]string `yaml:"fastcgi_params,omitempty"`
}

// ValidateNginxSnippet returns nil when s is balanced enough to splice into a
// server block: an unbalanced snippet would close the enclosing `server {` and
// declare servers of its own. Balance alone cannot contain an interpolated value
// (a `}` plus a `server {` still balances), so callers must also reject values
// that carry nginx syntax before substituting them.
func ValidateNginxSnippet(s string) error {
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("nginx snippet contains a NUL byte")
	}
	depth := 0
	for _, line := range strings.Split(s, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		for _, r := range line {
			switch r {
			case '{':
				depth++
			case '}':
				depth--
				if depth < 0 {
					return fmt.Errorf("nginx snippet closes a block it did not open")
				}
			}
		}
	}
	if depth != 0 {
		return fmt.Errorf("nginx snippet has %d unclosed block(s)", depth)
	}
	return nil
}

// FrameworkFrankenPHP describes how to serve the framework via FrankenPHP.
// Entrypoints are shell-quoted strings executed inside the container; the
// working directory is the project root mounted at the same path as the host.
type FrameworkFrankenPHP struct {
	// Entrypoint is the command to run when the site is served in normal
	// (non-worker) FrankenPHP mode. Example: ["php","artisan","octane:start",
	// "--server=frankenphp","--host=0.0.0.0","--port=8000"].
	Entrypoint []string `yaml:"entrypoint,omitempty"`
	// WorkerEntrypoint, when set and the site opts into worker mode, is used
	// instead of Entrypoint. When SupportsWorker is false the flag is ignored.
	WorkerEntrypoint []string `yaml:"worker_entrypoint,omitempty"`
	// WorkerReloadEntrypoint, when set, is the watch-enabled variant of
	// WorkerEntrypoint, selected instead of it when the project opts the
	// "octane" worker into auto-reload (restart on file changes) for
	// development. Keeping the watch flag in the framework definition rather
	// than rewriting WorkerEntrypoint in Go means the store stays the single
	// source of truth for what runs; core only appends the platform polling
	// flag on hosts where the container can't observe filesystem events (see
	// ResolveFrankenPHPWorkerEntrypoint). Laravel sets it to the octane:frankenphp
	// command with --watch.
	WorkerReloadEntrypoint []string `yaml:"worker_reload_entrypoint,omitempty"`
	// SupportsWorker declares whether the framework ships a FrankenPHP worker
	// script. If false, `--worker` is a no-op and the regular entrypoint is used.
	SupportsWorker bool `yaml:"supports_worker,omitempty"`
	// Env is the list of environment variables to set in the container in
	// normal mode (appended to the defaults lerd always sets).
	Env map[string]string `yaml:"env,omitempty"`
	// WorkerEnv, when the site opts into worker mode, is merged on top of Env.
	// Example for Symfony: {"FRANKENPHP_CONFIG": "worker ./public/index.php"}.
	WorkerEnv map[string]string `yaml:"worker_env,omitempty"`
}

// FrameworkWorker describes a long-running process managed as a systemd service.
// The Command is executed inside the PHP-FPM container for the site unless
// Host is true, in which case it runs directly on the host via fnm.
type FrameworkWorker struct {
	Label   string `yaml:"label,omitempty"`
	Command string `yaml:"command"`
	// ReloadCommand is the alternate command run when a project opts this
	// worker into auto-reload (restart on file changes) for development.
	// Empty means the worker has no reload variant. Laravel's horizon worker
	// sets it to "php artisan horizon:listen"; core selects it over Command
	// when the project enables reload for the worker and, on platforms where
	// the container cannot observe host filesystem events, appends the polling
	// flag (see resolveWorkerCommand). Keeping the literal command text in the
	// framework definition rather than rewriting Command in Go means the store
	// stays the single source of truth for what actually runs.
	ReloadCommand string `yaml:"reload_command,omitempty"`
	// TuneCommand is the parameterized variant of Command, a template whose
	// {placeholder} tokens become the flags of the worker's generated start
	// command: `--queue={queue} --tries={tries}` gives `lerd queue:start
	// --queue --tries`. Each flag's default is read back from Command, so the
	// definition declares both the syntax and the values. Empty falls back to
	// Command verbatim.
	TuneCommand string `yaml:"tune_command,omitempty"`
	// RequiresService names a lerd service the worker cannot run without, so a
	// start refuses with an actionable message instead of leaving the process to
	// crash-loop on a DNS error. WhenEnv narrows the requirement to sites whose
	// .env sets that key, since a queue worker only needs Redis when the site's
	// queue connection is Redis.
	RequiresService *WorkerService `yaml:"requires_service,omitempty"`
	// RestartCommand gracefully restarts the queue worker in-container (e.g.
	// Laravel's "php artisan queue:restart"). Empty means no graceful restart.
	RestartCommand string `yaml:"restart_command,omitempty"`
	// Icon names how the dashboard draws this worker: either one of the
	// built-in glyphs (queue, clock) or a mark the store ships beside the
	// definitions under workers/<icon>.svg. Color is the tone it is inked in;
	// a worker that declares none takes its framework's, which is what tells a
	// Laravel queue apart from a Symfony one at a glance.
	Icon          string           `yaml:"icon,omitempty"`
	Color         string           `yaml:"color,omitempty"`
	Restart       string           `yaml:"restart,omitempty"`        // always | on-failure (default: always)
	Schedule      string           `yaml:"schedule,omitempty"`       // systemd OnCalendar expression (e.g. "minutely"); when set, the worker is run as a Type=oneshot service triggered by a .timer rather than a long-running daemon. Use this for Laravel <=10 schedule:run, cron-style cleanup tasks, etc.
	Check         *FrameworkRule   `yaml:"check,omitempty"`          // only show when check passes (file exists or composer package installed)
	ExcludeCheck  *FrameworkRule   `yaml:"exclude_check,omitempty"`  // only show when check FAILS (e.g. queue is hidden when laravel/horizon is installed because horizon supersedes it)
	ConflictsWith []string         `yaml:"conflicts_with,omitempty"` // workers to stop before starting this one (e.g. horizon conflicts_with queue)
	Proxy         *WorkerProxy     `yaml:"proxy,omitempty"`          // WebSocket/HTTP proxy config for nginx
	DevServer     *WorkerDevServer `yaml:"dev_server,omitempty"`     // the dev server this worker starts
	Health        *WorkerHealth    `yaml:"health,omitempty"`         // reachability probe: process alive but server not accepting = unhealthy
	Host          bool             `yaml:"host,omitempty"`           // run on the host via fnm instead of inside the PHP-FPM container
	// PerWorktree opts the worker into running independently per git worktree
	// (lerd-<wname>-<site>-<wt>). Defaults to false; set true on workers that
	// need a separate process per checkout (e.g. dev servers like vite).
	PerWorktree *bool `yaml:"per_worktree,omitempty"`
	// PerInstance set to false runs the worker once for an app with instances,
	// as an asset dev server must, since its instances share one checkout.
	PerInstance *bool `yaml:"per_instance,omitempty"`
	// ReplacesBuild declares that, while this worker is running, the framework
	// can render pages without a static asset build. Used by lerd worktree add
	// and lerd setup to skip the npm run build step when the user opted into
	// such a worker (vite is the canonical case).
	ReplacesBuild bool `yaml:"replaces_build,omitempty"`
	// ProjectOrigin marks a worker that came from the untrusted project .lerd.yaml
	// (custom_workers), so the host-execution gate can require consent for it.
	// Never persisted; set only at the merge point.
	ProjectOrigin bool `yaml:"-" json:"-"`
}

// IsPerWorktree reports whether this worker can run independently per git
// worktree. Defaults to false; framework yamls opt in with per_worktree: true.
func (w FrameworkWorker) IsPerWorktree() bool {
	return w.PerWorktree != nil && *w.PerWorktree
}

// IsPerInstance reports whether an app with instances runs the worker once per
// instance. A host worker runs once, since an instance's values reach only PHP.
func (w FrameworkWorker) IsPerInstance() bool {
	return !w.Host && (w.PerInstance == nil || *w.PerInstance)
}

// RulesHold reports whether the worker's check rule holds at dir and its
// exclude_check does not, in an instance's values before .env.
func (w FrameworkWorker) RulesHold(dir string, values map[string]string) bool {
	if w.Check != nil && !MatchesInstanceRule(dir, values, *w.Check) {
		return false
	}
	return w.ExcludeCheck == nil || !MatchesInstanceRule(dir, values, *w.ExcludeCheck)
}

// RunsInWorktree reports whether the worker can run as a worktree's own unit.
// A proxied worker needs its own port and route on the worktree's domain,
// which only per_worktree workers get, so it otherwise stays on the parent.
func (w FrameworkWorker) RunsInWorktree() bool {
	return w.Proxy == nil || w.IsPerWorktree()
}

// WorkerDevServer names the dev server a worker starts, for a worker that
// starts it through something else: a framework's own console command reaches
// vite as surely as `npm run dev` does, and reading the command cannot tell.
// Declaring it here is what opts the framework into lerd's dev server handling
// rather than lerd inferring it from a command string.
type WorkerDevServer struct {
	Tool string `yaml:"tool"` // the dev server, e.g. "vite"
}

// WorkerProxy describes an HTTP/WebSocket proxy that nginx should configure
// for this worker. When present, nginx adds a location block that proxies
// requests to the worker inside the PHP-FPM container.
type WorkerProxy struct {
	Path string `yaml:"path"` // URL path to proxy (e.g. "/app")
	// Paths lists every path the worker's server answers on, one location each
	// (Reverb takes its WebSocket on /app and its HTTP API on /apps). It wins
	// over Path where both are set, so a definition can carry both and still
	// proxy on binaries too old to read this field.
	Paths       []string `yaml:"paths,omitempty"`
	PortEnvKey  string   `yaml:"port_env_key,omitempty"` // env key holding the port (e.g. "REVERB_SERVER_PORT")
	DefaultPort int      `yaml:"default_port,omitempty"` // fallback port if env key is missing (default: 8080)
	// Upstream names where the worker listens: "host" for a worker that runs on
	// the host (host: true), "container" (the default) for one inside the site's
	// FPM container. A host worker proxied to the container answers nothing.
	Upstream string `yaml:"upstream,omitempty"`
	// Port is "pinned" when lerd owns the port rather than reading it from the
	// site's .env: it allocates one, keeps it clear of other sites and hands it
	// to the worker through PortEnvKey. For a server configured from .env, leave
	// this empty and name the key it reads.
	Port string `yaml:"port,omitempty"`
	// Subdomain serves the worker on <subdomain>.<site primary domain>, the whole
	// host proxied to its port, independently of any path.
	Subdomain string `yaml:"subdomain,omitempty"`
}

var subdomainLabel = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidateSubdomainLabel accepts the labels a worktree branch sanitises to:
// lowercase letters, digits and single inner hyphens, at most 50 characters.
func ValidateSubdomainLabel(label string) error {
	if len(label) > 50 || !subdomainLabel.MatchString(label) {
		return fmt.Errorf("subdomain %q is not a valid host label (use lowercase letters, digits and hyphens)", label)
	}
	return nil
}

// WorkerSubdomainHosts returns the hosts the site's workers are served on
// through a valid proxy subdomain, e.g. docs.app.test, under each instance's
// domain instead for a worker that runs per instance.
func WorkerSubdomainHosts(s Site) []string {
	fw, ok := GetFrameworkForDir(s.Framework, s.Path)
	if !ok || !s.ServesWorkerSubdomains() {
		return nil
	}
	var hosts []string
	for _, np := range fw.Proxies() {
		l := np.Proxy.Subdomain
		if l == "" || ValidateSubdomainLabel(l) != nil {
			continue
		}
		onSite, insts := s.ProxyTargets(fw, np)
		if onSite {
			hosts = append(hosts, l+"."+s.PrimaryDomain())
		}
		for _, inst := range insts {
			hosts = append(hosts, l+"."+inst.PrimaryDomain())
		}
	}
	return hosts
}

// FindSiteByHost is FindSiteByOwnDomain that also resolves a worker's subdomain
// host, loading only definitions of sites the host sits under.
func FindSiteByHost(host string) (*Site, error) {
	if s, err := FindSiteByOwnDomain(host); err == nil {
		return s, nil
	}
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}
	for _, s := range reg.Sites {
		parents := append([]string{s.PrimaryDomain()}, s.InstanceDomains()...)
		under := slices.ContainsFunc(parents, func(d string) bool { return strings.HasSuffix(host, "."+d) })
		if under && slices.Contains(WorkerSubdomainHosts(s), host) {
			return &s, nil
		}
	}
	return nil, fmt.Errorf("site with host %q not found", host)
}

// FindSiteByOwnDomain returns the site holding domain as its own or as one of
// its instances', the names nginx also serves a *.<domain> wildcard for.
func FindSiteByOwnDomain(domain string) (*Site, error) {
	if s, err := FindSiteByDomain(domain); err == nil {
		return s, nil
	}
	reg, err := LoadSites()
	if err != nil {
		return nil, err
	}
	for _, s := range reg.Sites {
		if slices.Contains(s.InstanceDomains(), domain) {
			return &s, nil
		}
	}
	return nil, fmt.Errorf("site with domain %q not found", domain)
}

// HostAndParents lists host, then each domain above it, closest first: the order
// nginx tries a request's host against exact names and *.<domain> wildcards.
func HostAndParents(host string) []string {
	out := []string{host}
	for {
		_, parent, ok := strings.Cut(host, ".")
		if !ok || parent == "" {
			return out
		}
		out = append(out, parent)
		host = parent
	}
}

// FindSiteServingHost returns the site nginx serves host from, a subdomain only
// its *.<domain> wildcard answers included. FindSiteByHost stays exact, for
// callers asking whether a host is already taken.
func FindSiteServingHost(host string) (*Site, error) {
	for _, h := range HostAndParents(host) {
		if s, err := FindSiteByOwnDomain(h); err == nil {
			return s, nil
		}
	}
	return nil, fmt.Errorf("no site serves host %q", host)
}

// OnHost reports whether the worker's server listens on the host rather than
// inside the site's FPM container.
func (p *WorkerProxy) OnHost() bool { return p != nil && p.Upstream == "host" }

// PinnedPort reports whether lerd allocates and owns this worker's port.
func (p *WorkerProxy) PinnedPort() bool { return p != nil && p.Port == "pinned" }

// WorkerService is a running lerd service a worker depends on. WhenEnv is a
// "KEY=VALUE" pair the site's .env has to carry for the dependency to apply, so
// Laravel's queue worker can require Redis only where QUEUE_CONNECTION=redis.
type WorkerService struct {
	Name    string `yaml:"name"`
	WhenEnv string `yaml:"when_env,omitempty"`
}

// WorkerHealth declares how to tell whether a worker's server is actually
// reachable, not merely that its process is alive. A dev server (vite under
// fnm/npm) can keep its process up after its HTTP server has died, so systemd
// still reports the unit active while nothing is listening. Where the port lives
// is declared here, never in Go: URLFile names a file the server writes on boot
// (vite's public/hot) whose contents carry the URL to probe. A worker with no
// Health block keeps the process-only liveness check unchanged.
type WorkerHealth struct {
	URLFile string `yaml:"url_file,omitempty"` // file (relative to site root) holding the server URL, e.g. "public/hot"
}

// FrameworkLogSource describes where application log files live for a framework.
type FrameworkLogSource struct {
	Path   string `yaml:"path"`             // glob relative to project root, e.g. "storage/logs/*.log"
	Format string `yaml:"format,omitempty"` // "monolog" | "raw" (default: "raw")
}

// FrameworkSetupCmd describes a one-off bootstrap command run during project setup.
// FrameworkWorktree declares what a new worktree needs once its env file is
// seeded. An app that keeps deployment state in the database (Magento hashes its
// config there and refuses to serve when the file no longer matches) cannot come
// up on a copy of the parent's env alone.
type FrameworkWorktree struct {
	// DBIsolation "required" forces an isolated database instead of prompting:
	// the worktree's own config cannot be applied to a database it shares.
	DBIsolation string `yaml:"db_isolation,omitempty"`
	// DBSource is what an isolated database starts from, "empty" or "main".
	DBSource string `yaml:"db_source,omitempty"`
	// Commands are console commands run in the worktree once its env file and
	// database are in place, e.g. Magento's app:config:import.
	Commands []string `yaml:"commands,omitempty"`
	// Migrations is the folder, relative to the project root, holding the
	// schema migrations; comparing it across checkouts picks the database.
	Migrations string `yaml:"migrations,omitempty"`
	// WorkerEnv is written into the worktree's env file before one of its
	// workers starts there, so a worktree queue stops taking the parent's jobs.
	WorkerEnv *FrameworkWorktreeWorkerEnv `yaml:"worker_env,omitempty"`
}

// FrameworkWorktreeWorkerEnv names the workers that give a worktree its own
// queue storage and the env values, with worktree placeholders, that do it.
type FrameworkWorktreeWorkerEnv struct {
	Workers []string          `yaml:"workers,omitempty"`
	Env     map[string]string `yaml:"env,omitempty"`
}

type FrameworkSetupCmd struct {
	Label   string         `yaml:"label"`
	Command string         `yaml:"command"`
	Default bool           `yaml:"default,omitempty"`
	Check   *FrameworkRule `yaml:"check,omitempty"` // only show when check passes (file exists or composer package installed)
	// PerInstance runs the step once per instance of an app with instances, as
	// that instance, instead of once on the checkout: a migration, for one.
	PerInstance bool `yaml:"per_instance,omitempty"`
}

// SetupSelection names which of a definition's setup steps a caller runs.
type SetupSelection int

const (
	// SetupOffered is every step whose check holds, as lerd setup offers them.
	SetupOffered SetupSelection = iota
	// SetupDefaults is the offered steps on by default, as an unattended setup runs them.
	SetupDefaults
	// SetupNewInstance is the default steps that act on an instance, as a new one runs them.
	SetupNewInstance
)

// SetupSteps returns, in order, the definition's setup steps for the checkout
// at dir that sel takes.
func (f *Framework) SetupSteps(dir string, sel SetupSelection) []FrameworkSetupCmd {
	var out []FrameworkSetupCmd
	for _, sc := range f.Setup {
		if sc.Check != nil && !MatchesRule(dir, *sc.Check) {
			continue
		}
		if (sel != SetupOffered && !sc.Default) || (sel == SetupNewInstance && !sc.PerInstance) {
			continue
		}
		out = append(out, sc)
	}
	return out
}

// ServiceSuggestion is a service preset a definition suggests, with the reason
// the dashboard shows beside it so a user can tell whether it is for them.
type ServiceSuggestion struct {
	Name   string `yaml:"name" json:"name"`
	Reason string `yaml:"reason,omitempty" json:"reason,omitempty"`
	// Package is the composer package that made the suggestion, set on merge.
	Package string `yaml:"-" json:"package,omitempty"`
}

// PickPackageSuggestions narrows each package's suggestions, listed most
// important first because they are alternatives, to the one it puts forward:
// the first installed on this machine, else the first listed. A package whose
// project already uses any of them puts nothing forward, and a service two
// packages put forward is listed once.
func PickPackageSuggestions(all []ServiceSuggestion, uses, installed func(string) bool) []ServiceSuggestion {
	var order []string
	byPkg := map[string][]ServiceSuggestion{}
	for _, sg := range all {
		if _, seen := byPkg[sg.Package]; !seen {
			order = append(order, sg.Package)
		}
		byPkg[sg.Package] = append(byPkg[sg.Package], sg)
	}
	var out []ServiceSuggestion
	for _, pkg := range order {
		alts := byPkg[pkg]
		if slices.ContainsFunc(alts, func(sg ServiceSuggestion) bool { return uses(sg.Name) }) {
			continue
		}
		pick := alts[0]
		if i := slices.IndexFunc(alts, func(sg ServiceSuggestion) bool { return installed(sg.Name) }); i >= 0 {
			pick = alts[i]
		}
		if !slices.ContainsFunc(out, func(sg ServiceSuggestion) bool { return sg.Name == pick.Name }) {
			out = append(out, pick)
		}
	}
	return out
}

// FrameworkInstall is a framework's own installer, offered by setup while
// MissingFile, the file that installing writes, is absent. Command runs through
// sh -c the way a framework command does.
type FrameworkInstall struct {
	Label       string `yaml:"label"`
	Command     string `yaml:"command"`
	MissingFile string `yaml:"missing_file"`
}

// FrameworkCommand describes a one-shot, on-demand action surfaced in the
// dashboard "Commands" dropdown and as `lerd run <name>`. The framework yaml
// ships canonical defaults; projects extend or override them by name in
// .lerd.yaml. Distinct from FrameworkWorker (long-running) and
// FrameworkSetupCmd (install-time only).
// HostCommand declares that some of a framework's console commands cannot run
// in the PHP-FPM container and names the binary that must run them instead.
// The case it exists for is a desktop runtime: `php artisan native:run` opens a
// window, and on a lerd machine `php` is the shim into the container, where
// there is no Electron and no display. Args is a space-separated glob matched
// against the leading arguments as typed, so `artisan native:*` catches the
// whole namespace whether it arrives via `lerd php artisan ...` or `lerd
// artisan ...`. Binary is relative to the project root.
// InstallCommand is declared per entry rather than per package because a
// project can carry two packages whose runtimes are installed by differently
// named commands: nativephp/mobile installs through native:install-mobile
// precisely because the desktop package already owns native:install.
type HostCommand struct {
	Args           string `yaml:"args" json:"args"`
	Binary         string `yaml:"binary" json:"binary"`
	InstallCommand string `yaml:"install_command,omitempty" json:"install_command,omitempty"`
	// RequiresExtensions names the PHP extensions the declared binary must carry
	// for the command to work at all. The runtimes projects bundle are trimmed
	// builds, so a binary short one of them cannot run the command and lerd runs
	// it in the PHP container on the host's network instead.
	RequiresExtensions []string `yaml:"requires_extensions,omitempty" json:"requires_extensions,omitempty"`
}

// MatchHostCommand reports the declaration a framework carries for these
// arguments, if any. The first declaration that matches wins, so a package
// merged over a framework file is not shadowed by the pattern it replaces, and
// the whole entry comes back so the binary and the command that installs it can
// never be taken from two different declarations.
func MatchHostCommand(fw *Framework, argv []string) (HostCommand, bool) {
	if fw == nil || len(argv) == 0 {
		return HostCommand{}, false
	}
	for _, hc := range fw.HostCommands {
		if hc.Binary == "" {
			continue
		}
		pattern := strings.Fields(hc.Args)
		if len(pattern) == 0 || len(pattern) > len(argv) {
			continue
		}
		matched := true
		for i, tok := range pattern {
			if ok, err := filepath.Match(tok, argv[i]); err != nil || !ok {
				matched = false
				break
			}
		}
		if matched {
			return hc, true
		}
	}
	return HostCommand{}, false
}

type FrameworkCommand struct {
	Name        string         `yaml:"name" json:"name"`                                   // stable identifier, also the `lerd run` argument
	Label       string         `yaml:"label" json:"label"`                                 // human label shown in the UI
	Command     string         `yaml:"command" json:"command"`                             // shell command, passed to `sh -c`
	Description string         `yaml:"description,omitempty" json:"description,omitempty"` // one-line description for tooltips
	Output      string         `yaml:"output,omitempty" json:"output,omitempty"`           // silent | text | url | terminal (default: text)
	Confirm     bool           `yaml:"confirm,omitempty" json:"confirm,omitempty"`         // gate behind a confirm modal before running
	Icon        string         `yaml:"icon,omitempty" json:"icon,omitempty"`               // icon name from the known set
	Check       *FrameworkRule `yaml:"check,omitempty" json:"check,omitempty"`             // hide the command when this rule fails
	CWD         string         `yaml:"cwd,omitempty" json:"cwd,omitempty"`                 // working dir relative to project root (default: ".")
	// Pinned draws the command as its own button on the site's control row rather
	// than only inside the commands dropdown. A definition ships it as the default
	// for the commands a project runs constantly; the user's own choice, kept in
	// the site registry, overrides it.
	Pinned bool `yaml:"pinned,omitempty" json:"pinned,omitempty"`
	// Disabled, in a project .lerd.yaml entry, suppresses the framework default
	// of the same Name without replacing it. Ignored when read from a framework yaml.
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`
	// ProjectOrigin marks a command that came from the untrusted project .lerd.yaml
	// (top-level commands or framework_def), so the host-execution gate can require
	// consent before running it. Never persisted; set only at the merge point.
	ProjectOrigin bool `yaml:"-" json:"-"`
	// Plugin names the installed plugin a command came from; it runs that
	// plugin's file instead of Command. Never read from yaml.
	Plugin string `yaml:"-" json:"plugin,omitempty"`
}

// Valid Output values for FrameworkCommand.
const (
	CommandOutputSilent   = "silent"
	CommandOutputText     = "text"
	CommandOutputURL      = "url"
	CommandOutputTerminal = "terminal" // spawn the user's terminal emulator instead of streaming to the modal
)

// ValidCommandOutputs lists the accepted Output values; used by validation.
var ValidCommandOutputs = []string{CommandOutputSilent, CommandOutputText, CommandOutputURL, CommandOutputTerminal}

// KnownCommandIcons is the curated icon vocabulary. .lerd.yaml entries with an
// icon outside this set warn in `lerd site:doctor`. Keep in sync with the UI Icon
// component so an icon present here always resolves to a visual on screen.
var KnownCommandIcons = []string{
	"broom", "database", "refresh", "link", "check", "list",
	"key", "edit", "arrow-down", "arrow-up", "play", "terminal",
}

// ResolveCommands merges the framework's command set with project-level entries
// from .lerd.yaml. Rules:
//   - Project entry with the same Name as a framework entry fully replaces it.
//   - Project entry with Disabled=true suppresses the framework default and
//     does not contribute a runnable command.
//   - Project entries with no matching framework entry are appended.
//   - Framework entries with a failing Check are dropped before merging.
//
// The resulting slice preserves framework ordering, with project-only
// additions appended in declaration order.
func ResolveCommands(fw *Framework, proj *ProjectConfig, projectDir string) []FrameworkCommand {
	overrides := map[string]FrameworkCommand{}
	var extras []FrameworkCommand
	frameworkNames := map[string]bool{}
	if fw != nil {
		for _, c := range fw.Commands {
			frameworkNames[c.Name] = true
		}
	}
	if proj != nil {
		for _, c := range proj.Commands {
			// Tag project commands as project-origin so the host-execution gate can
			// require consent; framework-defined commands stay untagged.
			c.ProjectOrigin = true
			if frameworkNames[c.Name] {
				overrides[c.Name] = c
			} else if !c.Disabled {
				extras = append(extras, c)
			}
		}
	}

	var out []FrameworkCommand
	if fw != nil {
		for _, c := range fw.Commands {
			if ov, ok := overrides[c.Name]; ok {
				if ov.Disabled {
					continue
				}
				out = append(out, ov)
				continue
			}
			if c.Check != nil && !MatchesRule(projectDir, *c.Check) {
				continue
			}
			out = append(out, c)
		}
	}
	out = append(out, extras...)
	return out
}

// FrameworkPHP defines the supported PHP version range for a framework version.
type FrameworkPHP struct {
	Min string `yaml:"min,omitempty"` // minimum PHP version (e.g. "8.2")
	Max string `yaml:"max,omitempty"` // maximum PHP version (e.g. "8.4")
	// CLIIni are php.ini directives every PHP process lerd runs for this
	// framework needs. The CLI SAPI never reads a project's .user.ini, so a
	// framework whose commands exhaust PHP's 128M default declares it here
	// instead of prefixing every command with `php -d`.
	CLIIni map[string]string `yaml:"cli_ini,omitempty"`
}

// phpIniDirective matches a php.ini directive name: letters, digits, underscore,
// and the dot that namespaces an extension's settings (opcache.enable).
var phpIniDirective = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// phpIniForbidden are the characters a value may not contain. Each directive
// becomes one `-d name=value` argv entry, so an `=`, whitespace, or a NUL would
// split it into something PHP reads differently than the definition wrote.
const phpIniForbidden = "= \t\n\r\x00"

// ValidatePHPIni returns nil when every directive and value is safe to pass as
// a `-d name=value` argument.
func ValidatePHPIni(ini map[string]string) error {
	for k, v := range ini {
		if !phpIniDirective.MatchString(k) {
			return fmt.Errorf("invalid php.ini directive %q", k)
		}
		if i := strings.IndexAny(v, phpIniForbidden); i >= 0 {
			return fmt.Errorf("php.ini value for %q contains %q", k, v[i])
		}
	}
	return nil
}

// FrameworkRule is a single detection rule for a framework.
// Any matching rule is sufficient to identify the framework.
type FrameworkRule struct {
	File        string `yaml:"file,omitempty" json:"file,omitempty"`                 // file must exist in project root
	MissingFile string `yaml:"missing_file,omitempty" json:"missing_file,omitempty"` // file must NOT exist in project root, for a step that bootstraps a project
	Composer    string `yaml:"composer,omitempty" json:"composer,omitempty"`         // package must be in composer.json require/require-dev
	// Package gates on a dependency in the project's own language manifest.
	Package          *ManifestPackage `yaml:"package,omitempty" json:"package,omitempty"`
	ComposerSections []string         `yaml:"composer_sections,omitempty" json:"composer_sections,omitempty"` // extra composer.json keys to search (e.g. flex-require)
	VersionKey       string           `yaml:"version_key,omitempty" json:"version_key,omitempty"`             // dot-path to version in composer.json (e.g. extra.symfony.require)
	VersionFile      string           `yaml:"version_file,omitempty" json:"version_file,omitempty"`           // file to read version from (relative to project root)
	VersionPattern   string           `yaml:"version_pattern,omitempty" json:"version_pattern,omitempty"`     // regex with capture group for version (e.g. "\\$wp_version = '([^']+)'")
	// WhenEnv ("KEY=value") narrows the rule to sites whose .env holds that
	// value. It never matches alone: an older binary drops the key and sees an
	// empty rule, so it must always ride on a field that binary still reads.
	WhenEnv string `yaml:"when_env,omitempty" json:"when_env,omitempty"`
}

// ScaffoldCommand is the command that starts a new project, or "".
func (fw *Framework) ScaffoldCommand() string {
	if fw.Create == "" && fw.DevServer != nil {
		return fw.DevServer.Create
	}
	return fw.Create
}

// FrameworkDevServer is the dev server a non-PHP framework is served by.
type FrameworkDevServer struct {
	Command string `yaml:"command"`        // e.g. "npm run start:dev"
	Port    int    `yaml:"port,omitempty"` // first port to try; the next free one is used
	// Create is the scaffold command, run on the host. It is not the framework's
	// own create: an older lerd would run that one and link the result as PHP.
	Create string `yaml:"create,omitempty"`
	// PortEnvKey and HostEnvKey name the variables the server reads its port and
	// bind address from, when they are not PORT and HOST.
	PortEnvKey string `yaml:"port_env_key,omitempty"`
	HostEnvKey string `yaml:"host_env_key,omitempty"`
	// MovePort lets lerd start the server on another port when its own is taken,
	// which is only true of one that binds the port lerd injects.
	MovePort bool `yaml:"move_port,omitempty"`
	// Build is the compile step of a server that cannot answer until it is
	// built. See BuildSpec.
	Build *DevServerBuild `yaml:"build,omitempty"`
	// Socket says the server can inherit its listening socket. See InheritsSocket.
	Socket *DevServerSocket `yaml:"socket,omitempty"`
	// Tools are optional helpers site doctor suggests. See BuildTool.
	Tools []BuildTool `yaml:"tools,omitempty"`
	// Runtime is the language toolchain the server needs. See DevServerRuntime.
	Runtime *DevServerRuntime `yaml:"runtime,omitempty"`
}

// FrameworkEnvConf describes how the framework manages its env file.
type FrameworkEnvConf struct {
	File           string `yaml:"file,omitempty"`            // primary env file (relative to project)
	ExampleFile    string `yaml:"example_file,omitempty"`    // example to copy from if File missing
	Format         string `yaml:"format,omitempty"`          // dotenv | php-const (default: dotenv)
	FallbackFile   string `yaml:"fallback_file,omitempty"`   // used when File doesn't exist
	FallbackFormat string `yaml:"fallback_format,omitempty"` // format for FallbackFile

	// AppFile is the file the application itself reads, for a framework whose
	// configuration is not the dotenv file the older fields could describe:
	// Drupal's database lives in a $databases array its installer writes into
	// settings.php, and nothing lerd puts anywhere else reaches it.
	//
	// It is deliberately a new pair rather than a change to File and Format. The
	// store reaches every install within a day, whatever binary it runs, so a
	// definition that renamed the existing fields to a format an older release
	// cannot parse would break those installs. An unknown field is ignored
	// instead, leaving an older binary doing exactly what it does today while a
	// current one writes the file the application actually reads.
	AppFile   string `yaml:"app_file,omitempty"`
	AppFormat string `yaml:"app_format,omitempty"`

	// URLKey is the env key that holds the application URL (default: APP_URL).
	URLKey string `yaml:"url_key,omitempty"`

	// WorktreeURLKeys are env keys set to the worktree's own base URL
	// ("<scheme>://<domain>/") on every worktree. They exist for frameworks
	// whose canonical base URL lives outside the env file — Magento keeps its in
	// the database, so url_key is "none", but env.php's web.*.base_url overrides
	// the database and is what lets a worktree serve on its own domain instead of
	// redirecting to the parent. Written verbatim through the env format's writer.
	WorktreeURLKeys []string `yaml:"worktree_url_keys,omitempty"`

	// Vars are unconditional KEY=VALUE env defaults the framework always wants
	// applied during `lerd env`, regardless of which services are detected
	// (e.g. CodeIgniter's CI_ENVIRONMENT=development for local dev). They
	// support the same {{...}} template placeholders as service vars and are
	// applied as defaults, so detected-service values and personal
	// .env.lerd_override entries still win over them.
	Vars []string `yaml:"vars,omitempty"`

	// Services defines per-service detection rules and env vars to apply.
	// Keys match the built-in service names: mysql, postgres, redis, meilisearch, rustfs, mailpit.
	Services map[string]FrameworkServiceDef `yaml:"services,omitempty"`

	// SQLite declares how a framework is wired to a file database: its detect
	// rules say a project is already on one, its vars point it at one.
	//
	// It sits beside Services rather than among them because it is not a
	// service. Nothing installs it, starts it or draws a card for it, and an
	// older binary reading it as a service entry would announce it and then try
	// to start a container that does not exist. An unknown field is ignored
	// instead, for the same reason AppFile above is a new field.
	SQLite *FrameworkServiceDef `yaml:"sqlite,omitempty"`

	// DefaultService names the entry in Services a project is wired to when it
	// names no database at all, the state a fresh scaffold is in. It never
	// overrides a detected or picked database. An older binary ignores it.
	DefaultService string `yaml:"default_service,omitempty"`

	// KeyGeneration describes how to generate an application key if missing.
	KeyGeneration *EnvKeyGeneration `yaml:"key_generation,omitempty"`
}

// HasEnvConfig reports whether the framework manages an env file at all. A
// framework with no env section (a static or host-proxy app) is skipped by
// `lerd env` and the doctor's env checks, not flagged for a file it never had.
func (f *Framework) HasEnvConfig() bool {
	if f == nil {
		return false
	}
	e := f.Env
	return e.File != "" || e.FallbackFile != "" || e.ExampleFile != "" || e.KeyGeneration != nil ||
		len(e.Services) > 0 || e.SQLite != nil
}

// WritesEnv reports whether `lerd env` writes the framework's env: it names the
// file, its format or the services to wire there.
func (f *Framework) WritesEnv() bool {
	return f != nil && (f.Env.File != "" || f.Env.Format != "" || len(f.Env.Services) > 0)
}

// FrameworkNotifications lets a definition decline a warning that says nothing
// useful about sites built on it.
type FrameworkNotifications struct {
	// NPlusOne, set false, stops the repeated-query warning for this
	// framework's sites. It is for the frameworks whose own request pipeline
	// does the querying: on a content management system the entity, config and
	// cache layers issue the repeats, so the warning names a loop inside the
	// framework that nobody using it can change. Where the queries come from
	// the code a developer writes, which is most application frameworks, it
	// stays on.
	NPlusOne *bool `yaml:"nplusone,omitempty"`
}

// WarnsNPlusOne reports whether repeated-query warnings apply to a framework's
// sites, which they do unless the definition says otherwise.
func (f *Framework) WarnsNPlusOne() bool {
	if f == nil || f.Notifications == nil || f.Notifications.NPlusOne == nil {
		return true
	}
	return *f.Notifications.NPlusOne
}

// EnvKeyGeneration describes how to generate an application encryption key.
type EnvKeyGeneration struct {
	EnvKey         string `yaml:"env_key"`                   // env var to check/set (e.g. "APP_KEY")
	Command        string `yaml:"command,omitempty"`         // console command to run if vendor/ exists, via the framework's console binary (e.g. "key:generate")
	FallbackPrefix string `yaml:"fallback_prefix,omitempty"` // prefix for random key fallback (e.g. "base64:")
}

// FrameworkDoctor declares a framework's site-doctor checks, run after the
// universal baseline (env, dependency install/lock, audit, PHP range) that every
// framework gets. Keeping it declarative means new frameworks need no Go change.
type FrameworkDoctor struct {
	Checks []DoctorCheck `yaml:"checks,omitempty"`
	// MigrateCommand names the command from the framework's own command set that
	// applies the schema, so the universal database checks can offer it as their
	// fix. Every framework spells it differently (Laravel "migrate", Symfony
	// "doctrine:migrations:migrate", Drupal "updb"), and a framework with no such
	// command simply declares none and its findings carry no fix.
	MigrateCommand string `yaml:"migrate_command,omitempty"`
}

// DoctorCheck is one declarative health check; Type selects the evaluator
// (env_key_set, env_combo, symlink, command) and which other fields apply.
type DoctorCheck struct {
	Name  string `yaml:"name"`
	Type  string `yaml:"type"`
	Label string `yaml:"label,omitempty"`
	// Fix names a command from the framework's command set a UI can run to
	// resolve the finding, so the doctor never grows its own mutation endpoints.
	Fix string `yaml:"fix,omitempty"`
	// Detail overrides the generated finding message when set.
	Detail string `yaml:"detail,omitempty"`
	// Severity overrides the triggered status ("warn" or "fail"); each type has
	// a sensible default (command→fail, the rest→warn).
	Severity string `yaml:"severity,omitempty"`
	// Check gates the whole check the way a worker's does: a check that speaks
	// about an optional package is dropped on a project without it, rather than
	// reporting a permanently green row.
	Check *FrameworkRule `yaml:"check,omitempty"`

	// env_key_set
	EnvKey string `yaml:"env_key,omitempty"`

	// env_combo
	When   map[string]string `yaml:"when,omitempty"`
	WarnIf map[string]string `yaml:"warn_if,omitempty"`

	// symlink
	Link        string `yaml:"link,omitempty"`
	Target      string `yaml:"target,omitempty"`
	RequiresDir string `yaml:"requires_dir,omitempty"`

	// command
	Command              string `yaml:"command,omitempty"`
	FailIfOutputContains string `yaml:"fail_if_output_contains,omitempty"`
	// FailIfErrorContains names output that means the command ran and found the
	// very condition the check exists to catch, even though it exited non-zero.
	// It wins over UnknownOnError, so an unmigrated database reports as a real
	// finding with its fix instead of an unreachable dependency.
	FailIfErrorContains string `yaml:"fail_if_error_contains,omitempty"`
	UnknownOnError      bool   `yaml:"unknown_on_error,omitempty"`
	TimeoutSeconds      int    `yaml:"timeout,omitempty"`
}

// FrameworkServiceDef describes how a service is detected and configured for a framework.
type FrameworkServiceDef struct {
	// Detect lists env key conditions; any match signals the service is in use.
	Detect []FrameworkServiceDetect `yaml:"detect,omitempty"`
	// Vars is the list of KEY=VALUE pairs to apply when the service is detected.
	// Use {{site}} for the per-project database name.
	Vars []string `yaml:"vars,omitempty"`
}

// FrameworkServiceDetect is a single detection condition.
// The service is considered active when Key exists in the env file and,
// if ValuePrefix is set, its value starts with that prefix. With Absent the
// condition inverts: it matches when the key is not set at all, which is how a
// framework whose scaffold leaves the engine unset still resolves to the engine
// that framework itself defaults to.
type FrameworkServiceDetect struct {
	Key         string `yaml:"key"`
	ValuePrefix string `yaml:"value_prefix,omitempty"`
	Absent      bool   `yaml:"absent,omitempty"`
}

// DetectRulesMatch reports whether any of a declaration's detect rules matches
// the values read from a project. No rules means nothing rules it out, so the
// declaration applies. Shared by every caller so the three that evaluate these
// rules cannot drift apart.
func DetectRulesMatch(rules []FrameworkServiceDetect, vals map[string]string) bool {
	if len(rules) == 0 {
		return true
	}
	for _, rule := range rules {
		val, exists := vals[rule.Key]
		if rule.Absent {
			if !exists || val == "" {
				return true
			}
			continue
		}
		if !exists {
			continue
		}
		if rule.ValuePrefix == "" || strings.HasPrefix(val, rule.ValuePrefix) {
			return true
		}
	}
	return false
}

// ResolveWrite returns the env file lerd writes for a project, and its format.
// A definition that names a primary file means that file is lerd's to write,
// whether or not it exists yet, and any fallback is a read source for detecting
// an already-configured project: Drupal keeps its database in a $databases
// array its own installer writes into settings.php, and lerd writing there
// appends constants Drupal never reads while the .env its install command
// sources is never created. A definition naming no primary at all has only its
// fallback, and that fallback is the configuration itself, which is WordPress's
// wp-config.php and is written as normal.
func (e FrameworkEnvConf) ResolveWrite(projectDir string) (file, format string) {
	// The app file is lerd's to write once the installer has created it, and not
	// before: the framework reads the skeleton lerd would leave there as a site
	// already configured, so it stops serving the installer that would have
	// written the file and fails on the values that are missing. A definition
	// naming a plain file has somewhere to write in the meantime; one naming only
	// the app file is written as normal, since that file is the configuration.
	if e.AppFile != "" {
		if _, err := os.Stat(filepath.Join(projectDir, e.AppFile)); err == nil || e.File == "" {
			return e.AppFile, e.appFormat()
		}
	}
	if e.File == "" {
		return e.Resolve(projectDir)
	}
	format = e.Format
	if format == "" {
		format = "dotenv"
	}
	return e.File, format
}

// Resolve returns the env file path and format to read for the given project
// directory. It returns the primary file if it exists, otherwise the fallback.
// Defaults to ".env" with "dotenv" format if nothing is configured. Writers
// want ResolveWrite, which never answers with a fallback a framework only
// publishes so an existing project can be read.
func (e FrameworkEnvConf) Resolve(projectDir string) (file, format string) {
	// The application's own configuration file, where a framework declares one,
	// is what lerd reads as well as writes: it is the file the running site is
	// configured by, and detection asking anything else would answer about a
	// file nothing reads.
	if e.AppFile != "" {
		if _, err := os.Stat(filepath.Join(projectDir, e.AppFile)); err == nil {
			return e.AppFile, e.appFormat()
		}
	}
	primary := e.File
	if primary == "" {
		primary = ".env"
	}
	primaryFmt := e.Format
	if primaryFmt == "" {
		primaryFmt = "dotenv"
	}

	primaryPath := filepath.Join(projectDir, primary)
	if _, err := os.Stat(primaryPath); err == nil {
		return primary, primaryFmt
	}

	// Primary file doesn't exist — try fallback
	if e.FallbackFile != "" {
		fallbackPath := filepath.Join(projectDir, e.FallbackFile)
		if _, err := os.Stat(fallbackPath); err == nil {
			fallbackFmt := e.FallbackFormat
			if fallbackFmt == "" {
				fallbackFmt = "dotenv"
			}
			return e.FallbackFile, fallbackFmt
		}
	}

	// Return primary regardless (env.go will handle the missing file)
	return primary, primaryFmt
}

// appFormat is the declared format of the application's own file, defaulting to
// dotenv the way every other format field does.
func (e FrameworkEnvConf) appFormat() string {
	if e.AppFormat == "" {
		return "dotenv"
	}
	return e.AppFormat
}

// octaneAdminHostArg binds FrankenPHP's admin API to the container address so octane:reload run
// from the FPM container reaches it. octane:start does not forward --admin-host, older Octane
// lacks it (hence the grep), and $ is avoided because systemd and launchd expand it in Exec=.
const octaneAdminHostArg = "`grep -qs admin-host vendor/laravel/octane/src/Commands/StartFrankenPhpCommand.php && hostname -i | sed 's/ .*//; s/^/--admin-host=/'`"

// laravelFramework is the built-in Laravel adapter, the default shipped stack.
var laravelFramework = &Framework{
	Name:      "laravel",
	Label:     "Laravel",
	PublicDir: "public",
	Create:    "composer create-project --no-install --no-plugins --no-scripts laravel/laravel",
	Detect: []FrameworkRule{
		{File: "artisan"},
		{Composer: "laravel/framework"},
	},
	Env: FrameworkEnvConf{
		File:        ".env",
		ExampleFile: ".env.example",
		Format:      "dotenv",
		KeyGeneration: &EnvKeyGeneration{
			EnvKey:         "APP_KEY",
			Command:        "key:generate",
			FallbackPrefix: "base64:",
		},
		Services: map[string]FrameworkServiceDef{
			"mysql": {
				Detect: []FrameworkServiceDetect{
					{Key: "DB_CONNECTION", ValuePrefix: "mysql"},
					{Key: "DB_CONNECTION", ValuePrefix: "mariadb"},
				},
				Vars: []string{
					"DB_CONNECTION=mysql",
					"DB_HOST=lerd-mysql",
					"DB_PORT=3306",
					"DB_DATABASE={{site}}",
					"DB_USERNAME=root",
					"DB_PASSWORD=lerd",
				},
			},
			"postgres": {
				Detect: []FrameworkServiceDetect{
					{Key: "DB_CONNECTION", ValuePrefix: "pgsql"},
				},
				Vars: []string{
					"DB_CONNECTION=pgsql",
					"DB_HOST=lerd-postgres",
					"DB_PORT=5432",
					"DB_DATABASE={{site}}",
					"DB_USERNAME=postgres",
					"DB_PASSWORD=lerd",
				},
			},
			"redis": {
				Detect: []FrameworkServiceDetect{
					{Key: "REDIS_HOST"},
					{Key: "CACHE_STORE", ValuePrefix: "redis"},
					{Key: "SESSION_DRIVER", ValuePrefix: "redis"},
					{Key: "QUEUE_CONNECTION", ValuePrefix: "redis"},
				},
				Vars: []string{
					"REDIS_HOST=lerd-redis",
					"REDIS_PORT=6379",
					"REDIS_PASSWORD=",
					"REDIS_USERNAME=null",
				},
			},
			"meilisearch": {
				Detect: []FrameworkServiceDetect{
					{Key: "SCOUT_DRIVER", ValuePrefix: "meilisearch"},
				},
				Vars: []string{
					"MEILISEARCH_HOST=http://lerd-meilisearch:7700",
					"MEILISEARCH_NO_ANALYTICS=true",
				},
			},
			"rustfs": {
				Detect: []FrameworkServiceDetect{
					{Key: "FILESYSTEM_DISK", ValuePrefix: "s3"},
					{Key: "AWS_ENDPOINT"},
				},
				Vars: []string{
					"AWS_ACCESS_KEY_ID=lerd",
					"AWS_SECRET_ACCESS_KEY=lerdpassword",
					"AWS_BUCKET={{bucket}}",
					"AWS_ENDPOINT=http://lerd-rustfs:9000",
					"AWS_URL=http://localhost:9000/{{bucket}}",
					"AWS_USE_PATH_STYLE_ENDPOINT=true",
				},
			},
			"mailpit": {
				Detect: []FrameworkServiceDetect{
					{Key: "MAIL_HOST"},
				},
				Vars: []string{
					"MAIL_MAILER=smtp",
					"MAIL_HOST=lerd-mailpit",
					"MAIL_PORT=1025",
					"MAIL_USERNAME=null",
					"MAIL_PASSWORD=null",
					"MAIL_ENCRYPTION=null",
				},
			},
		},
	},
	Composer: "auto",
	NPM:      "auto",
	Console:  "artisan",
	Tinker: &FrameworkTinker{
		Command:         []string{"artisan", "tinker"},
		ExecuteFlag:     "--execute",
		RequiresPackage: "laravel/tinker",
		RequiresFile:    "artisan",
	},
	Workers: map[string]FrameworkWorker{
		"queue": {
			Label:          "Queue Worker",
			Command:        "php artisan queue:work --queue=default --tries=3 --timeout=60",
			TuneCommand:    "php artisan queue:work --queue={queue} --tries={tries} --timeout={timeout}",
			RestartCommand: "php artisan queue:restart",
			Restart:        "always",
			ExcludeCheck:   &FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}, // horizon supersedes queue, on redis only
			RequiresService: &WorkerService{
				Name:    "redis",
				WhenEnv: "QUEUE_CONNECTION=redis",
			},
		},
		"schedule": {
			Label:   "Task Scheduler",
			Command: "php artisan schedule:work",
			Restart: "always",
		},
		"reverb": {
			Label:   "Reverb WebSocket",
			Command: "php artisan reverb:start",
			Restart: "on-failure",
			Check:   &FrameworkRule{Composer: "laravel/reverb"},
			Proxy: &WorkerProxy{
				Path:        "/app",
				Paths:       []string{"/app", "/apps"},
				PortEnvKey:  "REVERB_SERVER_PORT",
				DefaultPort: 8080,
			},
		},
		"horizon": {
			Label:         "Horizon",
			Command:       "php artisan horizon",
			ReloadCommand: "php artisan horizon:listen",
			Restart:       "always",
			Check:         &FrameworkRule{Composer: "laravel/horizon"},
			ConflictsWith: []string{"queue"},
		},
	},
	Setup: []FrameworkSetupCmd{
		{Label: "php artisan storage:link", Command: "php artisan storage:link", Default: true},
		{Label: "php artisan migrate", Command: "php artisan migrate", Default: true},
		{Label: "php artisan db:seed", Command: "php artisan db:seed", Default: false},
	},
	Logs: []FrameworkLogSource{
		{Path: "storage/logs/*.log", Format: "monolog"},
	},
	FrankenPHP: &FrameworkFrankenPHP{
		// Non-worker serves via plain frankenphp php-server so code edits take effect
		// immediately (fresh request lifecycle), same UX as FPM.
		Entrypoint: []string{"frankenphp", "php-server", "-l", ":8000", "-r", "public/"},
		// Worker runs Octane. pcntl and nodejs are baked into lerd's derived
		// FrankenPHP image now (see podman.BuildFrankenPHPImage), so the entrypoint
		// no longer installs them at container start. By default code edits need
		// `lerd restart`; opting the octane worker into reload (lerd octane:reload
		// on) selects the watch variant below so the server restarts on changes.
		WorkerEntrypoint: []string{"sh", "-c",
			`exec php artisan octane:frankenphp --host=0.0.0.0 --port=8000 --workers=auto ` + octaneAdminHostArg},
		// Watch variant: same command plus --watch. Octane's watcher runs
		// vendor/laravel/octane/bin/file-watcher.cjs under node (baked into the
		// image) and resolves the chokidar npm package from the project. Core
		// appends --poll on hosts where the container can't see host fs events.
		WorkerReloadEntrypoint: []string{"sh", "-c",
			`exec php artisan octane:frankenphp --host=0.0.0.0 --port=8000 --workers=auto --watch ` + octaneAdminHostArg},
		SupportsWorker: true,
	},
	Commands: []FrameworkCommand{
		{Name: "optimize:clear", Label: "Clear all caches", Command: "php artisan optimize:clear", Description: "Clear config, route, view, event, and compiled caches", Output: "silent", Icon: "broom"},
		{Name: "migrate", Label: "Run migrations", Command: "php artisan migrate --force", Description: "Apply pending database migrations", Output: "silent", Icon: "database"},
		{Name: "migrate:fresh", Label: "Drop and re-migrate", Command: "php artisan migrate:fresh --seed --force", Description: "Wipe the database, re-run all migrations, then seed", Output: "silent", Confirm: true, Icon: "refresh"},
	},
	Doctor: &FrameworkDoctor{
		Checks: []DoctorCheck{
			{
				Name: "app_debug", Type: "env_combo",
				When:   map[string]string{"APP_ENV": "production"},
				WarnIf: map[string]string{"APP_DEBUG": "true"},
				Detail: "APP_DEBUG is on while APP_ENV=production, so stack traces and config will leak. Turn debug off.",
			},
			{
				Name: "storage_link", Type: "symlink",
				Link: "public/storage", Target: "storage/app/public", RequiresDir: "public",
				Fix:    "storage:link",
				Detail: "public/storage symlink is missing, so files on the public disk won't be web-accessible.",
			},
			{
				Name: "migrations", Type: "command",
				Command:              "php artisan migrate:status",
				FailIfOutputContains: "Pending",
				FailIfErrorContains:  "Migration table not found",
				UnknownOnError:       true,
				Fix:                  "migrate",
				Detail:               "There are pending migrations, run migrate to apply them.",
			},
		},
	},
}

// symfonyFramework is a built-in Symfony adapter. It detects Symfony via
// `symfony/runtime` or `symfony/framework-bundle` in composer.json and wires
// `bin/console messenger:consume`/`schedule:run` as workers. FrankenPHP support
// uses the `runtime/frankenphp` adapter; worker mode opts into the same entrypoint
// (Symfony's runtime picks up FRANKENPHP_CONFIG=worker).
var symfonyFramework = &Framework{
	Name:      "symfony",
	Label:     "Symfony",
	PublicDir: "public",
	Create:    "composer create-project --no-install --no-plugins --no-scripts symfony/skeleton",
	Detect: []FrameworkRule{
		{File: "symfony.lock"},
		{Composer: "symfony/runtime"},
		{Composer: "symfony/framework-bundle"},
	},
	Env: FrameworkEnvConf{
		// Symfony commits .env and gitignores .env.local as the local override,
		// so lerd writes its connection values into .env.local, seeded from .env.
		// Symfony's base URL lives under DEFAULT_URI, not APP_URL.
		File:        ".env.local",
		ExampleFile: ".env",
		Format:      "dotenv",
		URLKey:      "DEFAULT_URI",
		Services: map[string]FrameworkServiceDef{
			"mysql": {
				Detect: []FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "mysql"}},
				Vars:   []string{"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}?serverVersion=8.0"},
			},
			"postgres": {
				Detect: []FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "postgres"}, {Key: "DATABASE_URL", ValuePrefix: "pgsql"}},
				Vars:   []string{"DATABASE_URL=postgresql://postgres:lerd@lerd-postgres:5432/{{site}}?serverVersion=16"},
			},
			"redis": {
				Detect: []FrameworkServiceDetect{{Key: "REDIS_URL"}, {Key: "MESSENGER_TRANSPORT_DSN", ValuePrefix: "redis"}},
				Vars:   []string{"REDIS_URL=redis://lerd-redis:6379"},
			},
			"mailpit": {
				Detect: []FrameworkServiceDetect{{Key: "MAILER_DSN"}},
				Vars:   []string{"MAILER_DSN=smtp://lerd-mailpit:1025"},
			},
		},
	},
	Composer: "auto",
	NPM:      "auto",
	Console:  "bin/console",
	Workers: map[string]FrameworkWorker{
		"messenger": {
			Label:   "Messenger Consumer",
			Command: "php bin/console messenger:consume async --time-limit=3600",
			Restart: "always",
			Check:   &FrameworkRule{Composer: "symfony/messenger"},
		},
		"scheduler": {
			Label:   "Scheduler",
			Command: "php bin/console messenger:consume scheduler_default",
			Restart: "always",
			Check:   &FrameworkRule{Composer: "symfony/scheduler"},
		},
	},
	Setup: []FrameworkSetupCmd{
		{Label: "php bin/console doctrine:migrations:migrate --no-interaction", Command: "php bin/console doctrine:migrations:migrate --no-interaction", Default: true, Check: &FrameworkRule{Composer: "doctrine/doctrine-migrations-bundle"}},
	},
	Logs: []FrameworkLogSource{
		{Path: "var/log/*.log", Format: "monolog"},
	},
	FrankenPHP: &FrameworkFrankenPHP{
		Entrypoint: []string{"frankenphp", "php-server", "-l", ":8000", "-r", "public/"},
		// --watch reloads the worker on PHP/env/yaml/twig changes, no restart needed.
		WorkerEntrypoint: []string{
			"frankenphp", "php-server", "-l", ":8000", "-r", "public/",
			"--worker=public/index.php", "--watch",
		},
		SupportsWorker: true,
	},
	Commands: []FrameworkCommand{
		{Name: "cache:clear", Label: "Clear cache", Command: "bin/console cache:clear", Description: "Clear the Symfony cache for the current environment", Output: "silent", Icon: "broom"},
		{Name: "doctrine:migrations:migrate", Label: "Run migrations", Command: "bin/console doctrine:migrations:migrate --no-interaction", Description: "Apply pending Doctrine migrations", Output: "silent", Icon: "database", Check: &FrameworkRule{Composer: "doctrine/doctrine-migrations-bundle"}},
		{Name: "doctrine:fixtures:load", Label: "Load fixtures", Command: "bin/console doctrine:fixtures:load --no-interaction", Description: "Wipe data and load fixtures", Output: "silent", Confirm: true, Icon: "refresh", Check: &FrameworkRule{Composer: "doctrine/doctrine-fixtures-bundle"}},
	},
}

// GetFramework returns the framework definition for the given name.
// It loads the base definition from the built-in (laravel), store, or user dir,
// then merges any user-defined overlay on top. The overlay can add/override
// workers and setup commands without replacing the entire definition.
// Returns (nil, false) if the framework is not found.
func GetFramework(name string) (*Framework, bool) {
	if name == "" {
		return nil, false
	}

	// Find the base definition.
	base := loadBaseFramework(name)
	if base == nil {
		// No base — check if a user-only definition exists (custom framework).
		if fw := loadFrameworkYAML(filepath.Join(FrameworksDir(), name+".yaml")); fw != nil {
			return fw, true
		}
		if fw := loadPluginFramework(name); fw != nil {
			return fw, true
		}
		return nil, false
	}

	// Merge user overlay (if any) on top of the base.
	return mergeBuiltinTinker(mergeBuiltinFrankenPHP(mergeUserOverlay(base))), true
}

// GetFrameworkForScaffold returns the definition to scaffold a new project with.
// Unlike GetFramework it asks the store first, even for a name that is built in:
// the create command compiled into the binary is a snapshot of a published one,
// so a just-installed machine would otherwise scaffold from a definition every
// established install has already replaced. A copy installed here inside the
// store's refresh window counts as current, so a repeat scaffold and an offline
// one don't wait on the network. Falls back to what is installed, then to the
// built-in, and reports false only when nothing knows the name.
// version pins the major to scaffold, for a caller offering the choice; empty
// takes whatever the store publishes as its latest.
func GetFrameworkForScaffold(name, version string) (*Framework, bool) {
	if name == "" {
		return nil, false
	}

	installed := storeFrameworkPath(name)
	if version != "" {
		installed = filepath.Join(StoreFrameworksDir(), name+"@"+version+".yaml")
	}

	var base *Framework
	if !olderThan(installed, storeRefreshWindow) {
		base = loadFrameworkYAML(installed)
	}
	if base == nil && frameworkFetchHook != nil {
		if fetched, err := frameworkFetchHook(name, version); err == nil {
			base = fetched
		}
	}
	if base == nil {
		base = loadFrameworkYAML(installed)
	}
	// A pinned major nothing here or upstream serves resolves as if none had been
	// asked for, rather than reporting a framework lerd does not know.
	if base == nil && version != "" {
		return GetFrameworkForScaffold(name, "")
	}
	// A definition that cannot scaffold is no reason to lose one that can. The
	// store owns the create command and is free to publish a framework without
	// one, and that reaches every binary within the day, with nothing gating it
	// per version. So a name whose built-in can still scaffold keeps it.
	if base == nil || (base.ScaffoldCommand() == "" && builtinFramework(name) != nil) {
		return GetFramework(name)
	}
	// A framework's newest major can ship no project skeleton at all while the
	// ones before it do. Only a run that pinned that major asked for it, so an
	// unpinned one starts from the newest definition that can still scaffold.
	if base.ScaffoldCommand() == "" && version == "" {
		if creatable := newestScaffoldableFramework(name); creatable != nil {
			base = creatable
		}
	}
	return mergeBuiltinTinker(mergeBuiltinFrankenPHP(mergeUserOverlay(base))), true
}

// newestScaffoldableFramework returns the highest major of a framework whose
// definition carries a create command, or nil when none does. It walks the
// majors this install knows of, published as well as installed, since a machine
// that has only ever fetched the newest definition has nothing older on disk.
func newestScaffoldableFramework(name string) *Framework {
	vers := availableFrameworkVersions(name)
	for i := len(vers) - 1; i >= 0; i-- {
		v := strconv.Itoa(vers[i])
		fw := loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), name+"@"+v+".yaml"))
		if fw == nil && frameworkFetchHook != nil {
			fw, _ = frameworkFetchHook(name, v)
		}
		if fw != nil && fw.ScaffoldCommand() != "" {
			return fw
		}
	}
	return nil
}

// FrameworkScaffoldSupport reports, for every major this install holds a
// definition of, whether that definition can start a project. Scaffolding is a
// question per major rather than per framework: the newest one can ship no
// skeleton while the ones before it do.
func FrameworkScaffoldSupport(name string) map[string]bool {
	out := map[string]bool{}
	for _, fw := range FrameworkMajors(name) {
		out[fw.Version] = fw.ScaffoldCommand() != ""
	}
	return out
}

// FrameworkMajors returns every versioned definition of a framework this
// install holds.
func FrameworkMajors(name string) []*Framework {
	var out []*Framework
	for _, path := range versionedFrameworkPaths(name) {
		if fw := loadFrameworkYAML(path); fw != nil && fw.Version != "" {
			out = append(out, fw)
		}
	}
	return out
}

// loadBaseFramework returns the base definition for a framework:
// built-in for "laravel" and "symfony", then store-installed (versioned >
// unversioned).
func loadBaseFramework(name string) *Framework {
	if builtin := copyBuiltin(name); builtin != nil {
		return builtin
	}

	// Store-installed: unversioned first (backwards compat), then versioned.
	if fw := loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), name+".yaml")); fw != nil {
		return fw
	}
	return loadBestVersionedFramework(name, "")
}

// storeFrameworkPath returns the path of the store-installed definition for a
// framework: the unversioned file if it exists (backwards compatible), otherwise
// the highest version installed. Empty when the store has installed none.
func storeFrameworkPath(name string) string {
	unversioned := filepath.Join(StoreFrameworksDir(), name+".yaml")
	if _, err := os.Stat(unversioned); err == nil {
		return unversioned
	}
	if paths := versionedFrameworkPaths(name); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

// copyBuiltin returns a deep-enough copy of a built-in framework so callers
// can safely merge overlays without mutating the package-level global.
func copyBuiltin(name string) *Framework {
	src := builtinFramework(name)
	if src == nil {
		return nil
	}
	fw := *src
	workers := make(map[string]FrameworkWorker, len(src.Workers))
	for k, v := range src.Workers {
		workers[k] = v
	}
	fw.Workers = workers
	fw.Commands = append([]FrameworkCommand(nil), src.Commands...)
	if src.Doctor != nil {
		doctor := *src.Doctor
		doctor.Checks = append([]DoctorCheck(nil), src.Doctor.Checks...)
		fw.Doctor = &doctor
	}
	return &fw
}

// builtinFramework returns the package-level Framework for a known built-in
// name, or nil if the name is not built in.
func builtinFramework(name string) *Framework {
	switch name {
	case "laravel":
		return laravelFramework
	case "symfony":
		return symfonyFramework
	}
	return nil
}

// mergeBuiltinFrankenPHP backfills the FrankenPHP adapter from a built-in when
// a store- or user-provided definition doesn't ship one. This keeps existing
// store yamls for Laravel/Symfony working without needing a store update to
// pick up FrankenPHP support.
func mergeBuiltinFrankenPHP(fw *Framework) *Framework {
	if fw == nil || fw.FrankenPHP != nil {
		return fw
	}
	src := builtinFramework(fw.Name)
	if src == nil || src.FrankenPHP == nil {
		return fw
	}
	cp := *src.FrankenPHP
	fw.FrankenPHP = &cp
	return fw
}

// mergeBuiltinTinker backfills the Tinker REPL spec from a built-in when the
// store yaml predates the tinker block. Same shape as mergeBuiltinFrankenPHP.
func mergeBuiltinTinker(fw *Framework) *Framework {
	if fw == nil || fw.Tinker != nil {
		return fw
	}
	src := builtinFramework(fw.Name)
	if src == nil || src.Tinker == nil {
		return fw
	}
	cp := *src.Tinker
	fw.Tinker = &cp
	return fw
}

// mergeBuiltinDoctor backfills the framework's site-doctor checks from a built-in
// when a store yaml predates the doctor block (or its on-disk cache does), so a
// Laravel/Symfony site never silently loses its prod-debug, storage-symlink, and
// pending-migration checks. Same shape as mergeBuiltinFrankenPHP.
func mergeBuiltinDoctor(fw *Framework) *Framework {
	if fw == nil || fw.Doctor != nil {
		return fw
	}
	src := builtinFramework(fw.Name)
	if src == nil || src.Doctor == nil {
		return fw
	}
	cp := *src.Doctor
	fw.Doctor = &cp
	return fw
}

// mergeUserOverlay checks for a user-defined overlay file in FrameworksDir()
// and merges its workers, setup, logs, nginx block and requires on top of base.
// User additions/overrides win. If no overlay exists, base is returned as-is.
func mergeUserOverlay(base *Framework) *Framework {
	path := filepath.Join(FrameworksDir(), base.Name+".yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return base
	}
	var overlay Framework
	if yaml.Unmarshal(data, &overlay) != nil {
		return base
	}

	// Merge workers.
	if base.Workers == nil {
		base.Workers = make(map[string]FrameworkWorker)
	}
	for k, v := range overlay.Workers {
		base.Workers[k] = v
	}

	// Merge setup commands (overlay replaces the full list if provided).
	if overlay.Setup != nil {
		base.Setup = append(base.Setup, overlay.Setup...)
	}

	// Merge logs (overlay replaces the full list if provided).
	if overlay.Logs != nil {
		base.Logs = overlay.Logs
	}

	// The overlay is the user's own file, so unlike a project's .lerd.yaml its
	// nginx block and required services are trusted; each replaces the base's.
	if overlay.Nginx != nil {
		base.Nginx = overlay.Nginx
	}
	// An empty list counts as unset: SaveFramework's omitempty drops it, so
	// honouring it here would make the overlay mean something else once resaved.
	if len(overlay.Requires) > 0 {
		base.Requires = overlay.Requires
	}
	if overlay.Test != nil {
		base.Test = overlay.Test
	}

	return base
}

// GetFrameworkForDir is like GetFramework but auto-detects the framework version
// from projectDir, preferring what composer.lock resolved. If a version-specific store definition exists
// it is preferred over an unversioned one. User overlay workers are always merged.
// When a version is detected but no local definition exists, it attempts to fetch
// the definition from the store automatically.
//
// It is a read-only resolver. Rendering a vhost, drawing a TUI row, or serving a
// dashboard poll all land here, so it must never write to the project: use
// SyncProjectFrameworkVersion from the commands that own .lerd.yaml.
func GetFrameworkForDir(name, projectDir string) (*Framework, bool) {
	return getFrameworkForDir(name, projectDir, frameworkFetchHook)
}

// GetFrameworkForDirLocal is GetFrameworkForDir from what is on disk, never
// asking the store: for a dev server starting or a page being served, which
// must not wait on the network when the cached definition is stale.
func GetFrameworkForDirLocal(name, projectDir string) (*Framework, bool) {
	return getFrameworkForDir(name, projectDir, nil)
}

func getFrameworkForDir(name, projectDir string, fetchHook FrameworkFetchFunc) (*Framework, bool) {
	if name == "" {
		return nil, false
	}

	// 1. Resolve version from composer.lock (source of truth) or .lerd.yaml (fallback).
	version := DetectMajorVersion(projectDir, name)
	if version == "" {
		if proj, err := LoadProjectConfig(projectDir); err == nil {
			version = proj.FrameworkVersion
		}
	}

	// 2. Find the base definition from the store directory.
	var base *Framework
	versionedPath := ""
	if version != "" {
		versionedPath = filepath.Join(StoreFrameworksDir(), name+"@"+version+".yaml")
		base = loadFrameworkYAML(versionedPath)
	}

	// 3. Auto-fetch from the store: either the file is missing, or it's older
	//    than 24 hours and may have been updated upstream. A version the cached
	//    index says the store does not publish is never asked for, since that
	//    request can only 404; the nearest published definition is resolved below.
	if version != "" && fetchHook != nil && frameworkVersionPublished(name, version) {
		shouldFetch := base == nil
		if !shouldFetch && versionedPath != "" {
			shouldFetch = olderThan(versionedPath, storeRefreshWindow)
		}
		if shouldFetch {
			if fetched, err := fetchHook(name, version); err == nil && fetched != nil {
				base = fetched
			}
		}
	}

	// 3b. Legacy project below every available definition: serve it with the
	//     lowest one (not the latest) and mark it guessed, so callers relax PHP
	//     clamping (a Laravel 6 project must still allow PHP 7.4).
	guessed := false
	if base == nil && version != "" {
		if clamped := clampFrameworkVersion(name, version); clamped != "" {
			clampedPath := filepath.Join(StoreFrameworksDir(), name+"@"+clamped+".yaml")
			base = loadFrameworkYAML(clampedPath)
			if base == nil && fetchHook != nil {
				if fetched, err := fetchHook(name, clamped); err == nil && fetched != nil {
					base = fetched
				}
			}
			if base != nil {
				guessed = true
			}
		}
	}

	// 4. Fall back to any available local definition.
	if base == nil {
		base = loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), name+".yaml"))
	}
	if base == nil {
		base = loadBestVersionedFramework(name, "")
	}

	// 4b. Nothing on disk and no definition for the project's own version:
	//     fetch the newest one the store publishes, the same definition the
	//     on-disk fallback above would have served. A WordPress 7 project is
	//     still a WordPress project, and without this it resolves nothing at all
	//     on a machine that has never installed the framework.
	if base == nil && fetchHook != nil {
		if latest := latestPublishedFrameworkVersion(name); latest != "" {
			if fetched, err := fetchHook(name, latest); err == nil && fetched != nil {
				base = fetched
			}
		}
	}

	if base != nil {
		// A project served by a definition of another version reports its own,
		// whichever direction it was borrowed from: a WordPress 7 site read
		// "WordPress 6" because only the legacy clamp recorded it. VersionGuessed
		// stays the narrower claim, that the borrowed definition's PHP range must
		// not constrain the project, which is true when it predates every
		// definition and not when it postdates them all.
		if guessed {
			base.VersionGuessed = true
		}
		if version != "" && version != base.Version {
			base.DetectedVersion = version
		}
		base = mergeBuiltinFrankenPHP(base)
		base = mergeBuiltinTinker(base)
		base = mergeBuiltinDoctor(base)
		// Packages before the overlay: a package replaces what a version file
		// declares, and the overlay is the user's last word over both.
		base = mergeStorePackages(base, projectDir)
		base = mergeUserOverlay(base)
		return mergeProjectWorkers(base, projectDir), true
	}

	// 4. For built-ins (Laravel, Symfony), fall back to the built-in definition.
	if base := copyBuiltin(name); base != nil {
		base = mergeStorePackages(base, projectDir)
		base = mergeBuiltinTinker(mergeBuiltinFrankenPHP(mergeUserOverlay(base)))
		return mergeProjectWorkers(base, projectDir), true
	}

	// 5. No store definition — check user-only definition (custom framework).
	if fw := loadFrameworkYAML(filepath.Join(FrameworksDir(), name+".yaml")); fw != nil {
		return mergeProjectWorkers(mergeStorePackages(fw, projectDir), projectDir), true
	}
	if fw := loadPluginFramework(name); fw != nil {
		return mergeProjectWorkers(mergeStorePackages(fw, projectDir), projectDir), true
	}

	return nil, false
}

// mergeProjectWorkers merges custom_workers from .lerd.yaml on top of the
// framework definition. These are project-specific workers that live in git.
func mergeProjectWorkers(fw *Framework, projectDir string) *Framework {
	if projectDir == "" {
		return fw
	}
	proj, err := LoadProjectConfig(projectDir)
	if err != nil || len(proj.CustomWorkers) == 0 {
		return fw
	}
	if fw.Workers == nil {
		fw.Workers = make(map[string]FrameworkWorker)
	}
	for k, v := range proj.CustomWorkers {
		// Tag custom workers as project-origin so the host-execution gate can
		// require consent; trusted store/built-in/overlay workers stay untagged.
		v.ProjectOrigin = true
		fw.Workers[k] = v
	}
	return fw
}

// GetFrameworkSource returns the source of the active framework definition.
// Returns SourceBuiltIn for "laravel", SourceUser if a user-defined file exists,
// SourceStore if a store-installed file exists, or "" if not found.
func GetFrameworkSource(name string) FrameworkSource {
	if builtinFramework(name) != nil {
		return SourceBuiltIn
	}
	if loadFrameworkYAML(filepath.Join(FrameworksDir(), name+".yaml")) != nil {
		return SourceUser
	}
	// Check store (unversioned and versioned).
	if loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), name+".yaml")) != nil {
		return SourceStore
	}
	matches, _ := filepath.Glob(filepath.Join(StoreFrameworksDir(), name+"@*.yaml"))
	if len(matches) > 0 {
		return SourceStore
	}
	if loadPluginFramework(name) != nil {
		return SourcePlugin
	}
	return ""
}

// LoadUserFramework loads a user-defined framework from FrameworksDir().
// Returns nil if not found.
func LoadUserFramework(name string) *Framework {
	return loadFrameworkYAML(filepath.Join(FrameworksDir(), name+".yaml"))
}

// frameworkFileCache memoises parsed Framework definitions keyed by file path,
// invalidated by mtime+size. The daemon's snapshot path used to read and parse
// each framework YAML once per site per rebuild — pprof showed yaml.Unmarshal
// as the dominant CPU cost. Returns a clone of the mutable fields (Workers,
// Setup, Logs, FrankenPHP) so callers like mergeUserOverlay /
// mergeProjectWorkers can append without poisoning the cached value.
type frameworkCacheEntry struct {
	fw    *Framework // nil = file missing or unparseable
	mtime time.Time
	size  int64
}

var (
	frameworkFileCacheMu sync.Mutex
	frameworkFileCache   = map[string]frameworkCacheEntry{}
)

// loadFrameworkYAML reads and parses a single framework YAML file.
func loadFrameworkYAML(path string) *Framework {
	info, statErr := os.Stat(path)

	frameworkFileCacheMu.Lock()
	entry, hit := frameworkFileCache[path]
	cacheValid := hit && (statErr != nil && entry.fw == nil ||
		statErr == nil && entry.mtime.Equal(info.ModTime()) && entry.size == info.Size())
	if cacheValid {
		fw := entry.fw
		frameworkFileCacheMu.Unlock()
		return cloneFrameworkMutable(fw)
	}
	frameworkFileCacheMu.Unlock()

	var parsed *Framework
	if statErr == nil {
		if data, err := os.ReadFile(path); err == nil {
			var fw Framework
			if yaml.Unmarshal(data, &fw) == nil && fw.Name != "" {
				parsed = &fw
			}
		}
	}

	frameworkFileCacheMu.Lock()
	next := frameworkCacheEntry{fw: parsed}
	if statErr == nil {
		next.mtime = info.ModTime()
		next.size = info.Size()
	}
	frameworkFileCache[path] = next
	frameworkFileCacheMu.Unlock()

	return cloneFrameworkMutable(parsed)
}

// cloneFrameworkMutable returns a copy where the maps and slices that
// mergeUserOverlay/mergeProjectWorkers/mergeBuiltinFrankenPHP/mergeStorePackages
// touch are freshly allocated. Inner FrameworkWorker/Setup/Log values are copied
// by value; pointer fields inside them aren't cloned because the merges only
// replace whole entries, never mutate them in place. Commands and the doctor's
// checks are cloned for the same reason the rest are: yaml decodes a sequence
// into a slice with room to spare, so appending a package's command to the
// value this hands back would otherwise write into the cache two callers share.
func cloneFrameworkMutable(in *Framework) *Framework {
	if in == nil {
		return nil
	}
	out := *in
	if in.Workers != nil {
		out.Workers = make(map[string]FrameworkWorker, len(in.Workers))
		for k, v := range in.Workers {
			out.Workers[k] = v
		}
	}
	if in.Setup != nil {
		out.Setup = append([]FrameworkSetupCmd(nil), in.Setup...)
	}
	if in.Logs != nil {
		out.Logs = append([]FrameworkLogSource(nil), in.Logs...)
	}
	if in.FrankenPHP != nil {
		cp := *in.FrankenPHP
		out.FrankenPHP = &cp
	}
	if in.Commands != nil {
		out.Commands = append([]FrameworkCommand(nil), in.Commands...)
	}
	if in.Doctor != nil {
		cp := *in.Doctor
		cp.Checks = append([]DoctorCheck(nil), in.Doctor.Checks...)
		out.Doctor = &cp
	}
	out.PackageServices = append([]ServiceSuggestion(nil), in.PackageServices...)
	return &out
}

// availableFrameworkVersions returns the major versions for which a versioned
// store definition (<name>@<version>.yaml) exists locally, sorted ascending.
// Only numeric versions are considered, since clamping compares them as ints.
func availableFrameworkVersions(name string) []int {
	seen := map[int]bool{}
	var vers []int
	add := func(v string) {
		n, err := strconv.Atoi(v)
		if err != nil || seen[n] {
			return
		}
		seen[n] = true
		vers = append(vers, n)
	}

	pattern := filepath.Join(StoreFrameworksDir(), name+"@*.yaml")
	matches, _ := filepath.Glob(pattern)
	prefix := name + "@"
	for _, p := range matches {
		add(strings.TrimPrefix(strings.TrimSuffix(filepath.Base(p), ".yaml"), prefix))
	}
	// The published list too, so a machine that has installed nothing for this
	// framework can still tell where a project's version sits against what
	// exists, and clamp to a definition it has yet to fetch.
	if e := cachedStoreEntryByName(name); e != nil {
		for _, v := range e.Versions {
			add(v)
		}
	}

	sort.Ints(vers)
	return vers
}

// frameworkVersionPublished reports whether the store's cached index lists a
// version, so a request that could only 404 is never made. An index that is
// absent (a machine that has never reached the store) or that doesn't know the
// framework rules nothing out, and the version is asked for.
func frameworkVersionPublished(name, version string) bool {
	e := cachedStoreEntryByName(name)
	if e == nil || len(e.Versions) == 0 {
		return true
	}
	for _, v := range e.Versions {
		if v == version {
			return true
		}
	}
	// The index is a cache the store refreshes on its own schedule, and this
	// answers from it without refreshing anything. While it is current, a version
	// missing from it really is unpublished and asking would only 404. Once it is
	// older than the store's own refresh window it is no longer evidence: the day
	// a new major lands, every machine still holding yesterday's copy would
	// otherwise skip the fetch and quietly serve the project the previous major's
	// definition, with that major's PHP clamp, workers and doctor checks.
	return staleStoreIndex()
}

// storeRefreshWindow is how long a copy of store data stays current. Younger
// than this, what is on disk is taken as what the store publishes; older, it is
// re-fetched and what it does not say proves nothing.
const storeRefreshWindow = 24 * time.Hour

// staleStoreIndex reports whether the cached store index is older than the
// window definitions themselves are refreshed on, i.e. old enough that what it
// does not list proves nothing.
func staleStoreIndex() bool {
	return olderThan(StoreIndexFile(), storeRefreshWindow)
}

// olderThan reports whether a file was last written further back than d. A file
// that cannot be stat'ed counts as older, so the caller re-fetches it.
func olderThan(path string, d time.Duration) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) > d
}

// latestPublishedFrameworkVersion returns the newest version the cached index
// publishes for a framework, preferring the index's own latest over the highest
// it lists. Empty when there is no cached index to read.
func latestPublishedFrameworkVersion(name string) string {
	e := cachedStoreEntryByName(name)
	if e == nil {
		return ""
	}
	if e.Latest != "" {
		return e.Latest
	}
	highest := 0
	for _, v := range e.Versions {
		if n, err := strconv.Atoi(v); err == nil && n > highest {
			highest = n
		}
	}
	if highest == 0 {
		return ""
	}
	return strconv.Itoa(highest)
}

// clampFrameworkVersion returns the lowest available definition version for a
// legacy project whose detected version predates them all (so Laravel 6 uses the
// Laravel 10 definition), or "" when no such clamping applies.
func clampFrameworkVersion(name, detected string) string {
	d, err := strconv.Atoi(detected)
	if err != nil {
		return ""
	}
	vers := availableFrameworkVersions(name)
	if len(vers) == 0 {
		return ""
	}
	if lo := vers[0]; d < lo {
		return strconv.Itoa(lo)
	}
	return ""
}

// versionedFrameworkPaths returns the store's <name>@<version>.yaml paths for a
// framework, highest version first. The order is numeric on purpose: sorting the
// file names as strings ranks @9 above @12, which hands a caller asking for the
// newest definition the older one on any machine holding both.
func versionedFrameworkPaths(name string) []string {
	matches, _ := filepath.Glob(filepath.Join(StoreFrameworksDir(), name+"@*.yaml"))
	prefix := name + "@"
	version := func(path string) int {
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimSuffix(filepath.Base(path), ".yaml"), prefix))
		return n
	}
	sort.SliceStable(matches, func(i, j int) bool { return version(matches[i]) > version(matches[j]) })
	return matches
}

// loadBestVersionedFramework scans StoreFrameworksDir for <name>@<version>.yaml
// files. If preferVersion is set, it tries that first. Otherwise it takes the
// highest version that parses.
func loadBestVersionedFramework(name, preferVersion string) *Framework {
	if preferVersion != "" {
		if fw := loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), name+"@"+preferVersion+".yaml")); fw != nil {
			return fw
		}
	}
	for _, path := range versionedFrameworkPaths(name) {
		if fw := loadFrameworkYAML(path); fw != nil {
			return fw
		}
	}
	return nil
}

// ValidatePublicDir returns nil when s is a safe relative subdirectory and
// an error otherwise. A malicious .lerd.yaml could otherwise pivot the nginx
// document root out of the project with `public_dir: ../../etc`. Callers
// should reject the config or fall back to the framework default on error.
func ValidatePublicDir(s string) error {
	if s == "" || s == "." {
		return nil
	}
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("public_dir contains a NUL byte")
	}
	if strings.HasPrefix(s, "/") {
		return fmt.Errorf("public_dir must be relative, got %q", s)
	}
	if strings.HasPrefix(s, "~") {
		return fmt.Errorf("public_dir must not start with ~, got %q", s)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return fmt.Errorf("public_dir must not contain .. segments, got %q", s)
		}
	}
	return nil
}

// DetectPublicDir inspects dir for a well-known PHP public directory and returns it.
// It checks directories used by common PHP frameworks in priority order.
// A candidate is accepted only if it contains an index.php file, ensuring the
// directory is actually the document root and not an empty placeholder.
// Returns "." if no valid candidate is found (serve from project root).
func DetectPublicDir(dir string) string {
	candidates := []string{"public", "web", "webroot", "pub", "www", "htdocs"}
	for _, c := range candidates {
		info, err := os.Stat(filepath.Join(dir, c))
		if err != nil || !info.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, c, "index.php")); err == nil {
			return c
		}
	}
	return "."
}

// stripUntrustedDoctorChecks drops command-type doctor checks from a framework
// definition. A project's .lerd.yaml is untrusted input and command checks run
// via `sh -c` on the host when the site doctor runs, so they must not survive
// import into the store; env, symlink, and combo checks are inert and stay.
func stripUntrustedDoctorChecks(fw *Framework) {
	if fw == nil || fw.Doctor == nil {
		return
	}
	kept := fw.Doctor.Checks[:0]
	for _, c := range fw.Doctor.Checks {
		if c.Type != "command" {
			kept = append(kept, c)
		}
	}
	fw.Doctor.Checks = kept
	if len(fw.Doctor.Checks) == 0 {
		fw.Doctor = nil
	}
}

// SanitizeProjectFrameworkDef returns a copy of an embedded framework_def that is
// safe to install into the store. A .lerd.yaml is untrusted, so command-type
// doctor checks (which the site doctor would run on the host) are stripped. The
// original is left untouched so config diffs and round-trips see the real file.
func SanitizeProjectFrameworkDef(def *Framework) *Framework {
	safe := cloneFrameworkMutable(def)
	if safe == nil {
		return nil
	}
	// cloneFrameworkMutable shares the Doctor pointer, so copy it before stripping
	// or we'd mutate the caller's (and the cached project config's) checks.
	if safe.Doctor != nil {
		d := *safe.Doctor
		d.Checks = append([]DoctorCheck(nil), safe.Doctor.Checks...)
		safe.Doctor = &d
	}
	stripUntrustedDoctorChecks(safe)
	// Drop host-execution surfaces: a host worker runs its command on the host,
	// and every command runs via `sh -c` on the host, so an untrusted framework_def
	// must contribute neither. In-container workers (host:false) stay; a project's
	// own commands live in top-level proj.Commands, which never passes through here.
	for k, w := range safe.Workers {
		if w.Host {
			delete(safe.Workers, k)
		}
	}
	if len(safe.Workers) == 0 {
		safe.Workers = nil
	}
	safe.Commands = nil
	// The dev server command runs on the host too.
	safe.DevServer = nil
	// An nginx snippet is spliced into the site's server block, so it is a
	// config-injection surface: only the trusted store may declare one.
	safe.Nginx = nil
	// A required service pulls an image and starts a container, so an untrusted
	// definition must not be able to drive that either.
	safe.Requires = nil
	// auto_prepend_file would make every PHP process lerd runs execute a file from
	// the repo, so php.ini directives come only from the trusted store.
	safe.PHP.CLIIni = nil
	// Injecting arguments into a binary the user asked for is the project
	// steering a command it does not own, so only the trusted store may.
	safe.VendorBinArgs = nil
	// A tool is code lerd downloads and runs, so a cloned repo may not name one.
	safe.VendorBinTools = nil
	// What lerd test and the MCP test tool run is not a cloned repo's choice.
	safe.Test = nil
	return safe
}

// DetectFrameworkForDir is the primary entry point for framework detection.
// It checks .lerd.yaml first (committed source of truth), restoring embedded
// definitions if needed, then falls back to file/composer-based detection.
// Does NOT prompt or fetch from the remote store — callers that need store
// interaction should fall back to store.DetectFrameworkWithStore.
func DetectFrameworkForDir(dir string) (string, bool) {
	// 1. .lerd.yaml — committed source of truth.
	if proj, err := LoadProjectConfig(dir); err == nil && proj.Framework != "" {
		name := proj.Framework
		// User-defined override always wins.
		if LoadUserFramework(name) != nil {
			return name, true
		}
		// Restore the embedded definition from .lerd.yaml (the committed source of
		// truth, so inert edits propagate), sanitised so an untrusted .lerd.yaml
		// can't seed host-executing doctor checks into the store.
		if proj.FrameworkDef != nil && projectOwnsFramework(name) {
			safe := SanitizeProjectFrameworkDef(proj.FrameworkDef)
			safe.Name = name
			_ = SaveStoreFramework(safe)
		}
		// Check store-installed (may have just been restored above).
		if _, ok := GetFrameworkForDir(name, dir); ok {
			return name, true
		}
		return "", false
	}

	// 2. File/composer-based detection.
	return DetectFramework(dir)
}

// DetectFramework inspects dir and returns the detected framework name.
// It checks user-defined and store-installed frameworks first so that more
// specific frameworks (e.g. Statamic, which also contains an artisan file)
// are detected before the broad built-in Laravel detection.
// Returns ("", false) if no framework matches.
func DetectFramework(dir string) (string, bool) {
	// Collect all matching frameworks, then pick the most specific one.
	// Frameworks built on top of Laravel (e.g. Statamic) are more specific
	// than the generic Laravel detection, so they should win.
	var matches []string
	matched := map[string]bool{}
	seen := map[string]bool{}
	bases := map[string]bool{}
	for _, fwDir := range frameworkDirs() {
		entries, _ := filepath.Glob(filepath.Join(fwDir, "*.yaml"))
		// Every major of a framework gets a look, because majors can detect on
		// entirely different evidence: CodeIgniter 3 keys off
		// system/core/CodeIgniter.php and CodeIgniter 4 off spark, so stopping at
		// the first file the glob returns leaves one of them undetectable. Names
		// are claimed per directory instead, so a user definition still shadows
		// the store's copy of the same framework outright.
		claimed := map[string]bool{}
		for _, yamlPath := range entries {
			fw := loadFrameworkYAML(yamlPath)
			if fw == nil || seen[fw.Name] {
				continue
			}
			// An overlay without detect rules only adds workers or setup, so it
			// must leave the store and built-in detection for its name in place.
			if len(fw.Detect) == 0 {
				continue
			}
			claimed[fw.Name] = true
			if matched[fw.Name] || !matchesFramework(dir, fw) {
				continue
			}
			matched[fw.Name] = true
			matches = append(matches, fw.Name)
			bases[fw.BasedOn] = true
		}
		for name := range claimed {
			seen[name] = true
		}
	}

	// Cached store catalogue: lets any store framework be detected offline, not
	// just the ones already fetched to disk or built into the binary.
	for _, e := range loadCachedStoreEntries() {
		if seen[e.Name] {
			continue
		}
		seen[e.Name] = true
		if matched[e.Name] || !matchesFramework(dir, &Framework{Name: e.Name, Detect: e.Detect}) {
			continue
		}
		matched[e.Name] = true
		matches = append(matches, e.Name)
		bases[e.BasedOn] = true
	}

	// Built-in Laravel and Symfony as fallbacks.
	for _, fw := range builtinFrameworks() {
		if !seen[fw.Name] && !matched[fw.Name] && matchesFramework(dir, fw) {
			matched[fw.Name] = true
			matches = append(matches, fw.Name)
		}
	}

	// A framework that matched alongside the one built on it gives way to it.
	matches = slices.DeleteFunc(matches, func(m string) bool { return bases[m] })

	if len(matches) == 0 {
		return "", false
	}
	// If only one match, return it. If multiple, prefer the non-laravel one
	// since anything built on Laravel (Statamic, etc.) is more specific.
	if len(matches) == 1 {
		return matches[0], true
	}
	for _, m := range matches {
		if m != "laravel" {
			return m, true
		}
	}
	return matches[0], true
}

// builtinFrameworks returns all built-in Framework pointers in a stable order.
func builtinFrameworks() []*Framework {
	return []*Framework{laravelFramework, symfonyFramework}
}

// ListFrameworks returns all available framework definitions:
// the built-in frameworks plus any user-defined YAMLs in FrameworksDir().
func ListFrameworks() []*Framework {
	result := builtinFrameworks()
	seen := map[string]bool{}
	for _, fw := range result {
		seen[fw.Name] = true
	}

	// User-defined first (unversioned), then store-installed.
	// For store, include both <name>.yaml and <name>@<version>.yaml.
	// Deduplicate by name — user-defined wins, then first store version seen.
	for _, fwDir := range frameworkDirs() {
		entries, _ := filepath.Glob(filepath.Join(fwDir, "*.yaml"))
		// Sort reverse so higher versions appear first.
		sort.Sort(sort.Reverse(sort.StringSlice(entries)))
		for _, yamlPath := range entries {
			fw := loadFrameworkYAML(yamlPath)
			if fw == nil {
				continue
			}
			if seen[fw.Name] {
				continue
			}
			seen[fw.Name] = true
			result = append(result, fw)
		}
	}

	return result
}

// FrameworkSource describes where a framework definition came from.
type FrameworkSource string

const (
	SourceBuiltIn FrameworkSource = "built-in"
	SourceUser    FrameworkSource = "user"
	SourceStore   FrameworkSource = "store"
	SourcePlugin  FrameworkSource = "plugin"
)

// FrameworkInfo holds a framework definition together with its source metadata.
type FrameworkInfo struct {
	*Framework
	Source FrameworkSource
}

// ListFrameworksDetailed returns all available framework definitions with source info.
// Frameworks with a store base + user overlay show as "store" with merged workers.
func ListFrameworksDetailed() []FrameworkInfo {
	var result []FrameworkInfo
	seenNameVersion := map[string]bool{}
	storeNames := map[string]bool{}

	key := func(name, version string) string { return name + "@" + version }

	// Store-installed: each versioned file is a separate entry.
	storeEntries, _ := filepath.Glob(filepath.Join(StoreFrameworksDir(), "*.yaml"))
	sort.Sort(sort.Reverse(sort.StringSlice(storeEntries)))
	for _, yamlPath := range storeEntries {
		fw := loadFrameworkYAML(yamlPath)
		if fw == nil {
			continue
		}
		k := key(fw.Name, fw.Version)
		if seenNameVersion[k] {
			continue
		}
		seenNameVersion[k] = true
		merged := mergeUserOverlay(fw)
		result = append(result, FrameworkInfo{Framework: merged, Source: SourceStore})
		storeNames[fw.Name] = true
	}

	// Built-in adapters, only when no store-installed version supersedes them.
	for _, b := range builtinFrameworks() {
		if storeNames[b.Name] {
			continue
		}
		if fw, ok := GetFramework(b.Name); ok {
			result = append(result, FrameworkInfo{Framework: fw, Source: SourceBuiltIn})
		}
	}

	// User-only (skip if a store version for the same name already listed).
	seenName := map[string]bool{"laravel": true, "symfony": true}
	for _, info := range result {
		seenName[info.Name] = true
	}
	entries, _ := filepath.Glob(filepath.Join(FrameworksDir(), "*.yaml"))
	for _, yamlPath := range entries {
		fw := loadFrameworkYAML(yamlPath)
		if fw == nil || seenName[fw.Name] {
			continue
		}
		seenName[fw.Name] = true
		result = append(result, FrameworkInfo{Framework: fw, Source: SourceUser})
	}

	for _, name := range pluginDefinitionNames(PluginFrameworks) {
		if seenName[name] {
			continue
		}
		if fw := loadPluginFramework(name); fw != nil {
			seenName[name] = true
			result = append(result, FrameworkInfo{Framework: fw, Source: SourcePlugin})
		}
	}

	return result
}

// frameworkDirs lists the folders definitions are read from, first one winning
// a name: the user's own, the store's, then each plugin's.
func frameworkDirs() []string {
	return append([]string{FrameworksDir(), StoreFrameworksDir()}, PluginDefinitionDirs(PluginFrameworks)...)
}

// SaveFramework writes a framework definition to FrameworksDir()/{name}.yaml.
// For the laravel built-in, only the Workers field is persisted (other fields
// come from the built-in definition and are always merged in by GetFramework).
func SaveFramework(fw *Framework) error {
	if err := os.MkdirAll(FrameworksDir(), 0755); err != nil {
		return err
	}
	toSave := fw
	if fw.Name == "laravel" {
		// Only persist what mergeUserOverlay reads; the base handles everything else.
		toSave = &Framework{Name: fw.Name, Workers: fw.Workers, Setup: fw.Setup, Logs: fw.Logs, Nginx: fw.Nginx, Requires: fw.Requires}
	}
	data, err := yaml.Marshal(toSave)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(FrameworksDir(), fw.Name+".yaml"), data, 0644)
}

// FrameworkTinker describes how to launch a REPL for a framework. Lerd
// uses these to drive both the Tinker tab in the Web UI and the
// (future) `lerd tinker` CLI command. The schema is intentionally minimal
// so frameworks don't need to ship a full executable spec — just the
// argv (relative to a `php …` invocation) and how user code is fed in.
type FrameworkTinker struct {
	// Command is the argv to run, the first item is typically the entry
	// script (e.g. "artisan", "bin/console psysh"). Each item is passed
	// verbatim to `podman exec … php <Command…>`.
	// Example for Laravel: ["artisan", "tinker"]
	// Example for Symfony+psysh: ["vendor/bin/psysh"]
	Command []string `yaml:"command"`
	// ExecuteFlag, when set, is the flag used to pass user code as a
	// single argument. Example: "--execute" → `--execute=<code>`.
	// Mutually exclusive with ExecutePositional.
	ExecuteFlag string `yaml:"execute_flag,omitempty"`
	// ExecutePositional, when true, appends user code as a final
	// positional argv element instead of using a flag. Useful for tools
	// like `drush php:eval <code>` and `wp eval <code>` that take code
	// as a bare argument. Mutually exclusive with ExecuteFlag.
	ExecutePositional bool `yaml:"execute_positional,omitempty"`
	// When neither ExecuteFlag nor ExecutePositional is set, user code
	// is piped to the process via stdin.
	//
	// RequiresPackage is the composer package that must be installed in
	// vendor/ for this REPL to work. Example: "laravel/tinker".
	// When the package isn't found, lerd falls back to plain PHP.
	RequiresPackage string `yaml:"requires_package,omitempty"`
	// RequiresFile, similarly, is a relative path that must exist for
	// this REPL to be usable (e.g. "artisan"). Defaults to no check.
	RequiresFile string `yaml:"requires_file,omitempty"`
}

// GetTinkerForDir returns the framework's Tinker spec when:
//   - the project belongs to a registered framework,
//   - the framework definition declares a `tinker` block,
//   - all `requires_*` checks pass against the project directory.
//
// Otherwise returns nil so callers fall back to plain `php`.
func GetTinkerForDir(projectDir string) *FrameworkTinker {
	frameworkName := ""
	if site, err := FindSiteByPath(projectDir); err == nil {
		frameworkName = site.Framework
	}
	if frameworkName == "" {
		// Worktree paths are not registered as sites; auto-detect from the
		// directory contents so tinker still bootstraps Laravel/etc.
		if name, ok := DetectFrameworkForDir(projectDir); ok {
			frameworkName = name
		}
	}
	if frameworkName == "" {
		return nil
	}
	fw, ok := GetFrameworkForDir(frameworkName, projectDir)
	if !ok || fw.Tinker == nil || len(fw.Tinker.Command) == 0 {
		return nil
	}
	t := fw.Tinker
	if t.RequiresFile != "" {
		if _, err := os.Stat(filepath.Join(projectDir, t.RequiresFile)); err != nil {
			return nil
		}
	}
	if t.RequiresPackage != "" {
		pkgPath := filepath.Join(projectDir, "vendor", t.RequiresPackage)
		if _, err := os.Stat(pkgPath); err != nil {
			return nil
		}
	}
	return t
}

// GetConsoleCommand returns the console binary (without the "php" prefix) for
// the framework detected in projectDir. It checks the site registry first, then
// falls back to auto-detection. For Laravel the default is "artisan".
func GetConsoleCommand(projectDir string) (string, error) {
	frameworkName := ""
	if site, err := FindSiteByPath(projectDir); err == nil {
		frameworkName = site.Framework
	}
	if frameworkName == "" {
		// Worktree checkouts aren't registered as their own site; inherit the
		// parent site's framework so console commands run inside them too.
		if parent, ok := ParentSiteForWorktreeDir(projectDir); ok {
			frameworkName = parent.Framework
		}
	}
	if frameworkName == "" {
		return "", fmt.Errorf("no framework assigned — run 'lerd link' first")
	}

	fw, ok := GetFrameworkForDir(frameworkName, projectDir)
	if !ok {
		return "", fmt.Errorf("framework %q not found", frameworkName)
	}

	if fw.Console == "" {
		return "", fmt.Errorf(
			"no console command defined for framework %q — add 'console' field to %s/%s.yaml",
			fw.Name,
			FrameworksDir(),
			fw.Name,
		)
	}

	return fw.Console, nil
}

// SaveStoreFramework writes a store-installed framework definition to StoreFrameworksDir().
// If the framework has a Version field, the file is named <name>@<version>.yaml.
// Otherwise it is named <name>.yaml (backwards compatible).
//
// The write is atomic because the store has several writers and more readers:
// the fetch hook fires from any GetFrameworkForDir, which the watcher, the
// dashboard poll and the vhost renderer all reach, and the CLI hits it from
// link and framework add. A definition cut above the workers key still parses,
// so a torn read hands back a valid looking framework with nothing to run
// rather than the error that would fall through to the fallback.
func SaveStoreFramework(fw *Framework) error {
	dir := StoreFrameworksDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := yaml.Marshal(fw)
	if err != nil {
		return err
	}
	filename := fw.Name + ".yaml"
	if fw.Version != "" {
		filename = fw.Name + "@" + fw.Version + ".yaml"
	}
	return publishStoreFile(filepath.Join(dir, filename), data, 0644)
}

// RemoveUserFramework silently removes a user-defined framework YAML if it exists.
// Used when migrating from user-defined to store-installed.
func RemoveUserFramework(name string) {
	os.Remove(filepath.Join(FrameworksDir(), name+".yaml")) //nolint:errcheck
}

// FrameworkFile describes a framework definition file on disk.
type FrameworkFile struct {
	Path    string
	Version string // "" for unversioned
	Source  FrameworkSource
}

// ListFrameworkFiles returns all definition files for a framework across user
// and store directories.
func ListFrameworkFiles(name string) []FrameworkFile {
	var files []FrameworkFile
	seen := make(map[string]bool)

	add := func(path string, source FrameworkSource) {
		if seen[path] {
			return
		}
		if _, err := os.Stat(path); err != nil {
			return
		}
		seen[path] = true
		version := ""
		base := filepath.Base(path)
		if i := strings.IndexByte(base, '@'); i != -1 {
			version = strings.TrimSuffix(base[i+1:], ".yaml")
		}
		files = append(files, FrameworkFile{Path: path, Version: version, Source: source})
	}

	userDir := FrameworksDir()
	add(filepath.Join(userDir, name+".yaml"), SourceUser)
	userMatches, _ := filepath.Glob(filepath.Join(userDir, name+"@*.yaml"))
	for _, m := range userMatches {
		add(m, SourceUser)
	}

	storeDir := StoreFrameworksDir()
	add(filepath.Join(storeDir, name+".yaml"), SourceStore)
	matches, _ := filepath.Glob(filepath.Join(storeDir, name+"@*.yaml"))
	for _, m := range matches {
		add(m, SourceStore)
	}

	return files
}

// IsBuiltinFramework reports whether name is one of lerd's built-in frameworks
// (laravel, symfony). Their definitions ship in the binary, so their store or
// user files are overlays that prune and the unlink offer leave alone.
func IsBuiltinFramework(name string) bool {
	return builtinFramework(name) != nil
}

// SitesUsingFramework returns the names of active sites whose framework field
// matches name. Ignored entries (parked directories that were unlinked) are not
// served, so they do not count as usage. It is the basis for the remove
// confirmation and prune.
func SitesUsingFramework(name string) []string {
	reg, err := LoadSites()
	if err != nil || reg == nil {
		return nil
	}
	var out []string
	for _, s := range reg.Sites {
		if s.Ignored {
			continue
		}
		if s.Framework == name {
			out = append(out, s.Name)
		}
	}
	return out
}

// activeFrameworkSet returns the set of framework names referenced by at least
// one active (non-ignored) site, loading the registry once.
func activeFrameworkSet() map[string]bool {
	set := make(map[string]bool)
	reg, err := LoadSites()
	if err != nil || reg == nil {
		return set
	}
	for _, s := range reg.Sites {
		if s.Ignored || s.Framework == "" {
			continue
		}
		set[s.Framework] = true
	}
	return set
}

// UnusedInstalledFrameworks returns installed framework names that no active
// site references, sorted. Built-in frameworks are never included.
func UnusedInstalledFrameworks() []string {
	inUse := activeFrameworkSet()
	var out []string
	for _, name := range InstalledFrameworkNames() {
		if !inUse[name] {
			out = append(out, name)
		}
	}
	return out
}

// RemoveFrameworks removes each named framework definition, returning the names
// that were removed and the names that failed so callers can report accurately.
func RemoveFrameworks(names []string) (removed, failed []string) {
	for _, name := range names {
		if err := RemoveFramework(name); err != nil {
			failed = append(failed, name)
			continue
		}
		removed = append(removed, name)
	}
	return removed, failed
}

// InstalledFrameworkNames returns the unique names of frameworks that have a
// removable definition file on disk (user-defined or store-installed). Built-in
// frameworks are excluded: their definitions live in the binary, so what is on
// disk is only an overlay we never prune away.
func InstalledFrameworkNames() []string {
	seen := make(map[string]bool)
	var names []string

	collect := func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
		for _, m := range matches {
			base := strings.TrimSuffix(filepath.Base(m), ".yaml")
			if i := strings.IndexByte(base, '@'); i != -1 {
				base = base[:i]
			}
			if base == "" || seen[base] || IsBuiltinFramework(base) {
				continue
			}
			seen[base] = true
			names = append(names, base)
		}
	}

	collect(FrameworksDir())
	collect(StoreFrameworksDir())
	sort.Strings(names)
	return names
}

// RemoveFrameworkFile removes a single framework definition file.
func RemoveFrameworkFile(path string) error {
	return os.Remove(path)
}

// RemoveFramework deletes all framework definition files (user and store) for
// the given name.
func RemoveFramework(name string) error {
	files := ListFrameworkFiles(name)
	if len(files) == 0 {
		return &os.PathError{Op: "remove", Path: name, Err: os.ErrNotExist}
	}
	for _, f := range files {
		os.Remove(f.Path) //nolint:errcheck
	}
	return nil
}

// FrankenPHPEntrypoint returns the argv to launch inside the FrankenPHP
// container for this framework, preferring the worker entrypoint when worker
// mode is requested and the framework declares support. A generic fallback
// uses `frankenphp php-server` rooted at the framework's PublicDir.
func (fw *Framework) FrankenPHPEntrypoint(worker bool) []string {
	if fw != nil && fw.FrankenPHP != nil {
		if worker && fw.FrankenPHP.SupportsWorker && len(fw.FrankenPHP.WorkerEntrypoint) > 0 {
			return fw.FrankenPHP.WorkerEntrypoint
		}
		if len(fw.FrankenPHP.Entrypoint) > 0 {
			return fw.FrankenPHP.Entrypoint
		}
	}
	root := "public"
	if fw != nil && fw.PublicDir != "" {
		root = fw.PublicDir
	}
	return []string{"frankenphp", "php-server", "-l", ":8000", "-r", root}
}

// FrankenPHPEnv returns the environment variables to set in the FrankenPHP
// container, merging WorkerEnv on top of Env when worker mode is requested.
func (fw *Framework) FrankenPHPEnv(worker bool) map[string]string {
	out := make(map[string]string)
	if fw == nil || fw.FrankenPHP == nil {
		return out
	}
	for k, v := range fw.FrankenPHP.Env {
		out[k] = v
	}
	if worker && fw.FrankenPHP.SupportsWorker {
		for k, v := range fw.FrankenPHP.WorkerEnv {
			out[k] = v
		}
	}
	return out
}

// HasWorker returns true if the framework defines a worker with the given name
// and (if the worker has a Check rule) the check passes for the project at dir.
func (fw *Framework) HasWorker(name, dir string) bool {
	w, ok := fw.Workers[name]
	if !ok {
		return false
	}
	if w.Check != nil && dir != "" {
		return MatchesRule(dir, *w.Check)
	}
	return true
}

// NamedProxy is one worker's proxy together with the worker it belongs to, so a
// caller can find the port that worker was given.
type NamedProxy struct {
	Worker string
	Proxy  *WorkerProxy
}

// DetectProxies returns every worker proxy whose check rule passes for the
// project at dir, in worker-name order so a vhost renders the same way twice. A
// project can run an asset server next to a websocket server, and each needs its
// own location.
func (fw *Framework) DetectProxies(dir string) []NamedProxy {
	return slices.DeleteFunc(fw.Proxies(), func(np NamedProxy) bool { return !fw.HasWorker(np.Worker, dir) })
}

// Proxies returns every worker proxy, whether or not its rules hold, in
// worker-name order, for a caller that checks each instance's values itself.
func (fw *Framework) Proxies() []NamedProxy {
	var out []NamedProxy
	for _, name := range slices.Sorted(maps.Keys(fw.Workers)) {
		if p := fw.Workers[name].Proxy; p != nil {
			out = append(out, NamedProxy{Worker: name, Proxy: p})
		}
	}
	return out
}

// DetectProxy returns the first worker proxy that applies, for callers that
// only need to know whether the project has one at all.
func (fw *Framework) DetectProxy(dir string) (*WorkerProxy, string) {
	found := fw.DetectProxies(dir)
	if len(found) == 0 {
		return nil, ""
	}
	return found[0].Proxy, found[0].Worker
}

// MatchesRule returns true if the given rule matches the project directory. It
// is the check gate: a worker, command, setup step or doctor check asking
// whether what it runs is there, so a composer rule counts a package composer
// installed as well as one the project declares.
func MatchesRule(dir string, rule FrameworkRule) bool {
	return MatchesInstanceRule(dir, nil, rule)
}

// MatchesInstanceRule is MatchesRule for one instance of the site at dir, whose
// values a when_env condition reads before the checkout's .env.
func MatchesInstanceRule(dir string, values map[string]string, rule FrameworkRule) bool {
	return matchesRule(dir, values, rule, ComposerHasInstalled)
}

// MatchesDetectRule asks what the project is, not what is installed under it: a
// composer rule reads the manifest alone, since a library testing on Laravel is
// no Laravel site, and a package rule is no answer where composer.json is.
func MatchesDetectRule(dir string, rule FrameworkRule) bool {
	if rule.Package != nil && composerSections(dir) != nil {
		rule.Package = nil
	}
	return matchesRule(dir, nil, rule, ComposerHasPackage)
}

func matchesRule(dir string, values map[string]string, rule FrameworkRule, hasPackage func(string, string, ...string) bool) bool {
	if rule.WhenEnv != "" && !EnvHolds(dir, values, rule.WhenEnv) {
		return false
	}
	if rule.File != "" {
		if _, err := os.Stat(filepath.Join(dir, rule.File)); err == nil {
			return true
		}
	}
	if rule.MissingFile != "" {
		// Only a file that is genuinely not there counts as absent: an unreadable
		// path says nothing about whether the project was bootstrapped, and a step
		// gated this way is better left hidden than offered on a live project.
		if _, err := os.Stat(filepath.Join(dir, rule.MissingFile)); os.IsNotExist(err) {
			return true
		}
	}
	if rule.Composer != "" {
		if hasPackage(dir, rule.Composer, rule.ComposerSections...) {
			return true
		}
	}
	return rule.Package != nil && rule.Package.matches(dir)
}

// EnvHolds reports whether a "KEY=value" condition holds: in values when they
// set the key, else in the site's .env, dropping an inline " # comment" the way
// dotenv does.
func EnvHolds(dir string, values map[string]string, cond string) bool {
	key, want, ok := strings.Cut(cond, "=")
	if !ok {
		return false
	}
	if got, set := values[key]; set {
		return got == want
	}
	got := envfile.ReadKey(filepath.Join(dir, ".env"), key)
	for i := 1; i < len(got); i++ {
		if got[i] == '#' && (got[i-1] == ' ' || got[i-1] == '\t') {
			got = strings.Trim(strings.TrimSpace(got[:i]), `"'`)
			break
		}
	}
	return got == want
}

func matchesFramework(dir string, fw *Framework) bool {
	if len(fw.Detect) == 0 {
		return false
	}
	for _, rule := range fw.Detect {
		if MatchesDetectRule(dir, rule) {
			return true
		}
	}
	return false
}

// DetectMajorVersion detects the major version of a framework from the project directory.
// It tries composer.json constraints first, then falls back to version_file regex matching.
// frameworkDetectRules resolves the detect rules for a framework offline,
// preferring an installed store definition, then the cached store index (which
// covers every framework in the catalogue, not just the built-ins), then the
// built-in adapter as the no-network fallback.
func frameworkDetectRules(frameworkName string) []FrameworkRule {
	matches, _ := filepath.Glob(filepath.Join(StoreFrameworksDir(), frameworkName+"@*.yaml"))
	matches = append(matches, filepath.Join(StoreFrameworksDir(), frameworkName+".yaml"))
	// Every major contributes its rules. DetectMajorVersion walks them looking
	// for the package the project actually locked, and two majors can name
	// different packages (codeigniter/framework vs codeigniter4/framework), so
	// one file's rules alone can never tell them apart.
	var rules []FrameworkRule
	seen := map[string]bool{}
	for _, path := range matches {
		fw := loadFrameworkYAML(path)
		if fw == nil {
			continue
		}
		for _, rule := range fw.Detect {
			key := strings.Join([]string{
				rule.File, rule.MissingFile, rule.Composer, fmt.Sprintf("%v", rule.Package),
				strings.Join(rule.ComposerSections, ","),
				rule.VersionKey, rule.VersionFile, rule.VersionPattern,
			}, "\x00")
			if seen[key] {
				continue
			}
			seen[key] = true
			rules = append(rules, rule)
		}
	}
	if len(rules) > 0 {
		return rules
	}
	if e := cachedStoreEntryByName(frameworkName); e != nil && len(e.Detect) > 0 {
		return e.Detect
	}
	if b := builtinFramework(frameworkName); b != nil {
		return b.Detect
	}
	return nil
}

func DetectMajorVersion(projectDir, frameworkName string) string {
	if projectDir == "" {
		return ""
	}

	rules := frameworkDetectRules(frameworkName)
	if len(rules) == 0 {
		return ""
	}

	// What composer resolved comes first: a constraint is only a claim about
	// what would be installed, and one spanning two majors ("^11.0 || ^12.0")
	// reads as the older of them however new the project actually is.
	for _, rule := range rules {
		if rule.Composer == "" {
			continue
		}
		if v := lockedMajor(projectDir, rule.Composer); v != "" {
			return v
		}
	}

	// Then the manifest, which is all a project with no lock has.
	if v := detectVersionFromComposer(projectDir, rules); v != "" {
		return v
	}

	// Fall back to version_file regex detection.
	for _, rule := range rules {
		if rule.VersionFile != "" && rule.VersionPattern != "" {
			if v := detectVersionFromFile(projectDir, rule.VersionFile, rule.VersionPattern); v != "" {
				return v
			}
		}
	}

	return ""
}

// composerParseCache memoises the parsed top-level sections of a project's
// composer.json, keyed by path and invalidated by mtime+size. DetectMajorVersion
// runs on the daemon's hot snapshot path (once per site per tick, and now once
// per site inside workerheal.Detect), where re-reading and re-unmarshalling
// composer.json every call showed up as avoidable work. The cached map is only
// read by callers, so sharing it is safe.
type composerParseEntry struct {
	raw   map[string]json.RawMessage
	mtime time.Time
	size  int64
}

var (
	composerParseCacheMu sync.Mutex
	composerParseCache   = map[string]composerParseEntry{}
)

// parseComposerJSON returns the top-level sections of a project's composer.json,
// mtime-cached. ok is false when the file is missing or unparseable.
func parseComposerJSON(projectDir string) (raw map[string]json.RawMessage, ok bool) {
	path := filepath.Join(projectDir, "composer.json")
	info, statErr := os.Stat(path)
	if statErr != nil {
		return nil, false
	}

	composerParseCacheMu.Lock()
	if e, hit := composerParseCache[path]; hit && e.mtime.Equal(info.ModTime()) && e.size == info.Size() {
		composerParseCacheMu.Unlock()
		return e.raw, e.raw != nil
	}
	composerParseCacheMu.Unlock()

	var parsed map[string]json.RawMessage
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &parsed) // nil on failure -> cached as a miss
	}

	composerParseCacheMu.Lock()
	composerParseCache[path] = composerParseEntry{raw: parsed, mtime: info.ModTime(), size: info.Size()}
	composerParseCacheMu.Unlock()

	return parsed, parsed != nil
}

func detectVersionFromComposer(projectDir string, rules []FrameworkRule) string {
	raw, ok := parseComposerJSON(projectDir)
	if !ok {
		return ""
	}

	for _, rule := range rules {
		if rule.Composer == "" {
			continue
		}
		sections := append([]string{"require", "require-dev"}, rule.ComposerSections...)
		for _, section := range sections {
			chunk, ok := raw[section]
			if !ok {
				continue
			}
			var m map[string]string
			if json.Unmarshal(chunk, &m) != nil {
				continue
			}
			constraint, found := m[rule.Composer]
			if !found {
				continue
			}
			if v := extractMajorFromConstraint(constraint); v != "" {
				return v
			}
			if rule.VersionKey != "" {
				if v := resolveJSONPath(raw, rule.VersionKey); v != "" {
					return extractMajorFromConstraint(v)
				}
			}
		}
	}
	return ""
}

func detectVersionFromFile(projectDir, relPath, pattern string) string {
	data, err := os.ReadFile(filepath.Join(projectDir, relPath))
	if err != nil {
		return ""
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ""
	}
	m := re.FindSubmatch(data)
	if len(m) < 2 {
		return ""
	}
	return extractMajorFromConstraint(string(m[1]))
}

// resolveJSONPath walks a dot-separated path through nested JSON objects.
// e.g. "extra.symfony.require" returns the string value at that path.
func resolveJSONPath(raw map[string]json.RawMessage, path string) string {
	parts := strings.Split(path, ".")
	current := raw
	for i, part := range parts {
		chunk, ok := current[part]
		if !ok {
			return ""
		}
		if i == len(parts)-1 {
			var s string
			if json.Unmarshal(chunk, &s) == nil {
				return s
			}
			return ""
		}
		var next map[string]json.RawMessage
		if json.Unmarshal(chunk, &next) != nil {
			return ""
		}
		current = next
	}
	return ""
}

// extractMajorFromConstraint extracts the major version from a composer constraint.
func extractMajorFromConstraint(constraint string) string {
	for i := 0; i < len(constraint); i++ {
		b := constraint[i]
		if b >= '0' && b <= '9' {
			j := i
			for j < len(constraint) && constraint[j] >= '0' && constraint[j] <= '9' {
				j++
			}
			return constraint[i:j]
		}
	}
	return ""
}

// composerCacheEntry is one parsed composer.json: every top-level section that
// decodes as a package map, keyed by section name then package name, together
// with the file identity the parse was made from.
type composerCacheEntry struct {
	modTime  time.Time
	size     int64
	sections map[string]map[string]bool
}

var (
	composerCacheMu sync.Mutex
	composerCache   = map[string]composerCacheEntry{}

	// composerReadFile is swappable so a test can count reads.
	composerReadFile = os.ReadFile
)

// composerSections returns the package sections of dir's composer.json, reusing
// the previous parse while the file's mtime and size are both unchanged.
//
// Worker detection asks ComposerHasPackage once per rule per site, and the
// dashboard re-runs that on every snapshot rebuild, so an uncached read meant
// re-reading and re-decoding the same file dozens of times per refresh. A stat
// is a fraction of that, and an edit still lands: the site-file watcher already
// treats composer.json as a change trigger.
func composerSections(dir string) map[string]map[string]bool {
	path := filepath.Join(dir, "composer.json")
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}

	composerCacheMu.Lock()
	defer composerCacheMu.Unlock()
	if e, ok := composerCache[path]; ok && e.modTime.Equal(st.ModTime()) && e.size == st.Size() {
		return e.sections
	}

	data, err := composerReadFile(path)
	if err != nil {
		return nil
	}
	// Parse into a generic map so we can look up arbitrary top-level keys.
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	sections := make(map[string]map[string]bool, len(raw))
	for name, chunk := range raw {
		var m map[string]string
		if json.Unmarshal(chunk, &m) != nil {
			continue // not a package map (autoload, scripts, ...)
		}
		pkgs := make(map[string]bool, len(m))
		for p := range m {
			pkgs[p] = true
		}
		sections[name] = pkgs
	}
	composerCache[path] = composerCacheEntry{modTime: st.ModTime(), size: st.Size(), sections: sections}
	return sections
}

// ComposerHasPackage reports whether the composer.json in dir lists pkg
// in require, require-dev, or any of the extra sections specified.
func ComposerHasPackage(dir, pkg string, extraSections ...string) bool {
	sections := composerSections(dir)
	if sections == nil {
		return false
	}
	if sections["require"][pkg] || sections["require-dev"][pkg] {
		return true
	}
	for _, name := range extraSections {
		if sections[name][pkg] {
			return true
		}
	}
	return false
}
