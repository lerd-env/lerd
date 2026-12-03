package ui

import (
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	lerdcli "github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/webserver"
)

// buildPagePath is the endpoint a compiled dev server's vhost hands nginx's
// own 502 and 504 to, while the server's port does not answer.
const buildPagePath = "/_lerd/build"

// withBuildPage serves the build page ahead of the remote-control gate for the
// same reason the wake hold is: a site reached over the LAN gets it too. Only
// nginx may ask, since the request names a checkout on disk.
func withBuildPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != buildPagePath {
			next.ServeHTTP(w, r)
			return
		}
		if !fromNginx(r) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		serveBuildPage(w, r)
	})
}

// checkoutSite returns the registered site at path, or the site whose worktree
// path is, with its dev server unit and path as the registry or git records it.
// Nil for any other path: those are the only checkouts a build page reports on.
func checkoutSite(path string) (*config.Site, string, string) {
	if s, err := config.FindSiteByPath(path); err == nil && s != nil {
		return s, config.HostProxyWorkerUnit(s.Name), s.Path
	}
	s, ok := config.ParentSiteForWorktreeDir(path)
	if !ok {
		return nil, "", ""
	}
	// The checkout is git's own record of it, never the header that named it.
	worktrees, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
	for _, wt := range worktrees {
		if config.SamePath(wt.Path, path) {
			return s, config.HostProxyWorkerUnit(s.Name) + "-" + config.WorktreeUnitSlug(filepath.Base(wt.Path)), wt.Path
		}
	}
	return nil, "", ""
}

// checkoutBuilds reports whether the framework serving the checkout declares
// a build step this lerd can read, from disk only so a page never waits on
// the store. A value it does not know is refused by name, never guessed at.
func checkoutBuilds(site *config.Site, path string) bool {
	fw, ok := config.GetFrameworkForDirLocal(site.Framework, path)
	if !ok || fw == nil {
		return false
	}
	spec, err := fw.DevServer.BuildSpec()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lerd-ui: %s: %v\n", fw.Name, err)
	}
	return spec != nil
}

// nginxError answers what nginx itself would have, for a server that does not
// build or one that took the request and dropped it.
func nginxError(w http.ResponseWriter, r *http.Request) {
	status, text := http.StatusBadGateway, "502 Bad Gateway"
	// $upstream_status lists every upstream tried, the last one answered.
	if strings.HasSuffix(r.Header.Get("X-Lerd-Build-Status"), "504") {
		status, text = http.StatusGatewayTimeout, "504 Gateway Time-out"
	}
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<html>\r\n<head><title>%s</title></head>\r\n<body>\r\n<center><h1>%s</h1></center>\r\n<hr><center>nginx</center>\r\n</body>\r\n</html>\r\n", text, text)
}

// buildPageUnitStatus is a var so tests stand in for systemd. It reads past
// the status cache: the page polls every two seconds right after a start.
var buildPageUnitStatus = func(unit string) (string, error) {
	podman.InvalidateUnitStatusCache(unit)
	return podman.UnitStatus(unit)
}

// unitState is the dev server unit's state, empty when it cannot be read.
func unitState(unit string) string {
	st, err := buildPageUnitStatus(unit)
	if err != nil {
		return ""
	}
	return st
}

// buildPageAnswers reports whether the server's port accepts, a var for tests.
var buildPageAnswers = func(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

// serverAnswers reports whether the dev server nginx proxied to accepts. nginx
// names the host from its own network (pasta's gateway on Linux, the VM's
// host name on macOS), so loopback on the same port is tried too.
func serverAnswers(upstream string) bool {
	host, port, err := net.SplitHostPort(upstream)
	if err != nil {
		return false
	}
	if buildPageAnswers(net.JoinHostPort("127.0.0.1", port)) {
		return true
	}
	return host != "host.containers.internal" && buildPageAnswers(net.JoinHostPort(host, port))
}

func serveBuildPage(w http.ResponseWriter, r *http.Request) {
	var site *config.Site
	unit, path := "", ""
	if named := r.Header.Get("X-Lerd-Build-Path"); named != "" {
		site, unit, path = checkoutSite(named)
	}
	if site == nil {
		// A vhost that outlived its checkout keeps the 502 nginx would show.
		nginxError(w, r)
		return
	}
	// nginx's 502 also means a running app dropped the request, and its 504 a
	// slow one. A server whose port answers is not building: keep the error.
	if serverAnswers(r.Header.Get("X-Lerd-Build-Upstream")) {
		// On a socket lerd holds the port accepts even while nothing serves,
		// so a timeout there is a watcher still building or a failed build.
		if strings.HasSuffix(r.Header.Get("X-Lerd-Build-Status"), "504") && checkoutInherits(site, path) {
			writePage(w, notAnsweringHTML(r.Header.Get("X-Lerd-Build-Host")))
			return
		}
		nginxError(w, r)
		return
	}
	// Only a server that does not answer can be missing its runtime.
	if rt := lerdcli.MissingRuntime(site.Framework, path); rt != nil {
		writePage(w, runtimeMissingHTML(r.Header.Get("X-Lerd-Build-Host"), rt))
		return
	}
	if !checkoutBuilds(site, path) {
		nginxError(w, r)
		return
	}
	st := config.ReadBuildState(path)
	writePage(w, buildPageHTML(r.Header.Get("X-Lerd-Build-Host"), st, unitState(unit)))
}

func writePage(w http.ResponseWriter, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "2")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(page))
}

