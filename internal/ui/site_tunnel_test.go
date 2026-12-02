package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A terminal share lands in the run dir between two builds, often within the
// short window the tunnel scan is held for, and the next build has to see it or
// the dashboard keeps showing no share until something else changes.
func TestBuildSites_SeesACLIShareThatStartedRightAfterTheLastBuild(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "shop", Domains: []string{"shop.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := buildSites(); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(config.RunDir(), "tunnels")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, _ := json.Marshal(map[string]any{"site": "shop", "tool": "vmshare:tunnel", "url": "https://shop.example", "pid": os.Getpid()})
	if err := os.WriteFile(filepath.Join(dir, "shop.json"), st, 0o644); err != nil {
		t.Fatal(err)
	}

	sites, err := buildSites()
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0].TunnelURL != "https://shop.example" || !sites[0].TunnelExternal {
		t.Fatalf("site = %+v, want the CLI share that started after the last build", sites[0])
	}
}
