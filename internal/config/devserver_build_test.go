package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDevServerBuild_parsesFromTheDefinition(t *testing.T) {
	var fw Framework
	src := `
name: axum
dev_server:
  command: cargo run
  build:
    command: cargo build
    watch: [src, Cargo.toml]
    page: compiling
`
	if err := yaml.Unmarshal([]byte(src), &fw); err != nil {
		t.Fatal(err)
	}
	b, err := fw.DevServer.BuildSpec()
	if err != nil {
		t.Fatal(err)
	}
	if b == nil || b.Command != "cargo build" || len(b.Watch) != 2 || b.Page != "compiling" {
		t.Fatalf("build = %+v", b)
	}
}

func TestDevServerBuild_absentIsNil(t *testing.T) {
	ds := &FrameworkDevServer{Command: "npm run dev"}
	if b, err := ds.BuildSpec(); b != nil || err != nil {
		t.Fatalf("got %+v, %v", b, err)
	}
	var none *FrameworkDevServer
	if b, err := none.BuildSpec(); b != nil || err != nil {
		t.Fatalf("nil dev server: got %+v, %v", b, err)
	}
}

func TestDevServerBuild_refusesUnknownPageByName(t *testing.T) {
	ds := &FrameworkDevServer{Build: &DevServerBuild{Command: "cargo build", Page: "spinner"}}
	_, err := ds.BuildSpec()
	if err == nil || !strings.Contains(err.Error(), `"spinner"`) {
		t.Fatalf("want an error naming spinner, got %v", err)
	}
}

func TestDevServerBuild_refusesAMissingCommand(t *testing.T) {
	ds := &FrameworkDevServer{Build: &DevServerBuild{Watch: []string{"src"}}}
	if _, err := ds.BuildSpec(); err == nil {
		t.Fatal("a build with no command must be refused")
	}
}

func TestDevServerBuild_refusesAWatchPathOutsideTheProject(t *testing.T) {
	for _, p := range []string{"../elsewhere", "/etc"} {
		ds := &FrameworkDevServer{Build: &DevServerBuild{Command: "make", Watch: []string{p}}}
		if _, err := ds.BuildSpec(); err == nil {
			t.Fatalf("watch %q must be refused", p)
		}
	}
}

func TestBuildFingerprint_changesOnEditAddAndDelete(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main.rs", "fn main() {}")
	write("Cargo.toml", "[package]")
	write("target/debug/app", "binary")
	spec := &DevServerBuild{Command: "cargo build", Watch: []string{"src", "Cargo.toml", "missing"}}

	base := BuildFingerprint(dir, spec)
	if base == "" {
		t.Fatal("empty fingerprint")
	}
	if again := BuildFingerprint(dir, spec); again != base {
		t.Fatal("an unchanged tree must give the same fingerprint")
	}

	// Output outside the watch paths never counts as a source change.
	write("target/debug/app", "rebuilt")
	if got := BuildFingerprint(dir, spec); got != base {
		t.Fatal("a change outside the watch paths changed the fingerprint")
	}

	bump := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "src/main.rs"), bump, bump)
	edited := BuildFingerprint(dir, spec)
	if edited == base {
		t.Fatal("an edit did not change the fingerprint")
	}

	write("src/lib.rs", "")
	added := BuildFingerprint(dir, spec)
	if added == edited {
		t.Fatal("a new file did not change the fingerprint")
	}

	_ = os.Remove(filepath.Join(dir, "src/lib.rs"))
	if got := BuildFingerprint(dir, spec); got == added {
		t.Fatal("a deleted file did not change the fingerprint")
	}
}

func TestBuildState_roundTripsPerCheckout(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a, b := "/home/u/Lerd/app", "/home/u/Lerd/app-feature"
	if st := ReadBuildState(a); st.State != "" || st.Built {
		t.Fatalf("no state yet, got %+v", st)
	}
	if err := WriteBuildState(a, BuildState{State: BuildStateBuilding, Built: true, Fingerprint: "x"}); err != nil {
		t.Fatal(err)
	}
	if st := ReadBuildState(a); st.State != BuildStateBuilding || !st.Built || st.Fingerprint != "x" {
		t.Fatalf("got %+v", st)
	}
	if st := ReadBuildState(b); st.State != "" {
		t.Fatalf("a worktree must not share the parent's state, got %+v", st)
	}
	if !strings.HasPrefix(BuildLogPath(a), filepath.Dir(buildStatePath(a))) {
		t.Fatal("the log lives beside the state")
	}
}

