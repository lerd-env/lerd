package ui

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/serviceops"
)

// Bundled admin dashboards set session cookies the browser refuses to carry
// into a cross-origin iframe. We serve them same-origin under /_svc/<name>/ so
// their cookies are first-party again, the same trick the SPX profiler uses
// under /_spx/ (see profiler.go). Each upstream is told to mount its UI at that
// same prefix, so the proxy forwards the path unchanged rather than stripping
// it: rabbitmq via management.path_prefix and phpmyadmin via an apache Alias
// (conf mounts), redisinsight and mongo-express via env (PresetProxyEnv), and
// pgadmin per request (PresetProxyHeader).

const dashProxyPrefix = config.DashboardProxyPrefix

// dashProxyPath is the same-origin mount path for a proxied service dashboard.
func dashProxyPath(name string) string {
	return config.DashboardProxyPath(name)
}

// dashProxyName extracts the service name from a /_svc/<name>/... request path.
func dashProxyName(p string) string {
	rest := strings.TrimPrefix(p, dashProxyPrefix)
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// dashProxyEligible reports whether a custom service should be served through
// the same-origin proxy rather than opened in a new tab. It shares the decision
// with the quadlet generator, which uses it to tell the upstream where it is
// mounted, so the two can't disagree about where the dashboard lives.
func dashProxyEligible(svc *config.CustomService) bool {
	return config.DashboardProxied(svc)
}

// dashProxyTweaks are the per-preset adjustments one proxied dashboard needs:
// a request header telling the upstream which path it is mounted at, and an
// inline <script> injected into its HTML so it opens authenticated. Both are
// derived from the preset, so they are stable for a given service name.
type dashProxyTweaks struct {
	headerKey   string
	headerValue string
	bootstrap   string
	// stripPrefix removes /_svc/<name> from the request before forwarding, for
	// an upstream that has no setting for its mount path. The target URL's own
	// path carries what is left, so a UI whose assets are path-relative (Solr,
	// the Mercure hub UI) resolves them under the mount without being told.
	stripPrefix bool
	// rebaseAttrs are the extra HTML attributes whose root-absolute values are
	// rewritten onto the mount alongside href and src, for a page that hands its
	// own router a base path in an attribute of its own.
	rebaseAttrs []string
	// keepHost forwards the Host the browser sent. An upstream whose API is
	// signed needs it, the signature covering that header.
	keepHost bool
	// mount is the path this proxy answers at, when that is not /_svc/<name>/.
	// Cookies and redirects are scoped to it the same way.
	mount string
	// localeCookies are where the dashboard remembers its own language; they
	// are held back while lerd names one, or they would outrank it.
	localeCookies []string
}

// dashProxyTweaksFor collects what the proxy must add for a service's preset.
func dashProxyTweaksFor(svc *config.CustomService) dashProxyTweaks {
	tw := dashProxyTweaks{
		bootstrap:     config.PresetDashboardBootstrap(svc),
		stripPrefix:   config.DashboardProxyStrips(svc),
		rebaseAttrs:   config.DashboardProxyRebases(svc),
		keepHost:      config.DashboardProxyKeepsHost(svc),
		localeCookies: config.DashboardLocaleCookies(svc),
	}
	tw.bootstrap += config.DashboardLoginScript(svc)
	// Before the app's own scripts, since an app that reads the colour scheme
	// reads it as it boots.
	if config.DashboardFollowsColorScheme(svc) {
		tw.bootstrap = config.DashboardColorSchemeScript(config.DashboardSchemeKey(svc)) + tw.bootstrap
	}
	// The reroute goes in first: it has to be in place before the app's own
	// scripts build their first URL. A dashboard served at its own path keeps
	// that path out of it, since those requests are already where they belong.
	if config.DashboardProxyReroutes(svc) {
		keep := ""
		if config.DashboardProxyAtOwnPath(svc) {
			keep = config.DashboardMountPath(svc)
		}
		tw.bootstrap = config.DashboardRerouteScript(svc.Name, keep) + tw.bootstrap
	}
	if k, v, ok := config.PresetProxyHeader(svc); ok {
		tw.headerKey, tw.headerValue = k, v
	}
	return tw
}

var (
	dashProxyMu    sync.Mutex
	dashProxyCache = map[string]*httputil.ReverseProxy{}
)

// fingerprint is everything this proxy does to a request and a response on the
// way through. It belongs in the cache key because the tweaks are read from a
// preset, and a preset can change under a lerd-ui that is already running: the
// store ships without a release, which is the whole point of it. Keyed on the
// name alone, the first proxy built for a service would go on injecting a script
// the preset no longer asks for until someone restarted the process.
func (tw dashProxyTweaks) fingerprint() string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%q|%q|%q|%t|%q|%t|%q|%q", tw.headerKey, tw.headerValue, tw.bootstrap,
		tw.stripPrefix, strings.Join(tw.rebaseAttrs, ","), tw.keepHost, tw.mount,
		strings.Join(tw.localeCookies, ","))
	return strconv.FormatUint(h.Sum64(), 36)
}

