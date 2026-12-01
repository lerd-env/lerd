package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A site can point at a database without listing its service, SQLite always
// does, so the database fact comes from the check the plugin tabs use.
func TestPluginSiteFacts_DatabaseWithoutAServiceListed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("db:\n  service: postgres\n  database: shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := pluginSiteFacts(config.Site{Name: "shop", Path: dir})
	if !f.Database {
		t.Errorf("facts = %+v, want Database for a site that points at one", f)
	}
	if pluginSiteFacts(config.Site{Name: "static", Path: t.TempDir()}).Database {
		t.Error("a site with no database should not claim one")
	}
}
