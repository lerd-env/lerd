package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func buildFixture(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.rs"), []byte("fn main() {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEnsureBuilt_buildsOnceThenSkipsUntilSourcesChange(t *testing.T) {
	dir := buildFixture(t)
	spec := &config.DevServerBuild{Command: "cargo build", Watch: []string{"src"}}
	runs := 0
	run := func(string) error { runs++; return nil }

	if err := ensureBuilt(dir, spec, run); err != nil {
		t.Fatal(err)
	}
	if err := ensureBuilt(dir, spec, run); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("unchanged sources rebuilt: %d runs", runs)
	}
	st := config.ReadBuildState(dir)
	if st.State != config.BuildStateBuilt || !st.Built {
		t.Fatalf("state = %+v", st)
	}

	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "src", "main.rs"), later, later)
	if err := ensureBuilt(dir, spec, run); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("a source change did not rebuild: %d runs", runs)
	}
}

func TestEnsureBuilt_aFailedBuildWaitsForASourceChange(t *testing.T) {
	dir := buildFixture(t)
	spec := &config.DevServerBuild{Command: "cargo build", Watch: []string{"src"}}
	runs := 0
	fail := func(string) error { runs++; return errors.New("exit status 101") }

	if err := ensureBuilt(dir, spec, fail); err == nil {
		t.Fatal("a failed build must fail the start")
	}
	// The unit restarts every few seconds; the same broken sources must not
	// be compiled again on each restart.
	if err := ensureBuilt(dir, spec, fail); err == nil {
		t.Fatal("still broken, the start must still fail")
	}
	if runs != 1 {
		t.Fatalf("broken sources rebuilt on restart: %d runs", runs)
	}
	if st := config.ReadBuildState(dir); st.State != config.BuildStateFailed || st.Built {
		t.Fatalf("state = %+v", st)
	}

	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "src", "main.rs"), later, later)
	if err := ensureBuilt(dir, spec, func(string) error { runs++; return nil }); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("the fix was not built: %d runs", runs)
	}
}

func TestEnsureBuilt_aRebuildKeepsBuiltSoThePageSaysRebuilding(t *testing.T) {
	dir := buildFixture(t)
	spec := &config.DevServerBuild{Command: "cargo build", Watch: []string{"src"}}
	_ = ensureBuilt(dir, spec, func(string) error { return nil })

	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "src", "main.rs"), later, later)
	var during config.BuildState
	_ = ensureBuilt(dir, spec, func(string) error { during = config.ReadBuildState(dir); return nil })
	if during.State != config.BuildStateBuilding || !during.Built {
		t.Fatalf("while rebuilding, state = %+v", during)
	}
}

