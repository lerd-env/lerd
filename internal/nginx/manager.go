package nginx

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
)

// detectSiteProxy checks the site's framework definition for a worker with a
// proxy configuration. Returns one location path per path the worker's server
// answers on, plus the port. A worker can serve several: Reverb takes its
// WebSocket on /app and the HTTP broadcasting API on /apps. The list form wins
// over the single `path` when both are set, so a definition can carry both and
// still proxy on binaries too old to read the list.
//
// Each path is regexp.QuoteMeta-escaped: the vhost templates interpolate it
// into an nginx regex location (`location ~ ^{{.}}(/|$)`) so the anchoring only
// matches that path and its subpaths, not an unrelated one sharing the same
// prefix. A framework-declared path is realistically literal but can contain
// regex metacharacters a template author never intended as regex — "/socket.io"
// being the common one, where an unescaped "." would also match "/socketXio".
// The path is normalised first, since every way of writing one that reads
// naturally has to anchor the same: a trailing slash is trimmed (`^/app/(/|$)`
// would match the literal "/app/" and nothing else, not "/app" and nothing
// under it) and a missing leading slash is added (`^app(/|$)` can never match a
// URI, which always starts with "/"). A proxy declaring no path at all names
// nothing to proxy, and is reported as no proxy rather than capturing the site.
// VhostProxy is one worker's proxy: the paths it answers on, already
// regex-escaped, the port it listens on, and whether it listens on the host
// rather than inside the site's FPM container.
type VhostProxy struct {
	Paths  []string
	Port   int
	OnHost bool
}

// detectSiteProxies lists the proxies of a vhost, the site's own or, with inst
// set, an instance's, which proxies a per-instance worker to that instance's
// port and leaves out one the instance does not run.
func detectSiteProxies(site config.Site, inst *config.Instance) []VhostProxy {
	fw, fwOK := config.GetFrameworkForDir(site.Framework, site.Path)
	if !fwOK {
		return nil
	}
	var out []VhostProxy
	for _, np := range fw.Proxies() {
		paths := proxyPaths(np.Proxy)
		if len(paths) == 0 {
			continue
		}
		at, runs := proxyInstance(site, fw, np, inst)
		if !runs {
			continue
		}
		out = append(out, VhostProxy{
			Paths:  paths,
			Port:   site.WorkerProxyPort(np, at),
			OnHost: np.Proxy.OnHost(),
		})
	}
	return out
}

// proxyInstance names the instance whose worker serves np on inst's vhost: inst
// for a worker run per instance, none for one run once. runs is false when the
// worker's rules fail where it runs, in .env or in inst's values.
func proxyInstance(site config.Site, fw *config.Framework, np config.NamedProxy, inst *config.Instance) (at *config.Instance, runs bool) {
	if inst == nil {
		return nil, fw.HasWorker(np.Worker, site.Path)
	}
	insts, perInstance := site.InstancesRunningWorker(np.Worker, fw.Workers[np.Worker])
	if !perInstance {
		return nil, fw.HasWorker(np.Worker, site.Path)
	}
	return inst, slices.ContainsFunc(insts, func(i config.Instance) bool { return i.Name == inst.Name })
}

// proxyPaths normalises and escapes the declared paths.
func proxyPaths(proxy *config.WorkerProxy) []string {
	declared := proxy.Paths
	if len(declared) == 0 {
		declared = []string{proxy.Path}
	}
	var paths []string
	for _, raw := range declared {
		if raw == "" {
			continue
		}
		// "/" trims to empty, which renders `^(/|$)`: the root and everything
		// under it, what a root-mounted worker means. Restoring it to "/"
		// instead would render `^/(/|$)`, matching "/" and "//" and nothing else.
		p := strings.TrimSuffix(raw, "/")
		if p != "" && !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		paths = append(paths, regexp.QuoteMeta(p))
	}
	return paths
}

// detectSiteDevServer returns the prefix and host port for a site whose
// framework declares a dev server, once that server has been pinned to a port.
// An unpinned site has never started one, so nothing is proxied.
func detectSiteDevServer(site config.Site) (base string, port int) {
	if site.DevServerPort == 0 {
		return "", 0
	}
	tool := config.DevServerToolInstalled(site.Path)
	if tool == nil {
		return "", 0
	}
	return tool.Base, site.DevServerPort
}

// detectWorktreeDevServer is detectSiteDevServer for a worktree checkout, whose
// port is pinned on the parent site under the worktree's directory base.
func detectWorktreeDevServer(siteName, path string) (base string, port int) {
	site, err := config.FindSite(siteName)
	if err != nil || site == nil {
		return "", 0
	}
	port = site.WorktreeDevPorts[filepath.Base(path)]
	if port == 0 {
		return "", 0
	}
	tool := config.DevServerToolInstalled(path)
	if tool == nil {
		return "", 0
	}
	return tool.Base, port
}

type nginxConfData struct {
	Resolver        string
	AccessLogTarget string
}

// VhostData is the data passed to vhost templates.
type VhostData struct {
	Domain          string // primary domain (used for config file naming)
	ServerNames     string // space-separated list of all domains for server_name directive
	Path            string
	PHPVersion      string
	PHPVersionShort string
	// FPMContainer is the container nginx fastcgi's to: the shared
	// lerd-php<ver>-fpm, or a per-site container for custom-FPM sites.
	FPMContainer string
	// FPMPort is the port on FPMContainer nginx fastcgi's to: 9000 for a
	// container, the version's host listener for a native site.
	FPMPort    int
	CertDomain string // domain whose cert files to use (defaults to Domain)
	PublicDir  string // document root subdirectory, e.g. "public", "web", "."
	// Proxies are the worker servers this site answers for, one location per
	// path. A site can run more than one, an asset server next to a websocket
	// server, and each has its own port and upstream.
	Proxies         []VhostProxy
	CustomContainer string // container name for custom container sites (e.g. "lerd-custom-nestapp")
	CustomPort      int    // port the app listens on inside the custom container
	// DevServerBase is the URL prefix a host dev server serves everything
	// under, so one location covers its assets and its hot-reload socket.
	DevServerBase string
	DevServerPort int
	// DevServerConf is the dev server's locations, rendered once from
	// devserver.conf.tmpl so every vhost shape carries the same block.
	DevServerConf string
	UpstreamHost  string // host-proxy upstream address (e.g. "host.containers.internal")
	UpstreamPort  int    // host-proxy upstream port (the dev server's host port)
	BackendSSL    bool   // proxy to the backend via HTTPS (app serves TLS on its own port)
	// LerdSite / LerdBranch surface the parent site name and (for worktrees)
	// the branch to PHP via fastcgi_param so the debug bridge can tag events
	// with stable identifiers instead of guessing from DOCUMENT_ROOT.
	LerdSite   string
	LerdBranch string
	// LerdInstance names the instance a vhost serves, so the prepend loads
	// that instance's values and the app can tell its instances apart.
	LerdInstance string
	// Profiling arms the SPX profiler for the site: when true the .php
	// location injects SPX_ENABLED=1 into HTTP_COOKIE so every request is
	// profiled. SPX_KEY is injected regardless (gated by the $spx_key map)
	// so the profiler UI is reachable.
	Profiling bool
	// PageInjectConf is the server-level block that adds scripts to the site's
	// pages (browser logs, page plugins) and the locations proxied to lerd-ui
	// for them, or "" when nothing is injected, which leaves the page untouched.
	PageInjectConf string
	// RequestTimeout is the nginx request timeout in seconds rendered into the
	// fastcgi_*_timeout / proxy_*_timeout directives. Resolved per site by
	// resolveRequestTimeout (project .lerd.yaml, then global config, then 60s).
	RequestTimeout int
	// BuildPage is where nginx asks lerd-ui for the build page of a compiled
	// dev server, and BuildPath the quoted checkout it reports on. Empty
	// leaves nginx's own 502 in place.
	BuildPage string
	BuildPath string
	// ConnectTimeout, when set, is the proxy connect timeout of a compiled dev
	// server, whose requests wait through a rebuild.
	ConnectTimeout int
	// FrameworkNginx is the framework definition's nginx block, already
	// placeholder-expanded and indented. Rendered ahead of the generic
	// locations so a framework can claim paths they would otherwise swallow.
	FrameworkNginx string
	// FrameworkFastCGI is the framework definition's fastcgi_param lines,
	// already expanded and indented for the PHP location.
	FrameworkFastCGI string
	// FrontController narrows the php location to index.php and rewrites every
	// other .php URL onto it. Resolved by resolveFrontController.
	FrontController bool
}

// HTTPSRedirectHost is $host with the configured HTTPS port appended when nginx
// publishes something other than 443. The plain-HTTP vhost redirects to it, and
// without the port that redirect lands on 443, where a host that moved its ports
// has nothing listening (#1544).
func (d VhostData) HTTPSRedirectHost() string { return httpsRedirectHost() }

func httpsRedirectHost() string {
	if _, httpsPort := config.NginxPorts(); httpsPort != 443 {
		return "$host:" + strconv.Itoa(httpsPort)
	}
	return "$host"
}

// Root is the document root as the templates render it, quoted so a path with a
// space stays a single nginx token. Every generator that fills a VhostData goes
// through it, so the site, worktree, and SSL vhosts are all covered.
func (d VhostData) Root() string {
	return nginxQuote(d.Path + "/" + d.PublicDir)
}

// resolveFrameworkNginx returns the site framework's nginx block, expanded and
// indented for splicing into the server block. Empty when the framework declares
// none, when the snippet is unbalanced, or when a substituted value carries
// nginx syntax of its own.
func resolveFrameworkNginx(site config.Site, publicDir, fpmContainer string) (block, fastcgi string) {
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok || fw.Nginx == nil {
		return "", ""
	}
	var warn bytes.Buffer
	block = frameworkNginxBlock(&warn, site.Framework, site.PrimaryDomain(), fw.Nginx.Snippet, site.Path, publicDir, fpmContainer)
	fastcgi = frameworkFastCGIParams(&warn, site.Framework, site.PrimaryDomain(), fw.Nginx.FastCGIParams, site.Path, publicDir)
	emitOnce(os.Stdout, warn.String())
	return block, fastcgi
}

var (
	frameworkNginxWarnMu   sync.Mutex
	frameworkNginxWarnSeen = map[string]bool{}
)

// emitOnce writes msg to w only the first time this process sees it. A dropped
// snippet then surfaces on `lerd link` without the watcher repeating it on every
// vhost regeneration, and the http/ssl pair for one site collapses to one line.
func emitOnce(w io.Writer, msg string) {
	if msg == "" {
		return
	}
	frameworkNginxWarnMu.Lock()
	defer frameworkNginxWarnMu.Unlock()
	if frameworkNginxWarnSeen[msg] {
		return
	}
	frameworkNginxWarnSeen[msg] = true
	fmt.Fprint(w, msg)
}

// frameworkNginxBlock validates and expands a framework snippet into an indented
// server-block fragment, "" when it declares none. A drop writes a warning to w
// rather than vanishing silently (the caller rate-limits it, see emitOnce).
func frameworkNginxBlock(w io.Writer, framework, domain, snippet, sitePath, publicDir, fpmContainer string) string {
	if strings.TrimSpace(snippet) == "" {
		return ""
	}
	if err := config.ValidateNginxSnippet(snippet); err != nil {
		fmt.Fprintf(w, "[WARN] dropping %s nginx config for %s: %v\n", framework, domain, err)
		return ""
	}
	expanded, err := expandNginxSnippet(snippet, sitePath, publicDir, fpmContainer)
	if err != nil {
		fmt.Fprintf(w, "[WARN] dropping %s nginx config for %s: %v\n", framework, domain, err)
		return ""
	}
	return indentBlock(strings.TrimRight(expanded, "\n"), "    ")
}

