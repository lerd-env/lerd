package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/freeport"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/webserver"
)

// A host dev server normally advertises its own address, so everything it
// serves points at localhost on a port only this machine can reach. Behind a
// tunnel, on the LAN, or on a worktree domain, that address means nothing to
// the visitor and the page arrives unstyled. Giving the server a base prefix
// and proxying that one prefix from the site's vhost puts assets and the
// hot-reload socket on the site's own origin, where they follow whatever
// hostname the visitor actually used.

// devServerProjectConfig returns the first declared config filename that the
// project actually has, or empty when it has none of them.
func devServerProjectConfig(sitePath string, tool *config.DevServerTool) string {
	for _, name := range tool.ProjectConfig {
		if _, err := os.Stat(filepath.Join(sitePath, name)); err == nil {
			return name
		}
	}
	return ""
}

// pathIsIgnored reports whether the project's own git config already ignores
// rel. A project that would track the generated file is left alone: nobody
// should find lerd's plumbing staged in their commit. The index is deliberately
// consulted, so a path someone has actually committed counts as not ignored
// even when a rule would otherwise cover it.
func pathIsIgnored(sitePath, rel string) bool {
	cmd := exec.Command("git", "check-ignore", "-q", rel)
	cmd.Dir = sitePath
	err := cmd.Run()
	if err == nil {
		return true
	}
	// Exit 1 is git's answer that the path is not ignored. Anything else means
	// it could not answer at all, which for a project outside git is not a
	// refusal: there is no commit for a generated file to end up in.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false
	}
	return true
}

// jsLiterals encodes each value as a JavaScript literal for the wrapper
// template. JSON is a subset of JavaScript, so this is both the escaping and the
// quoting, and a string carrying a quote of its own stays one value.
func jsLiterals(values ...any) ([]any, error) {
	out := make([]any, 0, len(values))
	for _, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out = append(out, string(b))
	}
	return out, nil
}

// devServerPublicURL is the single address a browser reaches the dev server at:
// the site's origin carrying the prefix the vhost proxies. The base keeps its
// trailing slash for the tool, which resolves every asset against it, but the
// URL an app is handed is joined to a path of its own.
func devServerPublicURL(tool *config.DevServerTool, origin string) string {
	return origin + strings.TrimSuffix(tool.Base, "/")
}

// devServerWrapperBody renders the config that puts the dev server on the site's
// origin, returning its site-relative path and its contents. An empty path means
// the mechanism does not apply here and the caller must leave the command alone.
func devServerWrapperBody(sitePath string, tool *config.DevServerTool, addr devServerAddr) (string, string, error) {
	projectConfig := devServerProjectConfig(sitePath, tool)
	if projectConfig == "" {
		return "", "", nil
	}
	if !pathIsIgnored(sitePath, tool.WrapperPath) {
		return "", "", nil
	}

	importPath, err := filepath.Rel(filepath.Dir(tool.WrapperPath), projectConfig)
	if err != nil {
		return "", "", err
	}
	importPath = filepath.ToSlash(importPath)
	if !strings.HasPrefix(importPath, ".") {
		importPath = "./" + importPath
	}
	// The wrapper is JavaScript the dev server executes and a project's own
	// .lerd.yaml supplies its domains, so every value is encoded into a literal
	// rather than quoted by the template.
	// Resolved, so the config reads the same whichever spelling of the path
	// wrote it and a refresh does not see a change that is not there.
	root := config.CanonicalPath(sitePath)
	nestedWorktrees := []string{filepath.ToSlash(filepath.Join(root, filepath.Base(root)+"-*")) + "/**"}
	literals, err := jsLiterals(importPath, devServerPublicURL(tool, addr.Origin), tool.Base, addr.Origin, addr.Hosts, nestedWorktrees, addr.OriginPatterns)
	if err != nil {
		return "", "", err
	}
	return tool.WrapperPath, fmt.Sprintf(tool.Wrapper, literals...), nil
}

