package serviceops

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/presetfixtures"
	"github.com/geodro/lerd/internal/registry"
)

// defaultSeams drives ReconcileDefaultService: whether the unit is installed,
// whether rendering it changed it, and a running container started at boot.
func defaultSeams(t *testing.T, installed, unitChanged bool) *[]string {
	t.Helper()
	var calls []string
	prev := ensureDefaultQuadletFn
	t.Cleanup(func() { ensureDefaultQuadletFn = prev })
	ensureDefaultQuadletFn = func(name string) (bool, error) {
		calls = append(calls, "regenerate "+name)
		return unitChanged, nil
	}
	boot := time.Unix(1_000_000, 0)
	t.Cleanup(swapDriftSeams(t,
		func(*config.CustomService) error { return nil },
		func(*config.CustomService) (time.Time, bool) { return time.Time{}, false },
		func(string) (time.Time, bool) { return boot, true },
		func(name string) error { calls = append(calls, "restart "+name); return nil },
		func(string) bool { return installed },
	))
	return &calls
}

// A binary upgrade that changes a default preset's unit (mysql's start command)
// left the installed unit as it was, because lerd start only checked config files.
func TestReconcileDefaultService_rewritesAndRestartsAChangedUnit(t *testing.T) {
	reconcileEnv(t)
	calls := defaultSeams(t, true, true)

	restarted, err := ReconcileDefaultService("mysql")
	if err != nil {
		t.Fatal(err)
	}
	if !restarted || !slices.Equal(*calls, []string{"regenerate mysql", "restart lerd-mysql"}) {
		t.Fatalf("restarted = %v, calls = %v, want the unit rewritten then restarted", restarted, *calls)
	}
}

func TestReconcileDefaultService_leavesAnUninstalledServiceAlone(t *testing.T) {
	reconcileEnv(t)
	calls := defaultSeams(t, false, true)

	if restarted, err := ReconcileDefaultService("mysql"); err != nil || restarted || len(*calls) != 0 {
		t.Fatalf("restarted = %v, err = %v, calls = %v, want nothing for a service that is not installed", restarted, err, *calls)
	}
}

func TestReconcileDefaultService_noRestartWhenTheUnitIsCurrent(t *testing.T) {
	reconcileEnv(t)
	calls := defaultSeams(t, true, false)

	if restarted, err := ReconcileDefaultService("mysql"); err != nil || restarted || slices.Contains(*calls, "restart lerd-mysql") {
		t.Fatalf("restarted = %v, err = %v, calls = %v, want no restart in a steady state", restarted, err, *calls)
	}
}

// The refresh on start must not double as an upgrade: with no image recorded in
// config, resolving the preset afresh picked the newest minor from the registry.
func TestEnsureDefaultPresetQuadletDiff_keepsTheInstalledImage(t *testing.T) {
	reconcileEnv(t)
	const installed = "docker.io/library/mysql:8.4.1"
	plantInstalledImage(t, "mysql", installed, "8.4.1", "8.4.13")

	if _, err := ensureDefaultPresetQuadletDiff("mysql"); err != nil {
		t.Fatal(err)
	}
	if got := podman.InstalledImage("lerd-mysql"); got != installed {
		t.Fatalf("lerd start moved mysql to %s, want it left on %s", got, installed)
	}
}

// lerd update rewrites every default unit, and Meilisearch's patch strategy is
// what keeps an existing install on its minor when the preset moves on (v1.42 to
// v1.60): the new binary can't open the old data dir.
func TestEnsureDefaultPresetQuadlet_keepsMeilisearchOnItsMinor(t *testing.T) {
	reconcileEnv(t)
	const installed = "docker.io/getmeili/meilisearch:v1.42.1"
	plantInstalledImage(t, "meilisearch", installed, "v1.42.1", "v1.60.0", "v1.60.1")

	if err := EnsureDefaultPresetQuadlet("meilisearch"); err != nil {
		t.Fatal(err)
	}
	if got := podman.InstalledImage("lerd-meilisearch"); got != installed {
		t.Fatalf("lerd update moved meilisearch to %s, want it left on %s", got, installed)
	}
}

// plantInstalledImage writes name's unit on image and seeds the registry tag
// cache for its repository with tags, so resolving the preset never goes online.
func plantInstalledImage(t *testing.T, name, image string, tags ...string) {
	t.Helper()
	cacheDir := t.TempDir()
	t.Setenv("LERD_REGISTRY_CACHE_DIR", cacheDir)
	ref, err := registry.ParseImage(image)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]string, len(tags))
	for i, tag := range tags {
		items[i] = `{"name":"` + tag + `"}`
	}
	key := sha256.Sum256([]byte(ref.Registry + "/" + ref.Repo))
	cache := `{"fetched_at":"` + time.Now().UTC().Format(time.RFC3339) + `","tags":[` + strings.Join(items, ",") + `]}`
	if err := os.WriteFile(filepath.Join(cacheDir, hex.EncodeToString(key[:])+".json"), []byte(cache), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(config.QuadletDir(), "lerd-"+name+".container")
	if err := os.WriteFile(unit, []byte("[Container]\nImage="+image+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// With the default definitions missing, a stopped mysql looks exactly like a
// leftover unit, so nothing may be reaped until lerd knows what the defaults are.
func TestReconcileServices_LeavesUnitsAloneWhileTheDefaultsAreUnknown(t *testing.T) {
	reconcileEnv(t)
	config.SetExtraPresetsForTest(nil)
	t.Cleanup(func() { config.SetExtraPresetsForTest(presetfixtures.FS()) })
	writeQuadlet(t, "mysql", true)

	res, err := ReconcileServices(nil)
	if err != nil {
		t.Fatalf("ReconcileServices: %v", err)
	}
	if len(res.OrphansRemoved) != 0 || !podman.QuadletInstalled("lerd-mysql") {
		t.Errorf("the stopped mysql lost its unit, removed %v", res.OrphansRemoved)
	}
}

// Starting or reconciling a service whose definition has not arrived keeps the
// unit it was installed with, and one with no unit cannot be made up.
func TestEnsureDefaultPresetQuadlet_KeepsTheUnitWithoutADefinition(t *testing.T) {
	reconcileEnv(t)
	config.SetExtraPresetsForTest(nil)
	t.Cleanup(func() { config.SetExtraPresetsForTest(presetfixtures.FS()) })
	writeQuadlet(t, "mysql", true)
	unit := filepath.Join(config.QuadletDir(), "lerd-mysql.container")
	before, _ := os.ReadFile(unit)

	if err := EnsureDefaultPresetQuadlet("mysql"); err != nil {
		t.Errorf("starting an installed mysql: %v", err)
	}
	if changed, err := ensureDefaultPresetQuadletDiff("mysql"); err != nil || changed {
		t.Errorf("reconcile: changed = %v, err = %v", changed, err)
	}
	if after, _ := os.ReadFile(unit); string(after) != string(before) {
		t.Error("the unit was rewritten without a definition")
	}
	if err := EnsureDefaultPresetQuadlet("redis"); err == nil {
		t.Error("a service with neither unit nor definition was accepted")
	}
}