var fastcgiParamName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// frameworkFastCGIParams renders a framework's fastcgi params as indented
// fastcgi_param lines, sorted by name. An entry that could break out of its
// directive is dropped with a warning to w, like a bad snippet.
func frameworkFastCGIParams(w io.Writer, framework, domain string, params map[string]string, sitePath, publicDir string) string {
	docRoot := sitePath
	if publicDir != "" && publicDir != "." {
		docRoot = filepath.Join(sitePath, publicDir)
	}
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(params)) {
		value := strings.NewReplacer("{{root}}", sitePath, "{{public}}", docRoot).Replace(params[name])
		switch {
		case !fastcgiParamName.MatchString(name):
			fmt.Fprintf(w, "[WARN] dropping %s fastcgi param %q for %s: not a valid name\n", framework, name, domain)
		case strings.Contains(value, "{{"):
			fmt.Fprintf(w, "[WARN] dropping %s fastcgi param %s for %s: unknown {{placeholder}}\n", framework, name, domain)
		case strings.ContainsAny(value, nginxValueForbidden):
			fmt.Fprintf(w, "[WARN] dropping %s fastcgi param %s for %s: value would end the directive\n", framework, name, domain)
		// nginx reads $ as a variable even inside quotes: an unknown one fails the
		// config for every site, a known one changes what PHP receives.
		case strings.Contains(value, "$"):
			fmt.Fprintf(w, "[WARN] dropping %s fastcgi param %s for %s: value contains $, which nginx would read as a variable\n", framework, name, domain)
		default:
			fmt.Fprintf(&out, "        fastcgi_param %s %s;\n", name, nginxQuote(value))
		}
	}
	return out.String()
}

// nginxValueForbidden are the characters that let a substituted value break out
// of the directive it lands in: braces open or close blocks, `;` ends a
// directive, `#` comments out the rest of the line, newlines do both.
const nginxValueForbidden = "{};#\n\r\x00"

// validate refuses any value that could break out of the directive it lands in.
// A project's .lerd.yaml supplies the domains, the public dir and the path, and
// a worktree's domain carries a git branch name, which may legally contain `;`
// and braces. Checked here rather than per field so a field added to the struct
// later is covered without anyone remembering. Ints and bools cannot carry
// syntax, so only the strings are examined.
//
// Paths reach the template through nginxQuote, which handles whitespace but not
// these; a quoted token still ends at an unescaped `"`, and `;` inside one is
// only safe while the quoting holds.
func (d VhostData) validate() error {
	// Substituted bare, so anything that ends a directive or opens a block is
	// syntax the value must not carry.
	for name, v := range map[string]string{
		"server names":     d.ServerNames,
		"domain":           d.Domain,
		"cert domain":      d.CertDomain,
		"PHP version":      d.PHPVersion,
		"FPM container":    d.FPMContainer,
		"custom container": d.CustomContainer,
		"upstream host":    d.UpstreamHost,
		"site":             d.LerdSite,
		"branch":           d.LerdBranch,
		"instance":         d.LerdInstance,
	} {
		if i := strings.IndexAny(v, nginxValueForbidden); i >= 0 {
			return fmt.Errorf("nginx %s %q contains %q, which would end the directive it lands in", name, v, string(v[i]))
		}
	}
	for _, p := range d.Proxies {
		for _, v := range p.Paths {
			if i := strings.IndexAny(v, nginxValueForbidden); i >= 0 {
				return fmt.Errorf("nginx proxy path %q contains %q, which would end the directive it lands in", v, string(v[i]))
			}
		}
	}
	// The paths reach the templates only through Root(), which quotes them, so
	// `;` and `#` are literal there and a directory legitimately containing one
	// still serves. A line break is the one thing quoting does not contain.
	for name, v := range map[string]string{"path": d.Path, "public dir": d.PublicDir} {
		if i := strings.IndexAny(v, "\n\r\x00"); i >= 0 {
			return fmt.Errorf("nginx %s %q contains %q, which would break out of its line", name, v, string(v[i]))
		}
	}
	return nil
}

// renderVhost validates the substituted values and renders the template. Every
// vhost goes through here, so nothing reaches conf.d without being checked.
func renderVhost(tmpl *template.Template, data VhostData) ([]byte, error) {
	if err := data.validate(); err != nil {
		return nil, err
	}
	devServerConf, err := renderDevServerConf(data)
	if err != nil {
		return nil, err
	}
	data.DevServerConf = devServerConf
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// renderDevServerConf renders the dev server's locations, or "" for a site
// with no dev server pinned, which leaves its vhost as it was.
func renderDevServerConf(data VhostData) (string, error) {
	if data.DevServerBase == "" {
		return "", nil
	}
	raw, err := GetTemplate("devserver.conf.tmpl")
	if err != nil {
		return "", err
	}
	tmpl, err := template.New("devserver").Parse(string(raw))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return "\n" + buf.String(), nil
}

// nginxQuote renders a filesystem path as a quoted nginx token. nginx splits a
// directive on whitespace, so a project under a path with a space would give
// root three arguments and nginx rejects the whole config, taking every other
// site down with it. Backslash-escaping the spaces parses but does not work:
// nginx keeps the backslash in the value and realpath() then fails on it.
func nginxQuote(p string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
}

// Variables carrying the site paths for framework snippets to interpolate.
const (
	nginxRootVar   = "${lerd_root}"
	nginxPublicVar = "${lerd_public}"
)

// nginxPathVars declares the variables a framework snippet interpolates. A
// snippet may use a path mid-token, as Magento's does with {{public}}/static/,
// and a quoted token cannot be glued to anything, so the path reaches the
// snippet as a variable: nginx resolves it after tokenizing, spaces and all.
func nginxPathVars(sitePath, docRoot string) string {
	return fmt.Sprintf("set $lerd_root %s;\nset $lerd_public %s;\n\n",
		nginxQuote(sitePath), nginxQuote(docRoot))
}

// expandNginxSnippet substitutes the placeholders a framework snippet may use.
// Plain string replacement, not text/template: the snippet is data rendered into
// a template, so its braces must never be evaluated as template actions. Values
// are rejected rather than escaped, since nginx has no general escape for them
// and every legitimate value here is a path or a container name.
func expandNginxSnippet(snippet, sitePath, publicDir, fpmContainer string) (string, error) {
	docRoot := sitePath
	if publicDir != "" && publicDir != "." {
		docRoot = filepath.Join(sitePath, publicDir)
	}
	for _, v := range []string{sitePath, docRoot, fpmContainer} {
		if i := strings.IndexAny(v, nginxValueForbidden); i >= 0 {
			return "", fmt.Errorf("nginx value %q contains %q", v, v[i])
		}
	}
	out := strings.NewReplacer(
		"{{root}}", nginxRootVar,
		"{{public}}", nginxPublicVar,
		"{{fpm}}", fpmContainer,
	).Replace(snippet)
	// A misspelled placeholder has balanced braces, so it survives validation and
	// would reach nginx verbatim, breaking the config for every site.
	if strings.Contains(out, "{{") {
		return "", fmt.Errorf("nginx snippet has an unknown {{placeholder}}")
	}
	if strings.Contains(out, nginxRootVar) || strings.Contains(out, nginxPublicVar) {
		out = nginxPathVars(sitePath, docRoot) + out
	}
	return out, nil
}

// indentBlock prefixes every non-blank line with indent.
func indentBlock(s, indent string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			lines[i] = indent + l
		}
	}
	return strings.Join(lines, "\n")
}

// resolveRequestTimeout returns the effective request timeout in seconds for
// the site at sitePath: project .lerd.yaml wins, then global config, then 60s.
// An empty sitePath skips the project lookup (site-less proxy vhosts).
func resolveRequestTimeout(sitePath, phpVersion string) int {
	if sitePath != "" {
		if pc, err := config.LoadProjectConfig(sitePath); err == nil && pc.RequestTimeout > 0 {
			return pc.RequestTimeout
		}
	}
	gc, err := config.LoadGlobal()
	if err != nil {
		return config.DefaultRequestTimeout
	}
	if gc.Nginx.RequestTimeout > 0 {
		return gc.Nginx.RequestTimeout
	}
	if xdebugDebugs(gc.GetXdebugMode(phpVersion)) {
		return xdebugDebugRequestTimeout
	}
	return config.DefaultRequestTimeout
}

// resolveFrontController reports whether the site routes all php through
// index.php, set by the project's .lerd.yaml or by its framework definition.
func resolveFrontController(site config.Site) bool {
	if pc, err := config.LoadProjectConfig(site.Path); err == nil && pc.FrontController {
		return true
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	return ok && fw.FrontController
}

// xdebugDebugRequestTimeout is what a site gets while its PHP version runs
// Xdebug in debug mode. A request stopped at a breakpoint sends nginx nothing,
// so the 60s default answers 504 over a session that is still perfectly alive,
// and the gateway error is what the user sees instead of their breakpoint.
const xdebugDebugRequestTimeout = 3600

// xdebugDebugs reports whether an xdebug.mode value turns on step debugging.
// The value is a comma-separated set, so "develop,debug" debugs as well.
func xdebugDebugs(mode string) bool {
	for _, m := range strings.Split(mode, ",") {
		if strings.TrimSpace(m) == "debug" {
			return true
		}
	}
	return false
}

// phpShort converts "8.4" → "84".
func phpShort(version string) string {
	return strings.ReplaceAll(version, ".", "")
}

// profilerEnabled reports the global SPX profiler toggle. Vhosts inject
// SPX_ENABLED into FPM requests only when this is on.
func profilerEnabled() bool {
	cfg, err := config.LoadGlobal()
	return err == nil && cfg.IsProfilerEnabled()
}

// pageInjectConf renders one </head> injection for browser logs and the site's
// page plugins (nginx rewrites it once), plus the locations handing them to
// lerd-ui with the site in headers nginx sets. Empty leaves the page alone.
func pageInjectConf(siteName, branch, instance string) string {
	site, err := config.FindSite(siteName)
	if err != nil || site == nil {
		return ""
	}
	var tags, blocks string
	headers := fmt.Sprintf(`
        proxy_http_version 1.1;
        proxy_set_header X-Lerd-Site "%s";
        proxy_set_header X-Lerd-Branch "%s";
        proxy_set_header X-Lerd-Instance "%s";
        proxy_set_header X-Lerd-Host $host;`, siteName, branch, instance)

	if cfg, err := config.LoadGlobal(); err == nil && cfg.IsDumpsEnabled() && config.BrowserLogsFor(*site).Enabled {
		path := config.BrowserLogsPath
		// The script tag carries the id of the request that served the page, and a
		// page on another origin may read it off a response, so the browser's
		// events link to the PHP request behind them.
		tags += fmt.Sprintf(`<script src="%s.js" data-rid="$upstream_http_x_lerd_rid"></script>`, path)
		blocks += "\n    add_header Access-Control-Expose-Headers X-Lerd-Rid always;\n"
		for _, suffix := range []string{"", ".js"} {
			blocks += fmt.Sprintf(`
    location = %[1]s%[2]s {
        access_log off;
        client_max_body_size 64k;
        proxy_pass %[3]s%[1]s%[2]s;%[4]s
    }
`, path, suffix, lerdUIUpstream(), headers)
		}
	}

	if names := pagePlugins(site); len(names) > 0 {
		for _, name := range names {
			tags += fmt.Sprintf(`<script src="%s%s/page.js" defer></script>`, plugins.PagePath, name)
		}
		blocks += fmt.Sprintf(`
    location ^~ %s {
        access_log off;
        client_max_body_size 1m;
        proxy_pass %s;%s
    }
`, plugins.PagePath, lerdUIUpstream(), headers)
	}

	if tags == "" {
		return ""
	}
	return fmt.Sprintf(`
    sub_filter '</head>' '%s</head>';
    sub_filter_once on;`, tags) + blocks
}

// pagePlugins is the site's switched-on page plugins that are still installed
// and still ship a page script, in the order the site lists them.
func pagePlugins(site *config.Site) []string {
	var out []string
	for _, name := range site.PagePlugins {
		if p, err := plugins.Find(name); err == nil && p.UI != nil && p.UI.PageScript != "" {
			out = append(out, name)
		}
	}
	return out
}

// resolvePublicDir returns the document root subdirectory for a site, resolved
// from the project, the registry and the framework definition alike.
func resolvePublicDir(site config.Site) string {
	return config.PublicDirFor(site)
}

// serverNamesWithWildcards returns a space-separated list of all domains plus
// a *.domain wildcard for each, so subdomains are routed to the site too.
// Worktree subdomains take priority because they have their own vhost with an
// exact server_name (nginx prefers exact over wildcard).
func serverNamesWithWildcards(domains []string) string {
	var parts []string
	for _, d := range domains {
		parts = append(parts, d, "*."+d)
	}
	return strings.Join(parts, " ")
}

// writeSiteConf writes a rendered vhost into conf.d under name.
func writeSiteConf(name string, rendered []byte) error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	if err := ensureNativeUpstreamsFor(rendered); err != nil {
		return err
	}
	confPath := filepath.Join(config.NginxConfD(), name)
	config.GuardRealWrite(confPath)
	return writeConf(confPath, rendered)
}

