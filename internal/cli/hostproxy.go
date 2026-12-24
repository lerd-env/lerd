package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/freeport"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/sitedoctor"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

func init() {
	// The doctor finds a build tool where the dev server would: in the project's
	// toolchain dirs (~/.cargo/bin), which a daemon's PATH leaves out.
	sitedoctor.ToolDirs = func(projectPath string) []string {
		home, _ := os.UserHomeDir()
		dirs, fallback := hostToolDirs(projectPath, home, "/")
		return append(dirs, fallback...)
	}
	// certs.SecureSite/UnsecureSite regenerate worktree vhosts but can't import
	// cli (which owns host-proxy port allocation), so they call back through this
	// hook for host-proxy worktrees. Mirrors SetupHostProxyWorktree's vhost step.
	certs.RegenerateHostProxyWorktreeVhost = func(site config.Site, wtPath, wtDomain string, secured bool) error {
		proxy := parentProxyConfig(site)
		if proxy == nil {
			return nil
		}
		port := WorktreeHostPort(site.Name, proxy.Port, wtPath, hostProxyPortEnvKey(proxy))
		return webserver.ApplyHostProxyWorktree(wtDomain, wtPath, site.PrimaryDomain(), port, proxy.SSL, secured)
	}
}

// RegenerateHostProxyVhostsOnGatewayChange rewrites every host-proxy site's
// nginx vhost so the host-gateway IP baked into proxy_pass (Linux only) tracks a
// network change, then reloads nginx. Wired to the host-gateway watcher from
// main. No-op on macOS, where the upstream is the gvproxy-resolved
// host.containers.internal hostname rather than a literal IP.
func RegenerateHostProxyVhostsOnGatewayChange() {
	if platform.Current.UsesMachineVM {
		return
	}
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	regenerated := false
	for i := range reg.Sites {
		if reg.Sites[i].IsHostProxy() && repointHostProxySite(reg.Sites[i]) {
			regenerated = true
		}
	}
	if regenerated {
		_ = hostProxyNginxReload()
	}
}

// hostProxyNginxReload is the nginx reload the gateway passes use, a seam for tests.
var hostProxyNginxReload = webserver.Reload

// RepointStaleHostProxySites repoints each host-proxy site whose vhost or running
// dev server is on another address than the hosts file, which lerd start and link
// can move without the watcher noticing. Reports whether any site moved.
func RepointStaleHostProxySites() bool {
	gateway := hostGatewayBindIP()
	if platform.Current.UsesMachineVM || gateway == "" {
		return false
	}
	reg, err := config.LoadSites()
	if err != nil {
		return false
	}
	bind := hostProxyBindAddr()
	moved := false
	for _, s := range reg.Sites {
		if !s.IsHostProxy() || s.Paused || s.Ignored {
			continue
		}
		if (vhostOffGateway(s, gateway) || devServerOffGateway(s, bind)) && repointHostProxySite(s) {
			moved = true
		}
	}
	if moved {
		_ = hostProxyNginxReload()
	}
	return moved
}

// proxyPassIP matches the IPv4 address a host-proxy vhost proxies to. Waking
// and paused pages proxy to no host address, so they never match.
var proxyPassIP = regexp.MustCompile(`proxy_pass\s+https?://([0-9.]+):\d+;`)

// vhostOffGateway reports whether the site's vhost proxies to an address other
// than gateway, reading only the file nginx serves.
func vhostOffGateway(s config.Site, gateway string) bool {
	data, err := os.ReadFile(filepath.Join(config.NginxConfD(), s.PrimaryDomain()+".conf"))
	if err != nil {
		return false
	}
	for _, m := range proxyPassIP.FindAllStringSubmatch(string(data), -1) {
		if m[1] != gateway {
			return true
		}
	}
	return false
}

// devServerOffGateway reports whether the site's running dev server is bound to
// another address than bind and may be rebound. The unit file is read first, so
// a server already on bind costs no status call.
func devServerOffGateway(s config.Site, bind string) bool {
	proxy := parentProxyConfig(s)
	if proxy == nil || !hostProxyShouldBind(proxy) {
		return false
	}
	unit := hostProxyWorkerUnit(s.Name)
	data, err := os.ReadFile(filepath.Join(config.SystemdUserDir(), unit+".service"))
	if err != nil {
		return false
	}
	key := regexp.MustCompile(`(?:^|[\s'"])` + regexp.QuoteMeta(hostProxyHostEnvKey(proxy)) + `=([^\s'"]+)`)
	m := key.FindStringSubmatch(string(data))
	if m == nil || m[1] == bind || !isServiceActiveOrRestarting(unit) {
		return false
	}
	return gatewayRebindProxy(s) != nil
}