func TestDevServerRunCommand_quotesEachPartAndFallsBackWithoutLerd(t *testing.T) {
	got := devServerRunCommand("/usr/local/bin/lerd", "/home/u/app", "env PORT=3000 cargo run")
	want := `[ -x '/usr/local/bin/lerd' ] && exec '/usr/local/bin/lerd' dev-server-run '/home/u/app' 'env PORT=3000 cargo run'; env PORT=3000 cargo run`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestDevServerRunCommand_runsTheServerWhenLerdIsGone(t *testing.T) {
	out, err := exec.Command("/bin/sh", "-c", devServerRunCommand("/nonexistent/lerd", "/a", "echo served")).Output()
	if err != nil || strings.TrimSpace(string(out)) != "served" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestWrapDevServerBuild_everyDevServerUnitButNoOtherWorker(t *testing.T) {
	prev := devServerSiteFor
	t.Cleanup(func() { devServerSiteFor = prev })
	devServerSiteFor = func(string) string { return "app" }

	unit := config.HostProxyWorkerUnit("app")
	// Wrapped whatever the definition says today: the wrapper reads it at start.
	if got := wrapDevServerBuild(unit, "/a", "npm run dev"); !strings.Contains(got, " dev-server-run '/a' 'npm run dev'") {
		t.Fatalf("dev server not wrapped: %s", got)
	}
	if got := wrapDevServerBuild(unit+"-feature", "/a-feature", "cargo run"); !strings.Contains(got, "dev-server-run '/a-feature'") {
		t.Fatalf("worktree dev server not wrapped: %s", got)
	}
	if got := wrapDevServerBuild("lerd-queue-app", "/a", "cargo run -- queue:work"); got != "cargo run -- queue:work" {
		t.Fatalf("a queue worker must not build: %s", got)
	}
	devServerSiteFor = func(string) string { return "" }
	if got := wrapDevServerBuild(unit, "/a", "cargo run"); got != "cargo run" {
		t.Fatalf("a checkout no site owns must not be wrapped: %s", got)
	}
}

func TestRunDevServer_startsTheServerUnlessTheBuildFailed(t *testing.T) {
	dir := buildFixture(t)
	prevFor, prevExec := devServerFor, devServerExec
	t.Cleanup(func() { devServerFor, devServerExec = prevFor, prevExec })
	ran := ""
	devServerExec = func(c string, _ *os.File) error { ran = c; return nil }

	// Nothing to build, or nothing lerd could look up: the server just starts.
	devServerFor = func(string) (*config.Site, *config.FrameworkDevServer) { return nil, nil }
	if err := runDevServer(dir, "npm run dev"); err != nil || ran != "npm run dev" {
		t.Fatalf("ran %q, %v", ran, err)
	}

	ran = ""
	devServerFor = func(string) (*config.Site, *config.FrameworkDevServer) {
		return nil, &config.FrameworkDevServer{Build: &config.DevServerBuild{Command: "exit 3", Watch: []string{"src"}}}
	}
	if err := runDevServer(dir, "cargo run"); err == nil || ran != "" {
		t.Fatalf("a failed build started the server: ran %q, %v", ran, err)
	}

	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "src", "main.rs"), later, later)
	devServerFor = func(string) (*config.Site, *config.FrameworkDevServer) {
		return nil, &config.FrameworkDevServer{Build: &config.DevServerBuild{Command: "true", Watch: []string{"src"}}}
	}
	if err := runDevServer(dir, "cargo run"); err != nil || ran != "cargo run" {
		t.Fatalf("a good build did not start the server: ran %q, %v", ran, err)
	}
}

