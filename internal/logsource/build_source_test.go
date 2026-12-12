package logsource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// seedCompiledSite registers a dev-server site whose definition declares
// build (or not) and returns its name and path.
func seedCompiledSite(t *testing.T, build string) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	fwDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: compiled\ndev_server:\n  command: cargo run\n" + build
	if err := os.WriteFile(filepath.Join(fwDir, "compiled.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "rs", Domains: []string{"rs.test"}, Path: path, HostPort: 3000, Framework: "compiled"}); err != nil {
		t.Fatal(err)
	}
	return "rs", path
}

func TestSources_listsBuildForSiteThatBuilds(t *testing.T) {
	name, path := seedCompiledSite(t, "  build:\n    command: cargo build\n")
	srcs, err := Sources(name, path)
	if err != nil {
		t.Fatal(err)
	}
	src, ok := sourceByName(srcs, "build")
	if !ok {
		t.Fatalf("no build source in %v", srcs)
	}
	if src.Kind != KindFile || src.Scope != ScopeSite || src.Locator != config.BuildLogPath(path) {
		t.Errorf("build source = %+v", src)
	}
}

func TestSources_noBuildWithoutBuildDeclared(t *testing.T) {
	name, path := seedCompiledSite(t, "")
	srcs, _ := Sources(name, path)
	if _, ok := sourceByName(srcs, "build"); ok {
		t.Fatal("build source listed for a definition that declares no build")
	}
	if _, err := Resolve(name, path, "build"); err == nil {
		t.Fatal("Resolve found build for a definition that declares no build")
	}
}

func TestResolveAndRead_buildOutput(t *testing.T) {
	name, path := seedCompiledSite(t, "  build:\n    command: cargo build\n")
	if err := os.MkdirAll(filepath.Dir(config.BuildLogPath(path)), 0o755); err != nil {
		t.Fatal(err)
	}
	out := "   Compiling serde v1.0\nerror[E0425]: cannot find value `x`\n --> src/main.rs:3:5\n"
	if err := os.WriteFile(config.BuildLogPath(path), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := Resolve(name, path, "build")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Read(src, Opts{Grep: "E0425"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || !strings.Contains(res.Entries[0].Text, "cannot find value") {
		t.Fatalf("entries = %+v", res.Entries)
	}
}

func TestRead_buildBeforeFirstBuildSaysSo(t *testing.T) {
	name, path := seedCompiledSite(t, "  build:\n    command: cargo build\n")
	src, err := Resolve(name, path, "build")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Read(src, Opts{})
	if err == nil || !strings.Contains(err.Error(), "no build has run") {
		t.Fatalf("err = %v", err)
	}
}