// repointHostProxySite regenerates a host-proxy site's vhosts, its worktrees'
// included, and rebinds its running dev servers when their command is the one
// approved at link. Reports whether the vhost was regenerated.
func repointHostProxySite(s config.Site) bool {
	if err := siteops.RegenerateSiteVhost(&s, s.PrimaryDomain()); err != nil {
		feedback.Warn("regenerating host-proxy vhost for %s: %v", s.Name, err)
		return false
	}
	proxy := gatewayRebindProxy(s)
	if proxy != nil {
		if w, ok := hostProxyWorker(proxy); ok {
			rebindHostProxyDevServer(proxy, s.Name, s.Path, w)
		}
	}
	if wts, wErr := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain()); wErr == nil {
		for _, wt := range wts {
			_ = certs.RegenerateHostProxyWorktreeVhost(s, wt.Path, wt.Domain, s.Secured)
			if proxy != nil {
				port := WorktreeHostPort(s.Name, proxy.Port, wt.Path, hostProxyPortEnvKey(proxy))
				if w, ok := hostProxyWorkerForPort(proxy, port); ok {
					rebindHostProxyDevServer(proxy, s.Name, wt.Path, w)
				}
			}
		}
	}
	return true
}

// unapprovedRebindWarned remembers the changed command each site was last warned
// about, so a watcher pass every tick says it once rather than every 30 seconds.
var unapprovedRebindWarned sync.Map

// gatewayRebindProxy returns the proxy config a gateway rebind may restart the
// site's dev servers with, or nil when the unattended start gate refuses it.
func gatewayRebindProxy(s config.Site) *config.ProxyConfig {
	proxy := parentProxyConfig(s)
	if proxy == nil {
		return nil
	}
	if err := gateHostProxyAutostart(s, proxy.Command); err != nil {
		if prev, seen := unapprovedRebindWarned.Swap(s.Name, proxy.Command); !seen || prev != proxy.Command {
			feedback.Warn("dev server for %s not rebound: %v", s.Name, err)
		}
		return nil
	}
	return proxy
}

// rebindHostProxyDevServer rewrites a host-proxy dev server's unit with the
// current host-gateway bind address and restarts it so a network change can't
// strand it on a stale IP. It only touches a server that is already running and
// whose bind lerd injects (inject_host:false servers manage their own bind), and
// it restarts only when the rewritten unit actually changed, so an unchanged bind
// never churns a running server. This is a rewrite-and-restart rather than the
// full start path, which would tear down conflicts and emit a spurious "starting".
func rebindHostProxyDevServer(proxy *config.ProxyConfig, siteName, sitePath string, w config.FrameworkWorker) {
	if !hostProxyShouldBind(proxy) {
		return
	}
	unitName, unitSiteName := workerNames(siteName, sitePath, hostProxyWorkerName)
	if !isServiceActiveOrRestarting(unitName) {
		return
	}
	label := w.Label
	if label == "" {
		label = hostProxyWorkerName
	}
	restart := w.Restart
	if restart == "" {
		restart = "always"
	}
	command := resolveWorkerCommand(sitePath, hostProxyWorkerName, w)
	fpmUnit := resolveWorkerFPMUnit(siteName, "")
	changed, err := writeWorkerUnitFile(unitName, label, unitSiteName, sitePath, "", "", command, restart, w.Schedule, fpmUnit, requiredServiceUnit(sitePath, nil, w), w.Host)
	if err != nil {
		feedback.Warn("rebinding dev server for %s: %v", siteName, err)
		return
	}
	if !changed {
		return // bind unchanged — leave the running server alone
	}
	if err := podman.DaemonReloadFn(); err != nil {
		feedback.Warn("daemon-reload for %s: %v", siteName, err)
	}
	if err := restartDevServer(unitName, proxy.Port, hostProxyRebindTimeout); err != nil {
		feedback.Warn("restarting dev server for %s: %v", siteName, err)
	}
}

