package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// handleSiteWorktreeOptions must return the documented JSON shape for a
// registered site, including build/db option lists and the migrate flag.
func TestHandleSiteWorktreeOptions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	sitePath := t.TempDir()
	if err := os.WriteFile(filepath.Join(sitePath, "artisan"), []byte("#!/usr/bin/env php\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: sitePath, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/sites/worktree-options?domain=acme.test", nil)
	rec := httptest.NewRecorder()
	handleSiteWorktreeOptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		BuildOptions  []labeledOption `json:"build_options"`
		BuildDefault  string          `json:"build_default"`
		DBOptions     []labeledOption `json:"db_options"`
		CanMigrate    bool            `json:"can_migrate"`
		LocalBranches []string        `json:"local_branches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}
	if resp.BuildDefault != "auto" {
		t.Errorf("build_default: got %q want auto", resp.BuildDefault)
	}
	if len(resp.BuildOptions) == 0 || resp.BuildOptions[0].Value != "auto" {
		t.Errorf("build_options should start with auto, got %+v", resp.BuildOptions)
	}
	if last := resp.BuildOptions[len(resp.BuildOptions)-1]; last.Value != "skip" {
		t.Errorf("build_options should end with skip, got %+v", resp.BuildOptions)
	}
	if !resp.CanMigrate {
		t.Error("can_migrate should be true when artisan exists")
	}
	if !hasOption(resp.DBOptions, "share") || !hasOption(resp.DBOptions, "clone-main") {
		t.Errorf("db_options missing share/clone-main: %+v", resp.DBOptions)
	}
}

func TestHandleSiteWorktreeOptions_unknownSite(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "/api/sites/worktree-options?domain=nope.test", nil)
	rec := httptest.NewRecorder()
	handleSiteWorktreeOptions(rec, req)
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["error"] == nil {
		t.Fatalf("expected error for unknown site, got %s", rec.Body.String())
	}
}

// worktree:remove must reject a request with no branch parameter.
func TestHandleSiteAction_worktreeRemoveRequiresBranch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/sites/acme.test/worktree:remove", nil)
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var resp SiteActionResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error == "" {
		t.Fatalf("expected error when branch missing, got %s", rec.Body.String())
	}
}

func hasOption(opts []labeledOption, v string) bool {
	for _, o := range opts {
		if o.Value == v {
			return true
		}
	}
	return false
}

// A SQLite project's worktree gets a copy of the file, so the server-database
// choices, which fail on it, are not offered.
func TestWorktreeDBOptions_SQLiteProjectOffersOnlyTheCopy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	sitePath := t.TempDir()
	if err := os.WriteFile(filepath.Join(sitePath, ".env"), []byte("DB_CONNECTION=sqlite\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sitePath, "database"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sitePath, "database", "database.sqlite"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	opts := worktreeDBOptions(&config.Site{Name: "shop", Path: sitePath}, "")
	if len(opts) != 1 || opts[0].Value != "share" {
		t.Errorf("worktreeDBOptions = %+v, want the single copy choice", opts)
	}
}

// "Reuse" and "Reset, drops data" are for a database its branch left behind,
// never for the one a live worktree with a lookalike branch is using.
func TestWorktreeOptions_doNotOfferALookalikesDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	sitePath, checkout := t.TempDir(), t.TempDir()
	meta := filepath.Join(sitePath, ".git", "worktrees", "wt")
	if err := os.MkdirAll(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{"HEAD": "ref: refs/heads/feat/a-b\n", "gitdir": checkout + "/.git\n"} {
		if err := os.WriteFile(filepath.Join(meta, f), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: sitePath, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "shop", Branch: "feat-a-b", Service: "mysql", DBName: "shop_feat_a_b"}); err != nil {
		t.Fatal(err)
	}
	for branch, want := range map[string]bool{"feat/a-b": true, "feat-a.b": false} {
		rec := httptest.NewRecorder()
		handleSiteWorktreeOptions(rec, httptest.NewRequest(http.MethodGet, "/api/sites/worktree-options?domain=shop.test&branch="+url.QueryEscape(branch), nil))
		var resp struct {
			DB []labeledOption `json:"db_options"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if got := hasOption(resp.DB, "reset"); got != want {
			t.Errorf("%s: offered a reset = %v, want %v", branch, got, want)
		}
	}
}
