package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/platform"
)

// DumpsTCPPort is the loopback port the dump receiver binds on darwin
// (where a unix socket on the macOS host can't be reached from FPM
// inside the podman-machine VM). Linux uses a unix socket instead so
// this is unused there. Picked to avoid Symfony var-dump-server's
// default :9912 — see internal/dumps.DefaultAddr.
const DumpsTCPPort = "9913"

func xdgConfigHome() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

func xdgDataHome() string {
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

func xdgStateHome() string {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state")
}

// ConfigDir returns ~/.config/lerd/ (or $XDG_CONFIG_HOME/lerd/).
func ConfigDir() string {
	return filepath.Join(xdgConfigHome(), "lerd")
}

// DataDir returns ~/.local/share/lerd/ (or $XDG_DATA_HOME/lerd/).
func DataDir() string {
	return filepath.Join(xdgDataHome(), "lerd")
}

// CacheDir returns ~/.cache/lerd/ (or $XDG_CACHE_HOME/lerd/). Nothing in here
// is state a user would miss, which is why it is written without ceremony and
// why the uninstall takes it along with the rest.
func CacheDir() string {
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return filepath.Join(v, "lerd")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "lerd")
}

// CARootDir resolves the root CA's directory the way mkcert does, the CAROOT
// variable or else the platform data directory, so a CA either generated is
// the one the other finds.
func CARootDir() (string, error) {
	if dir := os.Getenv("CAROOT"); dir != "" {
		return dir, nil
	}
	return defaultCARootDir()
}

// BinDir returns the lerd bin directory.
func BinDir() string {
	return filepath.Join(DataDir(), "bin")
}