// renderFPMVhost renders the vhost for a site served by fastcgi, over HTTP or,
// with ssl set, HTTPS. Both are the same document root, upstream and framework
// snippet; only the template and the certificate differ.
func renderFPMVhost(site config.Site, phpVersion string, ssl bool) ([]byte, error) {
	return renderFPMVhostAs(site, phpVersion, ssl, nil)
}

// renderFPMVhostAs is renderFPMVhost for one instance of the site when inst is
// set: the instance's domains and name, under the site's certificate.
func renderFPMVhostAs(site config.Site, phpVersion string, ssl bool, inst *config.Instance) ([]byte, error) {
	name := "vhost.conf.tmpl"
	if ssl {
		name = "vhost-ssl.conf.tmpl"
	}
	tmplData, err := GetTemplate(name)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(strings.TrimSuffix(name, ".conf.tmpl")).Parse(string(tmplData))
	if err != nil {
		return nil, err
	}

	publicDir := resolvePublicDir(site)
	proxies := detectSiteProxies(site, inst)
	devBase, devPort := detectSiteDevServer(site)
	fpmContainer, fpmPort := fpmUpstream(&site, phpVersion)
	frameworkNginx, frameworkFastCGI := resolveFrameworkNginx(site, publicDir, fpmContainer)
	data := VhostData{
		Domain:           site.PrimaryDomain(),
		ServerNames:      serverNamesWithWildcards(site.Domains),
		Path:             site.Path,
		PHPVersion:       phpVersion,
		PHPVersionShort:  phpShort(phpVersion),
		FPMContainer:     fpmContainer,
		FPMPort:          fpmPort,
		PublicDir:        publicDir,
		Proxies:          proxies,
		UpstreamHost:     hostProxyUpstream(),
		DevServerBase:    devBase,
		DevServerPort:    devPort,
		LerdSite:         site.Name,
		Profiling:        profilerEnabled(),
		RequestTimeout:   resolveRequestTimeout(site.Path, phpVersion),
		FrameworkNginx:   frameworkNginx,
		FrameworkFastCGI: frameworkFastCGI,
		FrontController:  resolveFrontController(site),
	}
	if inst != nil {
		data.Domain = inst.PrimaryDomain()
		data.ServerNames = serverNamesWithWildcards(inst.Domains)
		data.LerdInstance = inst.Name
	}
	data.PageInjectConf = pageInjectConf(site.Name, "", data.LerdInstance)
	if ssl {
		data.CertDomain = site.PrimaryDomain()
	}
	return renderVhost(tmpl, data)
}

// GenerateVhost renders the HTTP vhost template and writes it to conf.d.
func GenerateVhost(site config.Site, phpVersion string) error {
	rendered, err := renderServedFPMVhost(site, phpVersion, false)
	if err != nil {
		return err
	}
	if err := writeSiteConf(site.PrimaryDomain()+".conf", keepWaking(site, rendered)); err != nil {
		return err
	}
	syncSubVhosts(site, phpVersion, false)
	return nil
}

// GenerateSSLVhost renders the SSL vhost template and writes it to conf.d.
func GenerateSSLVhost(site config.Site, phpVersion string) error {
	rendered, err := renderServedFPMVhost(site, phpVersion, true)
	if err != nil {
		return err
	}
	if err := writeSiteConf(site.PrimaryDomain()+"-ssl.conf", keepWaking(site, rendered)); err != nil {
		return err
	}
	syncSubVhosts(site, phpVersion, true)
	return nil
}

// siteWaitsOnSleepingService is the seam keepWaking asks through.
var siteWaitsOnSleepingService = config.SiteWaitsOnSleepingService

// keepWaking returns the waking vhost instead of the real one while a service
// the site needs is asleep. Every path that rewrites a site's vhost (install,
// secure, a PHP switch) goes through here, and handing back the real vhost
// then would send the next request to an app whose database is down.
func keepWaking(site config.Site, rendered []byte) []byte {
	if !siteWaitsOnSleepingService(site.Name) {
		return rendered
	}
	return []byte(landingVhostConf(withInstanceDomains(site), config.PausedDir(), "waking.html"))
}

// InstallSSLVhost moves the -ssl.conf every Generate*SSLVhost writes onto the
// served <domain>.conf, since conf.d's glob would load both. One rename, so a
// reload never finds the served file missing.
func InstallSSLVhost(domain string) error {
	confD := config.NginxConfD()
	return os.Rename(filepath.Join(confD, domain+"-ssl.conf"), filepath.Join(confD, domain+".conf"))
}

// renderContainerVhost renders the vhost for a site nginx reverse-proxies to a
// container, which is FrankenPHP and custom-container sites alike: only the
// container name, the port and whether the backend speaks TLS differ.
func renderContainerVhost(site config.Site, container string, port int, backendSSL, ssl bool) ([]byte, error) {
	name := "vhost-custom.conf.tmpl"
	if ssl {
		name = "vhost-custom-ssl.conf.tmpl"
	}
	tmplData, err := GetTemplate(name)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(strings.TrimSuffix(name, ".conf.tmpl")).Parse(string(tmplData))
	if err != nil {
		return nil, err
	}

	if site.IsFrankenPHP() && OnHost() {
		// The host's nginx cannot resolve the container, so it goes to its loopback port.
		hostPort, err := frankenPHPHostPortFn(site.Name)
		if err != nil {
			return nil, fmt.Errorf("publishing %s on a loopback port for the host's nginx: %w", site.Name, err)
		}
		container, port = "127.0.0.1", hostPort
	}
	devBase, devPort := detectSiteDevServer(site)
	data := VhostData{
		Domain:          site.PrimaryDomain(),
		ServerNames:     serverNamesWithWildcards(site.Domains),
		CustomContainer: container,
		CustomPort:      port,
		BackendSSL:      backendSSL,
		UpstreamHost:    hostProxyUpstream(),
		DevServerBase:   devBase,
		DevServerPort:   devPort,
		RequestTimeout:  resolveRequestTimeout(site.Path, site.PHPVersion),
	}
	data.PageInjectConf = pageInjectConf(site.Name, "", "")
	if ssl {
		data.CertDomain = site.PrimaryDomain()
	}
	return renderVhost(tmpl, data)
}

// writeNonFPMConf writes the vhost of a site not served by FPM, which drops any
// worker subdomain vhost it had as an FPM site: only that shape serves them.
func writeNonFPMConf(site config.Site, name string, rendered []byte) error {
	removeSubVhosts(site.PrimaryDomain())
	return writeSiteConf(name, rendered)
}

// frankenPHPHostPortFn is a seam so a test claims no port in the developer's registry.
var frankenPHPHostPortFn = podman.FrankenPHPHostPort

// GenerateFrankenPHPVhost renders the HTTP vhost template for a FrankenPHP
// site. Nginx reverse-proxies to the per-site lerd-fp-<name>:8000 container
// using the shared custom-container template.
func GenerateFrankenPHPVhost(site config.Site) error {
	rendered, err := renderContainerVhost(site, podman.FrankenPHPContainerName(site.Name), podman.FrankenPHPPort, false, false)
	if err != nil {
		return err
	}
	return writeNonFPMConf(site, site.PrimaryDomain()+".conf", rendered)
}

// GenerateFrankenPHPSSLVhost renders the HTTPS vhost template for a FrankenPHP site.
func GenerateFrankenPHPSSLVhost(site config.Site) error {
	rendered, err := renderContainerVhost(site, podman.FrankenPHPContainerName(site.Name), podman.FrankenPHPPort, false, true)
	if err != nil {
		return err
	}
	return writeNonFPMConf(site, site.PrimaryDomain()+"-ssl.conf", rendered)
}

// GenerateCustomVhost renders the HTTP vhost template for a custom container
// site and writes it to conf.d. Nginx reverse-proxies to the container instead
// of using fastcgi_pass.
func GenerateCustomVhost(site config.Site) error {
	rendered, err := renderContainerVhost(site, podman.CustomContainerName(site.Name), site.ContainerPort, site.ContainerSSL, false)
	if err != nil {
		return err
	}
	return writeNonFPMConf(site, site.PrimaryDomain()+".conf", rendered)
}

// GenerateCustomSSLVhost renders the SSL vhost template for a custom container
// site and writes it to conf.d.
func GenerateCustomSSLVhost(site config.Site) error {
	rendered, err := renderContainerVhost(site, podman.CustomContainerName(site.Name), site.ContainerPort, site.ContainerSSL, true)
	if err != nil {
		return err
	}
	return writeNonFPMConf(site, site.PrimaryDomain()+"-ssl.conf", rendered)
}

// hostProxyUpstream returns the host address nginx proxies a host-proxy site to.
// macOS resolves host.containers.internal via gvproxy; on Linux we reuse the
// routable gateway IP the probe cached in the hosts file (pure read, no podman).
func hostProxyUpstream() string {
	if platform.Current.UsesMachineVM {
		return "host.containers.internal"
	}
	if ip := podman.ReadHostGatewayFromFile(); ip != "" {
		return ip
	}
	return "host.containers.internal"
}

// GenerateHostProxyVhost renders the HTTP vhost for a host-proxy site and writes
// it to conf.d. Nginx reverse-proxies to a process on the host instead of a
// container.
func GenerateHostProxyVhost(site config.Site) error {
	return generateHostProxyVhost(site, "vhost-hostproxy.conf.tmpl", site.PrimaryDomain()+".conf", false)
}