// writeDevServerWrapper generates the config and returns its site-relative path.
func writeDevServerWrapper(sitePath string, tool *config.DevServerTool, addr devServerAddr) (string, error) {
	rel, body, err := devServerWrapperBody(sitePath, tool, addr)
	if err != nil || rel == "" {
		return "", err
	}
	full := filepath.Join(sitePath, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, []byte(body), 0644); err != nil {
		return "", err
	}
	return rel, nil
}

// devServerValuesBody renders the module a project imports when lerd cannot
// hand the tool a config of its own. An empty path means the tool declares no
// values module, or the project would commit the generated file.
func devServerValuesBody(sitePath string, tool *config.DevServerTool, addr devServerAddr, port int) (string, string, error) {
	if tool.ValuesPath == "" || tool.Values == "" {
		return "", "", nil
	}
	if !pathIsIgnored(sitePath, tool.ValuesPath) {
		return "", "", nil
	}
	literals, err := jsLiterals(addr.Origin, addr.Hosts, addr.OriginPatterns)
	if err != nil {
		return "", "", err
	}
	// The port is a number in the module, so it is rendered rather than encoded
	// as a JavaScript string like the addresses around it.
	args := append([]any{strconv.Itoa(port)}, literals...)
	return tool.ValuesPath, fmt.Sprintf(tool.Values, args...), nil
}

// writeDevServerValues writes the values module and returns its site-relative
// path, empty when the mechanism does not apply here.
func writeDevServerValues(sitePath string, tool *config.DevServerTool, addr devServerAddr, port int) (string, error) {
	rel, body, err := devServerValuesBody(sitePath, tool, addr, port)
	if err != nil || rel == "" {
		return "", err
	}
	full := filepath.Join(sitePath, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, []byte(body), 0644); err != nil {
		return "", err
	}
	return rel, nil
}

// devServerAddr is every address the site answers on, in the shape the generated
// config needs: the one origin asset URLs resolve to, the hosts the server may
// answer for, and the page origins allowed to fetch from it.
type devServerAddr struct {
	Origin         string
	Hosts          []string
	OriginPatterns []string
}

// devServerAddrFor mirrors what the vhost serves: assets resolve to the primary
// domain, and every domain with its subdomains, the vhost's wildcard, is both a
// host the server answers for and an origin a page may fetch from it on.
func devServerAddrFor(secured bool, primary string, domains []string) devServerAddr {
	scheme := "http"
	if secured {
		scheme = "https"
	}
	addr := devServerAddr{Origin: config.SiteURL(primary, secured)}
	// The page's origin names the port when nginx is off the scheme's own.
	port := regexp.QuoteMeta(strings.TrimPrefix(addr.Origin, scheme+"://"+primary))
	for _, d := range domains {
		addr.Hosts = append(addr.Hosts, "."+d)
		addr.OriginPatterns = append(addr.OriginPatterns, "^"+scheme+`://([a-z0-9-]+\.)*`+regexp.QuoteMeta(d)+port+"$")
	}
	return addr
}

// devServerAddress returns the addresses for whichever checkout is starting: the
// site itself, or one of its worktrees on its own subdomain, each with the
// domains its instances answer on there.
func devServerAddress(site *config.Site, sitePath string) (devServerAddr, error) {
	if isSiteItself(site, sitePath) {
		domains := site.Domains
		if len(domains) == 0 {
			domains = []string{site.PrimaryDomain()}
		}
		return devServerAddrFor(site.Secured, site.PrimaryDomain(), withInstanceDomains(site, domains, "")), nil
	}
	wt, ok := worktreeForPath(site, sitePath)
	if !ok {
		return devServerAddr{}, fmt.Errorf("no worktree registered for %s", sitePath)
	}
	domains := []string{wt.Domain}
	if !site.WorktreeInstanceClash(wt.Path).Taken() {
		domains = withInstanceDomains(site, domains, wt.Branch)
	}
	return devServerAddrFor(site.Secured, wt.Domain, domains), nil
}

