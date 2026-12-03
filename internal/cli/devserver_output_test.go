package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func cargoMarkers(t *testing.T) *config.DevServerBuild {
	t.Helper()
	ds := &config.FrameworkDevServer{Build: &config.DevServerBuild{
		Command: "cargo build",
		Watch:   []string{"src"},
		Output:  &config.BuildOutput{Start: `^\s*Compiling `, Done: `^\s*Finished `, Failed: `^error`},
	}}
	spec, err := ds.BuildSpec()
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// A watcher's rebuild shows up as a build: the state flips while it runs, its
// lines land in the build log, and the app's own output does not.
func TestBuildOutputWatcher_followsAWatchersRebuild(t *testing.T) {
	dir := buildFixture(t)
	spec := cargoMarkers(t)
	_ = config.WriteBuildState(dir, config.BuildState{State: config.BuildStateBuilt, Built: true, Fingerprint: "old"})
	w := newBuildOutputWatcher(dir, spec)
	defer w.close()

	w.line("GET / 200 in 2ms")
	if st := config.ReadBuildState(dir); st.State != config.BuildStateBuilt {
		t.Fatalf("an app line started a build: %+v", st)
	}
	w.line("\x1b[1m\x1b[32m   Compiling\x1b[0m app v0.1.0")
	if st := config.ReadBuildState(dir); st.State != config.BuildStateBuilding || !st.Built {
		t.Fatalf("a watcher build did not show: %+v", st)
	}
	w.line("    Finished `dev` profile in 1.2s")
	st := config.ReadBuildState(dir)
	if st.State != config.BuildStateBuilt || st.Fingerprint != config.BuildFingerprint(dir, spec) {
		t.Fatalf("the finished build was not recorded against the sources: %+v", st)
	}
	w.line("GET /after 200")
	log, _ := os.ReadFile(config.BuildLogPath(dir))
	if !strings.Contains(string(log), "Compiling") || !strings.Contains(string(log), "Finished") || strings.Contains(string(log), "GET /") {
		t.Fatalf("build log = %q", log)
	}
}

func TestBuildOutputWatcher_aFailedRebuildIsAFailure(t *testing.T) {
	dir := buildFixture(t)
	w := newBuildOutputWatcher(dir, cargoMarkers(t))
	defer w.close()
	w.line("   Compiling app v0.1.0")
	w.line("error[E0425]: cannot find value `x` in this scope")
	if st := config.ReadBuildState(dir); st.State != config.BuildStateFailed {
		t.Fatalf("got %+v", st)
	}
}

// The wrapper stays the dev command's parent: everything it prints still
// reaches the unit's log, and the build lines reach the build log too.
func TestRunDevServerWatched_copiesOutputAndTracksBuilds(t *testing.T) {
	dir := buildFixture(t)
	spec := cargoMarkers(t)
	var out bytes.Buffer
	cmd := `echo "listening"; echo "   Compiling app v0.1.0"; echo "    Finished dev"; echo "GET / 200"; exit 3`
	code := runDevServerWatched(dir, cmd, spec, nil, &out)
	if code != 3 {
		t.Fatalf("exit code %d, want the child's", code)
	}
	for _, want := range []string{"listening", "Compiling", "GET / 200"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("%q did not reach the unit's log: %q", want, out.String())
		}
	}
	if st := config.ReadBuildState(dir); st.State != config.BuildStateBuilt {
		t.Fatalf("state %+v", st)
	}
	log, _ := os.ReadFile(config.BuildLogPath(dir))
	if strings.Contains(string(log), "GET /") || !strings.Contains(string(log), "Finished") {
		t.Fatalf("build log = %q", log)
	}
}