// GenerateHostProxySSLVhost renders the SSL vhost for a host-proxy site and
// writes it to conf.d/<domain>-ssl.conf.
func GenerateHostProxySSLVhost(site config.Site) error {
	return generateHostProxyVhost(site, "vhost-hostproxy-ssl.conf.tmpl", site.PrimaryDomain()+"-ssl.conf", true)
}

func generateHostProxyVhost(site config.Site, tmplName, confName string, ssl bool) error {
	rendered, err := renderHostProxyVhost(site, tmplName, ssl)
	if err != nil {
		return err
	}
	return writeNonFPMConf(site, confName, rendered)
}

// renderHostProxyVhost renders the vhost for a site nginx proxies to a process
// on the host rather than to a container.
func renderHostProxyVhost(site config.Site, tmplName string, ssl bool) ([]byte, error) {
	tmplData, err := GetTemplate(tmplName)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(tmplName).Parse(string(tmplData))
	if err != nil {
		return nil, err
	}

	data := VhostData{
		Domain:         site.PrimaryDomain(),
		ServerNames:    serverNamesWithWildcards(site.Domains),
		UpstreamHost:   hostProxyUpstream(),
		UpstreamPort:   site.HostPort,
		BackendSSL:     site.HostSSL,
		RequestTimeout: resolveRequestTimeout(site.Path, ""),
	}
	data.PageInjectConf = pageInjectConf(site.Name, "", "")
	data.BuildPage, data.BuildPath = buildPage(site.Path)
	compiledTimeouts(&data, site.Framework, site.Path)
	// Its workers run on the host too, so a worker's server and Vite are
	// routed on the site's domain the way a PHP site's are.
	data.Proxies = detectSiteProxies(site, nil)
	data.DevServerBase, data.DevServerPort = detectSiteDevServer(site)
	if ssl {
		data.CertDomain = site.PrimaryDomain()
	}
	return renderVhost(tmpl, data)
}

// compiledTimeouts gives a server on a socket lerd holds time for a short
// rebuild: its port accepts throughout, so a request waits instead of failing.
// A server that binds for itself refuses at once and gains nothing from it.
func compiledTimeouts(data *VhostData, framework, path string) {
	fw, ok := config.GetFrameworkForDirLocal(framework, path)
	if !ok || fw == nil {
		return
	}
	if inherit, _ := fw.DevServer.InheritsSocket(path); !inherit {
		return
	}
	data.RequestTimeout = max(data.RequestTimeout, 120)
	// nginx caps a connect timeout near 75 seconds.
	data.ConnectTimeout = 75
}

// BuildPagePath is the lerd-ui endpoint a compiled dev server's vhost asks for
// its build page while the server's port does not answer.
const BuildPagePath = "/_lerd/build"

// buildPage returns the lerd-ui upstream and quoted checkout every host-proxy
// vhost hands its 502 and 504 to; lerd-ui reads the definition per request.
// A path nginx would read a variable out of keeps nginx's own 502.
func buildPage(path string) (upstream, quotedPath string) {
	if strings.ContainsAny(path, "$\n\r") {
		return "", ""
	}
	// A named location may not give proxy_pass a URI; the rewrite sets it.
	return lerdUIUpstream(), nginxQuote(path)
}

// GenerateWorktreeVhostFor picks GenerateWorktreeSSLVhost or GenerateWorktreeVhost
// based on the secured flag, so callers (scanWorktrees, syncWorktree,
// migrateWorktreeVhosts) don't repeat the if/else around the two
// underlying generators. parentDomain is consulted only on the SSL path.
// siteName + branch are forwarded so the worktree's PHP requests get tagged
// with LERD_SITE / LERD_BRANCH for dump grouping.
func GenerateWorktreeVhostFor(domain, path, phpVersion, parentDomain, siteName, branch string, secured bool) error {
	if secured {
		return GenerateWorktreeSSLVhost(domain, path, phpVersion, parentDomain, siteName, branch)
	}
	return GenerateWorktreeVhost(domain, path, phpVersion, siteName, branch)
}

// worktreeSite rebases the parent site onto the worktree checkout: same
// framework and public_dir, but rooted at the worktree's path and domain, so
// everything derived from it (document root, framework nginx block) resolves
// against the branch's own files. An unregistered parent yields a bare site,
// which falls back to the shared FPM container and a "public" root.
func worktreeSite(domain, path, siteName string) config.Site {
	site := config.Site{Name: siteName, Domains: []string{domain}, Path: path}
	if parent, _ := config.FindSite(siteName); parent != nil {
		site = *parent
		site.Path = path
		site.Domains = []string{domain}
	}
	return site
}

// worktreeVhostConfig resolves the framework-dependent parts of a worktree
// vhost, the same parts the main-site generators resolve for the parent.
func worktreeVhostConfig(domain, path, phpVersion, siteName string) (publicDir, fpmContainer, frameworkNginx, frameworkFastCGI string, fpmPort int) {
	site := worktreeSite(domain, path, siteName)
	publicDir = resolvePublicDir(site)
	fpmContainer, fpmPort = fpmUpstream(&site, phpVersion)
	frameworkNginx, frameworkFastCGI = resolveFrameworkNginx(site, publicDir, fpmContainer)
	return publicDir, fpmContainer, frameworkNginx, frameworkFastCGI, fpmPort
}

// hostServedBySite reports whether a registered site or one of its workers owns
// host. Callers rebuild worktree vhosts from every checkout on disk, so this is
// where a worktree on a reserved label is kept off the host.
func hostServedBySite(host string) bool {
	_, err := config.FindSiteByHost(host)
	return err == nil
}

// writeConfD writes a rendered vhost to conf.d/<domain>.conf.
func writeConfD(domain string, rendered []byte) error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	if err := ensureNativeUpstreamsFor(rendered); err != nil {
		return err
	}
	confPath := filepath.Join(config.NginxConfD(), domain+".conf")
	config.GuardRealWrite(confPath)
	return writeConf(confPath, rendered)
}

// GenerateWorktreeVhost renders the HTTP vhost template for a worktree checkout
// and writes it to conf.d/<domain>.conf.
func GenerateWorktreeVhost(domain, path, phpVersion, siteName, branch string) error {
	return writeWorktreeVhost("vhost.conf.tmpl", domain, path, phpVersion, "", siteName, branch)
}

// GenerateWorktreeSSLVhost renders the SSL vhost template for a worktree checkout,
// reusing the parent site's wildcard certificate (*.parentDomain).
func GenerateWorktreeSSLVhost(domain, path, phpVersion, parentDomain, siteName, branch string) error {
	return writeWorktreeVhost("vhost-ssl.conf.tmpl", domain, path, phpVersion, parentDomain, siteName, branch)
}

// writeWorktreeVhost renders one of the PHP vhost templates for a worktree and
// writes it to conf.d/<domain>.conf. certDomain is empty for plain HTTP.
func writeWorktreeVhost(tmplName, domain, path, phpVersion, certDomain, siteName, branch string) error {
	if hostServedBySite(domain) {
		return nil
	}
	tmplData, err := GetTemplate(tmplName)
	if err != nil {
		return err
	}

	tmpl, err := template.New(tmplName).Parse(string(tmplData))
	if err != nil {
		return err
	}

	publicDir, fpmContainer, frameworkNginx, frameworkFastCGI, fpmPort := worktreeVhostConfig(domain, path, phpVersion, siteName)
	devBase, devPort := detectWorktreeDevServer(siteName, path)
	data := VhostData{
		Domain:           domain,
		ServerNames:      domain + " *." + domain,
		Path:             path,
		PHPVersion:       phpVersion,
		PHPVersionShort:  phpShort(phpVersion),
		FPMContainer:     fpmContainer,
		FPMPort:          fpmPort,
		CertDomain:       certDomain,
		PublicDir:        publicDir,
		LerdSite:         siteName,
		LerdBranch:       branch,
		UpstreamHost:     hostProxyUpstream(),
		DevServerBase:    devBase,
		DevServerPort:    devPort,
		Profiling:        profilerEnabled(),
		RequestTimeout:   resolveRequestTimeout(path, phpVersion),
		FrameworkNginx:   frameworkNginx,
		FrameworkFastCGI: frameworkFastCGI,
		FrontController:  resolveFrontController(worktreeSite(domain, path, siteName)),
	}
	data.PageInjectConf = pageInjectConf(siteName, branch, "")

	rendered, err := renderVhost(tmpl, data)
	if err != nil {
		return err
	}
	if parent, _ := config.FindSite(siteName); parent != nil {
		// A worktree whose units would be another's serves no instance.
		if insts := servedInstances(*parent); len(insts) > 0 && !parent.WorktreeInstanceClash(path).Taken() {
			return writeWorktreeInstanceVhosts(tmpl, data, rendered, *parent, insts)
		}
	}
	removeInstanceVhosts(domain)
	return writeConfD(domain, rendered)
}

// GenerateWorktreeHostProxyVhostFor renders a worktree's host-proxy vhost: nginx
// reverse-proxies the worktree domain to the dev server running on the host at
// upstreamPort (the worktree's own port). The HTTP/SSL choice mirrors
// GenerateWorktreeVhostFor, and the SSL variant reuses the parent's wildcard
// cert (*.parentDomain) just like the PHP worktree path.
func GenerateWorktreeHostProxyVhostFor(domain, path, parentDomain string, upstreamPort int, backendSSL, secured bool) error {
	data := VhostData{
		Domain:         domain,
		ServerNames:    domain + " *." + domain,
		UpstreamHost:   hostProxyUpstream(),
		UpstreamPort:   upstreamPort,
		BackendSSL:     backendSSL,
		RequestTimeout: resolveRequestTimeout(path, ""),
	}
	data.BuildPage, data.BuildPath = buildPage(path)
	if parent, err := config.FindSiteByDomain(parentDomain); err == nil && parent != nil {
		compiledTimeouts(&data, parent.Framework, path)
		data.DevServerBase, data.DevServerPort = detectWorktreeDevServer(parent.Name, path)
	}
	tmplName := "vhost-hostproxy.conf.tmpl"
	if secured {
		tmplName = "vhost-hostproxy-ssl.conf.tmpl"
		data.CertDomain = parentDomain
	}

	tmplData, err := GetTemplate(tmplName)
	if err != nil {
		return err
	}
	tmpl, err := template.New(tmplName).Parse(string(tmplData))
	if err != nil {
		return err
	}
	rendered, err := renderVhost(tmpl, data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	if err := ensureNativeUpstreamsFor(rendered); err != nil {
		return err
	}
	config.GuardRealWrite(filepath.Join(config.NginxConfD(), domain+".conf"))
	return writeConf(filepath.Join(config.NginxConfD(), domain+".conf"), rendered)
}

// landingVhostConf renders a minimal vhost for site that serves htmlFile (read
// from pausedDir) for every path. Shared by the paused and the idle-waking
// landing pages. Secured sites get an 80->443 redirect plus a TLS server block;
// plain sites a single 80 server.
func landingVhostConf(site config.Site, pausedDir, htmlFile string) string {
	return landingVhostConfFor(serverNamesWithWildcards(site.Domains), site.PrimaryDomain(), site.Secured, pausedDir, htmlFile)
}

// landingVhostConfFor is landingVhostConf for server names under a certificate
// of another domain's, as a worktree serves under its parent's.
func landingVhostConfFor(serverNames, certDomain string, secured bool, pausedDir, htmlFile string) string {
	location := fmt.Sprintf(`    location / {
        try_files /%s =503;
        default_type text/html;
    }`, htmlFile)
	if htmlFile == "waking.html" {
		location = wakeHoldLocations()
	}
	if secured {
		return fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name %s;
    return 302 https://%s$request_uri;
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name %s;
    ssl_certificate /etc/nginx/certs/%s.crt;
    ssl_certificate_key /etc/nginx/certs/%s.key;
    root %s;
%s
}
`, serverNames, httpsRedirectHost(), serverNames, certDomain, certDomain, nginxQuote(pausedDir), location)
	}
	return fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name %s;
    root %s;
%s
}
`, serverNames, nginxQuote(pausedDir), location)
}