// withInstanceDomains adds what the instances answer on in the checkout of
// branch, "" for the site's own. One under a domain already listed is left out:
// the wildcard covers it, so adding it would restart the dev server for nothing.
func withInstanceDomains(site *config.Site, domains []string, branch string) []string {
	insts, _ := site.Instances()
	out := slices.Clone(domains)
	for _, inst := range insts {
		if branch != "" {
			inst = site.WorktreeInstance(inst, branch)
		}
		for _, d := range inst.Domains {
			if !slices.ContainsFunc(out, func(have string) bool { return d == have || strings.HasSuffix(d, "."+have) }) {
				out = append(out, d)
			}
		}
	}
	return out
}

func isSiteItself(site *config.Site, sitePath string) bool {
	return config.SamePath(sitePath, site.Path)
}

// worktreeForPath resolves a checkout directory to the worktree git knows about.
func worktreeForPath(site *config.Site, sitePath string) (gitpkg.Worktree, bool) {
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return gitpkg.Worktree{}, false
	}
	for _, wt := range wts {
		if config.SamePath(wt.Path, sitePath) {
			return wt, true
		}
	}
	return gitpkg.Worktree{}, false
}

// regenSiteOrWorktreeVhost rewrites whichever vhost fronts this checkout so the
// dev server locations land on the domain that actually serves it.
func regenSiteOrWorktreeVhost(site *config.Site, sitePath string) {
	if isSiteItself(site, sitePath) {
		regenNginxVhost(site.Name, sitePath)
		return
	}
	wt, ok := worktreeForPath(site, sitePath)
	if !ok {
		return
	}
	if site.IsHostProxy() {
		if err := GenerateHostProxyWorktreeVhost(*site, sitePath, wt.Domain); err == nil {
			_ = webserver.Reload()
		}
		return
	}
	phpVer := site.PHPVersion
	if resolved, err := phpVersionForDir(sitePath); err == nil && resolved != "" {
		phpVer = resolved
	}
	if err := webserver.ApplyWorktree(wt.Domain, sitePath, phpVer, site.PrimaryDomain(), site.Name, wt.Branch, site.Secured); err == nil {
		_ = webserver.Reload()
	}
}

// devServerEnsurePort pins the site's dev server to a stable host port and
// saves it, so the vhost generated later proxies somewhere the tool will
// actually be listening.
func devServerEnsurePort(siteName, sitePath, workerName string, defaultPort int) (int, error) {
	site, err := config.FindSite(siteName)
	if err != nil {
		return 0, err
	}
	key := ""
	current := site.DevServerPort
	if !isSiteItself(site, sitePath) {
		key = filepath.Base(sitePath)
		current = site.WorktreeDevPorts[key]
	}
	// A pinned port that something else has taken would make the tool refuse to
	// start rather than drift, so an unusable pin is re-picked here. The site's
	// own dev server holding it is not something else: this runs on every start,
	// and moving the vhost off the port the tool is already serving would leave
	// the page asking for assets on one nothing answers on.
	if current != 0 && (freeport.Bindable(current) || devServerHoldsPort(siteName, sitePath, workerName)) {
		return current, nil
	}
	port := assignDevServerPort(siteName, key, defaultPort)
	if port == current {
		return port, nil
	}
	if key == "" {
		site.DevServerPort = port
	} else {
		if site.WorktreeDevPorts == nil {
			site.WorktreeDevPorts = map[string]int{}
		}
		site.WorktreeDevPorts[key] = port
	}
	if err := config.AddSite(*site); err != nil {
		return 0, fmt.Errorf("saving dev server port: %w", err)
	}
	return port, nil
}

// assignDevServerPort walks up from the tool's own default until it finds a
// port no other site has claimed and nothing on the machine is holding. The
// registry alone is not enough: a dev server started before ports were pinned,
// or anything else on the box, owns a port no site has claimed.
func assignDevServerPort(excludeSiteName, excludeWorktree string, defaultPort int) int {
	if defaultPort == 0 {
		defaultPort = 5173
	}
	used := map[int]bool{}
	if reg, err := config.LoadSites(); err == nil {
		for _, s := range reg.Sites {
			own := s.Name == excludeSiteName
			if s.DevServerPort != 0 && !(own && excludeWorktree == "") {
				used[s.DevServerPort] = true
			}
			for wt, p := range s.WorktreeDevPorts {
				if p == 0 || (own && wt == excludeWorktree) {
					continue
				}
				used[p] = true
			}
		}
	}
	port := freeport.FirstFree(defaultPort, func(p int) bool {
		return used[p] || !freeport.Bindable(p)
	})
	if port == 0 {
		return defaultPort
	}
	return port
}