// PathWithBinDir returns the inherited PATH with lerd's shim dir in front, for
// child processes that run a shell command string. Framework commands all start
// with `php`, which only resolves through that dir, and it is absent from the
// user's own PATH both under `lerd path:disable` and under launchd on macOS.
// An empty inherited PATH yields the dir alone: a trailing separator would make
// the shell search the working directory.
func PathWithBinDir() string {
	parts := []string{BinDir()}
	// A doctor fix or a custom command may call `lerd` itself, and the daemons
	// that run those are started by launchd, whose PATH is the system default
	// and carries neither ~/.local/bin nor the shim dir.
	if exe, err := os.Executable(); err == nil {
		if dir := filepath.Dir(exe); dir != "" && dir != BinDir() {
			parts = append(parts, dir)
		}
	}
	if existing := os.Getenv("PATH"); existing != "" {
		parts = append(parts, existing)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// NodeGlobalDir is the npm prefix lerd points its node shim at, so
// `npm install -g foo` lands in a stable per-user path instead of a
// version-specific fnm directory that nothing has on PATH.
func NodeGlobalDir() string {
	return filepath.Join(DataDir(), "node-global")
}

// NginxDir returns the nginx data directory.
func NginxDir() string {
	return filepath.Join(DataDir(), "nginx")
}

// NginxConfD returns the nginx conf.d directory.
func NginxConfD() string {
	return filepath.Join(NginxDir(), "conf.d")
}

// NginxCustomD holds user-authored nginx snippets included at the end of
// each per-site server block. Lerd never writes here, so edits survive
// vhost regeneration and `lerd update`.
func NginxCustomD() string {
	return filepath.Join(NginxDir(), "custom.d")
}

// NginxCustomDBkp holds timestamped backups of per-site custom.d overrides
// produced by the web UI editor. It deliberately sits next to (not inside)
// custom.d/ because the generated vhost templates include
// /etc/nginx/custom.d/{domain}.conf*; a backup file in custom.d/ would be
// auto-loaded by nginx and produce duplicate directives.
func NginxCustomDBkp() string {
	return filepath.Join(NginxDir(), "custom.d.bkp")
}

// NginxHttpD holds user-authored nginx snippets included at the http{} level
// (e.g. global gzip, proxy buffers, client_max_body_size). Lerd never writes
// here, so edits survive nginx.conf regeneration and `lerd update`.
func NginxHttpD() string {
	return filepath.Join(NginxDir(), "http.d")
}

// NginxHttpUserConf is the single global http-level tuning override file. The
// zz- prefix sorts it after any other http.d snippets so user values win.
func NginxHttpUserConf() string {
	return filepath.Join(NginxHttpD(), "zz-lerd-user.conf")
}

// NginxHttpDBkp holds timestamped backups of the global http-level override
// produced by the web UI editor. It sits next to (not inside) http.d/ because
// nginx.conf includes /etc/nginx/http.d/*.conf; a backup inside http.d/ would
// be loaded too and produce duplicate http{} directives.
func NginxHttpDBkp() string {
	return filepath.Join(NginxDir(), "http.d.bkp")
}

// CertsDir returns the certs directory.
func CertsDir() string {
	return filepath.Join(DataDir(), "certs")
}

// DataSubDir returns a named subdirectory under data.
func DataSubDir(name string) string {
	return filepath.Join(DataDir(), "data", name)
}

// BackupsDir returns the directory where migration dumps are stored so users
// can recover manually if an automated migration fails.
func BackupsDir() string {
	return filepath.Join(DataDir(), "backups")
}

// SnapshotsDir returns the directory where db:snapshot point-in-time database
// copies are stored, organised per service and database scope.
func SnapshotsDir() string {
	return filepath.Join(DataDir(), "snapshots")
}

// DnsmasqDir returns the dnsmasq config directory.
func DnsmasqDir() string {
	return filepath.Join(DataDir(), "dnsmasq")
}

// SitesFile returns the path to sites.yaml.
func SitesFile() string {
	return filepath.Join(DataDir(), "sites.yaml")
}

// SitesBackupDir holds the rolling copies of sites.yaml taken before each
// change, so a registry that loses its sites can be put back.
func SitesBackupDir() string {
	return filepath.Join(DataDir(), "sites.bkp")
}

// GlobalConfigFile returns the path to config.yaml.
func GlobalConfigFile() string {
	return filepath.Join(ConfigDir(), "config.yaml")
}

// QuadletDir returns the Podman quadlet directory.
func QuadletDir() string {
	return filepath.Join(xdgConfigHome(), "containers", "systemd")
}

// SystemdUserDir returns the systemd user unit directory.
func SystemdUserDir() string {
	return filepath.Join(xdgConfigHome(), "systemd", "user")
}

// PHPImageHashFile returns the path to the stored PHP-FPM Containerfile hash.
// InstalledVersionFile records the lerd version whose `lerd install` last ran,
// so a binary replaced by a package manager can be told from one this install
// has already been set up for.
func InstalledVersionFile() string {
	return filepath.Join(DataDir(), "installed-version")
}

func PHPImageHashFile() string {
	return filepath.Join(DataDir(), "php-image-hash")
}

// PHPConfFile returns the host path for the per-version xdebug ini file.
func PHPConfFile(version string) string {
	return filepath.Join(DataDir(), "php", version, "99-xdebug.ini")
}

// PHPUserIniFile returns the host path for the per-version user php.ini file.
func PHPUserIniFile(version string) string {
	return filepath.Join(DataDir(), "php", version, "98-user.ini")
}

// SharedIniFile returns the host path for the version-agnostic shared php.ini.
// A single copy is bind-mounted into every PHP container below the per-version
// 98-user.ini, so a setting placed here applies to all versions while any
// per-version file still overrides it (conf.d loads alphabetically, last wins).
func SharedIniFile() string {
	return filepath.Join(DataDir(), "php", "shared", "95-shared.ini")
}

// OdbcInstFile returns the host path for the generated unixODBC driver registry.
// One file for every PHP version, bind-mounted read-only at /etc/odbcinst.ini,
// so a driver registered once resolves in every container.
func OdbcInstFile() string {
	return filepath.Join(DataDir(), "php", "shared", "odbcinst.ini")
}

// SharedIniBkpDir holds timestamped backups of the shared ini produced by the
// editor, next to (not inside) the shared dir so no FPM container's conf.d scan
// loads a backup as live config.
func SharedIniBkpDir() string {
	return filepath.Join(DataDir(), "php", "shared", "ini.bkp")
}

// SitePHPUserIniFile is the per-site user php.ini for a runtime site that runs
// its own container (FrankenPHP). Unlike PHPUserIniFile (shared by every site on
// a PHP version), this is scoped to one site so its php.ini is independent.
func SitePHPUserIniFile(siteName string) string {
	return filepath.Join(DataDir(), "php", "sites", siteName, "98-user.ini")
}

// SitePHPUserIniBkpDir holds timestamped backups of a site's per-site user ini,
// next to (not inside) the file so the container's conf.d scan never loads them.
func SitePHPUserIniBkpDir(siteName string) string {
	return filepath.Join(DataDir(), "php", "sites", siteName, "ini.bkp")
}

// PHPUserIniBkpDir holds timestamped backups of the per-version user ini
// produced by the web UI editor. It sits next to (not inside) the version
// directory's ini scan path so the FPM container does not load backup files
// as live config.
func PHPUserIniBkpDir(version string) string {
	return filepath.Join(DataDir(), "php", version, "ini.bkp")
}

// DumpsAssetsDir returns the host directory holding the version-agnostic dump
// bridge assets (PHP file + ini). Both files are bind-mounted read-only into
// every FPM container when `lerd dump on` is active. Single shared copy
// because the bridge is identical across PHP versions.
func DumpsAssetsDir() string {
	return filepath.Join(DataDir(), "php", "dumps")
}

// DumpsBridgeFile is the host path for dump-bridge.php (the auto-prepended
// PHP file).
func DumpsBridgeFile() string {
	return filepath.Join(DumpsAssetsDir(), "dump-bridge.php")
}

// DumpsIniFile is the host path for the conf.d ini that turns the bridge on.
func DumpsIniFile() string {
	return filepath.Join(DumpsAssetsDir(), "97-lerd-dump.ini")
}

// ProvidedEnvContainerDir is where ProvidedEnvDir is mounted in FPM containers.
const ProvidedEnvContainerDir = "/run/lerd/env"

// NativeProvidedEnvDir holds the instances' values files under the native PHP
// runtime, readable by the user alone. It is on disk, so it never holds
// env_provider output, which stays refused there.
func NativeProvidedEnvDir() string {
	return filepath.Join(RunDir(), "env")
}

// ProvidedEnvFile is the provided-env file for a site, named after the site
// because that is the LERD_SITE value nginx and the exec paths hand PHP, or for
// an instance under its ProvidedEnvKey.
func ProvidedEnvFile(key string) string {
	dir := ProvidedEnvDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, key+".env")
}

// ProvidedEnvKey names an instance's provided env file, and with a worktree's
// branch slug, the file of the instance in that worktree. lerd refuses an
// instance whose key another site's name could reach, so no two keys collide.
func ProvidedEnvKey(site, instance, branch string) string {
	if branch != "" {
		return site + "@" + instance + "@" + branch
	}
	return site + "@" + instance
}

// DevtoolsCollectorFile is the host path for the framework-neutral collector
// (agnostic mail and other shared-library capture), loaded lazily by the
// lerd_devtools extension. Lives in the dumps assets dir (mounted at
// /usr/local/etc/lerd), where the extension expects it.
func DevtoolsCollectorFile() string {
	return filepath.Join(DumpsAssetsDir(), "devtools-collector.php")
}

// DevtoolsSeamsFile is the host path for the store-declared capture seams the
// extension reads at startup, one line per observed method. Lives beside the
// collector in the dumps assets dir, mounted at /usr/local/etc/lerd.
func DevtoolsSeamsFile() string {
	return filepath.Join(DumpsAssetsDir(), "devtools-seams.conf")
}

// LaravelAdapterFile is the host path for the Laravel devtools adapter, loaded
// by the lerd_devtools extension at Application::boot. It lives in the dumps
// assets dir because that directory is bind-mounted into FPM at
// /usr/local/etc/lerd, where the extension expects it.
func LaravelAdapterFile() string {
	return filepath.Join(DumpsAssetsDir(), "laravel-adapter.php")
}

// DumpsSocketPath is the Unix socket lerd-ui binds for dump payloads. Kept
// in RunDir so it sits alongside the UI socket and so the existing %h:%h
// volume in every FPM container surfaces it at the same path inside.
func DumpsSocketPath() string {
	return filepath.Join(RunDir(), "lerd-dumps.sock")
}

// DumpsBufferFile is where lerd-ui before 1.37 saved its debug buffer on
// shutdown; a newer one imports it once into DebugEventsDB and deletes it.
func DumpsBufferFile() string {
	return filepath.Join(DataDir(), "dumps-buffer.json")
}

// DebugEventsDB holds the debug buffer, on disk so lerd-ui keeps no events in
// memory and a restart keeps what Inspect can open.
func DebugEventsDB() string {
	return filepath.Join(DataDir(), "debug-events.db")
}

// DumpsEnabledFlagFile is the sentinel the debug bridge checks on every
// request. Present file = bridge captures dump()/dd() calls; absent file
// = bridge is a fast no-op. Toggling is a single touch/rm on this file
// so the FPM container never restarts.
func DumpsEnabledFlagFile() string {
	return filepath.Join(DumpsAssetsDir(), "enabled.flag")
}

// SpxAssetsDir returns the host directory holding the SPX profiler conf.d ini
// and the generated http key. The ini is bind-mounted read-only into every
// FPM container.
func SpxAssetsDir() string {
	return filepath.Join(DataDir(), "php", "spx")
}

// SpxIniFile is the host path for the SPX conf.d ini.
func SpxIniFile() string {
	return filepath.Join(SpxAssetsDir(), "zz-lerd-spx.ini")
}

// SpxKeyFile holds the generated SPX http key.
func SpxKeyFile() string {
	return filepath.Join(SpxAssetsDir(), "key")
}

// SpxDataDir is the host directory SPX writes profile reports into. Mounted
// read-write into every FPM container at /var/spx.
func SpxDataDir() string {
	return filepath.Join(DataDir(), "spx")
}

// SpxWebUIDir is where the SPX profiler's web UI lives on the host. SPX ships
// it as files rather than inside the extension, and the image path it is built
// with does not exist on a machine running PHP natively, so the copy lerd
// installs beside its other assets is pointed at from the ini instead.
func SpxWebUIDir() string {
	return filepath.Join(DataDir(), "php-spx", "assets", "web-ui")
}

// DumpsListenNetwork reports the net.Listen network lerd-ui should bind
// for the dump receiver. On macOS we fall back to TCP because unix
// sockets don't traverse the podman-machine virtio-fs boundary as
// functional sockets (same constraint that drives EnsureLerdVhost's
// host.containers.internal:7073 fallback). On Linux the unix socket is
// reachable inside FPM via the %h:%h bind mount.
func DumpsListenNetwork() string {
	if platform.Current.UsesMachineVM {
		return "tcp"
	}
	return "unix"
}

// DumpsListenAddr is the address paired with DumpsListenNetwork.
func DumpsListenAddr() string {
	if platform.Current.UsesMachineVM {
		return "127.0.0.1:" + DumpsTCPPort
	}
	return DumpsSocketPath()
}

// DumpsBridgeTarget is the stream_socket_client target the PHP bridge
// reads from the conf.d ini. On macOS gvproxy forwards
// host.containers.internal:<port> from inside the podman-machine VM to
// the lerd-ui process on the host; on Linux the FPM container hits the
// host unix socket directly via the %h:%h bind mount.
func DumpsBridgeTarget() string {
	if platform.Current.UsesMachineVM {
		return "tcp://host.containers.internal:" + DumpsTCPPort
	}
	return "unix://" + DumpsSocketPath()
}

// DevtoolsAssetsDir holds the devtools collector conf.d ini. Bind-mounted
// read-only into every FPM container; version-agnostic like the debug bridge.
func DevtoolsAssetsDir() string {
	return filepath.Join(DataDir(), "php", "devtools")
}

// DevtoolsIniFile is the host path for the conf.d ini that configures the
// lerd_devtools extension (socket target + enabled kinds + sentinel path).
func DevtoolsIniFile() string {
	return filepath.Join(DevtoolsAssetsDir(), "96-lerd-devtools.ini")
}

// MailIniFile is the host path for the conf.d ini that points PHP's mail() at
// the mail catcher lerd runs. The FPM image's sendmail is BusyBox's, which
// connects to 127.0.0.1:25 by default and finds nothing listening inside the
// container, so every framework sending through mail() fails until this names
// the catcher.
func MailIniFile() string {
	return filepath.Join(DataDir(), "php", "mail", "94-lerd-mail.ini")
}

// FPMPoolFile is the host path for the pool override that switches the FPM
// containers to pm = ondemand (lerd php:ondemand). Written only while it is on.
func FPMPoolFile() string {
	return filepath.Join(DataDir(), "php", "pool", "zzz-lerd-ondemand.conf")
}

// DevtoolsWorkersFlagFile is the sentinel that opts worker (queue/scheduler)
// queries into capture. Absent (default) = workers skipped. Lives beside the
// devtools enable flag under the /usr/local/etc/lerd mount; toggling it never
// restarts FPM.
func DevtoolsWorkersFlagFile() string {
	return filepath.Join(DumpsAssetsDir(), "devtools-workers.flag")
}

// DevtoolsBridgeTarget is the socket the extension ships events to — the same
// receiver lerd-ui binds for dumps, so captured queries land in the shared
// ring and fan out through the same SSE stream.
func DevtoolsBridgeTarget() string {
	return DumpsBridgeTarget()
}

// CustomServicesDir returns the directory for custom service YAML files.
func CustomServicesDir() string {
	return filepath.Join(ConfigDir(), "services")
}

// ServiceFilesDir returns the directory holding rendered FileMount content
// for the named custom service. Each file is bind-mounted into the container
// at its declared target path.
func ServiceFilesDir(name string) string {
	return filepath.Join(ServiceFilesRoot(), name)
}

// ServiceFilesRoot returns the parent of every service's rendered FileMount
// directory, so a sweep can tell which of them no service claims any more.
func ServiceFilesRoot() string {
	return filepath.Join(DataDir(), "service-files")
}

// ServiceTuningFile returns the host path for a service's user-editable runtime
// tuning override. Lerd seeds it once with a commented template and never
// overwrites it afterwards, so edits survive `lerd service reinstall` and
// `lerd update` — the same never-clobber contract as NginxCustomD and the
// per-version PHP 98-user.ini.
func ServiceTuningFile(name string) string {
	return filepath.Join(DataDir(), "service-tuning", name+".conf")
}

// ServiceTuningAuxFile returns the host path for a service's lerd-managed
// tuning helper file — a static config that the family's tuning Command depends
// on (e.g. the postgres `config_file` wrapper that `include_dir`s the user
// override directory, because `-c include_dir` is rejected at runtime). Unlike
// ServiceTuningFile this is regenerated on every start, never user-edited, and
// lives alongside the override with a distinct `.aux.conf` suffix so it is never
// mistaken for it.
func ServiceTuningAuxFile(name string) string {
	return filepath.Join(DataDir(), "service-tuning", name+".aux.conf")
}

// ServiceTuningBkpDir holds timestamped backups of per-service tuning
// overrides produced when the user ticks "back up the current file first"
// before saving in the web UI editor. It lives next to (not inside) the
// service-tuning/ directory so it cannot be picked up by any future
// include glob and never gets bind-mounted into the service container,
// keeping backups invisible to the running service even if it tries to
// scan its config dir.
func ServiceTuningBkpDir() string {
	return filepath.Join(DataDir(), "service-tuning.bkp")
}

// FrameworksDir returns the directory for user-defined framework YAML files.
func FrameworksDir() string {
	return filepath.Join(ConfigDir(), "frameworks")
}

// StoreFrameworksDir returns the directory for store-installed framework YAML files.
func StoreFrameworksDir() string {
	return filepath.Join(DataDir(), "frameworks")
}

// StorePackagesDir returns the directory for store-installed package
// definitions, the layer that attaches workers, commands, setup steps and
// doctor checks to a composer package instead of to one framework major. It is
// a sibling of the framework store rather than a directory inside it, the way
// the store itself publishes the two, since a package is not a version of a
// framework. One file per package, named for the package.
func StorePackagesDir() string {
	return filepath.Join(DataDir(), "packages")
}

// StoreIndexFile returns the path to the locally cached framework store index.
// The store package refreshes it in the background; offline detection and
// listing read it so a fresh machine can resolve any framework without a
// definition already on disk.
func StoreIndexFile() string {
	return filepath.Join(StoreFrameworksDir(), "index.json")
}

// StorePresetsDir returns the directory for store-installed service-preset YAML
// files, fetched from the external service store. It sits under the preset-source
// seam as a layer above the embedded bundle: a valid preset here is served in
// place of (or in addition to) the built-in of the same name, while the embed
// bundle stays as the permanent offline fallback. Distinct from ConfigDir()/services
// (user-defined custom services) so store presets and user services never mix.
func StorePresetsDir() string {
	return filepath.Join(DataDir(), "service-presets")
}

// UpdateCheckFile returns the path to the cached update-check state file.
func UpdateCheckFile() string {
	return filepath.Join(DataDir(), "update-check.json")
}

// BackupBinaryFile returns the path to the backup lerd binary used for rollback.
func BackupBinaryFile() string {
	return filepath.Join(DataDir(), "lerd.bak")
}

// BackupCompanionFile returns the rollback backup of a binary shipped beside
// lerd, such as lerd-tray.
func BackupCompanionFile(name string) string {
	return filepath.Join(DataDir(), name+".bak")
}

// BackupVersionFile returns the path to the file storing the pre-update version string.
func BackupVersionFile() string {
	return filepath.Join(DataDir(), "rollback-version")
}

// PausedDir returns the directory where paused-site landing page HTML files are stored.
func PausedDir() string {
	return filepath.Join(DataDir(), "paused")
}

// ErrorPagesDir returns the directory where nginx error page HTML files are stored.
func ErrorPagesDir() string {
	return filepath.Join(DataDir(), "error-pages")
}

// RunDir returns the directory for runtime sockets shared between lerd-ui
// (host process) and lerd-nginx (container). Bind-mounted into lerd-nginx so
// the lerd.localhost vhost can reach lerd-ui without depending on container
// → host TCP routing (host.containers.internal / 169.254.1.2), which is
// unreliable across podman/netavark/pasta versions and host network changes.
func RunDir() string {
	return filepath.Join(DataDir(), "run")
}

// UISocketPath returns the path to the lerd-ui unix domain socket.
func UISocketPath() string {
	return filepath.Join(RunDir(), "lerd-ui.sock")
}

// UIClientNetwork / UIClientAddr give the transport a CLI process uses to reach
// the running lerd-ui daemon. On macOS the unix socket is never created (the
// server binds it Linux-only, see internal/ui/server.go), so the CLI dials the
// same TCP loopback the dashboard uses; on Linux it stays on the unix socket.
// Mirrors the DumpsListenNetwork/Addr split. The port matches lerd-ui's fixed
// listen port (internal/ui/server.go listenAddr).
func UIClientNetwork() string {
	if platform.Current.UsesMachineVM {
		return "tcp"
	}
	return "unix"
}

// UIClientAddr is the address paired with UIClientNetwork.
func UIClientAddr() string {
	if platform.Current.UsesMachineVM {
		return "127.0.0.1:7073"
	}
	return UISocketPath()
}

// IdleActivityFile is where the lerd-watcher persists per-site last-active times
// so a restart restores the idle countdowns instead of re-seeding to now; lerd-ui
// and the CLI read it to render each site's idle state. Lives in RunDir.
func IdleActivityFile() string {
	return filepath.Join(RunDir(), "idle-activity.json")
}

// RequestStatsFile is where the watcher persists its rolling per-site request
// timing snapshot for lerd-ui to read, since the two run as separate processes
// and only the watcher binds the nginx access feed. Ephemeral, lives in RunDir.
func RequestStatsFile() string {
	return filepath.Join(RunDir(), "request-stats.json")
}

// NotificationsDB keeps the dashboard bell's list, so what lerd raised while no
// dashboard was open is still there when one opens.
func NotificationsDB() string {
	return filepath.Join(DataDir(), "notifications.db")
}

// StatsHistoryDB keeps a week of the Resources card's readings, which lerd-ui
// samples whether or not a dashboard is open.
func StatsHistoryDB() string {
	return filepath.Join(DataDir(), "stats-history.db")
}

// RequestStatsDB is the durable SQLite store of individual requests the watcher
// writes and lerd-ui reads to build the request-timing analytics view over any
// window. Unlike the ephemeral snapshot it lives in DataDir so history survives
// a reboot.
func RequestStatsDB() string {
	return filepath.Join(DataDir(), "request-stats.db")
}

// AccessSocketPath is the unix datagram socket the lerd-watcher binds to receive
// the nginx access feed (one "$host" line per request) that drives idle-suspend's
// per-site last-active tracking. It lives in RunDir, which is bind-mounted into
// the lerd-nginx container at the same path, so nginx's syslog access_log can
// reach it without container→host TCP routing.
func AccessSocketPath() string {
	return filepath.Join(RunDir(), "lerd-access.sock")
}

// AccessFeedUDPPort is the UDP port the watcher binds on darwin for the nginx
// access feed: nginx runs in the podman-machine VM where the host unix socket
// isn't reachable, so the feed travels over gvproxy UDP (like DumpsTCPPort).
const AccessFeedUDPPort = "9914"

// AccessFeedListenAddr is the host address the watcher binds for the darwin UDP
// access feed. Loopback matches the gvproxy host.containers.internal forward.
func AccessFeedListenAddr() string {
	return "127.0.0.1:" + AccessFeedUDPPort
}

// AccessLogTarget is the nginx syslog `server=` for the access feed: the
// bind-mounted unix socket on Linux, or host.containers.internal over gvproxy
// UDP on macOS where nginx lives in the VM and the host socket isn't reachable.
func AccessLogTarget() string {
	if platform.Current.UsesMachineVM {
		return "host.containers.internal:" + AccessFeedUDPPort
	}
	return "unix:" + AccessSocketPath()
}

// ControlSocketPath is the unix datagram socket the lerd-watcher binds for
// idle-suspend control messages: "enable"/"disable" from the CLI and dashboard
// toggle, and "activity <site>" from the CLI shims and MCP.
func ControlSocketPath() string {
	return filepath.Join(RunDir(), "lerd-idle-control.sock")
}

// ServiceWakeSocketPath is the unix socket the lerd-watcher answers on when a
// lerd process asks it to bring a service up, so each is started once.
func ServiceWakeSocketPath() string {
	return filepath.Join(RunDir(), "lerd-service-wake.sock")
}

// stoppedMarkerPath is the sentinel `lerd stop` writes and `lerd start` clears.
// It lets long-running loops (the worker health watcher, heal notifications)
// tell an intentional shutdown from worker drift.
func stoppedMarkerPath() string {
	return filepath.Join(RunDir(), "stopped")
}

// MarkStopped records that lerd was intentionally stopped, so background
// watchers suppress worker heal/notification noise until the next start.
func MarkStopped() error {
	if err := os.MkdirAll(RunDir(), 0755); err != nil {
		return err
	}
	guardRealWrite(stoppedMarkerPath())
	return os.WriteFile(stoppedMarkerPath(), []byte("stopped\n"), 0644)
}

// ClearStopped clears the intentional-stop marker (lerd is starting or running).
func ClearStopped() error {
	if err := os.Remove(stoppedMarkerPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// IsStopped reports whether lerd was intentionally stopped via `lerd stop`.
func IsStopped() bool {
	_, err := os.Stat(stoppedMarkerPath())
	return err == nil
}

// watcherManagedStopMarkerPath is the sentinel lerd writes just before it stops
// the watcher itself. The watcher is signalled the same way by a logout and by
// `lerd install`, `lerd update`, or `lerd quit` restarting it, and SIGTERM
// carries nothing to tell those apart; this marker does.
func watcherManagedStopMarkerPath() string {
	return filepath.Join(RunDir(), "watcher-managed-stop")
}

// watcherManagedStopTTL bounds how long a marker stays believable. A managed
// stop signals within milliseconds of the write, so anything older is a marker
// whose watcher died before reading it, and a real logout must not inherit it.
const watcherManagedStopTTL = 60 * time.Second

// MarkWatcherManagedStop records that lerd is about to stop the watcher itself,
// so the watcher exits without running the shutdown teardown.
func MarkWatcherManagedStop() error {
	if err := os.MkdirAll(RunDir(), 0755); err != nil {
		return err
	}
	guardRealWrite(watcherManagedStopMarkerPath())
	return os.WriteFile(watcherManagedStopMarkerPath(), []byte("managed\n"), 0644)
}

// ConsumeWatcherManagedStop reports whether the stop the watcher just received
// came from lerd rather than from the OS, clearing the marker either way so a
// later logout is never mistaken for another managed stop.
func ConsumeWatcherManagedStop() bool {
	st, err := os.Stat(watcherManagedStopMarkerPath())
	guardRealWrite(watcherManagedStopMarkerPath())
	_ = os.Remove(watcherManagedStopMarkerPath())
	return err == nil && time.Since(st.ModTime()) < watcherManagedStopTTL
}

func supervisorRestartMarkerPath() string {
	return filepath.Join(RunDir(), "supervisor-restart")
}

// MarkSupervisorRestart records that lerd-supervisor is about to be restarted
// rather than stopped, so it leaves its workers running for the next one.
func MarkSupervisorRestart() error {
	if err := os.MkdirAll(RunDir(), 0755); err != nil {
		return err
	}
	guardRealWrite(supervisorRestartMarkerPath())
	return os.WriteFile(supervisorRestartMarkerPath(), []byte("restart\n"), 0644)
}

// ConsumeSupervisorRestart reports whether lerd-supervisor is being restarted
// rather than stopped, clearing the marker either way, with the managed stop's TTL.
func ConsumeSupervisorRestart() bool {
	st, err := os.Stat(supervisorRestartMarkerPath())
	guardRealWrite(supervisorRestartMarkerPath())
	_ = os.Remove(supervisorRestartMarkerPath())
	return err == nil && time.Since(st.ModTime()) < watcherManagedStopTTL
}

// runtimeSwitchMarkerPath is the sentinel lerd writes while it moves the install
// between the container and native PHP runtimes. The switch stops containers,
// rewrites every site's env and starts the other runtime, so for a few seconds
// nginx, the pools and the sites are all legitimately down. Without this the
// status surfaces read that transient as breakage and tell the reader to repair
// something that is already being rebuilt.
func runtimeSwitchMarkerPath() string {
	return filepath.Join(RunDir(), "php-runtime-switch")
}

// runtimeSwitchTTL bounds how long the marker is believed. A switch killed
// part-way would otherwise leave lerd claiming to be switching forever, and a
// real failure after that would never be reported.
const runtimeSwitchTTL = 30 * time.Minute

// MarkRuntimeSwitch records that a runtime switch is under way.
func MarkRuntimeSwitch() error {
	if err := os.MkdirAll(RunDir(), 0755); err != nil {
		return err
	}
	guardRealWrite(runtimeSwitchMarkerPath())
	return os.WriteFile(runtimeSwitchMarkerPath(), []byte("switching\n"), 0644)
}

// ClearRuntimeSwitch drops the marker once the switch has finished, however it
// finished: a failed switch is over too, and the reader needs the real state.
func ClearRuntimeSwitch() {
	guardRealWrite(runtimeSwitchMarkerPath())
	_ = os.Remove(runtimeSwitchMarkerPath())
}

// RuntimeSwitchInProgress reports whether a switch is running right now.
func RuntimeSwitchInProgress() bool {
	st, err := os.Stat(runtimeSwitchMarkerPath())
	return err == nil && time.Since(st.ModTime()) < runtimeSwitchTTL
}

// PprofMarkerPath is the sentinel that unlocks lerd-ui's profiling endpoints.
// Exported so the CLI and docs can name the exact file a user has to create.
func PprofMarkerPath() string {
	return filepath.Join(RunDir(), "pprof.enabled")
}

// PprofEnabled reports whether profiling has been unlocked. Deliberately read
// per request rather than at startup: a daemon that is burning CPU right now
// has to be profilable without a restart, since restarting it discards the
// very state worth capturing.
func PprofEnabled() bool {
	_, err := os.Stat(PprofMarkerPath())
	return err == nil
}

// ContainerHostsFile returns the path to the shared hosts file mounted into PHP containers.
func ContainerHostsFile() string {
	return filepath.Join(DataDir(), "hosts")
}

// BrowserHostsFile returns the path to the hosts file for browser testing
// containers (e.g. Selenium). It maps .test domains to the nginx container's
// IP so that Chromium inside the container can reach lerd sites directly over
// the Podman network instead of going through the host gateway.
func BrowserHostsFile() string {
	return filepath.Join(DataDir(), "browser-hosts")
}

// ThemesDir returns the directory for user-defined dashboard theme YAML files.
func ThemesDir() string {
	return filepath.Join(ConfigDir(), "themes")
}
