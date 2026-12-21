package cli

import (
	"os"
	"path/filepath"
	"testing"

	nodeDet "github.com/geodro/lerd/internal/node"
)

// recordingManager records installs; any other Manager call panics, so a test
// fails loudly if the code under test reaches the version manager unexpectedly.
type recordingManager struct {
	nodeDet.Manager
	installed []string
}

func (m *recordingManager) Install(v string) error { m.installed = append(m.installed, v); return nil }
func (m *recordingManager) HasDefault() bool       { return true }

func TestHostNodeVersion_UnmanagedNeverInstalls(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	pinned := t.TempDir()
	if err := os.WriteFile(filepath.Join(pinned, ".nvmrc"), []byte("18\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := &recordingManager{}
	if v, err := hostNodeVersion(mgr, pinned, false); err != nil || v != "18" {
		t.Fatalf("pinned project = %q, %v; want 18", v, err)
	}
	// No pin: the user's own default runs, not lerd's default_version.
	if v, err := hostNodeVersion(mgr, t.TempDir(), false); err != nil || v != "default" {
		t.Fatalf("unpinned dir = %q, %v; want default", v, err)
	}
	if len(mgr.installed) != 0 {
		t.Fatalf("installed %v into a manager lerd does not manage", mgr.installed)
	}
}

func TestHostNodeVersion_ManagedInstallsTheVersion(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	pinned := t.TempDir()
	if err := os.WriteFile(filepath.Join(pinned, ".nvmrc"), []byte("18\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := &recordingManager{}
	if v, err := hostNodeVersion(mgr, pinned, true); err != nil || v != "18" {
		t.Fatalf("got %q, %v; want 18", v, err)
	}
	if len(mgr.installed) != 1 || mgr.installed[0] != "18" {
		t.Fatalf("installed %v, want [18]", mgr.installed)
	}
}
