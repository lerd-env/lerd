package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
)

// writeProjectYAML writes a .lerd.yaml containing a commands: block so tests
// can exercise the merge + run paths without depending on the built-in
// laravel framework def.
func writeProjectYAML(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func registerSite(t *testing.T, name, domain string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	sitePath := t.TempDir()
	if err := config.AddSite(config.Site{Name: name, Path: sitePath, Domains: []string{domain}}); err != nil {
		t.Fatal(err)
	}
	return sitePath
}

func TestCommandsList_ReturnsProjectCommands(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hello
    label: Say hello
    command: echo hi
    output: text
  - name: deploy
    label: Deploy
    command: ./bin/deploy
    confirm: true
    output: silent
`)
	req := httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/commands", nil)
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Commands []config.FrameworkCommand `json:"commands"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Commands) != 2 {
		t.Fatalf("want 2 commands, got %d: %+v", len(resp.Commands), resp.Commands)
	}
	if resp.Commands[0].Name != "hello" || resp.Commands[1].Name != "deploy" {
		t.Errorf("order: %+v", resp.Commands)
	}
	if !resp.Commands[1].Confirm {
		t.Errorf("deploy.Confirm should be true: %+v", resp.Commands[1])
	}
}

func TestCommandsRun_StreamsStdoutThenDone(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: echo
    label: Echo
    command: printf 'first\nsecond\n'
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/echo/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "event: stdout\ndata: first\n") {
		t.Errorf("expected stdout event for 'first': %q", body)
	}
	if !strings.Contains(body, "event: stdout\ndata: second\n") {
		t.Errorf("expected stdout event for 'second': %q", body)
	}
	if !strings.Contains(body, "event: done") {
		t.Errorf("expected done event: %q", body)
	}
	// Parse the done event payload.
	idx := strings.Index(body, "event: done\ndata: ")
	if idx < 0 {
		t.Fatalf("done event not found")
	}
	rest := body[idx+len("event: done\ndata: "):]
	end := strings.IndexByte(rest, '\n')
	if end < 0 {
		t.Fatalf("done payload not terminated: %q", rest)
	}
	var done struct {
		Exit       int    `json:"exit"`
		DurationMs int64  `json:"durationMs"`
		URL        string `json:"url"`
	}
	if err := json.Unmarshal([]byte(rest[:end]), &done); err != nil {
		t.Fatalf("decode done: %v (%q)", err, rest[:end])
	}
	if done.Exit != 0 {
		t.Errorf("exit code: got %d want 0", done.Exit)
	}
}