// systemd reads a backslash in ExecStart as an escape, so a command that
// carries its own quotes (a version manager's path) must not gain one.
func TestDevServerRunCommand_quotesWithoutABackslashForSystemd(t *testing.T) {
	got := devServerRunCommand("/nonexistent/lerd", "/a", `printf '%s|' 'a b'`)
	if strings.Contains(got, `\`) {
		t.Fatalf("a backslash reaches the unit: %s", got)
	}
	out, err := exec.Command("/bin/sh", "-c", got).Output()
	if err != nil || string(out) != "a b|" {
		t.Fatalf("got %q, %v from %s", out, err, got)
	}
}

// A build can fail on its environment (a database the macros reach, a key not
// wired yet) with every source unchanged, so the skip only covers the restarts
// right after the failure.
func TestEnsureBuilt_aFailureIsRetriedOnceItIsAMinuteOld(t *testing.T) {
	dir := buildFixture(t)
	spec := &config.DevServerBuild{Command: "cargo build", Watch: []string{"src"}}
	runs := 0
	_ = ensureBuilt(dir, spec, func(string) error { runs++; return errors.New("exit status 101") })

	st := config.ReadBuildState(dir)
	st.Finished = time.Now().Add(-2 * time.Minute)
	_ = config.WriteBuildState(dir, st)
	if err := ensureBuilt(dir, spec, func(string) error { runs++; return nil }); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("an old failure was not retried: %d runs", runs)
	}
}

func TestEnsureBuilt_aChangedBuildCommandBuildsAgain(t *testing.T) {
	dir := buildFixture(t)
	runs := 0
	run := func(string) error { runs++; return nil }
	if err := ensureBuilt(dir, &config.DevServerBuild{Command: "go build -o bin/server .", Watch: []string{"src"}}, run); err != nil {
		t.Fatal(err)
	}
	if err := ensureBuilt(dir, &config.DevServerBuild{Command: "go build -tags prod -o bin/server .", Watch: []string{"src"}}, run); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("a new build command on unchanged sources was skipped: %d runs", runs)
	}
}

// A managed Node prefix has to wrap lerd's dev-server-run, not sit inside it,
// so the build step runs under the Node lerd picked for the site too.
func TestWithRuntimePrefix_runsTheWrapperInsideTheRuntime(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "lerd")
	out := filepath.Join(dir, "seen")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$LERDTEST_RUNTIME\" > "+out+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	command := "true"
	composed := withRuntimePrefix("env LERDTEST_RUNTIME=managed", devServerRunCommand(fake, dir, command), command)
	if err := exec.Command("/bin/sh", "-c", composed).Run(); err != nil {
		t.Fatalf("%q: %v", composed, err)
	}
	if got, _ := os.ReadFile(out); strings.TrimSpace(string(got)) != "managed" {
		t.Fatalf("the wrapper ran outside the runtime: %q", got)
	}
	if got := withRuntimePrefix("env X=1", command, command); got != "env X=1 true" {
		t.Fatalf("an unwrapped command keeps the plain prefix: %q", got)
	}
}

// A dev-server site's commands and setup steps run on the host, so they find
// its toolchain where the dev server does, even when the PATH lerd inherited
// leaves ~/.cargo/bin out, as a daemon's or a non-login shell's does.
func TestNewCommandExec_findsTheSitesToolchain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	bin := filepath.Join(home, ".cargo", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "lerdtest-cargo"), []byte("#!/bin/sh\necho ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := newCommandExec(dir, "lerdtest-cargo").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ran" {
		t.Fatalf("%q %v", out, err)
	}
}

// A build that writes a file it watches, cargo's Cargo.lock or go's go.sum,
// is recorded against what it left, so the next start does not build again.
func TestEnsureBuilt_aBuildThatWritesAWatchedFileIsNotRebuilt(t *testing.T) {
	dir := buildFixture(t)
	spec := &config.DevServerBuild{Command: "cargo build", Watch: []string{"src", "Cargo.lock"}}
	runs := 0
	run := func(string) error {
		runs++
		later := time.Now().Add(time.Duration(runs) * time.Minute)
		_ = os.WriteFile(filepath.Join(dir, "Cargo.lock"), []byte("lock"), 0o644)
		_ = os.Chtimes(filepath.Join(dir, "Cargo.lock"), later, later)
		return nil
	}
	_ = ensureBuilt(dir, spec, run)
	_ = ensureBuilt(dir, spec, run)
	if runs != 1 {
		t.Fatalf("the build's own lock file rebuilt it: %d runs", runs)
	}
}

func TestApprovedDevCommand(t *testing.T) {
	block := &config.ProjectConfig{Proxy: &config.ProxyConfig{Command: "cargo run --release"}}
	if cmd, ok := approvedDevCommand("cargo run", "cargo run --release", block); ok || cmd != "cargo run" {
		t.Fatalf("a changed .lerd.yaml command must wait for a re-link: %q %v", cmd, ok)
	}
	if cmd, ok := approvedDevCommand("cargo run", "cargo run -- serve", &config.ProjectConfig{}); !ok || cmd != "cargo run -- serve" {
		t.Fatalf("a changed definition command must follow the store: %q %v", cmd, ok)
	}
	if cmd, ok := approvedDevCommand("cargo run", "cargo run -- serve", nil); !ok || cmd != "cargo run -- serve" {
		t.Fatalf("no .lerd.yaml at all follows the store too: %q %v", cmd, ok)
	}
	if cmd, ok := approvedDevCommand("cargo run", "cargo run", block); !ok || cmd != "cargo run" {
		t.Fatalf("an unchanged command starts: %q %v", cmd, ok)
	}
}
