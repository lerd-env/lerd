package ui

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// prevAnswersForTest is the real port probe, for the tests that need it.
var prevAnswersForTest = buildPageAnswers

func buildPageFixture(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	prevStatus, prevAnswers := buildPageUnitStatus, buildPageAnswers
	t.Cleanup(func() { buildPageUnitStatus, buildPageAnswers = prevStatus, prevAnswers })
	buildPageUnitStatus = func(string) (string, error) { return "active", nil }
	writeDefinition(t, "  build:\n    command: cargo build\n")
	// The registry keeps a site's resolved path, /private/var on macOS.
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: path, HostPort: 3000, Framework: "compiled"}); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeDefinition installs the store definition the fixture site runs, with
// build appended under its dev_server.
func writeDefinition(t *testing.T, build string) {
	t.Helper()
	fwDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: compiled\ndev_server:\n  command: cargo run\n" + build
	if err := os.WriteFile(fwDir+"/compiled.yaml", []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getBuildPage(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
	req.Header.Set("X-Lerd-Build-Path", path)
	req.Header.Set("X-Lerd-Build-Host", "rs.test")
	rec := httptest.NewRecorder()
	serveBuildPage(rec, req)
	return rec
}

func TestBuildPage_firstBuildSaysCompiling(t *testing.T) {
	path := buildPageFixture(t)
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding})
	_ = os.WriteFile(config.BuildLogPath(path), []byte("   Compiling serde v1.0\n   Compiling axum v0.8\n"), 0o644)

	rec := getBuildPage(t, path)
	body := rec.Body.String()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{"Compiling", "rs.test", "first build can take a few minutes", `http-equiv="refresh"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	// lerd share serves this page to the internet; the output stays local.
	if strings.Contains(body, "serde") {
		t.Errorf("build output reached the page:\n%s", body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After for clients that are not a browser")
	}
}

func TestBuildPage_afterAGoodBuildSaysRebuilding(t *testing.T) {
	path := buildPageFixture(t)
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true})
	body := getBuildPage(t, path).Body.String()
	if !strings.Contains(body, "Rebuilding") || strings.Contains(body, "first build") {
		t.Fatalf("want the rebuilding page, got:\n%s", body)
	}
}

func TestBuildPage_aFailedBuildSaysSoWithoutTheCompilerOutput(t *testing.T) {
	path := buildPageFixture(t)
	buildPageUnitStatus = func(string) (string, error) { return "failed", nil }
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateFailed, Built: true})
	_ = os.WriteFile(config.BuildLogPath(path), []byte("error[E0425]: cannot find value `x` in /home/u/secret/src/main.rs\n"), 0o644)
	body := getBuildPage(t, path).Body.String()
	if !strings.Contains(body, "Build failed") || strings.Contains(body, `class="spinner"`) {
		t.Fatalf("want the failed page, got:\n%s", body)
	}
	if strings.Contains(body, "E0425") || strings.Contains(body, "/home/u/secret") {
		t.Fatalf("compiler output reached the page:\n%s", body)
	}
}

// A path no site owns, a worktree vhost that outlived its checkout, keeps the
// 502 nginx would have shown and reports on nothing.
func TestBuildPage_aPathNoSiteOwnsKeepsNginxsError(t *testing.T) {
	buildPageFixture(t)
	rec := getBuildPage(t, "/etc")
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "/etc") {
		t.Fatalf("status %d for a path no site owns: %s", rec.Code, rec.Body.String())
	}
}

func TestBuildLogTail_keepsTheLastLines(t *testing.T) {
	path := buildPageFixture(t)
	var b strings.Builder
	for i := range 50 {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i%3))
		b.WriteString("\n")
	}
	b.WriteString("the last one\n")
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding})
	_ = os.WriteFile(config.BuildLogPath(path), []byte(b.String()), 0o644)
	lines := buildLogTail(path, 5)
	if len(lines) != 5 || lines[4] != "the last one" {
		t.Fatalf("got %q", lines)
	}
}

func TestBuildPage_aLANClientCannotAskForIt(t *testing.T) {
	path := buildPageFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
	req.RemoteAddr = "203.0.113.7:51000"
	req.Header.Set("X-Lerd-Build-Path", path)
	rec := httptest.NewRecorder()
	withBuildPage(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

func getBuildRoute(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sites/rs.test/build", nil)
	if !buildRoute(rec, req, "rs.test", []string{"build"}) {
		t.Fatal("route not taken")
	}
	return rec.Body.String()
}

// The Build tab shows the last build's output whatever its state.
func TestBuildRoute_tailsTheLastBuild(t *testing.T) {
	path := buildPageFixture(t)
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding})
	_ = os.WriteFile(config.BuildLogPath(path), []byte("   Compiling tokio v1\n"), 0o644)
	if body := getBuildRoute(t); !strings.Contains(body, `"enabled":true`) || !strings.Contains(body, `"state":"building"`) || !strings.Contains(body, "Compiling tokio v1") {
		t.Fatalf("while building: %s", body)
	}
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilt, Built: true})
	if body := getBuildRoute(t); !strings.Contains(body, `"state":"built"`) || !strings.Contains(body, "Compiling tokio v1") {
		t.Fatalf("after the build: %s", body)
	}
}

func TestBuildRoute_aSiteThatDoesNotBuildSaysSo(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "")
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding})
	if body := getBuildRoute(t); !strings.Contains(body, `"enabled":false`) || strings.Contains(body, "building") {
		t.Fatalf("got %s", body)
	}
}

func TestBuildPage_aStoppedServerIsNotCalledRebuilding(t *testing.T) {
	path := buildPageFixture(t)
	var asked string
	buildPageUnitStatus = func(unit string) (string, error) { asked = unit; return "inactive", nil }

	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilt, Built: true})
	body := getBuildPage(t, path).Body.String()
	if !strings.Contains(body, "Dev server stopped") || strings.Contains(body, "Rebuilding") {
		t.Fatalf("want the stopped page, got:\n%s", body)
	}
	if asked != config.HostProxyWorkerUnit("rs") {
		t.Fatalf("asked about %q", asked)
	}

	// A server restarting itself after a change is still rebuilding.
	buildPageUnitStatus = func(string) (string, error) { return "active", nil }
	if body := getBuildPage(t, path).Body.String(); !strings.Contains(body, "Rebuilding") {
		t.Fatalf("an active unit is rebuilding, got:\n%s", body)
	}

	// Stopped before it ever built is still stopped, not compiling forever.
	buildPageUnitStatus = func(string) (string, error) { return "inactive", nil }
	_ = config.WriteBuildState(path, config.BuildState{})
	if body := getBuildPage(t, path).Body.String(); !strings.Contains(body, "Dev server stopped") {
		t.Fatalf("a never-built stopped server, got:\n%s", body)
	}
}

func TestBuildPage_anAppThatDroppedTheRequestKeepsItsOwnError(t *testing.T) {
	path := buildPageFixture(t)
	buildPageAnswers = prevAnswersForTest
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilt, Built: true})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	// nginx names the host by an address only the container network has
	// (pasta's gateway), so the port is also tried on loopback.
	for _, status := range []string{"502", "504"} {
		req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
		req.Header.Set("X-Lerd-Build-Path", path)
		req.Header.Set("X-Lerd-Build-Upstream", "169.254.1.2:"+port)
		req.Header.Set("X-Lerd-Build-Status", status)
		rec := httptest.NewRecorder()
		serveBuildPage(rec, req)
		if strconv.Itoa(rec.Code) != status || strings.Contains(rec.Body.String(), "Rebuilding") {
			t.Fatalf("a server that answers its port is not rebuilding: %d\n%s", rec.Code, rec.Body.String())
		}
	}
}

func TestBuildPage_aClosedPortGetsThePage(t *testing.T) {
	path := buildPageFixture(t)
	buildPageAnswers = prevAnswersForTest
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true})
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
	req.Header.Set("X-Lerd-Build-Path", path)
	req.Header.Set("X-Lerd-Build-Upstream", addr)
	req.Header.Set("X-Lerd-Build-Status", "502")
	rec := httptest.NewRecorder()
	serveBuildPage(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Rebuilding") {
		t.Fatalf("got %d\n%s", rec.Code, rec.Body.String())
	}
}

func TestBuildPage_aFrameworkThatDoesNotBuildKeepsNginxsOwn502(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "")
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding})
	rec := getBuildPage(t, path)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "502 Bad Gateway") || strings.Contains(rec.Body.String(), "Compiling") {
		t.Fatalf("got %d\n%s", rec.Code, rec.Body.String())
	}
}

func TestBuildPage_aPageThisLerdDoesNotKnowIsRefusedNotGuessed(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "  build:\n    command: cargo build\n    page: confetti\n")
	if rec := getBuildPage(t, path); rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "Compiling") {
		t.Fatalf("got %d\n%s", rec.Code, rec.Body.String())
	}
}

func TestBuildPage_aServerTheWrapperNeverRanSaysStartingNotCompiling(t *testing.T) {
	path := buildPageFixture(t)
	body := getBuildPage(t, path).Body.String()
	if !strings.Contains(body, "<h1>Starting</h1>") || strings.Contains(body, "first build") {
		t.Fatalf("no build state yet, got:\n%s", body)
	}
}

// On a held socket the port always accepts, so a timeout is the only sign of a
// watcher whose build failed: say so rather than hand back a bare 504.
func TestBuildPage_aTimeoutOnAHeldSocketPointsAtTheLog(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "  build:\n    command: cargo build\n  socket: inherit\n")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	buildPageAnswers = prevAnswersForTest
	get := func(status string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
		req.Header.Set("X-Lerd-Build-Path", path)
		req.Header.Set("X-Lerd-Build-Upstream", ln.Addr().String())
		req.Header.Set("X-Lerd-Build-Status", status)
		rec := httptest.NewRecorder()
		serveBuildPage(rec, req)
		return rec
	}
	rec := get("504")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Not answering") || !strings.Contains(rec.Body.String(), "log") {
		t.Fatalf("got %d\n%s", rec.Code, rec.Body.String())
	}
	// A request the server dropped is still the app's own 502.
	if rec := get("502"); rec.Code != http.StatusBadGateway {
		t.Fatalf("a dropped request got %d", rec.Code)
	}
}

// A server that builds fine but exits at start-up (a failed migration, a bad
// config) restarts every few seconds; calling that a rebuild hides it.
func TestBuildPage_aServerThatKeepsExitingSaysSo(t *testing.T) {
	path := buildPageFixture(t)
	buildPageUnitStatus = func(string) (string, error) { return "activating", nil }
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilt, Built: true})
	body := getBuildPage(t, path).Body.String()
	if !strings.Contains(body, "Dev server keeps exiting") || strings.Contains(body, "Rebuilding") || !strings.Contains(body, "log") {
		t.Fatalf("got:\n%s", body)
	}
	// While lerd builds, the unit is starting too: that is still a build.
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true})
	if body := getBuildPage(t, path).Body.String(); !strings.Contains(body, "Rebuilding") {
		t.Fatalf("a build in progress got:\n%s", body)
	}
}

func TestBuildPage_carriesTheLerdMark(t *testing.T) {
	body := buildPageHTML("rs.test", config.BuildState{State: config.BuildStateFailed}, "")
	if !strings.Contains(body, "<svg") || strings.Contains(body, `<div class="logo">L</div>`) {
		t.Fatalf("got:\n%s", body)
	}
}

// A dev server that cannot start because its runtime is missing says so,
// rather than leaving a bare 502 that reads like a crash.
func TestBuildPage_aMissingRuntimeSaysWhatToInstall(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "  runtime: {name: lerdtest-rt, label: LerdRT, binary: [lerdtest-missing-rt]}\n")
	buildPageUnitStatus = func(string) (string, error) { return "activating", nil }
	rec := getBuildPage(t, path)
	body := rec.Body.String()
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(body, "LerdRT is not installed") || !strings.Contains(body, "lerd runtime:install lerdtest-rt@latest") {
		t.Fatalf("%d\n%s", rec.Code, body)
	}
}

// A build cut off when its server was stopped leaves "building" on disk; with
// nothing running, the Build tab and the badge do not spin for it.
func TestBuildRoute_aBuildWhoseServerIsNotRunningIsNotShownBuilding(t *testing.T) {
	path := buildPageFixture(t)
	buildPageUnitStatus = func(string) (string, error) { return "inactive", nil }
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true})
	if body := getBuildRoute(t); strings.Contains(body, `"state":"building"`) {
		t.Fatalf("a stopped server shows as building: %s", body)
	}
}

// A server that answers, a prebuilt binary or a toolchain lerd does not look
// in, keeps its own 502 even when lerd cannot find the declared runtime.
func TestBuildPage_aServerThatAnswersKeepsItsErrorWhateverTheRuntime(t *testing.T) {
	path := buildPageFixture(t)
	writeDefinition(t, "  runtime: {name: lerdtest-rt, label: LerdRT, binary: [lerdtest-missing-rt]}\n")
	buildPageAnswers = func(string) bool { return true }
	req := httptest.NewRequest(http.MethodGet, "/_lerd/build", nil)
	req.Header.Set("X-Lerd-Build-Path", path)
	req.Header.Set("X-Lerd-Build-Upstream", "169.254.1.2:3000")
	rec := httptest.NewRecorder()
	serveBuildPage(rec, req)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "not installed") {
		t.Fatalf("%d\n%s", rec.Code, rec.Body.String())
	}
}