// lerdUIUpstream is lerd-ui as nginx reaches it: its unix socket on Linux, and
// on macOS host.containers.internal, since the VM cannot reach a host socket.
// Without a path, proxy_pass hands lerd-ui the request URI unchanged.
func lerdUIUpstream() string {
	if platform.Current.UsesMachineVM {
		return "http://host.containers.internal:7073"
	}
	return "http://unix:" + config.UISocketPath() + ":"
}

// WakeHoldPath is the lerd-ui endpoint a waking vhost hands each request to.
const WakeHoldPath = "/_lerd/wake"

// wakeHoldLocations holds a request to a sleeping site in lerd-ui until the
// site is back, then lerd-ui sends it on to the app and returns the app's own
// response, so any client, a webhook or an API call as much as a browser, gets
// its answer in the time the wake takes. The method and body travel with it.
// Only a failure of the hold itself answers 599, the one code turned into the
// static waking page, so the app's own errors reach the client untouched.
func wakeHoldLocations() string {
	upstream := lerdUIUpstream() + WakeHoldPath
	return fmt.Sprintf(`    location / {
        # Held requests are not the app's; the hold reports the activity itself.
        access_log off;
        # Without it nginx swaps only the matched "/" for the hold path, so a
        # deep link would reach lerd-ui as /_lerd/wake<path> and miss the hold.
        rewrite ^ %s? break;
        proxy_pass %s;
        proxy_http_version 1.1;
        proxy_set_header X-Lerd-Wake-Host $host;
        proxy_set_header X-Lerd-Wake-Uri $request_uri;
        proxy_set_header X-Lerd-Wake-Scheme $scheme;
        proxy_read_timeout 90s;
        proxy_intercept_errors on;
        error_page 502 504 599 = @waking;
    }
    location @waking {
        try_files /waking.html =503;
        default_type text/html;
    }`, WakeHoldPath, upstream)
}

// writeLandingVhost writes site's static-page vhost (serving htmlFile) to
// conf.d/<domain>.conf and, for secured sites, removes the separate -ssl.conf so
// nginx stops routing HTTPS to the real backend while the page is up.
func writeLandingVhost(site config.Site, htmlFile string) error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	conf := landingVhostConf(withInstanceDomains(site), config.PausedDir(), htmlFile)
	confPath := filepath.Join(config.NginxConfD(), site.PrimaryDomain()+".conf")
	config.GuardRealWrite(confPath)
	if err := writeConf(confPath, []byte(conf)); err != nil {
		return err
	}
	if site.Secured {
		_ = os.Remove(filepath.Join(config.NginxConfD(), site.PrimaryDomain()+"-ssl.conf"))
	}
	removeSubVhosts(site.PrimaryDomain())
	return nil
}

// GeneratePausedVhost writes a minimal nginx vhost that serves the static paused
// landing page for the given site. For secured sites it also adds the HTTPS block
// so the redirect and TLS still work while the site is paused.
func GeneratePausedVhost(site config.Site) error {
	return writeLandingVhost(site, "paused.html")
}

// GenerateWakingVhost swaps an idle-suspended host-proxy site's vhost to the
// auto-refreshing "waking up" page. A request to a sleeping site then wakes its
// dev server (the access hit drives idle-resume) and the page reloads onto the
// live app, instead of nginx returning 502 from proxying to the stopped server.
func GenerateWakingVhost(site config.Site) error {
	return writeLandingVhost(site, "waking.html")
}

// GeneratePausedWorktreeVhost writes a paused nginx vhost for a worktree domain.
// certDomain is the parent site's domain whose cert files back the wildcard.
func GeneratePausedWorktreeVhost(domain, certDomain, pausedDir string, secured bool) error {
	if hostServedBySite(domain) {
		return nil
	}
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	names := strings.Join(append([]string{domain}, pausedWorktreeInstanceHosts(domain, certDomain)...), " ")

	var conf string
	if secured {
		conf = fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name %s;
    return 302 https://%s$request_uri;
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name %s;
    ssl_certificate /etc/nginx/certs/%s.crt;
    ssl_certificate_key /etc/nginx/certs/%s.key;
    root %s;
    location / {
        try_files /paused.html =503;
        default_type text/html;
    }
}
`, names, httpsRedirectHost(), names, certDomain, certDomain, nginxQuote(pausedDir))
	} else {
		conf = fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name %s;
    root %s;
    location / {
        try_files /paused.html =503;
        default_type text/html;
    }
}
`, names, nginxQuote(pausedDir))
	}

	confPath := filepath.Join(config.NginxConfD(), domain+".conf")
	config.GuardRealWrite(confPath)
	return writeConf(confPath, []byte(conf))
}

// RemoveVhost deletes the vhost config files for the given domain.
func RemoveVhost(domain string) error {
	confD := config.NginxConfD()
	for _, suffix := range []string{".conf", "-ssl.conf"} {
		path := filepath.Join(confD, domain+suffix)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	removeSubVhosts(domain)
	return nil
}

// proxyVhostData is the template data for vhost-proxy.conf.tmpl.
type proxyVhostData struct {
	Domain         string
	UpstreamHost   string
	UpstreamPort   int
	RequestTimeout int
	// CORS answers the browser preflight on this domain, and CORSOrigin is the
	// nginx regex deciding which origins are answered for.
	CORS       bool
	CORSOrigin string
}

func (proxyVhostData) HTTPSRedirectHost() string { return httpsRedirectHost() }

// tldLabel is what a TLD may look like before it is interpolated into the CORS
// origin regex. It comes from user config, and a value that was never a TLD
// would otherwise build a pattern matching more than the hosts lerd serves.
var tldLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?$`)

// corsOriginPattern builds the regex matching every origin lerd serves: any host
// under the configured TLD, on either scheme, with or without an explicit port,
// since nginx's own ports are configurable. Reflecting these rather than
// answering "*" keeps a page on the open internet from reading a local service.
func corsOriginPattern(tld string) string {
	if !tldLabel.MatchString(tld) {
		tld = "test"
	}
	return `^https?://[^/]+\.` + strings.ReplaceAll(tld, ".", `\.`) + `(:[0-9]+)?$`
}