// devServerSetup pins the port, writes the generated config and regenerates the
// site's vhost so nginx proxies the prefix. It returns the arguments to append
// to the worker command, empty when the project is not shaped for this.
func devServerSetup(siteName, sitePath, workerName, command string, w config.FrameworkWorker, tool *config.DevServerTool) (string, error) {
	site, err := config.FindSite(siteName)
	if err != nil {
		return "", err
	}
	// A command that starts the tool itself can be handed lerd's own config. One
	// that reaches it through a framework's console command cannot: there is no
	// flag to put it on, and the tool loads whatever config that command decides.
	// Those projects import the values instead, and lerd keeps them current.
	if config.DevServerToolFor(sitePath, command) == nil {
		return "", devServerValuesSetup(siteName, sitePath, workerName, w, tool, site)
	}
	// A worktree fronts its own domain and runs its own dev server, so it gets
	// its own origin and its own pinned port rather than the parent's.
	addr, err := devServerAddress(site, sitePath)
	if err != nil {
		return "", err
	}
	wrapper, err := writeDevServerWrapper(sitePath, tool, addr)
	if err != nil || wrapper == "" {
		return "", err
	}
	port, err := devServerEnsurePort(siteName, sitePath, workerName, tool.DefaultPort)
	if err != nil {
		return "", err
	}
	regenSiteOrWorktreeVhost(site, sitePath)
	return devServerArgs(tool, wrapper, port), nil
}

// devServerValuesSetup pins the port, writes the values module and regenerates
// the vhost, for a dev server lerd cannot pass a config to. The port comes from
// the worker's own pinned proxy when it declares one, so the location nginx
// renders and the port the tool binds are the same number.
func devServerValuesSetup(siteName, sitePath, workerName string, w config.FrameworkWorker, tool *config.DevServerTool, site *config.Site) error {
	addr, err := devServerAddress(site, sitePath)
	if err != nil {
		return err
	}
	port := 0
	if w.Proxy.PinnedPort() {
		port = pinnedWorkerPort(siteName, workerName, w.Proxy.DefaultPort)
	} else {
		if port, err = devServerEnsurePort(siteName, sitePath, workerName, tool.DefaultPort); err != nil {
			return err
		}
	}
	if _, err := writeDevServerValues(sitePath, tool, addr, port); err != nil {
		return err
	}
	regenSiteOrWorktreeVhost(site, sitePath)
	return nil
}

// devServerArgs renders the store's flag syntax for the generated config and
// the port nginx proxies to. Empty when there is no wrapper to point at.
func devServerArgs(tool *config.DevServerTool, wrapperPath string, port int) string {
	if wrapperPath == "" || tool.Args == "" {
		return ""
	}
	args := strings.ReplaceAll(tool.Args, "{config}", wrapperPath)
	return strings.ReplaceAll(args, "{port}", strconv.Itoa(port))
}

// RefreshDevServers brings the generated config back in line with the addresses
// the site now answers on, for the site and for each of its worktrees, and
// restarts a dev server still running on the old ones. The tool reads those
// values once, at start, so every path that moves a site's scheme or its domains
// has to come through here. Nothing changed means nothing is restarted.
func RefreshDevServers(site *config.Site) {
	if site == nil || site.Path == "" {
		return
	}
	refreshDevServersAt(site, site.Path)
	// A worktree pins its own port the first time its dev server runs, so an
	// empty set means none of them has one to realign.
	if len(site.WorktreeDevPorts) == 0 {
		return
	}
	if wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
		for _, wt := range wts {
			refreshDevServersAt(site, wt.Path)
		}
	}
}

