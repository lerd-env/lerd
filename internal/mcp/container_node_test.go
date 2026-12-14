package mcp

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
)

// An assistant's composer and console runs must see the site's Node, as the
// CLI's do, rather than the one Alpine ships.
func TestExecArgs_CarryTheSitesNode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, ".nvmrc"), []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(nodeDet.MuslRoot(), "v22.23.3", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "node"), nil, 0o755); err != nil {
		t.Fatal(err)
	}

	want := "PATH=" + bin + ":" + podman.ContainerPath
	for name, args := range map[string][]string{
		"composer": composerExecArgs("c1", site, nil, []string{"install"}),
		"php":      projectPHPArgs("c1", site, []string{"artisan"}, nil),
	} {
		if i := slices.Index(args, want); i < 1 || args[i-1] != "--env" || i > slices.Index(args, "c1") {
			t.Errorf("%s exec must lead PATH with the site's Node: %q", name, args)
		}
	}
}