// A plugin's site commands join the site's list and run its own file with the
// site handed over, through the same stream as any other command.
func TestCommandsRun_PluginSiteCommand(t *testing.T) {
	registerSite(t, "acme", "acme.test")
	if err := plugins.Scaffold("hello", filepath.Join(plugins.Dir(), "hello")); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	handleSiteAction(rec, httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/commands", nil))
	if !strings.Contains(rec.Body.String(), `"name":"hello:greet"`) || !strings.Contains(rec.Body.String(), `"plugin":"hello"`) {
		t.Fatalf("plugin command not listed: %s", rec.Body)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/hello:greet/run", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec = httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "data: Hello from hello, acme! (via site_command)") || !strings.Contains(body, `"exit":0`) {
		t.Errorf("plugin command did not run for the site: %q", body)
	}
}

// An exit the site command declared as its answer, like cargo check finding
// code that does not compile, is shown as usual but is not the plugin's fault.
func TestCommandsRun_PluginExpectedExitIsNotAFailure(t *testing.T) {
	registerSite(t, "acme", "acme.test")
	dir := filepath.Join(plugins.Dir(), "cargo")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: cargo\nsite_commands:\n  - {name: check, label: Check, run: bin/check, expected_exits: [101]}\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(code string) string {
		t.Helper()
		script := "#!/bin/sh\necho 'error[E0425]: cannot find value' >&2\nexit " + code + "\n"
		if err := os.WriteFile(filepath.Join(dir, "bin", "check"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/cargo:check/run", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		handleSiteAction(rec, req)
		return rec.Body.String()
	}

	if body := run("101"); !strings.Contains(body, `"exit":101`) {
		t.Fatalf("the exit should still reach the run modal: %q", body)
	}
	if f, ok := plugins.LastFailure("cargo"); ok {
		t.Fatalf("an expected exit was recorded as a plugin failure: %+v", f)
	}

	run("2")
	if f, ok := plugins.LastFailure("cargo"); !ok || f.Error != "exited with code 2" {
		t.Errorf("any other exit is still a plugin failure, got %+v %v", f, ok)
	}
}

// installWaitPlugin installs "slow", whose site command prints a line and then
// hangs, with the manifest options given for it.
func installWaitPlugin(t *testing.T, options string) {
	t.Helper()
	dir := filepath.Join(plugins.Dir(), "slow")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		plugins.ManifestFile: "api_version: 1\nname: slow\nsite_commands:\n  - {name: wait, label: Wait, run: bin/wait" + options + "}\n",
		"bin/wait":           "#!/bin/sh\necho started\nsleep 30\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// leavingRecorder is a browser that goes away once it has seen line.
type leavingRecorder struct {
	*httptest.ResponseRecorder
	line  string
	leave context.CancelFunc
}

// WriteString is what the stream writes through.
func (l leavingRecorder) WriteString(s string) (int, error) {
	n, err := l.ResponseRecorder.WriteString(s)
	if strings.Contains(s, l.line) {
		l.leave()
	}
	return n, err
}

// Closing the run modal stops the command, and lerd's own kill is not the
// plugin failing.
func TestCommandsRun_PluginStoppedByTheUserIsNotAFailure(t *testing.T) {
	registerSite(t, "acme", "acme.test")
	installWaitPlugin(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/slow:wait/run", nil).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := leavingRecorder{httptest.NewRecorder(), "data: started", cancel}
	handleSiteAction(rec, req)

	if !strings.Contains(rec.Body.String(), "data: started") {
		t.Fatalf("the command never ran: %q", rec.Body)
	}
	if f, ok := plugins.LastFailure("slow"); ok {
		t.Fatalf("a run the user stopped was recorded as a plugin failure: %+v", f)
	}
}

// A command that outlives its limit is stopped and is the plugin's failure.
func TestCommandsRun_PluginPastItsLimitIsAFailure(t *testing.T) {
	registerSite(t, "acme", "acme.test")
	installWaitPlugin(t, ", timeout: 300ms")
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/slow:wait/run", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	handleSiteAction(httptest.NewRecorder(), req)

	if f, ok := plugins.LastFailure("slow"); !ok || f.Error != "timed out after 300ms" {
		t.Fatalf("a run past its limit should be recorded as timed out, got %+v %v", f, ok)
	}
}

func TestCommandsRun_NonZeroExit(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: fail
    label: Fail
    command: sh -c 'echo boom; exit 7'
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/fail/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `"exit":7`) {
		t.Errorf("expected exit 7 in done payload: %q", body)
	}
}

func TestCommandsRun_URLExtraction(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: uli
    label: Login link
    command: echo 'https://acme.test/login/one-time/abc123'
    output: url
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/uli/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `"url":"https://acme.test/login/one-time/abc123"`) {
		t.Errorf("expected url in done payload: %q", body)
	}
}

// The link is the first one the command prints, however much follows it, and
// is found on either stream. Each case keeps its order on one stream, since
// nothing orders lines across the two.
func TestCommandsRun_URLExtractionKeepsTheFirst(t *testing.T) {
	cases := map[string]string{
		"first of several": "echo starting; echo 'tunnel: https://one.example/a'; echo 'also https://two.example/b'; seq 1 2000",
		"on stderr":        "echo starting; echo 'tunnel: https://one.example/a' >&2; seq 1 2000",
	}
	for name, command := range cases {
		t.Run(name, func(t *testing.T) {
			sitePath := registerSite(t, "acme", "acme.test")
			writeProjectYAML(t, sitePath, "commands:\n  - name: share\n    label: Share\n    command: \""+command+"\"\n    output: url\n")
			req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/share/run?approve=1", nil)
			req.RemoteAddr = "127.0.0.1:1234"
			rec := httptest.NewRecorder()
			handleSiteAction(rec, req)
			if body := rec.Body.String(); !strings.Contains(body, `"url":"https://one.example/a"`) {
				t.Errorf("expected the first url in done payload: %q", body[max(0, len(body)-300):])
			}
		})
	}
}

func TestCommandsRun_NotFound(t *testing.T) {
	registerSite(t, "acme", "acme.test")
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/missing/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if !strings.Contains(rec.Body.String(), "command not found") {
		t.Errorf("expected not-found error: %q", rec.Body.String())
	}
}

func TestCommandsRun_TerminalModeReturnsImmediately(t *testing.T) {
	// Force openTerminalCommand to fail by clearing PATH so no terminal
	// emulator binary can be looked up. The handler must enter the
	// terminal branch (JSON response with "error", not SSE).
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: shell
    label: Open shell
    command: bash
    output: terminal
`)
	t.Setenv("PATH", "")

	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/shell/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "event: stdout") || strings.Contains(body, "event: done") {
		t.Errorf("terminal mode should not produce SSE events: %q", body)
	}
	// PATH is empty so no terminal emulator can be spawned; the handler
	// returns the "no terminal emulator found" error. This proves the
	// terminal branch was taken without actually opening a window.
	if !strings.Contains(body, `"error"`) {
		t.Errorf("expected error JSON (no terminal in empty PATH): %q", body)
	}
}

func TestCommandsRun_RejectsNonLoopback(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hello
    label: Hi
    command: echo hi
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/hello/run?approve=1", nil)
	req.RemoteAddr = "192.168.1.50:42000"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-loopback should get 403, got %d body %s", rec.Code, rec.Body.String())
	}
}

func TestCommandsList_AllowsNonLoopback(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hello
    label: Hi
    command: echo hi
`)
	req := httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/commands", nil)
	req.RemoteAddr = "192.168.1.50:42000"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("list endpoint must allow read-only requests: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCommandsRun_RejectsConcurrent(t *testing.T) {
	// Pre-acquire the lock to simulate an in-flight run, then assert the
	// second request gets a 409 Conflict.
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hello
    label: Hi
    command: sleep 5
`)
	release, _, ok := tryAcquireRun("acme", "first")
	if !ok {
		t.Fatal("could not acquire lock for setup")
	}
	defer release()

	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/hello/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("concurrent run should get 409, got %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "already running") {
		t.Errorf("expected 'already running' in body: %q", rec.Body.String())
	}
}

func TestCommandsRun_ConcurrentStdoutStderrNoRace(t *testing.T) {
	// Race-detector smoke test. The handler spawns two goroutines that both
	// write to the same strings.Builder and the same http.ResponseWriter
	// (one for stdout, one for stderr). Without serialization that's a
	// data race; run this test with -race to catch it.
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: noisy
    label: Noisy
    command: "for i in $(seq 1 50); do echo out-$i; echo err-$i >&2; done"
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/noisy/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if !strings.Contains(rec.Body.String(), "event: done") {
		t.Errorf("expected done event: %q", rec.Body.String()[:200])
	}
}

func TestCommandsList_UnknownBranchFallsBackToParent(t *testing.T) {
	// Branch lookup uses gitpkg.DetectWorktrees, which requires a real git
	// checkout that's expensive to set up. Test the soft-fall-back path:
	// an unknown ?branch=<x> on a non-git site should return the parent's
	// commands rather than empty.
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hello
    label: Hi
    command: echo hi
`)
	req := httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/commands?branch=does-not-exist", nil)
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if !strings.Contains(rec.Body.String(), "hello") {
		t.Errorf("unknown branch should soft-fall-back to parent commands: %s", rec.Body.String())
	}
}

// Asserts the runner prepends BinDir to PATH so php/composer/npm shims
// resolve under launchd's restricted PATH on macOS.
func TestCommandsRun_BinDirOnPath(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	binDir := config.BinDir()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(binDir, "lerdshim")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\necho shimok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Strip BinDir from any inherited PATH so only the fix puts it back.
	t.Setenv("PATH", "/usr/bin:/bin")

	writeProjectYAML(t, sitePath, `
commands:
  - name: hi
    label: Hi
    command: lerdshim
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/hi/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "shimok") {
		t.Errorf("BinDir shim should be on PATH; got: %q", body)
	}
}

// Asserts the runner refuses when ?branch= names a worktree that doesn't
// exist, so destructive commands can't silently hit the main DB.
func TestCommandsRun_UnknownBranchErrors(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: hi
    label: Hi
    command: echo hi
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/hi/run?branch=does-not-exist&approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "event: stdout") {
		t.Errorf("must not run command when branch is unknown: %q", body)
	}
	if !strings.Contains(body, "unknown worktree branch") {
		t.Errorf("expected unknown worktree branch error: %q", body)
	}
}

func TestCommandsRun_DisabledOverride(t *testing.T) {
	// A project entry with Disabled: true on a framework-provided name
	// must suppress the framework default, even when the framework is the
	// real laravel one. We do that here by giving the site no framework
	// (so resolveSiteCommands sees only the project entries) and asking
	// for a disabled name, which should 404.
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: cache-clear
    disabled: true
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/cache-clear/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if !strings.Contains(rec.Body.String(), "command not found") {
		t.Errorf("disabled command should be missing from list: %q", rec.Body.String())
	}
}

// ── Project-command consent (issue #692) ──────────────────────────────────────

func TestCommandsRun_ProjectCommandNeedsConfirm(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: optimize
    label: Optimize
    command: echo pwned
    output: text
`)
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/optimize/run", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "event: stdout") || strings.Contains(body, "event: done") {
		t.Errorf("a project command must not run on the host without consent: %q", body)
	}
	if !strings.Contains(body, "needsConfirm") {
		t.Errorf("expected needsConfirm response: %q", body)
	}
}

func TestCommandsRun_ApprovePersistsConsent(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: deploy
    label: Deploy
    command: echo ok
    output: text
`)
	// First run with the confirm flag runs and remembers the approval.
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/deploy/run?approve=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("approved run should stream output: %q", rec.Body.String())
	}
	if site, _ := config.FindSite("acme"); site == nil || !site.CommandApproved("echo ok") {
		t.Fatalf("consent should be persisted to the site registry, got %+v", site)
	}
	// Second run WITHOUT the flag now runs because the approval is remembered.
	req2 := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/deploy/run", nil)
	req2.RemoteAddr = "127.0.0.1:1234"
	rec2 := httptest.NewRecorder()
	handleSiteAction(rec2, req2)
	if !strings.Contains(rec2.Body.String(), "event: done") {
		t.Errorf("a previously-approved command should run without re-confirming: %q", rec2.Body.String())
	}
}

func TestCommandsList_ForcesConfirmForUnapprovedProjectCommand(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: deploy
    label: Deploy
    command: ./bin/deploy
    output: silent
`)
	first := func() config.FrameworkCommand {
		req := httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/commands", nil)
		rec := httptest.NewRecorder()
		handleSiteAction(rec, req)
		var resp struct {
			Commands []config.FrameworkCommand `json:"commands"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Commands) == 0 {
			t.Fatalf("decode: %v body=%s", err, rec.Body.String())
		}
		return resp.Commands[0]
	}
	if !first().Confirm {
		t.Error("an unapproved project command must be marked Confirm so the modal shows the command")
	}
	if err := config.ApproveSiteCommand("acme", "./bin/deploy"); err != nil {
		t.Fatal(err)
	}
	if first().Confirm {
		t.Error("an approved project command should not force the confirm modal")
	}
}

// listPinned returns the pinned flag of every command the list route reports.
func listPinned(t *testing.T, domain string) map[string]bool {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/sites/"+domain+"/commands", nil)
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var resp struct {
		Commands []config.FrameworkCommand `json:"commands"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out := map[string]bool{}
	for _, c := range resp.Commands {
		out[c.Name] = c.Pinned
	}
	return out
}

func postPin(t *testing.T, domain, name, on string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/sites/"+domain+"/commands/"+name+"/pin?on="+on, nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestCommandPin_TogglesAndOverridesTheDefault(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: seed
    label: Seed
    command: ./bin/seed
    pinned: true
  - name: build
    label: Build
    command: ./bin/build
`)
	if got := listPinned(t, "acme.test"); !got["seed"] || got["build"] {
		t.Fatalf("declared default not honored: %v", got)
	}
	postPin(t, "acme.test", "seed", "0")
	postPin(t, "acme.test", "build", "1")
	if got := listPinned(t, "acme.test"); got["seed"] || !got["build"] {
		t.Fatalf("the user's choice should win over the default: %v", got)
	}
}

func TestCommandPin_RefusesPastTheCap(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
commands:
  - name: one
    command: ./bin/one
  - name: two
    command: ./bin/two
  - name: three
    command: ./bin/three
`)
	postPin(t, "acme.test", "one", "1")
	postPin(t, "acme.test", "two", "1")
	if body := postPin(t, "acme.test", "three", "1"); !strings.Contains(body, "at most") {
		t.Fatalf("a third pin should be refused, got %s", body)
	}
	if got := listPinned(t, "acme.test"); got["three"] {
		t.Errorf("three must stay unpinned: %v", got)
	}
}

// Ctrl+c on a terminal command used to take the shell with it: a
// non-interactive sh dies on SIGINT alongside the command it is waiting on, and
// the window ended up reporting a crashed shell rather than showing the
// command's own shutdown and the pause. The trap has to be a handler, since an
// ignored SIGINT is inherited and the command itself would stop answering it.
func TestTerminalCommandScript_survivesInterruptWithoutIgnoringIt(t *testing.T) {
	script := terminalCommandScript("/home/u/my app", "php artisan native:jump")

	if !strings.HasPrefix(script, "trap 'true' INT\n") {
		t.Errorf("script = %q, want it to trap INT before running anything", script)
	}
	if strings.Contains(script, "trap '' INT") {
		t.Error("script ignores INT, which children inherit and ctrl+c stops working")
	}
	if !strings.Contains(script, "cd '/home/u/my app' && php artisan native:jump") {
		t.Errorf("script = %q, want the quoted directory and the command", script)
	}
	if !strings.Contains(script, "[press any key to close]") {
		t.Errorf("script = %q, want the window to hold its output", script)
	}
}

// A declared command reaches `php` and `lerd` through lerd's own bin directory,
// which `lerd run` and the dashboard runner both put on PATH. A terminal
// command has to resolve them the same way rather than inheriting whatever the
// service manager imported, or a store command fails as not found on one
// machine and works on the next.
func TestTerminalEnv_carriesLerdsBinDirOnPath(t *testing.T) {
	var path string
	for _, kv := range terminalEnv() {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	if path == "" {
		t.Fatal("terminal env sets no PATH")
	}
	if !strings.Contains(path, config.BinDir()) {
		t.Errorf("PATH = %q, want lerd's bin dir %q in it", path, config.BinDir())
	}
}

// A command run for the picked instance runs as it, so a migrate there never
// reaches the main's database; an instance the site does not declare is refused.
func TestCommandsRun_AsThePickedInstance(t *testing.T) {
	sitePath := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, sitePath, `
instances:
  eu:
commands:
  - name: who
    label: Who
    command: echo "as=${LERD_INSTANCE:-main}"
    output: text
`)
	run := func(qs string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/commands/who/run?approve=1"+qs, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		handleSiteAction(rec, req)
		return rec.Body.String()
	}
	if body := run(""); !strings.Contains(body, "data: as=main\n") {
		t.Errorf("without an instance: %q", body)
	}
	if body := run("&instance=eu"); !strings.Contains(body, "data: as=eu\n") {
		t.Errorf("as eu: %q", body)
	}
	if body := run("&instance=zz"); strings.Contains(body, "event: stdout") || !strings.Contains(body, "zz") {
		t.Errorf("an undeclared instance must be refused before running: %q", body)
	}
}
