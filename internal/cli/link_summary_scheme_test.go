package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// The link registers a `secured: true` project as secured and issues its
// certificate before it reports anything, so the summary has to name the scheme
// the site is actually served on (#1431).
func TestPrintLinkSummary_reportsTheSchemeTheSiteIsServedOn(t *testing.T) {
	for _, c := range []struct {
		name    string
		secured bool
		want    string
	}{
		{"a secured site is reported on https", true, "https://app.test"},
		{"a plain site is reported on http", false, "http://app.test"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func(prev bool) { linkApplied = prev }(linkApplied)
			site := config.Site{Name: "app", Domains: []string{"app.test"}, Path: t.TempDir(), Secured: c.secured}
			out, err := runCapturingStdout(func() error {
				printLinkSummary(site, time.Now(), false)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("summary does not mention %s:\n%s", c.want, out)
			}
		})
	}
}

// A site served with no framework whose subdirectories hold apps lerd knows is
// a monorepo's root, so the summary points to linking them as a project.
func TestPrintLinkSummary_pointsAMonorepoRootToProjects(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	defer func(prev bool) { linkApplied = prev }(linkApplied)
	dir := t.TempDir()
	for _, d := range []string{"apps/edge", "docs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "apps", "edge"), "artisan", "#!/usr/bin/env php\n")
	writeFile(t, filepath.Join(dir, "docs"), "index.php", "<?php\n")
	if err := os.MkdirAll(filepath.Join(dir, "docs", "apps", "edge"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "docs", "apps", "edge"), "artisan", "#!/usr/bin/env php\n")
	for name, c := range map[string]struct {
		site config.Site
		want bool
	}{
		"a root with no framework": {config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}, true},
		"a site with a framework":  {config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir, Framework: "laravel"}, false},
		"a site with an index":     {config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "docs"), PublicDir: "."}, false},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := runCapturingStdout(func() error { printLinkSummary(c.site, time.Now(), false); return nil })
			all := string(out)
			if got := strings.Contains(all, "This folder holds an app, in apps/edge: link it there as the main app") && strings.Contains(all, "lerd project add"); got != c.want {
				t.Errorf("hint shown = %v, want %v:\n%s", got, c.want, all)
			}
		})
	}
}

// The hint names the folder's apps as a list, worded for one app or several.
func TestMonorepoNote_namesTheApps(t *testing.T) {
	for apps, want := range map[string]string{
		"apps/edge":                   "This folder holds an app, in apps/edge: link it there as the main app, then add others with lerd project add <app> <path>",
		"apps/edge,apps/web":          "This folder holds apps, in apps/edge and apps/web: link the main one there, then add the others to its project with lerd project add <app> <path>",
		"apps/api,apps/edge,apps/web": "This folder holds apps, in apps/api, apps/edge and apps/web: link the main one there",
	} {
		if got := monorepoNote(strings.Split(apps, ",")); !strings.HasPrefix(got, want) {
			t.Errorf("monorepoNote(%s) = %q, want %q", apps, got, want)
		}
	}
}