// hostProxyWorkerName is the stable worker name for a host-proxy site's
// supervised dev server. Aliases the shared config constant so the unit name
// has a single source of truth (see config.HostProxyWorkerUnit).
const hostProxyWorkerName = config.HostProxyWorkerName

// hostProxyPortEnvKey returns the environment variable the port is injected
// as, defaulting to PORT (honoured by NestJS, Next, Nuxt, and most Node
// servers).
func hostProxyPortEnvKey(proxy *config.ProxyConfig) string {
	if proxy.PortEnvKey != "" {
		return proxy.PortEnvKey
	}
	return "PORT"
}

// hostProxyHostEnvKey returns the environment variable the bind address is
// injected as, defaulting to HOST (honoured by Nuxt, NestJS, and most Node
// servers). Set host_env_key to e.g. HOSTNAME for a Next.js standalone server.
func hostProxyHostEnvKey(proxy *config.ProxyConfig) string {
	if proxy.HostEnvKey != "" {
		return proxy.HostEnvKey
	}
	return "HOST"
}

// hostProxyShouldBind reports whether lerd injects the bind-address env
// (e.g. HOST=0.0.0.0). Defaults to true; a project sets `inject_host: false` to
// opt out entirely, for a dev server that reads HOST for something else or
// manages its own bind. The port injection is unaffected.
func hostProxyShouldBind(proxy *config.ProxyConfig) bool {
	return proxy.InjectHost == nil || *proxy.InjectHost
}

// hostGatewayBindIP resolves the host-gateway IP a host-proxy dev server should
// bind. It is the same address nginx proxies to, so binding it keeps the dev
// server reachable from the container while off every other interface. A package
// var so tests can pin it.
var hostGatewayBindIP = podman.ReadHostGatewayFromFile

// hostIPIsLocal reports whether an IP is assigned to a local interface (so a dev
// server can actually bind it). A package var so tests can pin it.
var hostIPIsLocal = isLocalInterfaceIP

// hostProxyBindAddr is the address the dev server must bind so the in-container
// nginx can reach it. On Linux that is the routable host-gateway IP, which keeps
// the dev server off other interfaces; but only when that IP is a local interface
// we can bind. A gateway that isn't local (slirp4netns 10.0.2.2, the 169.254.1.2
// fallback), an unknown gateway, or macOS (gvproxy) all fall back to 0.0.0.0,
// which always binds. Env-only: pure Vite reads --host, not this var.
func hostProxyBindAddr() string {
	if platform.Current.UsesMachineVM {
		return "0.0.0.0"
	}
	if ip := hostGatewayBindIP(); ip != "" && hostIPIsLocal(ip) {
		return ip
	}
	return "0.0.0.0"
}

// isLocalInterfaceIP reports whether ip is assigned to one of the host's network
// interfaces, so binding it won't fail with "cannot assign requested address".
func isLocalInterfaceIP(ip string) bool {
	target := net.ParseIP(ip)
	if target == nil {
		return false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(target) {
			return true
		}
	}
	return false
}

// buildHostProxyCommandPort prefixes the dev command with `env PORT=port
// HOST=<bind>` so the app binds the port nginx proxies to, on the interface the
// proxy container reaches it by. The `env` utility (not a bare `KEY=value`
// assignment) is used because host workers exec the command both through a
// shell (macOS) and directly via `fnm exec --` (Linux); `env` is a real
// executable that works in both. A HOST the user sets later in their own
// command still wins (env evaluates left to right). The bind injection is
// suppressed when `inject_host: false`, leaving only the port. Returns "" in
// proxy-only mode (no command).
func buildHostProxyCommandPort(proxy *config.ProxyConfig, port int) string {
	if proxy.Command == "" {
		return ""
	}
	key := hostProxyPortEnvKey(proxy)
	command := substitutePortReferences(proxy.Command, key, port)
	if !hostProxyShouldBind(proxy) {
		return fmt.Sprintf("env %s=%d %s", key, port, command)
	}
	return fmt.Sprintf("env %s=%d %s=%s %s",
		key, port,
		hostProxyHostEnvKey(proxy), hostProxyBindAddr(),
		command)
}

// substitutePortReferences writes the port into $KEY, ${KEY} and ${KEY:-default}
// references, because a wrapping shell expands them before `env` sets KEY, so a
// worktree would otherwise get the parent's default port.
func substitutePortReferences(command, key string, port int) string {
	var out strings.Builder
	for i := 0; i < len(command); {
		if n := portReferenceLen(command[i:], key); n > 0 {
			out.WriteString(strconv.Itoa(port))
			i += n
			continue
		}
		out.WriteByte(command[i])
		i++
	}
	return out.String()
}