func TestRunDevServerWatched_handsOnTheHeldSocket(t *testing.T) {
	dir := buildFixture(t)
	f, err := listenFile("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	start := time.Now()
	code := runDevServerWatched(dir, `test "$LISTEN_FDS" = 1 && test -e /dev/fd/3 && echo socket-ok`, cargoMarkers(t), f, &out)
	if code != 0 || !strings.Contains(out.String(), "socket-ok") {
		t.Fatalf("code %d out %q after %v", code, out.String(), time.Since(start))
	}
}

// Only a definition that marks its builds keeps lerd as the parent; every
// other dev server still becomes its command, as before.
func TestRunDevServer_staysTheParentOnlyWhenTheDefinitionMarksBuilds(t *testing.T) {
	dir := buildFixture(t)
	prevFor, prevExec, prevWatch, prevExit := devServerFor, devServerExec, devServerWatch, devServerExit
	t.Cleanup(func() {
		devServerFor, devServerExec, devServerWatch, devServerExit = prevFor, prevExec, prevWatch, prevExit
	})
	var how string
	devServerExec = func(string, *os.File) error { how = "exec"; return nil }
	devServerWatch = func(string, string, *config.DevServerBuild, *os.File) int { how = "watch"; return 7 }
	exited := 0
	devServerExit = func(code int) { exited = code }

	plain := &config.FrameworkDevServer{Build: &config.DevServerBuild{Command: "true", Watch: []string{"src"}}}
	devServerFor = func(string) (*config.Site, *config.FrameworkDevServer) { return nil, plain }
	_ = runDevServer(dir, "cargo run")
	if how != "exec" {
		t.Fatalf("a definition without output markers ran %s", how)
	}

	marked := &config.FrameworkDevServer{Build: &config.DevServerBuild{Command: "true", Watch: []string{"src"}, Output: &config.BuildOutput{Start: "Compiling", Done: "Finished", Failed: "^error"}}}
	devServerFor = func(string) (*config.Site, *config.FrameworkDevServer) { return nil, marked }
	_ = runDevServer(dir, "cargo watch -x run")
	if how != "watch" || exited != 7 {
		t.Fatalf("ran %s, exited %d", how, exited)
	}
}

// The failure marker is the first line of the compiler's error, so what follows
// it, the file location and the source, still belongs in the build log, up to
// the next build.
func TestBuildOutputWatcher_keepsTheErrorDetailsAfterTheFailureLine(t *testing.T) {
	dir := buildFixture(t)
	w := newBuildOutputWatcher(dir, cargoMarkers(t))
	defer w.close()
	w.line("   Compiling app v0.1.0")
	w.line("error[E0308]: mismatched types")
	w.line(" --> src/main.rs:3:5")
	w.line("error: could not compile `app`")
	if st := config.ReadBuildState(dir); st.State != config.BuildStateFailed {
		t.Fatalf("state = %+v", st)
	}
	log, _ := os.ReadFile(config.BuildLogPath(dir))
	if !strings.Contains(string(log), "src/main.rs:3:5") || !strings.Contains(string(log), "could not compile") {
		t.Fatalf("the error's details were dropped: %q", log)
	}
	w.line("   Compiling app v0.1.0")
	w.line("    Finished `dev` profile in 1.2s")
	log, _ = os.ReadFile(config.BuildLogPath(dir))
	if st := config.ReadBuildState(dir); st.State != config.BuildStateBuilt || strings.Contains(string(log), "mismatched") {
		t.Fatalf("the next build did not start a fresh log: %+v %q", st, log)
	}
}

// A dev server stopped by SIGTERM exits the way a shell reports it, 143, which
// the unit counts as a clean stop, not 255 from Go's -1 for a signalled child.
func TestRunDevServerWatched_aSignalledChildExitsAsTheShellWould(t *testing.T) {
	dir := buildFixture(t)
	var out bytes.Buffer
	code := runDevServerWatched(dir, "kill -TERM $$", cargoMarkers(t), nil, &out)
	if code != 143 {
		t.Fatalf("exit %d, want 143", code)
	}
}

// A watcher that dies between a start and a done line leaves no build behind
// it: the state stops saying building, and the next start builds again.
func TestBuildOutputWatcher_aBuildCutOffByTheChildsExitIsNotLeftBuilding(t *testing.T) {
	dir := buildFixture(t)
	spec := cargoMarkers(t)
	_ = config.WriteBuildState(dir, config.BuildState{State: config.BuildStateBuilt, Built: true, Fingerprint: config.BuildFingerprint(dir, spec)})
	w := newBuildOutputWatcher(dir, spec)
	w.line("   Compiling app v0.1.0")
	w.end()
	st := config.ReadBuildState(dir)
	if st.State == config.BuildStateBuilding || st.Fingerprint == config.BuildFingerprint(dir, spec) {
		t.Fatalf("an interrupted build is still recorded as %+v", st)
	}
}
