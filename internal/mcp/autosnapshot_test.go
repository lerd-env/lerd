package mcp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/serviceops"
)

// autoSnapshotEnv points config at temp dirs and registers one site whose .env
// names a lerd engine.
func autoSnapshotEnv(t *testing.T) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	dir := t.TempDir()
	env := "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=shop_db\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{
		{Name: "shop", Domains: []string{"shop.test"}, Path: dir, PHPVersion: "8.4"},
	}}); err != nil {
		t.Fatalf("save sites: %v", err)
	}
}

func TestExecDBAutoSet_policyAndSiteOverride(t *testing.T) {
	autoSnapshotEnv(t)

	res, rpcErr := execDBAutoSet(map[string]any{"enabled": true, "every": "6h", "keep": float64(5)})
	if rpcErr != nil {
		t.Fatalf("auto_set: %v", rpcErr)
	}
	if !strings.Contains(toolText(res), `"enabled": true`) {
		t.Fatalf("policy not reported back: %s", toolText(res))
	}
	cfg, _ := config.LoadGlobal()
	if !cfg.AutoSnapshotEnabled() || cfg.AutoSnapshotEvery() != 6*time.Hour || cfg.AutoSnapshotKeep() != 5 {
		t.Fatalf("policy not saved: %+v", cfg.AutoSnapshot)
	}

	if _, rpcErr = execDBAutoSet(map[string]any{"site": "shop", "mode": "off"}); rpcErr != nil {
		t.Fatalf("site override: %v", rpcErr)
	}
	reg, _ := config.LoadSites()
	if reg.Sites[0].AutoSnapshot != config.AutoSnapshotOff {
		t.Errorf("site override = %q, want off", reg.Sites[0].AutoSnapshot)
	}

	res, _ = execDBAuto(nil)
	text := toolText(res)
	if !strings.Contains(text, `"covered": false`) || !strings.Contains(text, "shop_db") {
		t.Errorf("auto should report the opted-out site: %s", text)
	}
}

func TestExecDBAutoSet_selection(t *testing.T) {
	autoSnapshotEnv(t)

	res, rpcErr := execDBAutoSet(map[string]any{"enabled": true, "selection": "opt-in"})
	if rpcErr != nil {
		t.Fatalf("auto_set: %v", rpcErr)
	}
	text := toolText(res)
	if !strings.Contains(text, `"selection": "opt_in"`) {
		t.Fatalf("selection not reported: %s", text)
	}
	// Opt-in covers nothing until a site opts in, which the listing must show.
	if !strings.Contains(text, `"covered": false`) {
		t.Errorf("a site that says nothing should not be covered under opt-in: %s", text)
	}

	res, _ = execDBAutoSet(map[string]any{"selection": "maybe"})
	if !strings.Contains(toolText(res), "selection") {
		t.Errorf("expected a selection complaint: %s", toolText(res))
	}
}

func TestExecDBAutoSet_rejectsBadDuration(t *testing.T) {
	autoSnapshotEnv(t)
	res, _ := execDBAutoSet(map[string]any{"enabled": true, "every": "sometimes"})
	if !strings.Contains(toolText(res), "not a duration") {
		t.Errorf("expected a duration complaint: %s", toolText(res))
	}
	cfg, _ := config.LoadGlobal()
	if cfg.AutoSnapshot.Every != "" {
		t.Errorf("a rejected auto_set stored %q", cfg.AutoSnapshot.Every)
	}
}

func TestExecDBSnapshotKeep(t *testing.T) {
	autoSnapshotEnv(t)
	dir := filepath.Join(config.SnapshotsDir(), "mysql", "databases", "shop_db", "auto-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(serviceops.Snapshot{
		Name: "auto-1", Created: time.Now().UTC(), Service: "mysql", Family: "mysql", Database: "shop_db", Auto: true,
	})
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}

	args := map[string]any{"service": "mysql", "database": "shop_db", "name": "auto-1"}
	if _, rpcErr := execDBSnapshotKeep(args); rpcErr != nil {
		t.Fatalf("snapshot_keep: %v", rpcErr)
	}
	snaps, err := serviceops.ListSnapshots("mysql", "shop_db", false)
	if err != nil || len(snaps) != 1 || !snaps[0].Kept {
		t.Fatalf("snapshot not kept: %+v (%v)", snaps, err)
	}

	args["kept"] = false
	if _, rpcErr := execDBSnapshotKeep(args); rpcErr != nil {
		t.Fatalf("release: %v", rpcErr)
	}
	snaps, _ = serviceops.ListSnapshots("mysql", "shop_db", false)
	if snaps[0].Kept {
		t.Error("snapshot should be back under retention")
	}

	res, _ := execDBSnapshotKeep(map[string]any{"service": "mysql", "database": "shop_db"})
	if !strings.Contains(toolText(res), "name is required") {
		t.Errorf("expected a missing-name complaint: %s", toolText(res))
	}
}

// A snapshot taken through MCP carries the site and branch like a CLI one, so a
// branch switch can find the copy taken while that branch was checked out.
func TestSnapshotMetaFor_recordsSiteAndBranch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "feature/x"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "base"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}

	if got := snapshotMetaFor(dir); got.Site != "acme" || got.GitBranch != "feature/x" {
		t.Errorf("meta = %+v, want site acme on feature/x", got)
	}
	if got := snapshotMetaFor(""); got.Site != "" || got.GitBranch != "" {
		t.Errorf("meta without a path = %+v, want empty", got)
	}
}

func TestMCPSnapshotTarget_followsDBHostToCustomService(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	env := "DB_CONNECTION=pgsql\nDB_HOST=lerd-postgres-18\nDB_DATABASE=shop_db\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	target, err := mcpSnapshotTarget(map[string]any{"path": dir})
	if err != nil {
		t.Fatalf("mcpSnapshotTarget: %v", err)
	}
	if target.Service != "postgres-18" || target.Database != "shop_db" {
		t.Errorf("target = %s/%s, want postgres-18/shop_db", target.Service, target.Database)
	}
}

// auto_set with service and database opts that database in by itself; auto
// reports what is listed so an assistant can see it is covered.
func TestExecDBAutoSet_database(t *testing.T) {
	autoSnapshotEnv(t)

	res, _ := execDBAutoSet(map[string]any{"service": "nosuch-engine", "database": "legacy", "mode": "on"})
	if !strings.Contains(toolText(res), "nosuch-engine") {
		t.Errorf("an engine without snapshots should be refused by name: %s", toolText(res))
	}

	cfg, _ := config.LoadGlobal()
	cfg.AutoSnapshot.Databases = []config.AutoSnapshotDatabase{{Service: "postgres", Database: "legacy"}}
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	res, _ = execDBAuto(nil)
	if text := toolText(res); !strings.Contains(text, `"databases"`) || !strings.Contains(text, "legacy") {
		t.Errorf("auto should list the opted-in database: %s", text)
	}

	res, _ = execDBAutoSet(map[string]any{"service": "postgres", "database": "legacy", "mode": "off"})
	cfg, _ = config.LoadGlobal()
	if len(cfg.AutoSnapshot.Databases) != 0 {
		t.Errorf("off left %+v listed (%s)", cfg.AutoSnapshot.Databases, toolText(res))
	}
}