// refreshDevServersAt rewrites one checkout's generated config when the addresses
// in it have moved, and restarts the worker holding the stale copy. The port is
// left alone: it lives in the unit, nginx already proxies to it, and a plain
// restart re-reads the config the unit is pointed at. A config that was never
// generated here settles it in two stats, since this runs from every path that
// regenerates a vhost.
func refreshDevServersAt(site *config.Site, sitePath string) {
	tool := config.DevServerToolInstalled(sitePath)
	if tool == nil {
		return
	}
	addr, err := devServerAddress(site, sitePath)
	if err != nil {
		return
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, sitePath)
	if !ok || fw == nil {
		return
	}
	// The wrapper is one file for the whole checkout, so it is realigned once.
	// The values module belongs to whichever worker asked for it, which is where
	// its port comes from, so that one is realigned per worker below.
	moved := rewriteDevServerWrapper(sitePath, tool, addr)

	for name, w := range fw.Workers {
		if !w.Host || config.DevServerToolForWorker(sitePath, w, resolveWorkerCommand(sitePath, name, w)) == nil {
			continue
		}
		stale := moved
		if rewriteDevServerValues(site, sitePath, name, w, tool, addr) {
			stale = true
		}
		if !stale {
			continue
		}
		unit := WorkerUnitName(site.Name, sitePath, name)
		if !unitIsActiveOrActivating(unit) {
			continue
		}
		if err := podman.RestartUnit(unit); err != nil {
			feedback.Warn("restarting %s so it serves %s: %v", name, addr.Origin, err)
		}
	}
}

// rewriteDevServerValues updates a values module that is already on disk and
// reports whether it had drifted. A project that never imported one has no file
// here and gets none written behind its back.
func rewriteDevServerValues(site *config.Site, sitePath, workerName string, w config.FrameworkWorker, tool *config.DevServerTool, addr devServerAddr) bool {
	if tool.ValuesPath == "" {
		return false
	}
	full := filepath.Join(sitePath, tool.ValuesPath)
	current, err := os.ReadFile(full)
	if err != nil {
		return false
	}
	port := site.DevServerPort
	if w.Proxy.PinnedPort() {
		port = site.WorkerPorts[workerName]
	}
	if port == 0 {
		return false
	}
	_, body, err := devServerValuesBody(sitePath, tool, addr, port)
	if err != nil || body == "" || string(current) == body {
		return false
	}
	if err := os.WriteFile(full, []byte(body), 0644); err != nil {
		feedback.Warn("updating the generated dev server values: %v", err)
		return false
	}
	return true
}

// rewriteDevServerWrapper updates an already generated config in place and
// reports whether it had drifted. A config this mechanism never generated here
// is left absent rather than created: no unit is pointed at it.
func rewriteDevServerWrapper(sitePath string, tool *config.DevServerTool, addr devServerAddr) bool {
	rel, body, err := devServerWrapperBody(sitePath, tool, addr)
	if err != nil || rel == "" {
		return false
	}
	full := filepath.Join(sitePath, rel)
	current, err := os.ReadFile(full)
	if err != nil || string(current) == body {
		return false
	}
	if err := os.WriteFile(full, []byte(body), 0644); err != nil {
		feedback.Warn("updating the generated dev server config: %v", err)
		return false
	}
	return true
}

// devServerCommand appends the dev server flags to a host worker's command, so
// every path that writes a worker unit points the tool at the generated config
// and the pinned port. Anything the mechanism cannot apply cleanly leaves the
// command as it was.
func devServerCommand(siteName, sitePath, workerName, command string, w config.FrameworkWorker) string {
	if !w.Host {
		return command
	}
	tool := config.DevServerToolForWorker(sitePath, w, command)
	if tool == nil {
		return command
	}
	args, err := devServerSetup(siteName, sitePath, workerName, command, w, tool)
	if err != nil {
		feedback.Warn("dev server stays on its own port: %v", err)
		return command
	}
	if args == "" {
		return command
	}
	return command + " " + args
}

// devServerHoldsPort reports whether the site's own dev server worker is the
// one sitting on its pinned port, which is the difference between a pin that
// has drifted and a pin that is doing its job.
func devServerHoldsPort(siteName, sitePath, workerName string) bool {
	if workerName == "" || services.Mgr == nil {
		return false
	}
	return services.Mgr.IsActive(WorkerUnitName(siteName, sitePath, workerName))
}