// dashProxyFor returns a cached reverse proxy for the named service, keyed by
// name and target so a changed dashboard URL rebuilds.
func dashProxyFor(name string, target *url.URL, tw dashProxyTweaks) *httputil.ReverseProxy {
	key := name + "|" + target.String() + "|" + tw.fingerprint()
	dashProxyMu.Lock()
	defer dashProxyMu.Unlock()
	if p, ok := dashProxyCache[key]; ok {
		return p
	}
	p := newDashProxy(name, target, tw)
	dashProxyCache[key] = p
	return p
}

// newDashProxy builds the reverse proxy that serves one bundled dashboard
// same-origin under /_svc/<name>/. The request path is forwarded unchanged
// because the upstream is mounted at the same prefix; the response is rewritten
// so it can be embedded in the lerd-ui iframe (strip framing headers, scope
// cookies and redirects to the mount path).
// dashLocaleCookie carries the language picked in the dashboard, which lives in
// the browser's own storage and never reaches the proxy any other way.
const dashLocaleCookie = "lerd_locale"

// validLocaleTag is a BCP 47 language with an optional region; the cookie is
// client input headed for a request header, so nothing else gets through.
var validLocaleTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

func newDashProxy(name string, target *url.URL, tw dashProxyTweaks) *httputil.ReverseProxy {
	prefix := strings.TrimSuffix(dashProxyPath(name), "/")
	if tw.mount != "" {
		prefix = strings.TrimSuffix(tw.mount, "/")
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	orig := proxy.Director
	proxy.Director = func(req *http.Request) {
		// Before the single-host director joins the target's base path: the
		// upstream never sees the mount, so what it gets is target.Path + the
		// remainder, which is the path it actually serves.
		if tw.stripPrefix {
			rest := strings.TrimPrefix(req.URL.Path, prefix)
			if rest == "" {
				rest = "/"
			}
			req.URL.Path = rest
		}
		orig(req)
		if !tw.keepHost {
			req.Host = target.Host
		}
		// Set, not add: the mount path is ours to state, and a client-supplied
		// value would otherwise steer where the upstream thinks it lives.
		if tw.headerKey != "" {
			req.Header.Set(tw.headerKey, tw.headerValue)
		}
		// Preserve the scheme the browser actually used (nginx forwards it, and
		// lerd.localhost is served over https) so an upstream that builds absolute
		// URLs from X-Forwarded-Proto doesn't downgrade them to http. Default to
		// http only when nothing upstream told us otherwise.
		if proto := req.Header.Get("X-Forwarded-Proto"); proto != "http" && proto != "https" {
			// nginx (lerd.localhost) sets this from $scheme, overwriting any client
			// value; only an unexpected/injected value or a direct-to-socket client
			// reaches here, so recompute it from the connection rather than forward
			// whatever the client supplied.
			if req.TLS != nil {
				req.Header.Set("X-Forwarded-Proto", "https")
			} else {
				req.Header.Set("X-Forwarded-Proto", "http")
			}
		}
		// The browser's Accept-Language is what a dashboard picks its language
		// from, and it can differ from the one chosen in lerd, so that choice wins.
		if c, err := req.Cookie(dashLocaleCookie); err == nil && validLocaleTag.MatchString(c.Value) {
			req.Header.Set("Accept-Language", c.Value+",en;q=0.5")
			dropRequestCookies(req, tw.localeCookies)
		}
		// We rewrite the HTML to inject the auth bootstrap or to rebase its own
		// links, so ask the upstream for an uncompressed body we can edit.
		if tw.bootstrap != "" || tw.stripPrefix {
			req.Header.Del("Accept-Encoding")
		}
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		// These admin UIs (or an upstream proxy) may forbid framing; lerd-ui
		// embeds them in an iframe, so drop the framing guards. Same intent as
		// pgadmin's X_FRAME_OPTIONS='' config mount, applied here upstream-agnostic.
		resp.Header.Del("X-Frame-Options")
		csp := resp.Header.Get("Content-Security-Policy")
		if stripped := stripFrameAncestors(csp); stripped == "" {
			resp.Header.Del("Content-Security-Policy")
		} else {
			resp.Header.Set("Content-Security-Policy", stripped)
		}
		rewriteSetCookiePaths(resp.Header, prefix+"/")
		// The upstream marks its session cookie Secure to survive the cross-origin
		// framing an older lerd does. Proxied same-origin, the attribute is only a
		// liability: a browser stores nothing Secure that arrives over plain http,
		// so the session this proxy exists to keep would never be stored at all.
		if resp.Request == nil || resp.Request.Header.Get("X-Forwarded-Proto") != "https" {
			unsecureSetCookies(resp.Header)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			base := ""
			if tw.stripPrefix {
				base = target.Path
			}
			resp.Header.Set("Location", rewriteLocationFrom(loc, target.Host, prefix, base))
		}
		if tw.stripPrefix {
			if err := rebaseDashboardHTML(resp, prefix, tw.rebaseAttrs); err != nil {
				return err
			}
		}
		if tw.bootstrap != "" {
			if policy := resp.Header.Get("Content-Security-Policy"); policy != "" {
				resp.Header.Set("Content-Security-Policy", withScriptHashes(policy, tw.bootstrap))
			}
			return injectDashboardBootstrap(resp, withScriptNonce(tw.bootstrap, csp))
		}
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "dashboard upstream unavailable", http.StatusBadGateway)
	}
	return proxy
}

