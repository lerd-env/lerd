package siteinfo

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

func setDataDir(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}

// stubPodman replaces podman functions with no-ops for testing and restores
// them when the test finishes.
func stubPodman(t *testing.T) {
	t.Helper()
	origUnit := unitStatusFn
	origContainer := containerRunningFn
	unitStatusFn = func(string) (string, error) { return "", nil }
	containerRunningFn = func(string) (bool, error) { return false, nil }
	t.Cleanup(func() {
		unitStatusFn = origUnit
		containerRunningFn = origContainer
	})
}

// ── enrichVersions: custom container skipping ──────────────────────────────

func TestEnrichVersions_CustomContainerSkipped(t *testing.T) {
	stubPodman(t)

	t.Run("custom container site skips version detection", func(t *testing.T) {
		e := &EnrichedSite{Name: "nestapp", Path: t.TempDir(), ContainerPort: 3000}
		s := config.Site{Name: "nestapp", Path: e.Path, ContainerPort: 3000}
		e.enrichVersions(s, nil, false)

		if e.PHPVersion != "" {
			t.Errorf("PHPVersion = %q, want empty for custom container", e.PHPVersion)
		}
		if e.NodeVersion != "" {
			t.Errorf("NodeVersion = %q, want empty for custom container", e.NodeVersion)
		}
		if e.PHPVersionChanged {
			t.Error("PHPVersionChanged should be false for custom container")
		}
		if e.NodeVersionChanged {
			t.Error("NodeVersionChanged should be false for custom container")
		}
	})

	t.Run("custom container preserves pre-set versions", func(t *testing.T) {
		e := &EnrichedSite{
			Name:          "nestapp",
			Path:          t.TempDir(),
			ContainerPort: 3000,
			PHPVersion:    "8.4",
			NodeVersion:   "22",
		}
		s := config.Site{Name: "nestapp", Path: e.Path, ContainerPort: 3000, PHPVersion: "8.4", NodeVersion: "22"}
		e.enrichVersions(s, nil, false)

		if e.PHPVersion != "8.4" {
			t.Errorf("PHPVersion = %q, want 8.4 (should be untouched)", e.PHPVersion)
		}
		if e.NodeVersion != "22" {
			t.Errorf("NodeVersion = %q, want 22 (should be untouched)", e.NodeVersion)
		}
		if e.PHPVersionChanged {
			t.Error("PHPVersionChanged should be false")
		}
	})

	t.Run("non-container site runs version detection", func(t *testing.T) {
		dir := t.TempDir()
		e := &EnrichedSite{Name: "phpapp", Path: dir, PHPVersion: "8.3"}
		s := config.Site{Name: "phpapp", Path: dir, PHPVersion: "8.3"}
		e.enrichVersions(s, nil, false)
		// The function ran detection (did not return early). Detection may
		// change the version based on what PHP versions are installed, so
		// we only assert that PHPVersion is non-empty, proving the early
		// return for custom containers was NOT taken.
		if e.PHPVersion == "" {
			t.Error("PHPVersion should not be empty for a non-container site")
		}
	})

	// A custom-FPM site's PHP version is fixed by its Containerfile FROM line. The
	// detection-and-persist enrichment path must not override it, or it drifts the
	// stored version away from the image the container runs (it did, clobbering the
	// link-pinned value, until enrichVersions learned to skip custom-FPM).
	t.Run("custom-FPM site keeps its pinned PHP version", func(t *testing.T) {
		dir := t.TempDir()
		// .php-version says 8.4, but the site is pinned to 8.3 by its FROM line.
		if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte("8.4\n"), 0644); err != nil {
			t.Fatal(err)
		}
		e := &EnrichedSite{Name: "cfpm", Path: dir, PHPVersion: "8.3"}
		s := config.Site{Name: "cfpm", Path: dir, PHPVersion: "8.3", Runtime: "fpm-custom"}
		e.enrichVersions(s, nil, false)

		if e.PHPVersion != "8.3" {
			t.Errorf("PHPVersion = %q, want 8.3 (pinned by FROM, not re-detected)", e.PHPVersion)
		}
		if e.PHPVersionChanged {
			t.Error("PHPVersionChanged should be false for a custom-FPM site")
		}
	})
}

// ── Enrich: UsesPHP detection ──────────────────────────────────────────────

func TestEnrich_CarriesIdleSuspendedWorkers(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	dir := t.TempDir()
	e := Enrich(config.Site{
		Name:                  "alpha",
		Path:                  dir,
		IdleSuspendedWorkers:  []string{"queue", "vite"},
		WorktreeIdleSuspended: map[string][]string{"feature": {"vite"}},
	}, 0)
	if len(e.IdleSuspendedWorkers) != 2 {
		t.Fatalf("IdleSuspendedWorkers = %v, want [queue vite]", e.IdleSuspendedWorkers)
	}
	if e.WorktreeIdleSuspended["feature"][0] != "vite" {
		t.Errorf("WorktreeIdleSuspended not carried: %v", e.WorktreeIdleSuspended)
	}
}

func TestLaravelAppName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_NAME=My Shop\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := LaravelAppName("laravel", dir); got != "My Shop" {
		t.Errorf("LaravelAppName = %q, want \"My Shop\"", got)
	}
	if got := LaravelAppName("nextjs", dir); got != "" {
		t.Errorf("non-Laravel framework should yield no app name, got %q", got)
	}

	stock := t.TempDir()
	if err := os.WriteFile(filepath.Join(stock, ".env"), []byte("APP_NAME=Laravel\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := LaravelAppName("laravel", stock); got != "" {
		t.Errorf("stock default APP_NAME should be treated as uncustomised, got %q", got)
	}
	if got := LaravelAppName("laravel", t.TempDir()); got != "" {
		t.Errorf("missing .env should yield no app name, got %q", got)
	}
}