// checkoutInherits reports whether lerd holds the checkout's socket.
func checkoutInherits(site *config.Site, path string) bool {
	fw, ok := config.GetFrameworkForDirLocal(site.Framework, path)
	if !ok || fw == nil {
		return false
	}
	inherit, _ := fw.DevServer.InheritsSocket(path)
	return inherit
}

// buildLogTail returns the last n lines of the checkout's build output.
func buildLogTail(path string, n int) []string {
	data, err := os.ReadFile(config.BuildLogPath(path))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// buildPageHTML is the page a compiled site answers while its server is down.
// It carries no build output: lerd share serves this vhost to the internet,
// and compiler errors quote source and paths. The dashboard shows the output.
func buildPageHTML(host string, st config.BuildState, unit string) string {
	title, copy, spinner := "Compiling", "The first build can take a few minutes. This page refreshes on its own.", true
	switch {
	case st.State == config.BuildStateFailed:
		title, copy, spinner = "Build failed", "The compiler's output is in the site's Build tab in the Lerd dashboard. Fix the error and save, and the site rebuilds. Lerd also tries again every minute.", false
	case unit == "inactive" || unit == "failed":
		title, copy, spinner = "Dev server stopped", "Start it from the dashboard, or run lerd restart in the project.", false
	// systemd's state between automatic restarts: built, started, and gone again.
	case unit == "activating" && st.State == config.BuildStateBuilt:
		title, copy, spinner = "Dev server keeps exiting", "It built, but exits right after it starts. See its log in the Lerd dashboard; it starts again on its own.", false
	case st.Built:
		title, copy = "Rebuilding", "The dev server is restarting after a change. This page refreshes on its own."
	case st.State == "":
		// Lerd has not built this checkout: its unit predates the build step.
		title, copy = "Starting", "The dev server is not answering yet. This page refreshes on its own."
	}
	return statusPage(host, title, copy, spinner)
}

// notAnsweringHTML is the page for a request that waited out the timeout on a
// socket lerd holds: the watcher is still building, or its build failed.
func runtimeMissingHTML(host string, rt *config.DevServerRuntime) string {
	name := html.EscapeString(rt.DisplayName())
	return statusPage(host, name+" is not installed", "This site's dev server needs "+name+" and cannot start without it. Install it from the site's doctor in the Lerd dashboard, or run <code>lerd runtime:install "+html.EscapeString(rt.Tool())+"</code>.", false)
}

func notAnsweringHTML(host string) string {
	return statusPage(host, "Not answering", "The dev server took the request but did not answer in time. It may still be rebuilding, or its build failed: see its log in the Lerd dashboard.", false)
}

func statusPage(host, title, copy string, spinner bool) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta http-equiv="refresh" content="2">
  <title>` + title + `</title>
  <style>
` + webserver.StatusPageFrameCSS + webserver.StatusPageTextCSS + `    .spinner {
      width: 40px;
      height: 40px;
      margin: 0 auto 1.25rem;
      border: 3px solid #2d3142;
      border-top-color: #FF2D20;
      border-radius: 50%;
      animation: spin 0.8s linear infinite;
    }
    @keyframes spin { to { transform: rotate(360deg); } }
  </style>
</head>
<body>
  <div class="card">
`)
	if spinner {
		b.WriteString(`    <div class="spinner"></div>` + "\n")
	} else {
		b.WriteString("    " + webserver.StatusPageLogo + "\n")
	}
	b.WriteString(`    <h1>` + title + `</h1>
    <p class="host">` + html.EscapeString(host) + `</p>
    <p>` + copy + `</p>
`)
	b.WriteString(`  </div>
</body>
</html>
`)
	return b.String()
}

// siteBuild is the dashboard's view of a compiled site's build: whether the
// framework builds at all, the state, and the last build's output.
type siteBuild struct {
	Enabled bool     `json:"enabled"`
	State   string   `json:"state"`
	Built   bool     `json:"built"`
	Lines   []string `json:"lines"`
}

// buildRoute answers GET /api/sites/{domain}/build[?branch=] for the site's
// checkout or the worktree on that branch.
func buildRoute(w http.ResponseWriter, r *http.Request, domain string, rest []string) bool {
	if len(rest) != 1 || rest[0] != "build" || r.Method != http.MethodGet {
		return false
	}
	site, err := config.FindSiteByDomain(domain)
	if err != nil || site == nil {
		writeJSON(w, map[string]any{"error": "site not found: " + domain})
		return true
	}
	path := resolveSitePath(site, r.URL.Query().Get("branch"))
	out := siteBuild{Lines: []string{}}
	if fw, ok := config.GetFrameworkForDirLocal(site.Framework, path); path != "" && ok && fw != nil {
		spec, _ := fw.DevServer.BuildSpec()
		out.Enabled = spec != nil
	}
	if !out.Enabled {
		writeJSON(w, out)
		return true
	}
	st := config.ReadBuildState(path)
	out.State, out.Built = st.State, st.Built
	// A build cut off by a stop leaves "building" behind its wrapper.
	if out.State == config.BuildStateBuilding {
		if _, unit, _ := checkoutSite(path); unit != "" {
			if us, _ := buildPageUnitStatus(unit); us != "active" && us != "activating" && us != "reloading" {
				out.State = ""
			}
		}
	}
	if tail := buildLogTail(path, 400); tail != nil {
		out.Lines = tail
	}
	writeJSON(w, out)
	return true
}