// isLoopbackTarget reports whether host is a loopback destination: the literal
// "localhost" or a loopback IP (127.0.0.0/8, ::1). A non-literal hostname is
// rejected rather than resolved, so DNS can't be used to slip past the gate.
func isLoopbackTarget(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// stripFrameAncestors removes the frame-ancestors directive from a CSP value so
// the dashboard can be embedded same-origin, leaving the rest of the policy
// intact. Returns the empty string when nothing else remains.
// nonceIn reads the nonce a page's own policy hands its inline scripts. An
// upstream that sets one (pgAdmin) refuses every other inline script, so what
// lerd injects has to carry the same one or it is never run.
var nonceIn = regexp.MustCompile(`'nonce-([A-Za-z0-9+/=_-]+)'`)

// withScriptNonce stamps the page's own nonce onto the scripts lerd injects,
// leaving the policy itself as the upstream wrote it.
func withScriptNonce(script, csp string) string {
	m := nonceIn.FindStringSubmatch(scriptPolicy(csp))
	if m == nil || script == "" {
		return script
	}
	return strings.ReplaceAll(script, "<script>", `<script nonce="`+m[1]+`">`)
}

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// scriptPolicy is the directive that governs scripts: script-src, or default-src
// without one. A nonce elsewhere, on style-src say, does not let a script run.
func scriptPolicy(csp string) string {
	fallback := ""
	for _, d := range strings.Split(csp, ";") {
		switch name, _, _ := strings.Cut(strings.TrimSpace(d), " "); name {
		case "script-src":
			return d
		case "default-src":
			fallback = d
		}
	}
	return fallback
}

// withScriptHashes allows the scripts lerd injects by hash, for a page whose
// policy has no nonce to stamp on them. One that allows 'unsafe-inline' is left
// alone, since naming a hash would switch that off for the page's own scripts.
func withScriptHashes(csp, script string) string {
	policy := scriptPolicy(csp)
	if policy == "" || script == "" || nonceIn.MatchString(policy) || strings.Contains(policy, "'unsafe-inline'") {
		return csp
	}
	var hashes []string
	for _, m := range inlineScript.FindAllStringSubmatch(script, -1) {
		sum := sha256.Sum256([]byte(m[1]))
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	extra := " " + strings.Join(hashes, " ")
	if name, _, _ := strings.Cut(strings.TrimSpace(policy), " "); name == "default-src" {
		return csp + "; script-src" + strings.TrimPrefix(strings.TrimSpace(policy), "default-src") + extra
	}
	return strings.Replace(csp, policy, strings.TrimRight(policy, " ")+extra, 1)
}

func stripFrameAncestors(csp string) string {
	if csp == "" {
		return ""
	}
	var kept []string
	for _, d := range strings.Split(csp, ";") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(d)), "frame-ancestors") {
			continue
		}
		if strings.TrimSpace(d) == "" {
			continue
		}
		kept = append(kept, strings.TrimSpace(d))
	}
	return strings.Join(kept, "; ")
}