func TestGetFrameworkForDirLocal_neverWaitsOnTheStore(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prev := frameworkFetchHook
	t.Cleanup(func() { frameworkFetchHook = prev })
	fetched := 0
	frameworkFetchHook = func(string, string) (*Framework, error) { fetched++; return nil, os.ErrDeadlineExceeded }

	if err := os.MkdirAll(StoreFrameworksDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(StoreFrameworksDir(), "compiled@0.yaml")
	if err := os.WriteFile(def, []byte("name: compiled\nversion: \"0\"\ndev_server:\n  command: cargo run\n  build:\n    command: cargo build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Past the refresh window, where the fetching lookup asks the store first.
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(def, old, old)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework_version: \"0\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(StoreFrameworksDir(), "index.json"), []byte(`{"frameworks":[{"name":"compiled","versions":["0"],"latest":"0"}]}`), 0o644)

	fw, ok := GetFrameworkForDirLocal("compiled", dir)
	if !ok || fw.DevServer == nil || fw.DevServer.Build == nil {
		t.Fatalf("got %+v, %v", fw, ok)
	}
	if fetched != 0 {
		t.Fatalf("the local lookup asked the store %d times", fetched)
	}
	// The ordinary lookup does ask, which is what makes this test mean something.
	GetFrameworkForDir("compiled", dir)
	if fetched == 0 {
		t.Fatal("the fetching lookup never asked the store; the fixture is not stale")
	}
}

func TestDevServerSocket_inheritsOnlyWhereTheProjectCan(t *testing.T) {
	var fw Framework
	src := `
name: axum
dev_server:
  command: cargo run
  socket:
    mode: inherit
    check:
      package: {file: Cargo.toml, name: listenfd}
`
	if err := yaml.Unmarshal([]byte(src), &fw); err != nil {
		t.Fatal(err)
	}
	with, without := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(with, "Cargo.toml"), []byte("[dependencies]\naxum = \"0.8\"\nlistenfd = \"1\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(without, "Cargo.toml"), []byte("[dependencies]\naxum = \"0.8\"\n"), 0o644)

	if ok, err := fw.DevServer.InheritsSocket(with); !ok || err != nil {
		t.Fatalf("a project using listenfd: %v, %v", ok, err)
	}
	// An app that binds the port itself would fail on one lerd already holds.
	if ok, err := fw.DevServer.InheritsSocket(without); ok || err != nil {
		t.Fatalf("a project without listenfd: %v, %v", ok, err)
	}
}

func TestDevServerSocket_noBlockNoCheckAndUnknownModes(t *testing.T) {
	if ok, err := (&FrameworkDevServer{}).InheritsSocket(t.TempDir()); ok || err != nil {
		t.Fatalf("no socket block: %v, %v", ok, err)
	}
	var none *FrameworkDevServer
	if ok, _ := none.InheritsSocket(t.TempDir()); ok {
		t.Fatal("no dev server inherits nothing")
	}
	if ok, err := (&FrameworkDevServer{Socket: &DevServerSocket{Mode: "inherit"}}).InheritsSocket(t.TempDir()); !ok || err != nil {
		t.Fatalf("inherit with no check: %v, %v", ok, err)
	}
	_, err := (&FrameworkDevServer{Socket: &DevServerSocket{Mode: "systemd"}}).InheritsSocket(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), `"systemd"`) {
		t.Fatalf("want an error naming systemd, got %v", err)
	}
}

func TestDevServerSocket_theShortFormIsTheBlockWithNoCheck(t *testing.T) {
	var fw Framework
	if err := yaml.Unmarshal([]byte("name: x\ndev_server:\n  command: cargo run\n  socket: inherit\n"), &fw); err != nil {
		t.Fatal(err)
	}
	if fw.DevServer.Socket == nil || fw.DevServer.Socket.Mode != "inherit" || fw.DevServer.Socket.Check != nil {
		t.Fatalf("got %+v", fw.DevServer.Socket)
	}
}

// A fetched definition is saved through SaveStoreFramework, which marshals it
// again: every new key has to come back as the store shipped it.
func TestSaveStoreFramework_keepsTheCompiledServerKeys(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	src := `
name: axum
version: "0"
dev_server:
  command: cargo run
  build:
    command: cargo build
    watch: [src, .env]
    page: compiling
  socket:
    mode: inherit
    check:
      package: {file: Cargo.toml, name: listenfd}
  tools:
    - name: mold
      binary: [mold]
      snippet:
        files: [.cargo/config.toml]
        contains: fuse-ld=mold
        content: |
          [target.'cfg(target_os = "linux")']
          rustflags = ["-C", "link-arg=-fuse-ld=mold"]
`
	var fw Framework
	if err := yaml.Unmarshal([]byte(src), &fw); err != nil {
		t.Fatal(err)
	}
	if err := SaveStoreFramework(&fw); err != nil {
		t.Fatal(err)
	}
	got := loadFrameworkYAML(filepath.Join(StoreFrameworksDir(), "axum@0.yaml"))
	if got == nil || got.DevServer == nil {
		t.Fatal("the saved definition did not load")
	}
	b, err := got.DevServer.BuildSpec()
	if err != nil || b == nil || b.Command != "cargo build" || len(b.Watch) != 2 {
		t.Fatalf("build = %+v, %v", b, err)
	}
	s := got.DevServer.Socket
	if s == nil || s.Mode != "inherit" || s.Check == nil || s.Check.Package == nil || s.Check.Package.Name != "listenfd" {
		t.Fatalf("socket = %+v", s)
	}
	if len(got.DevServer.Tools) != 1 || got.DevServer.Tools[0].Snippet == nil || !strings.Contains(got.DevServer.Tools[0].Snippet.Content, "\nrustflags") {
		t.Fatalf("tools = %+v", got.DevServer.Tools)
	}
}

func TestDevServerBuild_outputMarkersParseAndRefuseABadPattern(t *testing.T) {
	var fw Framework
	src := `
name: rs
dev_server:
  command: cargo watch -x run
  build:
    command: cargo build
    output:
      start: '^\s*Compiling '
      done: '^\s*Finished '
      failed: '^error'
`
	if err := yaml.Unmarshal([]byte(src), &fw); err != nil {
		t.Fatal(err)
	}
	b, err := fw.DevServer.BuildSpec()
	if err != nil || b.Output == nil || !b.Output.StartRe.MatchString("   Compiling axum v0.8") || !b.Output.DoneRe.MatchString("    Finished `dev` profile") || !b.Output.FailedRe.MatchString("error: could not compile") {
		t.Fatalf("got %+v, %v", b, err)
	}
	bad := &FrameworkDevServer{Build: &DevServerBuild{Command: "cargo build", Output: &BuildOutput{Start: "(", Done: "x", Failed: "z"}}}
	if _, err := bad.BuildSpec(); err == nil || !strings.Contains(err.Error(), "output.start") {
		t.Fatalf("a pattern that does not compile must be refused by name, got %v", err)
	}
	half := &FrameworkDevServer{Build: &DevServerBuild{Command: "cargo build", Output: &BuildOutput{Start: "x"}}}
	if _, err := half.BuildSpec(); err == nil {
		t.Fatal("output without done can never finish a build")
	}
	// A failed rebuild prints a start line but never done, so without failed
	// it would show as building until the server restarts.
	noFailed := &FrameworkDevServer{Build: &DevServerBuild{Command: "cargo build", Output: &BuildOutput{Start: "x", Done: "y"}}}
	if _, err := noFailed.BuildSpec(); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("output without failed can never end a broken build, got %v", err)
	}
}