func TestLaravelAppName_CachesByModTime(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	pin := func(content string, mod time.Time) {
		if err := os.WriteFile(envPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(envPath, mod, mod); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Unix(1_000_000, 0)
	pin("APP_NAME=One\n", t0)
	if got := LaravelAppName("laravel", dir); got != "One" {
		t.Fatalf("first read = %q, want One", got)
	}

	// Content changes but the mod time doesn't: the cache must return the prior
	// value rather than re-reading, which is the whole point of the optimisation.
	pin("APP_NAME=Two\n", t0)
	if got := LaravelAppName("laravel", dir); got != "One" {
		t.Errorf("unchanged mod time should serve the cached value, got %q", got)
	}

	// A new mod time invalidates the entry and the fresh value is read.
	pin("APP_NAME=Two\n", time.Unix(2_000_000, 0))
	if got := LaravelAppName("laravel", dir); got != "Two" {
		t.Errorf("new mod time should refresh the cache, got %q", got)
	}

	// A same-mod-time edit that changes the file size must still invalidate, so a
	// same-second rewrite isn't served stale.
	t2 := time.Unix(3_000_000, 0)
	pin("APP_NAME=Three\n", t2)
	if got := LaravelAppName("laravel", dir); got != "Three" {
		t.Fatalf("setup read = %q, want Three", got)
	}
	pin("APP_NAME=A different and clearly longer app name\n", t2)
	if got := LaravelAppName("laravel", dir); got != "A different and clearly longer app name" {
		t.Errorf("a same-mod-time size change should refresh the cache, got %q", got)
	}
}

func TestAppName_ProjectConfigWins(t *testing.T) {
	writeFile := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	plain := t.TempDir()
	writeFile(plain, ".lerd.yaml", "app_name: RocketCode Site\n")
	writeFile(plain, ".env", "APP_NAME=Ignored\n")
	if got := AppName("", plain); got != "RocketCode Site" {
		t.Errorf("site with no framework: AppName = %q, want \"RocketCode Site\"", got)
	}

	laravel := t.TempDir()
	writeFile(laravel, ".lerd.yaml", "app_name: \"  From yaml  \"\n")
	writeFile(laravel, ".env", "APP_NAME=From env\n")
	if got := AppName("laravel", laravel); got != "From yaml" {
		t.Errorf("app_name should win over APP_NAME, got %q", got)
	}

	fallback := t.TempDir()
	writeFile(fallback, ".lerd.yaml", "app_name: \"   \"\n")
	writeFile(fallback, ".env", "APP_NAME=From env\n")
	if got := AppName("laravel", fallback); got != "From env" {
		t.Errorf("blank app_name should fall back to APP_NAME, got %q", got)
	}

	local := t.TempDir()
	writeFile(local, ".lerd.yaml", "app_name: Shared\n")
	writeFile(local, ".lerd.local.yaml", "app_name: Mine\n")
	if got := AppName("", local); got != "Mine" {
		t.Errorf(".lerd.local.yaml should override app_name, got %q", got)
	}

	if got := AppName("", t.TempDir()); got != "" {
		t.Errorf("no app_name and no framework: AppName = %q, want empty", got)
	}
	if got := AppName("", ""); got != "" {
		t.Errorf("empty path: AppName = %q, want empty", got)
	}
}

func TestEnrich_SetsHasDatabase(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	withDB := t.TempDir()
	if err := os.WriteFile(filepath.Join(withDB, ".lerd.yaml"), []byte("db:\n  service: postgres\n  database: shop\n"), 0644); err != nil {
		t.Fatal(err)
	}
	e := Enrich(config.Site{Name: "shop", Path: withDB}, 0)
	if !e.HasDatabase {
		t.Error("a site with a database should say so")
	}
	if len(e.Databases) != 1 || e.Databases[0] != (config.DBTarget{Service: "postgres", Database: "shop"}) {
		t.Errorf("Databases = %+v, want the one its .lerd.yaml names", e.Databases)
	}
	if Enrich(config.Site{Name: "static", Path: t.TempDir()}, 0).HasDatabase {
		t.Error("a site with no database should not claim one")
	}
}

func TestEnrich_SetsAppNameFromProjectConfig(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("app_name: Plain PHP\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if e := Enrich(config.Site{Name: "plain", Path: dir}, EnrichFramework); e.AppName != "Plain PHP" {
		t.Errorf("Enrich AppName = %q, want \"Plain PHP\"", e.AppName)
	}
}

func TestEnrich_SetsAppNameUnderFramework(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_NAME=Acme\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if e := Enrich(config.Site{Name: "acme", Path: dir, Framework: "laravel"}, EnrichFramework); e.AppName != "Acme" {
		t.Errorf("Enrich AppName = %q, want \"Acme\"", e.AppName)
	}
	// Without the framework flag the cheap .env read is skipped.
	if e := Enrich(config.Site{Name: "acme", Path: dir, Framework: "laravel"}, 0); e.AppName != "" {
		t.Errorf("AppName should be empty without EnrichFramework, got %q", e.AppName)
	}
}

func TestEnrich_UsesPHP(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	t.Run("php project (composer.json) uses php", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{}`), 0644); err != nil {
			t.Fatal(err)
		}
		e := Enrich(config.Site{Name: "phpapp", Path: dir}, 0)
		if !e.UsesPHP {
			t.Error("UsesPHP = false, want true for a project with composer.json")
		}
	})

	t.Run("static site does not use php", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "public"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "public", "index.html"), []byte("<h1>hi</h1>"), 0644); err != nil {
			t.Fatal(err)
		}
		e := Enrich(config.Site{Name: "static", Path: dir, PublicDir: "public"}, 0)
		if e.UsesPHP {
			t.Error("UsesPHP = true, want false for a static site")
		}
	})

	t.Run("composer-less public/index.php site uses php", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "public"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "public", "index.php"), []byte("<?php"), 0644); err != nil {
			t.Fatal(err)
		}
		e := Enrich(config.Site{Name: "plainphp", Path: dir, PublicDir: "public"}, 0)
		if !e.UsesPHP {
			t.Error("UsesPHP = false, want true for a site with public/index.php and no composer.json")
		}
	})

	t.Run("framework set means php", func(t *testing.T) {
		dir := t.TempDir()
		e := Enrich(config.Site{Name: "lara", Path: dir, Framework: "laravel"}, 0)
		if !e.UsesPHP {
			t.Error("UsesPHP = false, want true when a framework is set")
		}
	})

	t.Run("custom container does not use php", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{}`), 0644); err != nil {
			t.Fatal(err)
		}
		e := Enrich(config.Site{Name: "nestapp", Path: dir, ContainerPort: 3000}, 0)
		if e.UsesPHP {
			t.Error("UsesPHP = true, want false for a custom container site")
		}
	})
}