// unsecureSetCookies drops what a browser refuses to store over plain http from
// every cookie the upstream set: the Secure attribute, and the SameSite=None
// that is invalid without it.
func unsecureSetCookies(h http.Header) {
	cookies := h["Set-Cookie"]
	for i, c := range cookies {
		cookies[i] = unsecureCookie(c)
	}
}

func unsecureCookie(cookie string) string {
	// A __Secure- or __Host- name is only valid with the attribute that names it,
	// so such a cookie is left as it came: without Secure the browser refuses it
	// either way, and rewriting it would only hide where the problem is.
	name := strings.ToLower(strings.TrimSpace(cookie))
	if strings.HasPrefix(name, "__secure-") || strings.HasPrefix(name, "__host-") {
		return cookie
	}
	parts := strings.Split(cookie, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		lower := strings.ToLower(t)
		if lower == "secure" {
			continue
		}
		if strings.HasPrefix(lower, "samesite=") && strings.TrimSpace(lower[len("samesite="):]) == "none" {
			p = " SameSite=Lax"
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, ";")
}

// rewriteSetCookiePaths scopes root-path cookies to the proxy mount so cookies
// from different proxied dashboards don't collide on the shared lerd-ui origin.
// Cookies the upstream already scoped to a sub-path are left untouched.
func rewriteSetCookiePaths(h http.Header, mountPath string) {
	cookies := h["Set-Cookie"]
	for i, c := range cookies {
		cookies[i] = rewriteCookiePath(c, mountPath)
	}
}

func rewriteCookiePath(cookie, mountPath string) string {
	parts := strings.Split(cookie, ";")
	for i, p := range parts {
		t := strings.TrimSpace(p)
		lower := strings.ToLower(t)
		if !strings.HasPrefix(lower, "path=") {
			continue
		}
		val := strings.TrimSpace(t[len("path="):])
		if val == "/" || val == "" {
			parts[i] = " Path=" + mountPath
		}
		return strings.Join(parts, ";")
	}
	return cookie + "; Path=" + mountPath
}

// rewriteLocation ensures a redirect issued by the upstream lands back inside
// the /_svc/<name> mount instead of escaping to the lerd-ui root or the
// upstream's own host.
func rewriteLocation(loc, targetHost, prefix string) string {
	return rewriteLocationFrom(loc, targetHost, prefix, "")
}

// rewriteLocationFrom is rewriteLocation for a stripping mount, where the
// upstream names its own base path (/solr/...) in the redirect and the browser
// would follow it out of the mount. basePath is empty for a forwarding mount.
func rewriteLocationFrom(loc, targetHost, prefix, basePath string) string {
	// Browsers read a backslash before the query as a slash, so \\host, /\host and
	// https:\\host all name another host; normalising first lets the host check see it.
	if end := strings.IndexAny(loc, "?#"); end >= 0 {
		loc = strings.ReplaceAll(loc[:end], `\`, "/") + loc[end:]
	} else {
		loc = strings.ReplaceAll(loc, `\`, "/")
	}
	u, err := url.Parse(loc)
	if err == nil && u.Scheme != "" && u.Host == "" {
		// https:/host and https:host carry no host for Go, but a browser still
		// takes the first path segment as one.
		return prefix + "/"
	}
	if err == nil && u.Host != "" {
		if u.Host != targetHost {
			// Off-origin redirect (a foreign absolute URL, or a scheme-relative
			// //host that the browser would follow away from the iframe). These
			// local admin dashboards never legitimately redirect off-host, so
			// neutralize the escape by keeping the browser inside the mount.
			return prefix + "/"
		}
		loc = u.EscapedPath()
		if loc == "" {
			// A redirect to the upstream's bare origin (no path) must map to the
			// mount root, not an empty Location that the browser resolves to a
			// no-op reload of the current page.
			loc = "/"
		}
		if u.RawQuery != "" {
			loc += "?" + u.RawQuery
		}
	}
	if !strings.HasPrefix(loc, "/") {
		return loc
	}
	if loc == prefix || strings.HasPrefix(loc, prefix+"/") {
		return loc
	}
	if basePath != "" && basePath != "/" {
		trimmed := strings.TrimSuffix(basePath, "/")
		if loc == trimmed {
			return prefix + "/"
		}
		loc = strings.TrimPrefix(loc, trimmed)
	}
	return prefix + loc
}

// rebaseDashboardHTML moves a page's own root-absolute links onto the mount it
// is served at. Stripping the prefix lets an upstream that cannot be told where
// it lives answer at all, but its page still asks for /dist/app.css, which on
// the shared lerd-ui origin is lerd's own root rather than the upstream's.
// Attributes whose value does not start with a single slash are left alone, so
// a relative link, an absolute URL and a protocol-relative one all pass through.
func rebaseDashboardHTML(resp *http.Response, prefix string, extra []string) error {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return err
	}
	html := string(body)
	for _, attr := range append([]string{"href", "src"}, extra...) {
		html = rebaseAttribute(html, attr, prefix)
	}
	resp.Body = io.NopCloser(strings.NewReader(html))
	resp.ContentLength = int64(len(html))
	resp.Header.Set("Content-Length", strconv.Itoa(len(html)))
	resp.Header.Del("Content-Encoding")
	return nil
}

// rebaseAttribute prefixes every root-absolute value of one HTML attribute. A
// protocol-relative URL starts with two slashes and is another origin's, so the
// second character decides.
func rebaseAttribute(html, attr, prefix string) string {
	var b strings.Builder
	rest := html
	for {
		i := strings.Index(rest, attr+`="/`)
		if i < 0 {
			break
		}
		cut := i + len(attr) + 2
		b.WriteString(rest[:cut])
		if strings.HasPrefix(rest[cut:], "//") {
			rest = rest[cut:]
			continue
		}
		b.WriteString(prefix)
		rest = rest[cut:]
	}
	b.WriteString(rest)
	return b.String()
}

// injectDashboardBootstrap rewrites an HTML dashboard response to insert the
// auth bootstrap script right after <head>, so it runs before the app's own
// scripts and the dashboard opens already logged in. Non-HTML responses (assets,
// API) pass through untouched.
func injectDashboardBootstrap(resp *http.Response, script string) error {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return err
	}
	html := string(body)
	if i := strings.Index(html, "<head>"); i >= 0 {
		html = html[:i+len("<head>")] + script + html[i+len("<head>"):]
	} else {
		html = script + html
	}
	resp.Body = io.NopCloser(strings.NewReader(html))
	resp.ContentLength = int64(len(html))
	resp.Header.Set("Content-Length", strconv.Itoa(len(html)))
	resp.Header.Del("Content-Encoding")
	return nil
}

// resolveDashboardURL returns the dashboard upstream a proxied service should
// target. The stored dashboard URL keeps the preset's default host port; a user
// port move is recorded in the service config, not rewritten into svc.Dashboard,
// so follow the move the same way the dashboard link does, or the proxy keeps
// dialing the stale port after the container rebinds.
func resolveDashboardURL(svc *config.CustomService, services map[string]config.ServiceConfig) string {
	return serviceops.WithDashboardPort(config.ServiceDashboard(svc), svc.Ports, services[svc.Name])
}

// handleDashProxy serves a bundled service dashboard same-origin under
// /_svc/<name>/. It requires dashboard-control authority.
func handleDashProxy(w http.ResponseWriter, r *http.Request) {
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// The global CSRF gate trusts the unix socket unconditionally, but every
	// /_svc/ request arrives over it (the lerd.localhost vhost proxies to the
	// socket), so that trust alone would forward a cross-origin request straight
	// into the third-party admin API (RabbitMQ management, RedisInsight) with the
	// dashboard's first-party cookies attached. Re-apply the cross-origin check
	// here without the socket bypass: the dashboard is embedded same-origin, so
	// its own traffic is same-origin/none; reject a cross-site or same-site
	// initiator. A missing header (host tooling, old clients) keeps loopback trust.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	name := dashProxyName(r.URL.Path)
	if name == "" {
		http.NotFound(w, r)
		return
	}
	svc, err := config.LoadCustomService(name)
	if err != nil {
		// A default-stack service has no service file to load; it is the preset.
		svc = config.DefaultPresetService(name)
	}
	if svc == nil {
		http.NotFound(w, r)
		return
	}
	if login, body := dashTokenLoginFor(svc); login != nil {
		serveDashTokenLogin(w, r, svc, login, body)
		return
	}
	handedOn := !dashProxyEligible(svc)
	if handedOn && !dashboardHandedOn(svc) {
		http.NotFound(w, r)
		return
	}
	target, err := url.Parse(resolveDashboardURL(svc, loadServicesMap()))
	if err != nil || target.Host == "" {
		http.Error(w, fmt.Sprintf("invalid dashboard URL for %s", name), http.StatusBadGateway)
		return
	}
	// The dashboard URL comes from a user-writable service file; every bundled
	// preset points at a loopback admin UI. Refuse anything else so the proxy
	// can't be coerced into reaching an arbitrary host (cloud metadata, internal
	// services) with the dashboard's injected credentials attached.
	if !isLoopbackTarget(target.Hostname()) {
		http.Error(w, fmt.Sprintf("dashboard for %s must be loopback", name), http.StatusBadGateway)
		return
	}
	if handedOn {
		serveHandOn(w, r, name, target)
		return
	}
	// A dashboard served at its own path is reached there; what arrives here is
	// what the page asks of the upstream's root, so the dashboard's own path is
	// not part of the target.
	if config.DashboardProxyAtOwnPath(svc) {
		target = &url.URL{Scheme: target.Scheme, Host: target.Host}
	}
	if !serveWhileWaking(w, r, name, target) {
		return
	}
	dashProxyFor(name, target, dashProxyTweaksFor(svc)).ServeHTTP(w, r)
}

// dashMounts caches which service answers at which path, for the dashboards
// served at a path of their own rather than under /_svc/. It is rebuilt on a
// timer rather than on demand: every request to lerd-ui passes this way, and a
// service is installed far less often than a page is loaded.
var (
	dashMountMu   sync.Mutex
	dashMountAt   time.Time
	dashMountList map[string]*config.CustomService
)

const dashMountTTL = 5 * time.Second

func dashMountsNow() map[string]*config.CustomService {
	dashMountMu.Lock()
	defer dashMountMu.Unlock()
	if time.Since(dashMountAt) < dashMountTTL && dashMountList != nil {
		return dashMountList
	}
	mounts := map[string]*config.CustomService{}
	add := func(svc *config.CustomService) {
		if svc == nil || !dashProxyEligible(svc) || !config.DashboardProxyAtOwnPath(svc) {
			return
		}
		mounts[config.DashboardMountPath(svc)] = svc
	}
	for _, name := range config.DefaultPresetNames() {
		add(config.DefaultPresetService(name))
	}
	if custom, err := config.ListCustomServices(); err == nil {
		for _, svc := range custom {
			add(svc)
		}
	}
	dashMountList, dashMountAt = mounts, time.Now()
	return mounts
}

// dashMountFor returns the service serving this request path, for a dashboard
// mounted where its own build expects to be.
func dashMountFor(path string) (*config.CustomService, string) {
	for mount, svc := range dashMountsNow() {
		if path == strings.TrimSuffix(mount, "/") || strings.HasPrefix(path, mount) {
			return svc, mount
		}
	}
	return nil, ""
}

// withDashboardMounts serves a dashboard that has to live at a path of its own
// before the rest of lerd-ui sees the request. The path is the upstream's, not
// lerd's, so it is matched against what the presets declare rather than
// registered on the mux, and a service installed while lerd-ui runs is served
// without a restart.
func withDashboardMounts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc, mount := dashMountFor(r.URL.Path)
		if svc == nil {
			next.ServeHTTP(w, r)
			return
		}
		serveDashMount(w, r, svc, mount)
	})
}

