package php

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	nodeDet "github.com/geodro/lerd/internal/node"
)

// nodeSite makes a project pinned to Node 22 through .nvmrc, with or without a
// musl build of it on disk.
func nodeSite(t *testing.T, built bool) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, ".nvmrc"), []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if built {
		bin := filepath.Join(nodeDet.MuslRoot(), "v22.23.3", "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "node"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return site
}

// Until the site's musl build is on disk, every exec into the container runs
// Alpine's Node without a word, so a site that asks for another Node hears it.
func TestImageNodeWarning(t *testing.T) {
	if w := ImageNodeWarning(nodeSite(t, false)); !strings.Contains(w, "lerd shell") || !strings.Contains(w, "22") {
		t.Errorf("ImageNodeWarning = %q, want it to name the site's Node and lerd shell", w)
	}
	if w := ImageNodeWarning(nodeSite(t, true)); w != "" {
		t.Errorf("ImageNodeWarning = %q with the build on disk, want none", w)
	}
	if w := ImageNodeWarning(t.TempDir()); w != "" {
		t.Errorf("ImageNodeWarning = %q for a project without Node, want none", w)
	}
}