// portReferenceLen returns the length of the KEY reference s starts with, 0 if
// none. A ${KEY:-default} is matched to its balanced closing brace, so a nested
// default such as ${PORT:-${DEV_PORT:-5173}} is replaced whole.
func portReferenceLen(s, key string) int {
	if rest, ok := strings.CutPrefix(s, "$"+key); ok {
		if rest == "" || !isShellNameChar(rest[0]) {
			return len(s) - len(rest)
		}
		return 0
	}
	rest, ok := strings.CutPrefix(s, "${"+key)
	if !ok || !(strings.HasPrefix(rest, "}") || strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, ":-")) {
		return 0
	}
	depth := 1
	for j := len(s) - len(rest); j < len(s); j++ {
		switch s[j] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return j + 1
			}
		}
	}
	return 0
}

func isShellNameChar(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func buildHostProxyCommand(proxy *config.ProxyConfig) string {
	return buildHostProxyCommandPort(proxy, proxy.Port)
}

// hostProxyWorkerForPort builds the supervised dev-server worker on a specific
// port. Worktrees mirror the parent command on their own port; the parent uses
// proxy.Port via hostProxyWorker. ok is false in proxy-only mode (no command).
func hostProxyWorkerForPort(proxy *config.ProxyConfig, port int) (config.FrameworkWorker, bool) {
	command := buildHostProxyCommandPort(proxy, port)
	if command == "" {
		return config.FrameworkWorker{}, false
	}
	return config.FrameworkWorker{
		Label:   "Dev Server",
		Command: command,
		Restart: "always",
		Host:    true,
	}, true
}

// hostProxyWorker builds the supervised dev-server worker for a host-proxy
// site on its configured port.
func hostProxyWorker(proxy *config.ProxyConfig) (config.FrameworkWorker, bool) {
	return hostProxyWorkerForPort(proxy, proxy.Port)
}

// hostProxyWorkerUnit returns the worker unit name for a host-proxy site.
func hostProxyWorkerUnit(siteName string) string {
	return config.HostProxyWorkerUnit(siteName)
}

// devScriptCandidates are the package.json scripts a host-proxy site might run
// as its dev server, in the order the wizard prefers them.
var devScriptCandidates = []string{"start:dev", "dev", "serve", "start"}

// packageManifest is the slice of package.json the host-proxy wizard reads.
type packageManifest struct {
	Scripts map[string]string `json:"scripts"`
}

// defaultDevServerPort is where host-port allocation starts when the command
// doesn't name a port; the allocator walks up from here to the first free port.
const defaultDevServerPort = 3000

// readPackageManifest parses package.json once; nil if absent or invalid. The
// methods below are nil-safe so callers don't have to branch.
func readPackageManifest(cwd string) *packageManifest {
	data, err := os.ReadFile(filepath.Join(cwd, "package.json"))
	if err != nil {
		return nil
	}
	var m packageManifest
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	return &m
}

// devScripts returns the present dev-server scripts in preference order, each
// rendered as "npm run <name>".
func (m *packageManifest) devScripts() []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, c := range devScriptCandidates {
		if _, ok := m.Scripts[c]; ok {
			out = append(out, "npm run "+c)
		}
	}
	return out
}

// AvailableDevScripts returns the dev-server scripts present in the project's
// package.json, in preference order, each rendered as "npm run <name>".
func AvailableDevScripts(cwd string) []string {
	return readPackageManifest(cwd).devScripts()
}

// runsVite reports whether the wizard's chosen dev command launches Vite,
// resolving "npm run <script>" against package.json so the allowedHosts note
// only prints for Vite projects. A custom command naming vite counts too.
func (m *packageManifest) runsVite(command string) bool {
	if strings.Contains(command, "vite") {
		return true
	}
	if name, ok := strings.CutPrefix(command, "npm run "); ok && m != nil {
		return strings.Contains(m.Scripts[name], "vite")
	}
	return false
}

var portFlagRe = regexp.MustCompile(`(?:--port[ =]|PORT=)(\d+)`)