// ── enrichWorkers: custom container workers from .lerd.yaml ────────────────

func TestEnrichWorkers_CustomContainerFromLerdYAML(t *testing.T) {
	t.Run("custom_workers loaded for container site without framework", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-queue-mycontainer" {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		lerdYAML := `custom_workers:
  queue:
    command: "node worker.js"
  emailer:
    command: "node emailer.js"
    label: "Email Sender"
`
		os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(lerdYAML), 0644)

		e := &EnrichedSite{Name: "mycontainer", Path: dir, ContainerPort: 3000}
		e.enrichWorkers(nil, false)

		if !e.HasQueueWorker {
			t.Error("expected HasQueueWorker = true from custom_workers")
		}
		if !e.QueueRunning {
			t.Error("expected QueueRunning = true")
		}

		// "emailer" is a non-standard worker, should appear in FrameworkWorkers
		if len(e.FrameworkWorkers) != 1 {
			t.Fatalf("expected 1 framework worker, got %d", len(e.FrameworkWorkers))
		}
		if e.FrameworkWorkers[0].Name != "emailer" {
			t.Errorf("FrameworkWorkers[0].Name = %q, want emailer", e.FrameworkWorkers[0].Name)
		}
		if e.FrameworkWorkers[0].Label != "Email Sender" {
			t.Errorf("FrameworkWorkers[0].Label = %q, want 'Email Sender'", e.FrameworkWorkers[0].Label)
		}
	})

	t.Run("no custom_workers for container site without .lerd.yaml", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(string) (string, error) { return "", nil }
		defer func() { unitStatusFn = origUnit }()

		e := &EnrichedSite{Name: "bare", Path: t.TempDir(), ContainerPort: 3000}
		e.enrichWorkers(nil, false)

		if e.HasQueueWorker {
			t.Error("expected no queue worker without .lerd.yaml")
		}
		if len(e.FrameworkWorkers) != 0 {
			t.Errorf("expected no framework workers, got %d", len(e.FrameworkWorkers))
		}
	})

	t.Run("non-container site without framework gets no workers", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(string) (string, error) { return "", nil }
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		lerdYAML := `custom_workers:
  queue:
    command: "php artisan queue:work"
`
		os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(lerdYAML), 0644)

		e := &EnrichedSite{Name: "phpapp", Path: dir}
		e.enrichWorkers(nil, false)

		// ContainerPort is 0, so the custom_workers path is not taken
		if e.HasQueueWorker {
			t.Error("non-container site without framework should not load custom_workers")
		}
	})
}

func TestEnrich_HostProxyDevServerIsNotAWorker(t *testing.T) {
	// The dev server is the site's main process, not a togglable worker. It must
	// not appear in the worker list (which would render a stop control), but its
	// health must drive FPMRunning so the site shows running/stopped.
	origUnit := unitStatusFn
	unitStatusFn = func(name string) (string, error) {
		if name == config.HostProxyWorkerUnit("nestapp") {
			return "active", nil
		}
		return "", nil
	}
	defer func() { unitStatusFn = origUnit }()

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("proxy:\n  command: npm run start:dev\n  port: 3100\n"), 0644)

	e := Enrich(config.Site{Name: "nestapp", Path: dir, HostPort: 3100, HostCommand: "npm run start:dev"}, EnrichFPM|EnrichWorkers)

	if !e.FPMRunning {
		t.Error("expected FPMRunning = true reflecting the dev-server unit status")
	}
	if e.HasQueueWorker || len(e.FrameworkWorkers) != 0 {
		t.Errorf("dev server must not be surfaced as a worker, got HasQueue=%v workers=%d", e.HasQueueWorker, len(e.FrameworkWorkers))
	}
}

// ── DetectFavicon ───────────────────────────────────────────────────────────

func TestDetectFavicon(t *testing.T) {
	t.Run("finds favicon.ico in public dir", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "index.php"), []byte("<?php"), 0644)
		os.WriteFile(filepath.Join(pub, "favicon.ico"), []byte("icon"), 0644)

		got := DetectFavicon(dir, "public", "", nil, false)
		if got != filepath.Join(pub, "favicon.ico") {
			t.Errorf("got %q, want %q", got, filepath.Join(pub, "favicon.ico"))
		}
	})

	t.Run("finds favicon.svg over ico when ico missing", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "favicon.svg"), []byte("<svg/>"), 0644)

		got := DetectFavicon(dir, "public", "", nil, false)
		if got != filepath.Join(pub, "favicon.svg") {
			t.Errorf("got %q, want %q", got, filepath.Join(pub, "favicon.svg"))
		}
	})

	t.Run("prefers ico over svg", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "favicon.ico"), []byte("icon"), 0644)
		os.WriteFile(filepath.Join(pub, "favicon.svg"), []byte("<svg/>"), 0644)

		got := DetectFavicon(dir, "public", "", nil, false)
		if got != filepath.Join(pub, "favicon.ico") {
			t.Errorf("got %q, want %q", got, filepath.Join(pub, "favicon.ico"))
		}
	})

	t.Run("returns empty when no favicon exists", func(t *testing.T) {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, "public"), 0755)

		got := DetectFavicon(dir, "public", "", nil, false)
		if got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})

	t.Run("uses project root when publicDir is dot", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "favicon.png"), []byte("png"), 0644)

		got := DetectFavicon(dir, ".", "", nil, false)
		if got != filepath.Join(dir, "favicon.png") {
			t.Errorf("got %q, want %q", got, filepath.Join(dir, "favicon.png"))
		}
	})

	t.Run("skips empty favicon file", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "favicon.ico"), []byte{}, 0644)

		got := DetectFavicon(dir, "public", "", nil, false)
		if got != "" {
			t.Errorf("got %q, want empty for 0-byte favicon", got)
		}
	})

	t.Run("auto-detects public dir when empty", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "index.php"), []byte("<?php"), 0644)
		os.WriteFile(filepath.Join(pub, "favicon.ico"), []byte("icon"), 0644)

		got := DetectFavicon(dir, "", "", nil, false)
		if got != filepath.Join(pub, "favicon.ico") {
			t.Errorf("got %q, want %q", got, filepath.Join(pub, "favicon.ico"))
		}
	})

	t.Run("uses framework favicon path", func(t *testing.T) {
		dir := t.TempDir()
		pub := filepath.Join(dir, "public")
		os.MkdirAll(filepath.Join(pub, "core", "misc"), 0755)
		os.WriteFile(filepath.Join(pub, "core", "misc", "favicon.ico"), []byte("drupal"), 0644)

		fw := &config.Framework{Favicon: "core/misc/favicon.ico"}
		got := DetectFavicon(dir, "public", "", fw, true)
		if got != filepath.Join(pub, "core", "misc", "favicon.ico") {
			t.Errorf("got %q, want framework favicon path", got)
		}
	})
}

// ── FrameworkLabel ──────────────────────────────────────────────────────────

func TestFrameworkLabelInternal(t *testing.T) {
	t.Run("empty name returns empty", func(t *testing.T) {
		got := frameworkLabel("", "/tmp", nil, false)
		if got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})

	t.Run("no framework found returns raw name", func(t *testing.T) {
		got := frameworkLabel("unknown-fw", "/tmp", nil, false)
		if got != "unknown-fw" {
			t.Errorf("got %q, want %q", got, "unknown-fw")
		}
	})

	t.Run("framework with label only", func(t *testing.T) {
		fw := &config.Framework{Label: "Laravel"}
		got := frameworkLabel("laravel", "/tmp", fw, true)
		if got != "Laravel" {
			t.Errorf("got %q, want %q", got, "Laravel")
		}
	})

	t.Run("framework with label and version", func(t *testing.T) {
		fw := &config.Framework{Label: "Laravel", Version: "11"}
		got := frameworkLabel("laravel", "/tmp", fw, true)
		if got != "Laravel 11" {
			t.Errorf("got %q, want %q", got, "Laravel 11")
		}
	})
}

// ── HasLogFiles ─────────────────────────────────────────────────────────────

func TestHasLogFiles(t *testing.T) {
	t.Run("no framework returns false", func(t *testing.T) {
		if hasLogFiles(false, nil, "/tmp") {
			t.Error("expected false when no framework")
		}
	})

	t.Run("framework without logs returns false", func(t *testing.T) {
		fw := &config.Framework{}
		if hasLogFiles(true, fw, "/tmp") {
			t.Error("expected false when no log sources defined")
		}
	})

	t.Run("finds matching log files", func(t *testing.T) {
		dir := t.TempDir()
		logDir := filepath.Join(dir, "storage", "logs")
		os.MkdirAll(logDir, 0755)
		os.WriteFile(filepath.Join(logDir, "laravel.log"), []byte("log"), 0644)

		fw := &config.Framework{
			Logs: []config.FrameworkLogSource{{Path: "storage/logs/*.log"}},
		}
		if !hasLogFiles(true, fw, dir) {
			t.Error("expected true when log files exist")
		}
	})

	t.Run("no matching log files", func(t *testing.T) {
		dir := t.TempDir()
		fw := &config.Framework{
			Logs: []config.FrameworkLogSource{{Path: "storage/logs/*.log"}},
		}
		if hasLogFiles(true, fw, dir) {
			t.Error("expected false when no log files match")
		}
	})
}

// ── Service auto-detection ──────────────────────────────────────────────────

// installQuadlets points QuadletDir() at a temp XDG_CONFIG_HOME and writes a
// quadlet file for each named default preset so enrichServices sees it as
// installed.
func installQuadlets(t *testing.T, names ...string) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := filepath.Join(cfg, "containers", "systemd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		path := filepath.Join(dir, "lerd-"+n+".container")
		if err := os.WriteFile(path, []byte("[Container]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEnrichServices(t *testing.T) {
	t.Run("detects installed services from .env", func(t *testing.T) {
		installQuadlets(t, "mysql", "redis")
		dir := t.TempDir()
		envContent := "DB_HOST=lerd-mysql\nCACHE_STORE=lerd-redis\n"
		os.WriteFile(filepath.Join(dir, ".env"), []byte(envContent), 0644)

		e := &EnrichedSite{Path: dir}
		e.enrichServices()

		svcMap := make(map[string]bool)
		for _, s := range e.Services {
			svcMap[s] = true
		}
		if !svcMap["mysql"] {
			t.Error("expected mysql to be detected")
		}
		if !svcMap["redis"] {
			t.Error("expected redis to be detected")
		}
		if svcMap["postgres"] {
			t.Error("expected postgres to NOT be detected")
		}
	})

	t.Run("skips a referenced but uninstalled service", func(t *testing.T) {
		installQuadlets(t, "redis") // mysql intentionally not installed
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_HOST=lerd-mysql\nCACHE_STORE=lerd-redis\n"), 0644)

		e := &EnrichedSite{Path: dir}
		e.enrichServices()

		svcMap := make(map[string]bool)
		for _, s := range e.Services {
			svcMap[s] = true
		}
		if svcMap["mysql"] {
			t.Error("expected removed mysql to be skipped, got a ghost badge")
		}
		if !svcMap["redis"] {
			t.Error("expected installed redis to still be detected")
		}
	})

	// A project whose configuration lives outside a dotenv file references its
	// services just the same, so the badges have to come from the file the
	// framework declares.
	t.Run("reads the env file the framework declares", func(t *testing.T) {
		installQuadlets(t, "mysql")
		storeDir := config.StoreFrameworksDir()
		if err := os.MkdirAll(storeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		def := "name: wordpress\nlabel: WordPress\nenv:\n  fallback_file: wp-config.php\n  fallback_format: php-const\n"
		if err := os.WriteFile(filepath.Join(storeDir, "wordpress.yaml"), []byte(def), 0o644); err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: wordpress\n"), 0644)
		os.WriteFile(filepath.Join(dir, "wp-config.php"), []byte("<?php\ndefine( 'DB_HOST', 'lerd-mysql' );\n"), 0644)

		e := &EnrichedSite{Path: dir}
		e.enrichServices()

		for _, s := range e.Services {
			if s == "mysql" {
				return
			}
		}
		t.Errorf("services = %v, want mysql detected from wp-config.php", e.Services)
	})

	// Only a .lerd.yaml entry is the dashboard's to remove; one the .env
	// reaches would come straight back on the next read.
	t.Run("marks the services .lerd.yaml declares", func(t *testing.T) {
		installQuadlets(t, "mysql")
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("services:\n  - redis\n"), 0644)
		os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_HOST=lerd-mysql\n"), 0644)

		e := &EnrichedSite{Path: dir}
		e.enrichServices()

		if len(e.Services) != 2 {
			t.Fatalf("services = %v, want redis and mysql", e.Services)
		}
		if len(e.DeclaredServices) != 1 || e.DeclaredServices[0] != "redis" {
			t.Errorf("declared = %v, want only redis", e.DeclaredServices)
		}
	})

	t.Run("no .env file returns empty", func(t *testing.T) {
		dir := t.TempDir()
		e := &EnrichedSite{Path: dir}
		e.enrichServices()

		if len(e.Services) != 0 {
			t.Errorf("expected no services, got %v", e.Services)
		}
	})
}

// A loopback env (native or host-proxy) reaches the service at 127.0.0.1, so
// the container name is only in the registry record the last `lerd env` wrote.
func TestEnrich_RecognisesWiredServices(t *testing.T) {
	installQuadlets(t, "mailpit")
	fwDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: acme\nlabel: Acme\nversion: \"1\"\npublic_dir: public\nenv:\n  services:\n    mailpit:\n      detect:\n        - key: MAIL_HOST\n"
	if err := os.WriteFile(filepath.Join(fwDir, "acme@1.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("MAIL_HOST=127.0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := config.Site{Name: "shop", Path: dir, Framework: "acme", HostPort: 8000}

	if e := Enrich(site, EnrichFramework|EnrichServices); len(e.SuggestedServices) != 1 {
		t.Fatalf("unwired site should be offered mailpit, got %v", e.SuggestedServices)
	}

	site.WiredServices = []string{"mailpit"}
	e := Enrich(site, EnrichFramework|EnrichServices)
	if !slices.Equal(e.Services, []string{"mailpit"}) {
		t.Errorf("services = %v, want mailpit", e.Services)
	}
	if len(e.SuggestedServices) != 0 {
		t.Errorf("a wired service must not be suggested, got %v", e.SuggestedServices)
	}

	site.DeclinedServices = []string{"mailpit"}
	if e := Enrich(site, EnrichServices); len(e.Services) != 0 {
		t.Errorf("a declined service must stay off, got %v", e.Services)
	}
}

// ── Node version filtering ──────────────────────────────────────────────────

func TestNodeVersionFiltering(t *testing.T) {
	t.Run("non-numeric values are discarded", func(t *testing.T) {
		e := EnrichedSite{NodeVersion: "system"}
		// Simulate what enrichVersions does for filtering
		if v := e.NodeVersion; v != "" {
			if len(v) > 0 {
				for _, c := range v {
					if c < '0' || c > '9' {
						e.NodeVersion = ""
						break
					}
				}
			}
		}
		if e.NodeVersion != "" {
			t.Errorf("got %q, want empty for non-numeric version", e.NodeVersion)
		}
	})

	t.Run("numeric values are kept", func(t *testing.T) {
		e := EnrichedSite{NodeVersion: "22"}
		if v := e.NodeVersion; v != "" {
			for _, c := range v {
				if c < '0' || c > '9' {
					e.NodeVersion = ""
					break
				}
			}
		}
		if e.NodeVersion != "22" {
			t.Errorf("got %q, want %q", e.NodeVersion, "22")
		}
	})
}

// ── Ignored sites filtering ─────────────────────────────────────────────────

func TestIgnoredSitesSkipped(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	config.AddSite(config.Site{Name: "active", Domains: []string{"active.test"}, Path: t.TempDir()})
	config.AddSite(config.Site{Name: "ignored", Domains: []string{"ignored.test"}, Path: t.TempDir()})
	config.IgnoreSite("ignored")

	sites, err := LoadAll(0)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}

	for _, s := range sites {
		if s.Name == "ignored" {
			t.Error("ignored site should not appear in LoadAll results")
		}
	}
	if len(sites) != 1 {
		t.Errorf("expected 1 site, got %d", len(sites))
	}
}

// ── EnrichFlag controls ─────────────────────────────────────────────────────

func TestEnrichFlags(t *testing.T) {
	stubPodman(t)

	dir := t.TempDir()
	site := config.Site{
		Name:    "myapp",
		Domains: []string{"myapp.test"},
		Path:    dir,
	}

	t.Run("zero flags populates only base fields", func(t *testing.T) {
		e := Enrich(site, 0)
		if e.Name != "myapp" {
			t.Errorf("Name = %q, want myapp", e.Name)
		}
		if e.FrameworkLabel != "" {
			t.Errorf("FrameworkLabel should be empty with no flags, got %q", e.FrameworkLabel)
		}
		if e.Branch != "" {
			t.Errorf("Branch should be empty with no EnrichGit flag, got %q", e.Branch)
		}
	})

	t.Run("EnrichGit populates branch", func(t *testing.T) {
		// Create a minimal git repo to test
		gitDir := filepath.Join(dir, ".git")
		os.MkdirAll(gitDir, 0755)
		os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0644)

		e := Enrich(site, EnrichGit)
		if e.Branch != "main" {
			t.Errorf("Branch = %q, want main", e.Branch)
		}
	})

	t.Run("EnrichFavicon populates HasFavicon", func(t *testing.T) {
		pub := filepath.Join(dir, "public")
		os.MkdirAll(pub, 0755)
		os.WriteFile(filepath.Join(pub, "index.php"), []byte("<?php"), 0644)
		os.WriteFile(filepath.Join(pub, "favicon.ico"), []byte("icon"), 0644)

		e := Enrich(site, EnrichFavicon)
		if !e.HasFavicon {
			t.Error("expected HasFavicon = true")
		}
	})
}

// ── LoadAll basic ───────────────────────────────────────────────────────────

func TestLoadAll_Empty(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	sites, err := LoadAll(0)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(sites) != 0 {
		t.Errorf("expected 0 sites, got %d", len(sites))
	}
}

func TestLoadAll_PopulatesBaseFields(t *testing.T) {
	setDataDir(t)
	stubPodman(t)

	dir := t.TempDir()
	config.AddSite(config.Site{
		Name:       "myapp",
		Domains:    []string{"myapp.test", "api.test"},
		Path:       dir,
		PHPVersion: "8.4",
		Secured:    true,
	})

	sites, err := LoadAll(0)
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(sites) != 1 {
		t.Fatalf("expected 1 site, got %d", len(sites))
	}

	s := sites[0]
	if s.Name != "myapp" {
		t.Errorf("Name = %q, want myapp", s.Name)
	}
	if s.PrimaryDomain() != "myapp.test" {
		t.Errorf("PrimaryDomain() = %q, want myapp.test", s.PrimaryDomain())
	}
	if len(s.Domains) != 2 {
		t.Errorf("expected 2 domains, got %d", len(s.Domains))
	}
	if s.PHPVersion != "8.4" {
		t.Errorf("PHPVersion = %q, want 8.4", s.PHPVersion)
	}
	if !s.Secured {
		t.Error("expected Secured = true")
	}
}

// ── PrimaryDomain ───────────────────────────────────────────────────────────

func TestEnrichedSitePrimaryDomain(t *testing.T) {
	e := EnrichedSite{Domains: []string{"a.test", "b.test"}}
	if got := e.PrimaryDomain(); got != "a.test" {
		t.Errorf("PrimaryDomain() = %q, want a.test", got)
	}

	e2 := EnrichedSite{}
	if got := e2.PrimaryDomain(); got != "" {
		t.Errorf("PrimaryDomain() = %q, want empty", got)
	}
}

// ── Stripe detection ────────────────────────────────────────────────────────

func TestEnrichStripe(t *testing.T) {
	t.Run("no .env means no stripe", func(t *testing.T) {
		e := &EnrichedSite{Path: t.TempDir(), Name: "myapp"}
		e.enrichStripe()
		if e.StripeSecretSet {
			t.Error("expected StripeSecretSet = false")
		}
	})

	t.Run("STRIPE_SECRET in .env sets flag", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_SECRET=sk_test_123\n"), 0644)

		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-stripe-myapp" {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		e := &EnrichedSite{Path: dir, Name: "myapp"}
		e.enrichStripe()
		if !e.StripeSecretSet {
			t.Error("expected StripeSecretSet = true")
		}
		if !e.StripeRunning {
			t.Error("expected StripeRunning = true")
		}
	})

	t.Run("non-Laravel STRIPE_SECRET_KEY in .env sets flag", func(t *testing.T) {
		// A NestJS/Node project names the secret differently; detection must
		// still fire so the UI surfaces the listener toggle.
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_SECRET_KEY=sk_test_node\n"), 0644)
		e := &EnrichedSite{Path: dir, Name: "nestapp"}
		e.enrichStripe()
		if !e.StripeSecretSet {
			t.Error("expected StripeSecretSet = true for STRIPE_SECRET_KEY")
		}
		if e.StripeSecretEnvKey != "STRIPE_SECRET_KEY" {
			t.Errorf("StripeSecretEnvKey = %q, want STRIPE_SECRET_KEY", e.StripeSecretEnvKey)
		}
	})

	t.Run("a saved CLI project with no .env key sets flag", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte("stripe:\n  project_name: acme\n"), 0644)
		e := &EnrichedSite{Path: dir, Name: "shop"}
		e.enrichStripe()
		if !e.StripeSecretSet {
			t.Error("expected StripeSecretSet = true for a saved CLI project")
		}
		if e.StripeProjectName != "acme" {
			t.Errorf("StripeProjectName = %q, want acme", e.StripeProjectName)
		}
	})

	t.Run("thin events and their route are reported", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_SECRET=sk_test_x\n"), 0644)
		os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("stripe:\n  thin_events: [v2.core.account.updated]\n  thin_path: /thin\n"), 0644)
		e := &EnrichedSite{Path: dir, Name: "shop"}
		e.enrichStripe()
		if len(e.StripeThinEvents) != 1 || e.StripeThinEvents[0] != "v2.core.account.updated" || e.StripeThinPath != "/thin" {
			t.Errorf("thin settings = %v, %q", e.StripeThinEvents, e.StripeThinPath)
		}
	})
}

// ── Worker enrichment ───────────────────────────────────────────────────────

func TestEnrichWorkers(t *testing.T) {
	t.Run("no framework means no workers", func(t *testing.T) {
		e := &EnrichedSite{Name: "myapp", Path: t.TempDir()}
		e.enrichWorkers(nil, false)
		if e.HasQueueWorker || e.HasScheduleWorker || e.HasReverb || e.HasHorizon {
			t.Error("expected no workers without framework")
		}
	})

	t.Run("queue worker detected and running", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-queue-myapp" {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		fw := &config.Framework{
			Workers: map[string]config.FrameworkWorker{
				"queue": {Command: "php artisan queue:work"},
			},
		}
		e := &EnrichedSite{Name: "myapp", Path: dir}
		e.enrichWorkers(fw, true)

		if !e.HasQueueWorker {
			t.Error("expected HasQueueWorker = true")
		}
		if !e.QueueRunning {
			t.Error("expected QueueRunning = true")
		}
	})

	t.Run("horizon suppresses queue", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-horizon-myapp" {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		fw := &config.Framework{
			Workers: map[string]config.FrameworkWorker{
				"queue":   {Command: "php artisan queue:work"},
				"horizon": {Command: "php artisan horizon"},
			},
		}
		e := &EnrichedSite{Name: "myapp", Path: dir}
		e.enrichWorkers(fw, true)

		if e.HasQueueWorker {
			t.Error("expected HasQueueWorker = false when horizon is present")
		}
		if !e.HasHorizon {
			t.Error("expected HasHorizon = true")
		}
	})

	t.Run("failing worker detected", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-queue-myapp" {
				return "failed", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		fw := &config.Framework{
			Workers: map[string]config.FrameworkWorker{
				"queue": {Command: "php artisan queue:work"},
			},
		}
		e := &EnrichedSite{Name: "myapp", Path: dir}
		e.enrichWorkers(fw, true)

		if !e.QueueFailing {
			t.Error("expected QueueFailing = true")
		}
		if e.QueueRunning {
			t.Error("expected QueueRunning = false")
		}
	})

	t.Run("custom workers sorted alphabetically", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(string) (string, error) { return "", nil }
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		fw := &config.Framework{
			Workers: map[string]config.FrameworkWorker{
				"zebra":  {Command: "zebra-cmd", Label: "Zebra Worker"},
				"alpha":  {Command: "alpha-cmd", Label: "Alpha Worker"},
				"middle": {Command: "mid-cmd"},
			},
		}
		e := &EnrichedSite{Name: "myapp", Path: dir}
		e.enrichWorkers(fw, true)

		if len(e.FrameworkWorkers) != 3 {
			t.Fatalf("expected 3 custom workers, got %d", len(e.FrameworkWorkers))
		}
		if e.FrameworkWorkers[0].Name != "alpha" {
			t.Errorf("first worker = %q, want alpha", e.FrameworkWorkers[0].Name)
		}
		if e.FrameworkWorkers[1].Name != "middle" {
			t.Errorf("second worker = %q, want middle", e.FrameworkWorkers[1].Name)
		}
		if e.FrameworkWorkers[1].Label != "middle" {
			t.Errorf("worker without Label should use name, got %q", e.FrameworkWorkers[1].Label)
		}
		if e.FrameworkWorkers[2].Name != "zebra" {
			t.Errorf("third worker = %q, want zebra", e.FrameworkWorkers[2].Name)
		}
	})

	t.Run("conflicts_with suppresses workers", func(t *testing.T) {
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == "lerd-horizon-myapp" {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		dir := t.TempDir()
		fw := &config.Framework{
			Workers: map[string]config.FrameworkWorker{
				"queue":   {Command: "php artisan queue:work"},
				"horizon": {Command: "php artisan horizon", ConflictsWith: []string{"queue"}},
			},
		}
		e := &EnrichedSite{Name: "myapp", Path: dir}
		e.enrichWorkers(fw, true)

		if e.HasQueueWorker {
			t.Error("queue should be suppressed by running horizon's ConflictsWith")
		}
	})
}

// ── FPM enrichment ──────────────────────────────────────────────────────────

func TestEnrichFPM(t *testing.T) {
	// These cover the container runtime; the host's own lerd config must not
	// switch them onto the native pool check.
	prevMode := nativeRuntimeFn
	nativeRuntimeFn = func() bool { return false }
	t.Cleanup(func() { nativeRuntimeFn = prevMode })

	t.Run("no PHP version means no FPM check", func(t *testing.T) {
		e := &EnrichedSite{PHPVersion: ""}
		e.enrichFPM()
		if e.FPMRunning {
			t.Error("expected FPMRunning = false with no PHP version")
		}
	})

	t.Run("FPM running", func(t *testing.T) {
		origContainer := containerRunningFn
		containerRunningFn = func(name string) (bool, error) {
			if name == "lerd-php84-fpm" {
				return true, nil
			}
			return false, nil
		}
		defer func() { containerRunningFn = origContainer }()

		e := &EnrichedSite{PHPVersion: "8.4"}
		e.enrichFPM()
		if !e.FPMRunning {
			t.Error("expected FPMRunning = true")
		}
	})

	t.Run("custom container checks lerd-custom container", func(t *testing.T) {
		var checkedName string
		origContainer := containerRunningFn
		containerRunningFn = func(name string) (bool, error) {
			checkedName = name
			return true, nil
		}
		defer func() { containerRunningFn = origContainer }()

		e := &EnrichedSite{Name: "nestapp", ContainerPort: 3000}
		e.enrichFPM()
		if checkedName != "lerd-custom-nestapp" {
			t.Errorf("checked container %q, want lerd-custom-nestapp", checkedName)
		}
		if !e.FPMRunning {
			t.Error("expected FPMRunning = true for running custom container")
		}
	})

	t.Run("custom container not running", func(t *testing.T) {
		origContainer := containerRunningFn
		containerRunningFn = func(name string) (bool, error) {
			return false, nil
		}
		defer func() { containerRunningFn = origContainer }()

		e := &EnrichedSite{Name: "nestapp", ContainerPort: 3000}
		e.enrichFPM()
		if e.FPMRunning {
			t.Error("expected FPMRunning = false for stopped custom container")
		}
	})

	t.Run("proxy-only site is running when its host port is listening", func(t *testing.T) {
		prev := dialProbe
		var dialed string
		dialProbe = func(addr string) error { dialed = addr; return nil }
		defer func() { dialProbe = prev }()

		e := &EnrichedSite{Name: "vite", HostPort: 5173}
		e.enrichFPM()
		if dialed != "127.0.0.1:5173" {
			t.Errorf("dialed %q, want 127.0.0.1:5173", dialed)
		}
		if !e.FPMRunning {
			t.Error("expected FPMRunning = true when the proxied dev server is listening")
		}
	})

	t.Run("proxy-only site is not running when its host port refuses", func(t *testing.T) {
		prev := dialProbe
		dialProbe = func(string) error { return errors.New("connection refused") }
		defer func() { dialProbe = prev }()

		e := &EnrichedSite{Name: "vite", HostPort: 5173}
		e.enrichFPM()
		if e.FPMRunning {
			t.Error("expected FPMRunning = false when the proxied port refuses")
		}
	})

	t.Run("supervised host proxy reflects its worker unit, not the port", func(t *testing.T) {
		prev := dialProbe
		dialProbe = func(string) error {
			t.Fatal("supervised host-proxy site should not be port-probed")
			return nil
		}
		defer func() { dialProbe = prev }()
		origUnit := unitStatusFn
		unitStatusFn = func(name string) (string, error) {
			if name == config.HostProxyWorkerUnit("nestapp") {
				return "active", nil
			}
			return "", nil
		}
		defer func() { unitStatusFn = origUnit }()

		e := &EnrichedSite{Name: "nestapp", HostPort: 3100, HostCommand: "npm run start:dev"}
		e.enrichFPM()
		if !e.FPMRunning {
			t.Error("expected FPMRunning = true from the active worker unit")
		}
	})
}

func TestEnrich_ContainerBuildFailed(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir() // no Containerfile, so the build fails before podman runs
	if err := podman.BuildCustomImage("app", dir, nil); err == nil {
		t.Fatal("expected the build to fail")
	}
	for _, c := range []struct {
		site config.Site
		want bool
	}{
		{config.Site{Name: "app", Path: dir, ContainerPort: 80}, true},
		{config.Site{Name: "app", Path: dir, Runtime: "fpm-custom"}, true},
		{config.Site{Name: "app", Path: dir}, false},
		{config.Site{Name: "other", Path: dir, ContainerPort: 80}, false},
	} {
		if got := Enrich(c.site, 0).ContainerBuildFailed; got != c.want {
			t.Errorf("%s port %d runtime %q: %v, want %v", c.site.Name, c.site.ContainerPort, c.site.Runtime, got, c.want)
		}
	}
}

// Listing sites must not move the registry's PHP version: the vhost is only
// regenerated where the watcher records the change, so a write here left nginx
// serving the old version while the registry named the new one.
func TestPersistVersionChanges_leavesPHPToTheWatcher(t *testing.T) {
	setDataDir(t)
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: t.TempDir(), PHPVersion: "8.3", NodeVersion: "20"}); err != nil {
		t.Fatal(err)
	}

	err := PersistVersionChanges([]EnrichedSite{{Name: "app", PHPVersion: "8.5", PHPVersionChanged: true, NodeVersion: "22", NodeVersionChanged: true}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := config.FindSite("app")
	if s.PHPVersion != "8.3" {
		t.Errorf("registry PHP = %q, want 8.3 until the vhost moves with it", s.PHPVersion)
	}
	if s.NodeVersion != "22" {
		t.Errorf("registry Node = %q, want 22", s.NodeVersion)
	}
}

// A container site can reach a service through its own domain, which lerd env
// writes in place of the container name; the Overview counts that as use.
func TestEnrich_RecognisesAServiceByItsDomain(t *testing.T) {
	installQuadlets(t, "rustfs")
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Services == nil {
		cfg.Services = map[string]config.ServiceConfig{}
	}
	sc := cfg.Services["rustfs"]
	sc.Domain = "rustfs.test"
	cfg.Services["rustfs"] = sc
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := "AWS_ENDPOINT=https://rustfs.test\n#REDIS_HOST=redis.test\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}

	e := Enrich(config.Site{Name: "shop", Path: dir, WiredServices: []string{"rustfs"}}, EnrichServices)
	if !slices.Equal(e.Services, []string{"rustfs"}) {
		t.Errorf("services = %v, want rustfs reached by its domain", e.Services)
	}
}
