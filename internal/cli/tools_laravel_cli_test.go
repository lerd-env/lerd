package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/tools"
	"github.com/ulikunitz/xz"
)

// laravelCLIRelease serves an archive shaped like the CLI's releases: a folder
// named after the platform holding the binary, which is itself called laravel.
func laravelCLIRelease(t *testing.T, version string) *pinnedTools {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	for name, body := range map[string]string{
		"README.md": "readme",
		"laravel":   "#!/bin/sh\necho \"cli $*\"\ncommand -v php\n",
	} {
		if err := tw.WriteHeader(&tar.Header{Name: "laravel-cli-x/" + name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	xw.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) }))
	t.Cleanup(srv.Close)
	return &pinnedTools{m: &tools.Manifest{Tools: map[string]tools.Tool{"laravel-cli": {
		Version: version,
		URL:     srv.URL + "/{asset}",
		Assets:  map[string]string{runtime.GOOS + "/" + runtime.GOARCH: "cli.tar.xz"},
	}}}}
}

// laravelCLIHome is an isolated install with lerd's shims written.
func laravelCLIHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("COMPOSER_HOME", "")
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("LERD_TOOLS_URL", "http://127.0.0.1:1/tools.yaml")
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := addShellShims(false); err != nil {
		t.Fatal(err)
	}
	return home
}

// The archive's binary carries the shim's own name, so unpacking it must leave
// the shim, and the rest of the bin dir, as they were.
func TestInstallLaravelCLI_keepsTheShim(t *testing.T) {
	laravelCLIHome(t)
	shim := filepath.Join(config.BinDir(), "laravel")
	before, _ := os.ReadFile(shim)

	if err := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli"); err != nil {
		t.Fatal(err)
	}

	after, _ := os.ReadFile(shim)
	if !bytes.Equal(before, after) {
		t.Errorf("the laravel shim was overwritten:\n%s", after)
	}
	if bin, _ := os.ReadFile(tools.Path("laravel-cli")); !bytes.HasPrefix(bin, []byte("#!/bin/sh")) {
		t.Error("the binary was not unpacked from its archive")
	}
	if _, err := os.Stat(filepath.Join(config.BinDir(), "README.md")); err == nil {
		t.Error("the archive's README landed in the bin dir")
	}
	if v := tools.InstalledVersion("laravel-cli"); v != "0.5.5" {
		t.Errorf("InstalledVersion = %q, want 0.5.5", v)
	}
}

// A download that is not an archive leaves the working copy in place.
func TestInstallLaravelCLI_failureKeepsTheOldBinary(t *testing.T) {
	laravelCLIHome(t)
	if err := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "nope") }))
	t.Cleanup(srv.Close)
	bad := laravelCLIRelease(t, "0.5.6")
	tool := bad.m.Tools["laravel-cli"]
	tool.URL = srv.URL + "/{asset}"
	bad.m.Tools["laravel-cli"] = tool

	if err := updateTool(bad, "laravel-cli"); err == nil {
		t.Fatal("a broken archive was accepted")
	}
	if v := tools.InstalledVersion("laravel-cli"); v != "0.5.5" {
		t.Errorf("InstalledVersion = %q, want the old 0.5.5", v)
	}
}

func runLaravelShim(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(config.BinDir(), "laravel"), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("laravel %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The shim runs the pinned CLI against lerd's php, even when lerd's bin dir is
// not on PATH.
func TestLaravelShim_runsTheCLIWithLerdsPHP(t *testing.T) {
	home := laravelCLIHome(t)
	if err := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli"); err != nil {
		t.Fatal(err)
	}

	out := runLaravelShim(t, "route:list", "--name=a b")
	if !strings.Contains(out, "cli route:list --name=a b\n") {
		t.Errorf("arguments did not reach the CLI:\n%s", out)
	}
	if !strings.Contains(out, filepath.Join(config.BinDir(), "php")) {
		t.Errorf("the CLI does not see lerd's php:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".laravel")); err == nil {
		t.Error("a command other than new wrote ~/.laravel")
	}
}

// `laravel new` offers to update itself outside the pin unless its daily check
// already has an answer, so the shim supplies the pinned version each time.
func TestLaravelShim_newSilencesTheSelfUpdate(t *testing.T) {
	home := laravelCLIHome(t)
	if err := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli"); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(home, ".laravel", "latest-version")
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, []byte("9.9.9"), 0o644); err != nil {
		t.Fatal(err)
	}

	runLaravelShim(t, "new", "app")

	got, err := os.ReadFile(cache)
	if err != nil || strings.TrimSpace(string(got)) != "0.5.5" {
		t.Errorf("latest-version = %q (%v), want 0.5.5", got, err)
	}
}

// A host with GNU tar but no xz cannot unpack the release with tar, so nothing
// outside lerd may be needed.
func TestInstallLaravelCLI_needsNoHostTools(t *testing.T) {
	laravelCLIHome(t)
	t.Setenv("PATH", t.TempDir())
	if err := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli"); err != nil {
		t.Fatal(err)
	}
}

// The dashboard and tools:update can install the same tool at once. A second
// install that runs while the first is about to unpack must not take its files.
func TestInstallLaravelCLI_overlappingInstallsBothFinish(t *testing.T) {
	laravelCLIHome(t)
	orig := verifiedDownload
	t.Cleanup(func() { verifiedDownload = orig })
	var second error
	overlapped := false
	verifiedDownload = func(ctx context.Context, url, dest string, mode os.FileMode, digest string, w io.Writer) error {
		err := orig(ctx, url, dest, mode, digest, w)
		if !overlapped {
			overlapped = true
			second = updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli")
		}
		return err
	}

	first := updateTool(laravelCLIRelease(t, "0.5.5"), "laravel-cli")
	if first != nil || second != nil {
		t.Errorf("overlapping installs: first = %v, second = %v", first, second)
	}
}