// renderProxyVhost is renderVhost for the LAN proxy template, which carries its
// own smaller data type. Same rule: nothing substituted may end its directive.
func renderProxyVhost(tmpl *template.Template, data proxyVhostData) ([]byte, error) {
	for name, v := range map[string]string{"domain": data.Domain, "upstream host": data.UpstreamHost} {
		if i := strings.IndexAny(v, nginxValueForbidden); i >= 0 {
			return nil, fmt.Errorf("nginx %s %q contains %q, which would end the directive it lands in", name, v, string(v[i]))
		}
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// GenerateProxyVhost renders vhost-proxy.conf.tmpl and writes conf.d/{domain}.conf.
func GenerateProxyVhost(domain, upstreamHost string, upstreamPort int) error {
	tmplData, err := GetTemplate("vhost-proxy.conf.tmpl")
	if err != nil {
		return err
	}

	tmpl, err := template.New("vhost-proxy").Parse(string(tmplData))
	if err != nil {
		return err
	}

	data := proxyVhostData{
		Domain:         domain,
		UpstreamHost:   upstreamHost,
		UpstreamPort:   upstreamPort,
		RequestTimeout: resolveRequestTimeout("", ""),
	}

	rendered, err := renderProxyVhost(tmpl, data)
	if err != nil {
		return err
	}

	return writeConfD(domain, rendered)
}

// GenerateServiceProxyVhost writes the vhost that serves a service on its own
// domain: HTTP when ssl is false, HTTPS with an HTTP redirect in front when it
// is. It is the plain proxy vhost with TLS, kept separate so the LAN proxy above
// keeps its narrower shape. cors additionally answers the browser preflight, for
// a service a page talks to directly rather than through the app.
func GenerateServiceProxyVhost(domain, upstreamHost string, upstreamPort int, ssl, cors bool) error {
	if !ssl {
		return GenerateProxyVhost(domain, upstreamHost, upstreamPort)
	}
	tmplData, err := GetTemplate("vhost-proxy-ssl.conf.tmpl")
	if err != nil {
		return err
	}
	tmpl, err := template.New("vhost-proxy-ssl").Parse(string(tmplData))
	if err != nil {
		return err
	}
	rendered, err := renderProxyVhost(tmpl, proxyVhostData{
		Domain:         domain,
		UpstreamHost:   upstreamHost,
		UpstreamPort:   upstreamPort,
		RequestTimeout: resolveRequestTimeout("", ""),
		CORS:           cors,
		CORSOrigin:     corsOriginPattern(config.EffectiveTLD()),
	})
	if err != nil {
		return err
	}
	return writeConfD(domain, rendered)
}

// ErrNotRunning reports that lerd-nginx is down, so there is no process to
// signal. The on-disk config is still authoritative: whoever starts nginx next
// reads it. Callers that only need the config correct (the install reconcile,
// which starts nginx later in the same run) treat this as benign.
var ErrNotRunning = errors.New("lerd-nginx is not running")

var (
	containerRunningFn = func(unit string) (bool, bool) {
		if OnHost() {
			return hostRunning()
		}
		return podman.ContainerRunningKnown(unit)
	}
	reloadExecFn = func() error {
		if OnHost() {
			_, err := hostNginx("-s", "reload")
			return err
		}
		_, err := podman.Run("exec", podman.WebServerUnit, "nginx", "-s", "reload")
		return err
	}
	configTestFn   = Test
	restartNginxFn = func() error { return podman.RestartUnit(podman.WebServerUnit) }
	// restartReadyTimeout is how long a restarted lerd-nginx gets to answer a reload.
	restartReadyTimeout = 20 * time.Second
)

// Reload signals nginx to reload its configuration. A failed signal is
// classified after the fact rather than pre-checked, so the common path costs
// no extra inspect and a genuine podman failure is never mistaken for a
// stopped container.
// reloadedMarker is touched after every successful reload, so another process
// can tell whether nginx has picked up a vhost written before it.
func reloadedMarker() string { return filepath.Join(config.RunDir(), "nginx-reloaded") }

func markReloaded() {
	if err := os.MkdirAll(config.RunDir(), 0755); err == nil {
		_ = os.WriteFile(reloadedMarker(), nil, 0644)
	}
}

// ServesVhostWrittenAt reports whether nginx has reloaded since a vhost file
// was last written at mod, i.e. whether it is serving that file yet.
func ServesVhostWrittenAt(mod time.Time) bool {
	st, err := os.Stat(reloadedMarker())
	return err == nil && !st.ModTime().Before(mod)
}

func Reload() error {
	err := reloadOnce()
	// On macOS conf.d reaches nginx over the VM's shared folder, which reports a
	// file just renamed over as missing for a moment after the rename.
	if err != nil && strings.Contains(err.Error(), "No such file or directory") {
		time.Sleep(time.Second)
		err = reloadOnce()
	}
	return withConfigDiagnostics(err)
}

func reloadOnce() error {
	err := reloadExecFn()
	if err == nil {
		markReloaded()
		return nil
	}
	// Only a stop podman confirmed counts: callers treat ErrNotRunning as benign,
	// so an unreachable podman has to surface as the reload failure it is.
	if running, known := containerRunningFn(podman.WebServerUnit); known && !running {
		return ErrNotRunning
	}
	if !OnHost() && strings.Contains(err.Error(), `open() "/etc/nginx/nginx.conf" failed (2: No such file or directory)`) {
		return restartForLostConf()
	}
	return err
}

// restartForLostConf restarts a lerd-nginx started before nginx.conf was replaced
// by a rename, which its mount lost. A restart only counts once the new nginx
// answers a reload, which it cannot do down or on a config it rejects.
func restartForLostConf() error {
	if err := restartNginxFn(); err != nil {
		return fmt.Errorf("restarting lerd-nginx, which lost nginx.conf: %w", err)
	}
	deadline := time.Now().Add(restartReadyTimeout)
	for {
		err := reloadExecFn()
		if err == nil {
			markReloaded()
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("lerd-nginx did not come back after a restart: %w", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// withConfigDiagnostics appends nginx -t output to a reload that failed for a
// reason other than a stopped container. podman reports only the exit status,
// which never says which line nginx objected to, and a definition from a newer
// store can ship a directive this build has no module for. Applied once per
// call rather than inside the retry loop, where an exec per attempt would
// stretch the caller's timeout well past what it asked for.
func withConfigDiagnostics(err error) error {
	if err == nil || errors.Is(err, ErrNotRunning) {
		return err
	}
	if out, _ := configTestFn(); out != "" {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return err
}

// ReloadWithRetry reloads nginx, retrying on failure for up to timeout. The cert
// file is now swapped in atomically, but the cert and key are still two separate
// renames, so a concurrent reissue (the watcher or UI reacting to the same site
// change) can momentarily pair a new cert with the old key. A reload that lands
// in that window crashes with "cannot load certificate"; retrying a beat later,
// once the swap has settled, succeeds. nginx keeps serving its previous config
// across a rejected reload, so retrying is safe. It returns once the previous
// workers have retired, since every caller reports a site change as live.
func ReloadWithRetry(timeout time.Duration) error {
	return reloadAndSettle(func() error {
		return withConfigDiagnostics(reloadWithRetry(reloadOnce, timeout))
	}, nginxWorkerPIDs, settleTimeout, time.Sleep)
}

func reloadWithRetry(reload func() error, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := reload()
		// A stopped nginx will not come back within the window; retrying only
		// stalls the caller for the full timeout before failing anyway.
		if err == nil || errors.Is(err, ErrNotRunning) {
			return err
		}
		if !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// Test runs `nginx -t` inside the lerd-nginx container and returns the
// combined stdout+stderr output along with the exit error. nginx writes its
// per-directive validation diagnostics to stderr, so the output is the
// useful payload regardless of success or failure, and callers should
// surface it as-is.
//
// The exec is bounded by a 10 second context so a paused/stuck container
// cannot wedge the calling HTTP handler indefinitely; nginx -t against a
// healthy container completes in well under a second. On timeout the
// returned error wraps context.DeadlineExceeded and the buffer carries
// whatever podman managed to emit before the deadline fired.
func Test() (string, error) {
	if OnHost() {
		return hostNginx("-t")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := podman.CmdContext(ctx, "exec", podman.WebServerUnit, "nginx", "-t")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := strings.TrimSpace(buf.String())
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("nginx -t timed out after 10s: %w", ctx.Err())
	}
	return out, err
}

// VhostRepair describes a single vhost that was repaired during pre-flight.
type VhostRepair struct {
	Domain string
	Reason string // "missing-cert" or "orphan-ssl"
}

// RepairVhosts performs pre-flight validation of nginx vhost configs before start.
// It fixes SSL vhosts that reference cert files that don't exist on the host:
//
//   - If the domain belongs to a registered site, the vhost is regenerated as
//     plain HTTP and the site registry is updated (Secured = false).
//   - If no matching site exists (orphan SSL vhost), the config is removed.
//
// Plain HTTP vhosts are left untouched even if they don't match any site — they
// are harmless and may belong to worktrees, parked sites, or ignored sites.
func RepairVhosts() []VhostRepair {
	certsDir := filepath.Join(config.CertsDir(), "sites")
	confDir := config.NginxConfD()
	entries, err := os.ReadDir(confDir)
	if err != nil {
		return nil
	}

	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}

	serviceDomains := map[string]bool{}
	for _, domain := range config.ServiceDomains() {
		serviceDomains[domain] = true
	}

	var repairs []VhostRepair
	dirty := false

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") {
			continue
		}
		// Skip internal configs (default catch-all, lerd dashboard proxy, native pools).
		if entry.Name() == "_default.conf" || entry.Name() == "lerd.localhost.conf" || entry.Name() == nativeUpstreamsFile {
			continue
		}
		// A service domain is served by no site, so the orphan rule below would
		// delete the vhost that makes it answer at all.
		if serviceDomains[strings.TrimSuffix(entry.Name(), ".conf")] {
			continue
		}

		confPath := filepath.Join(confDir, entry.Name())
		// A site is served from <domain>.conf, so a <domain>-ssl.conf beside it
		// is a half-installed render. Both name the same site, and stripping
		// only ".conf" would leave the sidecar matching none of them, so its
		// site could never be repaired — only deleted as an orphan.
		sidecar := strings.HasSuffix(entry.Name(), "-ssl.conf")
		domain := strings.TrimSuffix(entry.Name(), ".conf")
		if sidecar {
			domain = strings.TrimSuffix(entry.Name(), "-ssl.conf")
		}

		data, err := os.ReadFile(confPath)
		if err != nil {
			continue
		}

		// A sidecar whose certificate is fine is the second half of a render that
		// never finished: nginx loads it as a duplicate server block, sorts it
		// ahead of the served file and answers from it, so the site runs on
		// whatever was true when it was generated. Installing it is the step that
		// was skipped. A paused or idle-suspended site is serving a vhost lerd
		// swapped on purpose, so its sidecar waits for the site to come back.
		if sidecar && !hasMissingCert(string(data), certsDir) {
			if site, ok := securedServingSite(reg, domain); ok {
				if err := InstallSSLVhost(site.PrimaryDomain()); err == nil {
					repairs = append(repairs, VhostRepair{Domain: domain, Reason: "stranded-ssl"})
				}
			}
			continue
		}

		// Only act on vhosts with missing TLS certificates — those crash nginx.
		if !hasMissingCert(string(data), certsDir) {
			continue
		}

		repaired := false
		for i, site := range reg.Sites {
			// Ownership is the domain alone. Requiring the registry to also call
			// the site secured meant a site whose entry and whose file disagreed,
			// which is exactly what a half-finished unsecure leaves, read as
			// belonging to nobody and had the only vhost serving it deleted. An
			// ignored site is the one exception: it serves nothing by design, so
			// its file goes rather than coming back.
			if site.PrimaryDomain() != domain || site.Ignored {
				continue
			}
			// Regenerate as plain HTTP vhost.
			var regenErr error
			switch {
			case site.IsHostProxy():
				regenErr = GenerateHostProxyVhost(site)
			case site.IsCustomContainer():
				regenErr = GenerateCustomVhost(site)
			case site.IsFrankenPHP():
				regenErr = GenerateFrankenPHPVhost(site)
			default:
				regenErr = GenerateVhost(site, site.PHPVersion)
			}
			if regenErr != nil {
				continue
			}
			if site.Secured {
				reg.Sites[i].Secured = false
				dirty = true
			}
			repaired = true
			repairs = append(repairs, VhostRepair{Domain: domain, Reason: "missing-cert"})
			os.Remove(filepath.Join(certsDir, domain+".crt")) //nolint:errcheck
			os.Remove(filepath.Join(certsDir, domain+".key")) //nolint:errcheck
			// The HTTP render lands at <domain>.conf, so a sidecar is a
			// separate file nginx would go on loading and failing over.
			if sidecar {
				os.Remove(confPath) //nolint:errcheck
			}
			break
		}
		if !repaired {
			// No matching site — orphan SSL vhost with missing cert, remove it.
			os.Remove(confPath) //nolint:errcheck
			repairs = append(repairs, VhostRepair{Domain: domain, Reason: "orphan-ssl"})
		}
	}

	if dirty {
		config.SaveSites(reg) //nolint:errcheck
	}

	return repairs
}

// securedServingSite finds the registered site a sidecar belongs to, and only
// when that site is the one nginx should be serving its SSL vhost for: a site
// that is not secured, ignored, or paused is deliberately being served
// something else.
func securedServingSite(reg *config.SiteRegistry, domain string) (config.Site, bool) {
	for _, site := range reg.Sites {
		if site.PrimaryDomain() != domain {
			continue
		}
		if !site.Secured || site.Paused || site.Ignored {
			return config.Site{}, false
		}
		return site, true
	}
	return config.Site{}, false
}

// hasMissingCert returns true if the vhost content contains an ssl_certificate
// directive pointing to a cert file that doesn't exist on the host.
func hasMissingCert(content, certsDir string) bool {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ssl_certificate ") {
			continue
		}
		certPath := strings.TrimSuffix(strings.TrimPrefix(line, "ssl_certificate "), ";")
		certPath = strings.TrimSpace(certPath)
		hostPath := filepath.Join(certsDir, filepath.Base(certPath))
		if _, err := os.Stat(hostPath); os.IsNotExist(err) {
			return true
		}
	}
	return false
}

// defaultVhostManagedHashSuffix is appended to the conf filename to form
// a sentinel that records the sha256 of what lerd last wrote. nginx
// ignores files that don't match its `*.conf` include glob, so the
// sentinel stays out of the way.
const defaultVhostManagedHashSuffix = ".lerd-managed-hash"

// EnsureDefaultVhost writes a catch-all default server that shows a branded
// error page for any HTTP request that doesn't match a registered site. For
// HTTPS we cannot serve a real catch-all because browsers (Chrome especially)
// reject TLD-level wildcard certificates like `*.test` with
// ERR_CERT_COMMON_NAME_INVALID, and we can't issue per-domain certs ahead of
// time. ssl_reject_handshake produces a clean connection error
// (ERR_SSL_UNRECOGNIZED_NAME_ALERT) which is the best UX available.
//
// The file is left alone when the user has manually edited it: lerd
// stores a sentinel hash of what it last wrote, and skips rewriting when
// the on-disk content no longer matches that hash. Removing the file (or
// the sentinel) restores lerd's automatic management.
func EnsureDefaultVhost() error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	if err := writeErrorPages(); err != nil {
		return fmt.Errorf("writing error pages: %w", err)
	}

	canonical := asHost(renderDefaultVhost())
	path := filepath.Join(config.NginxConfD(), "_default.conf")
	sentinelPath := path + defaultVhostManagedHashSuffix

	canonicalHash := contentHashHex(canonical)

	onDisk, readErr := os.ReadFile(path)
	if errors.Is(readErr, os.ErrNotExist) {
		if err := WriteFileAtomic(path, canonical, 0644); err != nil {
			return err
		}
		return WriteFileAtomic(sentinelPath, []byte(canonicalHash), 0644)
	}
	if readErr != nil {
		return readErr
	}

	onDiskHash := contentHashHex(onDisk)
	lastWritten := strings.TrimSpace(readFileOrEmpty(sentinelPath))
	if lastWritten == "" {
		// Sentinel missing: sentinel-write crash (reclaim if hashes match),
		// pre-sentinel binary upgrade, or hand edit. The last two are
		// indistinguishable, so preserve and tell the user how to opt back in.
		if onDiskHash == canonicalHash {
			return WriteFileAtomic(sentinelPath, []byte(canonicalHash), 0644)
		}
		fmt.Printf("  [INFO] %s has no lerd sentinel; preserving on-disk content. If this is from a lerd upgrade and you haven't edited it, run: rm %s\n", path, path)
		return keepEditForHost(path, onDisk)
	}
	if lastWritten != onDiskHash {
		fmt.Printf("  [INFO] %s differs from lerd's recorded last-write; preserving your edits. Remove the file to restore lerd's catch-all.\n", path)
		return keepEditForHost(path, onDisk)
	}
	if onDiskHash == canonicalHash {
		return nil
	}
	// On-disk matches what lerd last wrote, but the template moved on.
	if err := WriteFileAtomic(path, canonical, 0644); err != nil {
		return err
	}
	return WriteFileAtomic(sentinelPath, []byte(canonicalHash), 0644)
}

// keepEditForHost rewrites a preserved hand edit in the host's form, keeping the
// original to put back when nginx returns to its container. An edit made on the
// host has paths the container cannot load, so it is set aside as <file>.host.
func keepEditForHost(path string, onDisk []byte) error {
	original := path + ".container"
	if !OnHost() {
		saved, err := os.ReadFile(original)
		if err != nil {
			return nil
		}
		if !bytes.Equal(hostForm(saved), onDisk) {
			if err := WriteFileAtomic(path+".host", onDisk, 0644); err != nil {
				return err
			}
			fmt.Printf("  [INFO] %s was edited while nginx ran on the host; restored your earlier version and kept that edit in %s.host\n", path, path)
		}
		if err := WriteFileAtomic(path, saved, 0644); err != nil {
			return err
		}
		return os.Remove(original)
	}
	translated := hostForm(onDisk)
	if bytes.Equal(translated, onDisk) {
		return nil
	}
	if err := WriteFileAtomic(original, onDisk, 0644); err != nil {
		return err
	}
	return WriteFileAtomic(path, translated, 0644)
}

// readFileOrEmpty returns the file's contents as a string, or "" on any
// error. Used for the sentinel read so a missing file and an unreadable
// file collapse to the same "no recorded last-write" state.
func readFileOrEmpty(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// WriteFileAtomic writes data to a uniquely named sibling then renames it over
// path, so nginx never reads half a conf and concurrent writers never share a
// temp file. An existing file keeps its mode; mode applies only to a new one.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	effective := mode
	if info, err := os.Stat(path); err == nil {
		effective = info.Mode().Perm()
	}
	config.GuardRealWrite(path)
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp, effective)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// renderDefaultVhost returns the canonical _default.conf content. An unknown or
// just-unlinked domain lands here and has to be told so with a 404: try_files
// serves the page it finds with a 200, and its =404 only fires when the file is
// missing, which left an unlinked site looking like it was still served.
// Separate from the writer so callers (and tests) can compute the same
// bytes lerd would write without touching disk.
func renderDefaultVhost() []byte {
	errorDir := config.ErrorPagesDir()
	return []byte(fmt.Sprintf(`server {
    listen 80 default_server;
    listen [::]:80 default_server;
    root %s;
    location / {
        return 404;
    }
    error_page 404 /404.html;
    location = /404.html {
        internal;
        default_type text/html;
    }
}
server {
    listen 443 default_server ssl;
    listen [::]:443 default_server ssl;
    ssl_reject_handshake on;
}
`, nginxQuote(errorDir)))
}

// contentHashHex is sha256 → hex, used as the managed-file sentinel value.
func contentHashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The CSS lerd's own status pages share (not found, paused, waking), so they
// stay one design. StatusPageFrameCSS is the dark page and its centred card.
const StatusPageFrameCSS = `    *, *::before, *::after { box-sizing: border-box; }
    body {
      background: #0f1117;
      color: #e5e7eb;
      font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif;
      display: flex;
      align-items: center;
      justify-content: center;
      min-height: 100vh;
      margin: 0;
    }
    .card {
      background: #1a1d27;
      border: 1px solid #2d3142;
      border-radius: 14px;
      padding: 2.5rem 3rem;
      max-width: 420px;
      width: calc(100% - 2rem);
      text-align: center;
    }
`

// statusLogoSVG is the Lerd mark for dark surfaces, a copy of the dashboard's
// icons/icon-dark.svg kept beside the pages that inline it.
//
//go:embed status-logo.svg
var statusLogoSVG string

// StatusPageLogo is the mark at the top of lerd's status pages. It is inline
// because those pages are served on the site's domain, away from lerd-ui.
var StatusPageLogo = `<div class="logo">` + strings.TrimSpace(statusLogoSVG) + `</div>`

// StatusPageTextCSS styles the logo, heading, host line and copy in the card.
const StatusPageTextCSS = `    .logo {
      width: 48px;
      height: 48px;
      margin: 0 auto 1.25rem;
    }
    .logo svg { display: block; width: 100%; height: 100%; }
    h1 { font-size: 1.2rem; font-weight: 600; margin: 0 0 0.5rem; }
    .host {
      font-size: 0.85rem;
      color: #FF2D20;
      font-family: ui-monospace, 'Cascadia Code', monospace;
      margin: 0 0 1rem;
      word-break: break-all;
    }
    p {
      font-size: 0.85rem;
      color: #9ca3af;
      margin: 0 0 1.5rem;
      line-height: 1.5;
    }
`

// StatusPageButtonCSS lays out the card's row of actions.
const StatusPageButtonCSS = `    .actions { display: flex; gap: 0.5rem; }
    a, button {
      flex: 1;
      display: inline-block;
      text-decoration: none;
      text-align: center;
      border-radius: 8px;
      padding: 0.6rem 0;
      font-size: 0.85rem;
      font-weight: 500;
      cursor: pointer;
      transition: background 0.15s;
      border: none;
    }
`

var errorPageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Site Not Found — Lerd</title>
  <style>
` + StatusPageFrameCSS + StatusPageTextCSS + `    code {
      background: #262a36;
      padding: 0.15rem 0.4rem;
      border-radius: 4px;
      font-size: 0.8rem;
      font-family: ui-monospace, 'Cascadia Code', monospace;
      color: #e5e7eb;
    }
` + StatusPageButtonCSS + `    .btn-primary { background: #FF2D20; color: #fff; }
    .btn-primary:hover { background: #e02419; }
    .btn-secondary { background: #262a36; color: #e5e7eb; border: 1px solid #2d3142; }
    .btn-secondary:hover { background: #2d3142; }
  </style>
</head>
<body>
  <div class="card">
    ` + StatusPageLogo + `
    <h1>Site Not Found</h1>
    <p class="host" id="host"></p>
    <p>This domain is not linked to any site. Run <code>lerd link</code> in your project directory to register it.</p>
    <div class="actions">
      <a id="dashboard-link" href="#" class="btn-primary">Open Dashboard</a>
      <button class="btn-secondary" onclick="location.reload()">Retry</button>
    </div>
  </div>
  <script>
    document.getElementById('host').textContent = location.hostname;
    // The dashboard runs on lerd-ui at port 7073 on the same host the visitor
    // already reached. Using location.hostname (rather than a hardcoded
    // lerd.localhost) means LAN clients get a working link to the server's
    // address, not their own loopback.
    document.getElementById('dashboard-link').href = location.protocol + '//' + location.hostname + ':7073/';
  </script>
</body>
</html>
`

// writeErrorPages ensures the error page HTML files exist in the error pages directory.
func writeErrorPages() error {
	dir := config.ErrorPagesDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	config.GuardRealWrite(filepath.Join(dir, "404.html"))
	return os.WriteFile(filepath.Join(dir, "404.html"), []byte(errorPageHTML), 0644)
}

// EnsureLerdVhost generates the nginx vhost for http://lerd.localhost,
// which reverse-proxies to the lerd-ui process running on the host so the
// browser's URL bar stays on lerd.localhost (no redirect to localhost:7073).
//
// The upstream differs by platform because container → host connectivity
// works differently on each:
//
//   - Linux: lerd-nginx runs in a rootless podman bridge. Reaching the
//     host over TCP via host.containers.internal depends on netavark /
//     pasta wiring up the 169.254.1.2 alias, which silently breaks
//     across podman versions and host network changes. We bind-mount
//     lerd-ui's unix socket into the container instead — filesystem
//     access only, no networking, no detection. lerd-ui marks
//     socket-arriving requests as loopback in isLoopbackRequest.
//
//   - macOS: lerd-ui runs as a native macOS process and lerd-nginx runs
//     inside the podman-machine VM. Unix sockets don't traverse the
//     virtio-fs / 9p hypervisor boundary as functional sockets, so
//     binding one on the macOS host doesn't help the VM. We fall back
//     to TCP via host.containers.internal:7073 — gvproxy reliably
//     forwards this on podman-machine, and the request carries an
//     X-Lerd-Trust header that the gate matches against the per-install
//     token (proxy_set_header overwrites any client-supplied value, so
//     a LAN attacker can't inject it).
//
// .localhost is RFC 6761 reserved and always resolves to the visiting
// device's loopback, so this vhost is unreachable from a LAN browser doing
// the obvious thing (http://lerd.localhost from a remote machine hits the
// remote machine's own 127.0.0.1, not the lerd server).
func EnsureLerdVhost() error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	content, err := renderLerdVhost()
	if err != nil {
		return err
	}
	return writeLerdVhost(content)
}

// renderLerdVhost builds the vhost lerd would serve its own dashboard from right
// now, dashboard mounts included. Split from the write so a caller can compare
// it with what is on disk before touching the file.
func renderLerdVhost() (string, error) {
	var content string
	if platform.Current.UsesMachineVM {
		token, err := LoadOrGenerateTrustToken()
		if err != nil {
			return "", fmt.Errorf("loading trust token: %w", err)
		}
		content = fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name lerd.localhost;

    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Lerd-Trust %s;
    # The claim redirect names 127.0.0.1:7073, the proxy_pass of a host nginx,
    # which nginx would otherwise rewrite back onto this vhost.
    proxy_redirect off;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";

    location = / {
        proxy_pass http://host.containers.internal:7073;
    }

    location ^~ /icons/ {
        proxy_pass http://host.containers.internal:7073;
    }

    location ^~ /assets/ {
        proxy_pass http://host.containers.internal:7073;
    }

    location ^~ /_spx/ {
        proxy_pass http://host.containers.internal:7073;
    }

    location ^~ /_svc/ {
        proxy_pass http://host.containers.internal:7073;
    }
%[2]s

    location ^~ /docs/ {
        proxy_pass http://host.containers.internal:7073;
    }

    location = /manifest.webmanifest {
        proxy_pass http://host.containers.internal:7073;
    }

    location = /sw.js {
        proxy_pass http://host.containers.internal:7073;
    }

    location = /offline.html {
        proxy_pass http://host.containers.internal:7073;
    }

    location / {
        return 444;
    }
}
`, token, dashboardMountLocations("        proxy_pass http://host.containers.internal:7073;"))
	} else {
		content = fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name lerd.localhost;

    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";

    location = / {
        proxy_pass http://unix:%[1]s:;
    }

    location ^~ /icons/ {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location ^~ /assets/ {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location ^~ /_spx/ {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location ^~ /_svc/ {
        proxy_pass http://unix:%[1]s:$request_uri;
    }
%[2]s

    location ^~ /docs/ {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location = /manifest.webmanifest {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location = /sw.js {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location = /offline.html {
        proxy_pass http://unix:%[1]s:$request_uri;
    }

    location / {
        return 444;
    }
}
`, config.UISocketPath(), dashboardMountLocations("        proxy_pass http://unix:"+config.UISocketPath()+":$request_uri;"))
	}
	return content, nil
}

func writeLerdVhost(content string) error {
	path := filepath.Join(config.NginxConfD(), "lerd.localhost.conf")
	return writeConf(path, []byte(content))
}

// SyncLerdVhost rewrites the lerd vhost when what lerd would serve no longer
// matches the file doing the serving, and reports whether it had to. Service
// operations call it because the vhost names the dashboard mounts of the
// services installed at the time it was written: one installed later is served
// by nobody, and its console is closed by the catch-all, until this runs.
// Unchanged means untouched, so an operation that moves nothing never provokes
// a reload.
func SyncLerdVhost() (bool, error) {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return false, err
	}
	content, err := renderLerdVhost()
	if err != nil {
		return false, err
	}
	current, err := os.ReadFile(filepath.Join(config.NginxConfD(), "lerd.localhost.conf"))
	if err == nil && string(current) == string(asHost([]byte(content))) {
		return false, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err := writeLerdVhost(content); err != nil {
		return false, err
	}
	return true, nil
}

// dashboardMountLocations renders one location per dashboard served at a path
// of its own. The lerd vhost answers only the paths it names and closes the rest,
// so a console mounted where its own build expects has to be named here too; the
// paths come from the presets, which is the same place lerd-ui reads them.
func dashboardMountLocations(pass string) string {
	mounts := config.DashboardMounts()
	if len(mounts) == 0 {
		return ""
	}
	paths := make([]string, 0, len(mounts))
	for _, path := range mounts {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, path := range paths {
		fmt.Fprintf(&b, "\n    location ^~ %s {\n%s\n    }\n", path, pass)
	}
	return b.String()
}

// EnsureNginxConfig copies the base nginx.conf to the data dir if it is missing.
func EnsureNginxConfig() error {
	if err := writeNginxConfig(); err != nil {
		return err
	}
	if OnHost() {
		return RewriteNativeUpstreams()
	}
	return nil
}

func writeNginxConfig() error {
	nginxDir := config.NginxDir()
	if err := os.MkdirAll(nginxDir, 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	if err := EnsureCustomD(); err != nil {
		return err
	}
	if err := EnsureHttpD(); err != nil {
		return err
	}
	if err := EnsureForwardedConf(); err != nil {
		return err
	}

	destPath := filepath.Join(nginxDir, "nginx.conf")
	tmplData, err := GetTemplate("nginx.conf")
	if err != nil {
		return fmt.Errorf("failed to read embedded nginx.conf: %w", err)
	}
	tmpl, err := template.New("nginx.conf").Parse(string(tmplData))
	if err != nil {
		return fmt.Errorf("parsing nginx.conf template: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, nginxConfData{
		Resolver:        podman.NetworkGateway("lerd"),
		AccessLogTarget: config.AccessLogTarget(),
	}); err != nil {
		return fmt.Errorf("rendering nginx.conf: %w", err)
	}
	rendered := buf.String()
	if OnHost() {
		if err := ensureHostFiles(); err != nil {
			return err
		}
		// Behind the port forward nginx's own port is the loopback one, so a
		// redirect it builds keeps the client's host and port rather than name it.
		rendered = strings.Replace(rendered, "http {", "http {\n    absolute_redirect off;", 1)
		// launchd supervises it, so it must not fork away from the process it
		// started, and starts it with 256 open files, fewer than worker_connections.
		rendered = "daemon off;\nworker_rlimit_nofile 8192;\n" + rendered
	}
	// After the host defaults, so a user's http.d override of one replaces it.
	rendered = dropOverriddenDefaults(rendered, httpOverrideNames())
	if OnHost() {
		return writeConf(destPath, []byte(rendered))
	}
	// lerd-nginx mounts this one file on its own, and the mount stays on the file
	// it started with, so replacing the file would lose it inside the container.
	config.GuardRealWrite(destPath)
	return os.WriteFile(destPath, []byte(rendered), 0644)
}

// forwardedConf declares $real_forwarded_host / $real_forwarded_proto /
// $real_forwarded_port at http{} level. Each falls back to the local
// connection value when no X-Forwarded-* header is present, so direct
// browser access still works. The port map fixes URLs that frameworks
// (Ziggy, Symfony Request::getSchemeAndHttpHost) compute from
// SERVER_PORT — without it a tunneled/LAN-shared site emits absolute
// URLs with the nginx listen port (e.g. http://<ip>:443/foo).
const forwardedConf = `# Generated by lerd. Declares variables used by per-site vhosts.
# Edit user overrides in ~/.local/share/lerd/nginx/custom.d/ instead.
map $http_x_forwarded_host $real_forwarded_host {
    default $http_x_forwarded_host;
    ""      $host$lerd_port_suffix;
}

map $http_x_forwarded_proto $real_forwarded_proto {
    default $http_x_forwarded_proto;
    ""      $scheme;
}

map $http_x_forwarded_port $real_forwarded_port {
    default $http_x_forwarded_port;
    ""      $server_port;
}
`

// EnsureForwardedConf writes the shared _forwarded.conf snippet into
// conf.d. The "_" prefix makes it load before site vhosts.
func EnsureForwardedConf() error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	key, err := config.LoadOrGenerateProfilerKey()
	if err != nil {
		return err
	}
	// Always there, so a vhost written right after a port change finds the variable.
	content := forwardedConf + spxKeyMap(key) + publicPortMap()
	return writeConf(filepath.Join(config.NginxConfD(), "_forwarded.conf"), []byte(content))
}

// spxKeyMap resolves $spx_key to the SPX http key for direct local requests
// and to an empty string when an X-Forwarded-Host header is present, so the
// SPX profiler stays unreachable through tunnels and LAN shares.
func spxKeyMap(key string) string {
	return fmt.Sprintf(`
map $http_x_forwarded_host $spx_key {
    default "";
    ""      %q;
}
`, key)
}

// ProfilerStatePath is a marker location on the profiler.localhost vhost that
// answers with the profiler setting the serving configuration was generated
// from. Arming rewrites every FPM vhost and reloads nginx, and a reload drains
// the old workers rather than swapping in place, so a request sent the instant
// the reload returns can still be served with no profiler attached. Asking nginx
// what it is serving is the only honest way to know the toggle has landed.
const ProfilerStatePath = "/_lerd/profiler-state"

// EnsureProfilerVhost writes the profiler.localhost vhost: a dedicated
// hostname routed to a PHP-FPM container so SPX serves its report UI for the
// dashboard's global Profiler entry, independent of any site.
func EnsureProfilerVhost() error {
	if err := os.MkdirAll(config.NginxConfD(), 0755); err != nil {
		return err
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	state := "off"
	if cfg.IsProfilerEnabled() {
		state = "on"
	}
	content := profilerVhost(cfg.PHPRuntimeMode(), cfg.PHP.DefaultVersion, ProfilerStatePath, state)
	return writeConf(filepath.Join(config.NginxConfD(), "_profiler.conf"), []byte(content))
}

// ServedProfilerState reports the profiler setting nginx is serving right now,
// read from the marker location. ok is false when the answer cannot be trusted:
// nginx down, or an install whose vhost predates the marker.
func ServedProfilerState() (on bool, ok bool) {
	httpPort := 80
	if cfg, err := config.LoadGlobal(); err == nil && cfg.Nginx.HTTPPort > 0 {
		httpPort = cfg.Nginx.HTTPPort
	}
	return servedProfilerStateAt(fmt.Sprintf("127.0.0.1:%d", httpPort))
}

// servedProfilerStateAt is ServedProfilerState against a given address, so the
// probe can be tested without a running nginx.
func servedProfilerStateAt(addr string) (on bool, ok bool) {
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+ProfilerStatePath, nil)
	if err != nil {
		return false, false
	}
	req.Host = "profiler.localhost"
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16))
	if err != nil || resp.StatusCode != http.StatusOK {
		return false, false
	}
	switch strings.TrimSpace(string(body)) {
	case "on":
		return true, true
	case "off":
		return false, true
	}
	return false, false
}

// EnsureCustomD creates the user-override directory. Lerd never writes here
// after creation, so user snippets survive `lerd update`.
func EnsureCustomD() error {
	return os.MkdirAll(config.NginxCustomD(), 0755)
}

// EnsureHttpD creates the http.d directory for user http-level overrides so the
// nginx.conf `include /etc/nginx/http.d/*.conf;` always resolves, even before
// the user has added any override.
func EnsureHttpD() error {
	return os.MkdirAll(config.NginxHttpD(), 0755)
}

// RewriteNginxQuadlet rewrites lerd-nginx.container from the bundled template
// and reports whether the on-disk quadlet actually changed. Callers use this
// to bring installs that pre-date a template change (e.g. the new http.d
// mount) up to current shape on demand, instead of waiting for the next
// `lerd start` / `lerd update`. The http config editor calls it before
// writing the user override so the freshly written file is actually mounted
// into the running nginx container — without this heal, the file would be
// orphaned on disk and silently ignored.
func RewriteNginxQuadlet() (changed bool, err error) {
	if OnHost() {
		return writeHostUnit()
	}
	content, err := podman.GetQuadletTemplate("lerd-nginx.container")
	if err != nil {
		return false, fmt.Errorf("reading bundled nginx quadlet template: %w", err)
	}
	// The template carries only the lerd-owned mounts, so a site or parked
	// directory outside $HOME must have its Volume= line re-injected here, the
	// same way RewriteFPMQuadlets does, or nginx restarts without the docroot.
	httpPort, httpsPort := config.NginxPorts()
	content = podman.ApplyNginxPorts(content, httpPort, httpsPort)
	content = podman.InjectExtraVolumes(content, podman.ExtraVolumePaths())
	return podman.WriteQuadletDiff(podman.WebServerUnit, content)
}

// profilerVhost renders the profiler.localhost vhost for the runtime serving
// PHP. Under the native runtime nothing listens on the FPM container, so a
// vhost naming it answered 502 for SPX's own dashboard, and the bridge it names
// as SCRIPT_FILENAME lives at a path that only exists inside the image.
//
// SCRIPT_FILENAME just needs a real file to exist: SPX intercepts the
// SPX_UI_URI request and serves its UI before the bridge runs.
func profilerVhost(mode, defaultVersion, statePath, state string) string {
	upstream := fmt.Sprintf(`set $fpm "lerd-php%s-fpm";
        fastcgi_pass $fpm:9000;`, phpShort(defaultVersion))
	script := "/usr/local/etc/lerd/dump-bridge.php"
	if mode == config.PHPRuntimeNative {
		// An unparseable version falls back to the container, the same way a
		// site vhost does, so a bad value can never render port 0 and fail the
		// whole configuration.
		if port, err := nativephp.PortFor(defaultVersion); err == nil {
			upstream = fmt.Sprintf(`set $fpm "%s";
        fastcgi_pass $fpm:%d;`, hostGateway, port)
			script = config.DumpsBridgeFile()
		}
	}
	return fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name profiler.localhost;

    location = %s {
        access_log off;
        default_type text/plain;
        return 200 %q;
    }

    location / {
        %s
        include fastcgi_params;
        fastcgi_param SCRIPT_FILENAME %s;
        fastcgi_param HTTP_COOKIE "SPX_KEY=$spx_key";
    }
}
`, statePath, state, upstream, script)
}