// portFromCommand extracts an explicit port from a command string, or 0 if none.
// A dev command that already names a port keeps it; otherwise the port is
// auto-assigned and injected via the PORT env var.
func portFromCommand(command string) int {
	m := portFlagRe.FindStringSubmatch(command)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// hostToolDirs returns the toolDirs and fallbackDirs present on this machine for
// every runtime whose manifest sitePath has, absolute ones under root. Host workers
// run with a fixed PATH, so a toolchain outside it would otherwise not resolve.
func hostToolDirs(sitePath, home, root string) (dirs, fallback []string) {
	seen := map[string]bool{}
	present := func(list []string) []string {
		var out []string
		for _, d := range list {
			if filepath.IsAbs(d) {
				d = filepath.Join(root, d)
			} else {
				d = filepath.Join(home, d)
			}
			if !seen[d] && fileExists(d) {
				seen[d] = true
				out = append(out, d)
			}
		}
		return out
	}
	for i := range knownRuntimes {
		if knownRuntimes[i].presentIn(sitePath) {
			dirs = append(dirs, present(knownRuntimes[i].toolDirs)...)
			fallback = append(fallback, present(knownRuntimes[i].fallbackDirs)...)
		}
	}
	return dirs, fallback
}

// reservedHostPorts returns host ports already claimed by other host-proxy
// sites in the registry, so two sites never get assigned the same port even
// when the other site's dev server isn't currently running. exceptSite is
// skipped so re-running init on a site keeps its own port.
func reservedHostPorts(exceptSite string) map[int]bool {
	out, exceptPort := siteHostPorts(exceptSite)
	// Reserve host ports lerd services publish (e.g. gotenberg on 3000) even when
	// the container is stopped: a stopped service still owns its published port
	// and would collide the moment it starts, which a bind probe can't foresee.
	for p := range lerdServiceHostPorts() {
		out[p] = true
	}
	// Honour exceptSite across the whole set: re-running init on a site keeps its
	// own already-assigned port even when it coincides with a service's port, so
	// allocation stays idempotent instead of silently bumping the site.
	if exceptPort > 0 {
		delete(out, exceptPort)
	}
	return out
}

// siteHostPorts returns the dev-server ports the registered sites hold, whether
// or not they run, and exceptSite's own main port apart. A stopped worktree's
// port is in the registry or its .env, which a bind probe cannot see.
func siteHostPorts(exceptSite string) (ports map[int]bool, exceptPort int) {
	ports = map[int]bool{}
	reg, err := config.LoadSites()
	if err != nil {
		return ports, 0
	}
	for _, s := range reg.Sites {
		if s.Name == exceptSite {
			exceptPort = s.HostPort
		}
		for _, p := range s.HeldHostPorts() {
			if s.Name != exceptSite || p != s.HostPort {
				ports[p] = true
			}
		}
		if !s.IsHostProxy() {
			continue
		}
		proxy := parentProxyConfig(s)
		if proxy == nil {
			continue
		}
		key := hostProxyPortEnvKey(proxy)
		wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		for _, wt := range wts {
			if p, _ := strconv.Atoi(envfile.ReadKey(filepath.Join(wt.Path, ".env"), key)); p > 0 {
				ports[p] = true
			}
		}
	}
	return ports, exceptPort
}

// lerdServiceHostPorts returns every host port a lerd service may publish:
// installed/default services (with their resolved ports), all bundled presets
// (including optional ones like gotenberg that aren't in the default set), and
// installed custom services. It delegates to config.ReservedHostPorts, the single
// shared definition the serviceops port-ownership guard consumes too, so a
// host-proxy dev server is never assigned a port a service will reclaim and the
// two reserved sets can't drift.
func lerdServiceHostPorts() map[int]bool {
	return config.ReservedHostPorts()
}

// allocateHostPort picks a free host port for a dev server, starting from the
// tool's conventional default and walking up past anything another host-proxy
// site reserves or any process currently binds (e.g. lerd-gotenberg on 3000).
func allocateHostPort(start int, exceptSite string) int {
	reserved := reservedHostPorts(exceptSite)
	// freeport.FirstFree returns 0 when nothing in range is free; preserve this
	// allocator's long-standing fall-back-to-start behaviour in that case.
	if p := freeport.FirstFree(start, func(p int) bool {
		return reserved[p] || !freeport.Bindable(p)
	}); p > 0 {
		return p
	}
	return start
}

// WorktreeHostPort returns the dev-server port for a host-proxy site's worktree:
// the value persisted in the worktree's .env if present, otherwise one recorded
// on the parent site, so it stays stable and no two worktrees share it.
func WorktreeHostPort(siteName string, parentPort int, wtPath, portEnvKey string) int {
	envPath := filepath.Join(wtPath, ".env")
	if v := envfile.ReadKey(envPath, portEnvKey); v != "" {
		if n, _ := strconv.Atoi(v); n > 0 {
			return n
		}
	}
	pick := func() int { return allocateHostPort(parentPort+1, "") }
	port, err := config.ClaimWorktreeHostPort(siteName, filepath.Base(wtPath), pick)
	if err != nil {
		port = pick()
	}
	if _, err := os.Stat(envPath); err == nil {
		_ = envfile.ApplyUpdates(envPath, map[string]string{portEnvKey: strconv.Itoa(port)})
	}
	return port
}

// parentProxyConfig returns the host-proxy config a worktree should mirror. It
// prefers the parent's committed .lerd.yaml proxy block, falling back to the
// fields persisted on the registered Site (proxy config is local config, so a
// worktree checkout usually can't see it).
func parentProxyConfig(site config.Site) *config.ProxyConfig {
	if proj, err := config.LoadProjectConfig(site.Path); err == nil {
		if proxy := config.ProjectProxy(site.Path, proj); proxy != nil {
			return liveProxy(site, proxy)
		}
	}
	if site.HostCommand == "" && site.HostPort == 0 {
		return nil
	}
	return &config.ProxyConfig{Command: site.HostCommand, Port: site.HostPort, SSL: site.HostSSL}
}

// SetupHostProxyWorktree wires a host-proxy site's worktree: it mirrors the
// parent's dev command on a per-worktree port, generates the worktree proxy
// vhost, and starts the dev server from the worktree checkout. The unit name
// (lerd-app-<site>-<branch>) and teardown are handled by the shared per-worktree
// worker machinery.
func SetupHostProxyWorktree(site config.Site, wtPath, wtDomain string) error {
	if err := GenerateHostProxyWorktreeVhost(site, wtPath, wtDomain); err != nil {
		return err
	}
	return StartHostProxyWorktreeServer(site, wtPath)
}

// GenerateHostProxyWorktreeVhost writes the proxy vhost that fronts a host-proxy
// worktree's dev server. Split from starting that server so the watcher's boot
// scan can route every worktree subdomain before it starts anything.
func GenerateHostProxyWorktreeVhost(site config.Site, wtPath, wtDomain string) error {
	proxy := parentProxyConfig(site)
	if proxy == nil {
		return fmt.Errorf("parent site %s has no proxy config to mirror", site.Name)
	}
	port := WorktreeHostPort(site.Name, proxy.Port, wtPath, hostProxyPortEnvKey(proxy))
	return webserver.ApplyHostProxyWorktree(wtDomain, wtPath, site.PrimaryDomain(), port, proxy.SSL, site.Secured)
}

// StartHostProxyWorktreeServer supervises the parent's dev command from the
// worktree checkout, on the per-worktree port its vhost already proxies to.
func StartHostProxyWorktreeServer(site config.Site, wtPath string) error {
	proxy := parentProxyConfig(site)
	if proxy == nil {
		return fmt.Errorf("parent site %s has no proxy config to mirror", site.Name)
	}
	port := WorktreeHostPort(site.Name, proxy.Port, wtPath, hostProxyPortEnvKey(proxy))
	w, ok := hostProxyWorkerForPort(proxy, port)
	if !ok {
		return nil
	}
	if err := gateHostProxyAutostart(site, proxy.Command); err != nil {
		return err
	}
	if err := WorkerStartForSite(site.Name, wtPath, "", hostProxyWorkerName, w, false); err != nil {
		return fmt.Errorf("starting worktree dev server: %w", err)
	}
	return gitpkg.MarkDevServerStarted(site.Path, wtPath)
}

// startHostProxyWorktreeServer is a seam so tests see the start without a unit.
var startHostProxyWorktreeServer = StartHostProxyWorktreeServer

// unitWrittenAt is a seam so tests date a unit without writing one.
var unitWrittenAt = services.UnitWrittenAt

// RestoreHostProxyWorktreeServer is StartHostProxyWorktreeServer for a reconcile:
// it refreshes a running dev server and starts one lerd never started (a worktree
// added while the watcher was down), leaving a stopped or crashed one down.
func RestoreHostProxyWorktreeServer(site config.Site, wtPath string) error {
	unit := WorkerUnitName(site.Name, wtPath, hostProxyWorkerName)
	started := gitpkg.DevServerStarted(site.Path, wtPath)
	if written := unitWrittenAt(unit); !started && !written.IsZero() {
		if written.Before(gitpkg.WorktreeCreatedAt(site.Path, wtPath)) {
			// Left by a removed worktree of the same name, whose checkout is gone.
			_ = podman.StopUnit(unit)
		} else if err := gitpkg.MarkDevServerStarted(site.Path, wtPath); err != nil {
			return err
		} else {
			// A unit from before the mark existed means lerd already started it once.
			started = true
		}
	}
	if started && !unitIsActiveOrActivating(unit) {
		return nil
	}
	return startHostProxyWorktreeServer(site, wtPath)
}

// startHostProxyWorker supervises the dev command for a host-proxy site as a
// host-mode worker (launchd/fnm on macOS), reusing the standard worker
// machinery for auto-restart, logs, and health. No-op in proxy-only mode.
func startHostProxyWorker(site config.Site, proxy *config.ProxyConfig) {
	if err := launchHostProxy(&site, proxy); err != nil {
		feedback.Warn("dev server not started: %v", err)
	}
}

// launchHostProxy starts the dev server and reports why it could not.
func launchHostProxy(site *config.Site, proxy *config.ProxyConfig) error {
	l, err := prepareHostProxyStart(site, proxy)
	if err != nil || l == nil {
		return err
	}
	if err := podman.DaemonReloadIfNeeded(l.reload); err != nil {
		feedback.Warn("daemon-reload: %v", err)
	}
	return launchWorker(l, false)
}

// prepareHostProxyStart writes the dev server's unit without reloading or
// starting it; nil when the proxy runs no command.
func prepareHostProxyStart(site *config.Site, proxy *config.ProxyConfig) (*workerLaunch, error) {
	if proxy.Command == "" {
		return nil, nil
	}
	if err := gateHostProxyAutostart(*site, proxy.Command); err != nil {
		return nil, err
	}
	settleDevServerPort(site, proxy)
	w, ok := hostProxyWorker(liveProxy(*site, proxy))
	if !ok {
		return nil, nil
	}
	return prepareWorkerStart(site.Name, site.Path, "", "", hostProxyWorkerName, w)
}

// gateHostProxyAutostart authorises auto-(re)starting a host-proxy dev command
// on a non-link path (watcher, unpause): the command must match the one approved
// at link and host_proxy.disabled must be off, else it is refused unattended.
func gateHostProxyAutostart(site config.Site, command string) error {
	approved := command != "" && command == site.HostCommand
	return approveHostProxyCommand(site.Name, command, approved)
}

// hostProxyPreApproved lets the init wizard mark the command the user just chose
// as approved, so the link it triggers doesn't prompt again for the same command.
var hostProxyPreApproved bool

// hostProxyApproved folds the init wizard's pre-approval into the caller's
// approved flag, so the link the wizard triggers doesn't ask again about the
// command the user just chose.
func hostProxyApproved(approved bool) bool { return approved || hostProxyPreApproved }

// approveHostProxyCommand enforces the consent gates before lerd supervises a
// dev-server command on the host: the global disable switch and an interactive
// confirmation of the exact command. approved short-circuits the prompt when the
// command already matches the registry-approved one or the caller passed --yes.
func approveHostProxyCommand(siteName, command string, approved bool) error {
	gcfg, _ := config.LoadGlobal()
	proceed, prompt, reason := linker.HostProxyGate(command, gcfg.HostProxy.Disabled, gcfg.HostProxy.SkipConfirmation, hostProxyApproved(approved), isInteractive())
	if proceed {
		return nil
	}
	if !prompt {
		return fmt.Errorf("host-proxy %s: %s", siteName, reason)
	}
	fmt.Printf("\nlerd supervises this dev-server command on your host, outside any container:\n\n  %s\n", command)
	if !promptConfirm(fmt.Sprintf("Start and auto-restart it for %s?", siteName)) {
		return fmt.Errorf("host-proxy setup declined for %s", siteName)
	}
	return nil
}