// serveDashMount proxies one request to a dashboard mounted at its own path.
// The upstream is its origin: the path the browser asked for is the path the
// upstream serves, so nothing is stripped and nothing is joined.
func serveDashMount(w http.ResponseWriter, r *http.Request, svc *config.CustomService, mount string) {
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	target, err := url.Parse(resolveDashboardURL(svc, loadServicesMap()))
	if err != nil || target.Host == "" {
		http.Error(w, fmt.Sprintf("invalid dashboard URL for %s", svc.Name), http.StatusBadGateway)
		return
	}
	if !isLoopbackTarget(target.Hostname()) {
		http.Error(w, fmt.Sprintf("dashboard for %s must be loopback", svc.Name), http.StatusBadGateway)
		return
	}
	origin := &url.URL{Scheme: target.Scheme, Host: target.Host}
	tw := dashProxyTweaksFor(svc)
	tw.stripPrefix = false
	tw.mount = mount
	if !serveWhileWaking(w, r, svc.Name, origin) {
		return
	}
	dashProxyFor(svc.Name, origin, tw).ServeHTTP(w, r)
}

// dropRequestCookies rewrites the Cookie header without the named cookies.
func dropRequestCookies(req *http.Request, names []string) {
	if len(names) == 0 {
		return
	}
	kept := req.Cookies()
	kept = slices.DeleteFunc(kept, func(c *http.Cookie) bool { return slices.Contains(names, c.Name) })
	req.Header.Del("Cookie")
	for _, c := range kept {
		req.AddCookie(c)
	}
}
