package serviceops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// stubPodmanRemove swaps the podman seams used by RemoveService for in-memory
// fakes and restores them on test cleanup. Returns a recorder so individual
// tests can introspect what RemoveService called.
type podmanRemoveRecorder struct {
	stopped         []string
	removed         []string
	removedQuadlets []string
	daemonReloads   int

	stopErr       error
	removeQuadErr error
	currentStatus string
}

func stubPodmanRemove(t *testing.T) *podmanRemoveRecorder {
	t.Helper()
	rec := &podmanRemoveRecorder{currentStatus: "active"}

	prevStop := removeStopUnit
	prevRm := removeContainerFn
	prevRmq := removeQuadletFn
	prevStatus := removeUnitStatusFn
	prevDaemon := podman.DaemonReloadFn

	removeStopUnit = func(name string) error {
		rec.stopped = append(rec.stopped, name)
		return rec.stopErr
	}
	removeContainerFn = func(name string) {
		rec.removed = append(rec.removed, name)
	}
	removeQuadletFn = func(name string) error {
		rec.removedQuadlets = append(rec.removedQuadlets, name)
		return rec.removeQuadErr
	}
	removeUnitStatusFn = func(name string) (string, error) {
		return rec.currentStatus, nil
	}
	podman.DaemonReloadFn = func() error { rec.daemonReloads++; return nil }

	t.Cleanup(func() {
		removeStopUnit = prevStop
		removeContainerFn = prevRm
		removeQuadletFn = prevRmq
		removeUnitStatusFn = prevStatus
		podman.DaemonReloadFn = prevDaemon
	})
	return rec
}

func mkTestDataDir(t *testing.T, name string, contents string) string {
	t.Helper()
	dir := config.DataSubDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	marker := filepath.Join(dir, "marker.txt")
	if err := os.WriteFile(marker, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", marker, err)
	}
	return dir
}

// mkTestQuadlet installs a service the way lerd sees one: its quadlet on disk.
func mkTestQuadlet(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatalf("mkdir quadlet dir: %v", err)
	}
	path := filepath.Join(config.QuadletDir(), "lerd-"+name+".container")
	if err := os.WriteFile(path, []byte("[Container]\n"), 0o644); err != nil {
		t.Fatalf("write quadlet: %v", err)
	}
}

// mkTestServiceFiles seeds a service's rendered preset files the way
// MaterializeServiceFilesChanged would, hash sidecar included.
func mkTestServiceFiles(t *testing.T, name string) string {
	t.Helper()
	dir := config.ServiceFilesDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	for file, body := range map[string]string{
		"pgpass":        "lerd-postgres:5432:*:postgres:lerd\n",
		"pgpass.sha256": "0000000000000000000000000000000000000000000000000000000000000000",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", file, err)
		}
	}
	return dir
}

func TestRemoveService_NoData_PreservesDataDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)

	dir := mkTestDataDir(t, "redis", "important")

	var events []PhaseEvent
	if err := RemoveService("redis", RemoveOptions{RemoveData: false}, func(e PhaseEvent) {
		events = append(events, e)
	}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "marker.txt")); err != nil {
		t.Errorf("data marker should still exist when RemoveData=false: %v", err)
	}

	gotPhases := map[string]bool{}
	for _, e := range events {
		gotPhases[e.Phase] = true
	}
	if gotPhases["removing_data"] {
		t.Errorf("removing_data phase emitted when RemoveData=false")
	}
	if !gotPhases["done"] {
		t.Errorf("expected done phase, got %v", events)
	}
}

func TestRemoveService_WithData_RenamesAside(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "mariadb")

	dir := mkTestDataDir(t, "mariadb", "user-data")

	if err := RemoveService("mariadb", RemoveOptions{RemoveData: true}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("live data dir should be gone, stat err = %v", err)
	}

	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var aside string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "mariadb.pre-remove-") {
			aside = filepath.Join(parent, e.Name())
			break
		}
	}
	if aside == "" {
		t.Fatalf("expected mariadb.pre-remove-<ts> sibling in %s, got %v", parent, entries)
	}
	body, err := os.ReadFile(filepath.Join(aside, "marker.txt"))
	if err != nil || string(body) != "user-data" {
		t.Errorf("rename-aside should preserve marker contents, got body=%q err=%v", body, err)
	}
}

func TestRemoveService_WithData_DeletesTuningOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "mariadb")

	mkTestDataDir(t, "mariadb", "user-data")
	// Seed a tuning override the way MaterializeServiceTuning would.
	tuningPath := config.ServiceTuningFile("mariadb")
	if err := os.MkdirAll(filepath.Dir(tuningPath), 0o755); err != nil {
		t.Fatalf("mkdir tuning dir: %v", err)
	}
	if err := os.WriteFile(tuningPath, []byte("max_allowed_packet = 1G\n"), 0o644); err != nil {
		t.Fatalf("seed tuning file: %v", err)
	}

	if err := RemoveService("mariadb", RemoveOptions{RemoveData: true}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	if _, err := os.Stat(tuningPath); !os.IsNotExist(err) {
		t.Errorf("tuning override must be removed when RemoveData=true, stat err = %v", err)
	}
}

func TestRemoveService_WithoutData_KeepsTuningOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "mariadb")

	mkTestDataDir(t, "mariadb", "user-data")
	tuningPath := config.ServiceTuningFile("mariadb")
	if err := os.MkdirAll(filepath.Dir(tuningPath), 0o755); err != nil {
		t.Fatalf("mkdir tuning dir: %v", err)
	}
	if err := os.WriteFile(tuningPath, []byte("max_allowed_packet = 1G\n"), 0o644); err != nil {
		t.Fatalf("seed tuning file: %v", err)
	}

	if err := RemoveService("mariadb", RemoveOptions{RemoveData: false}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	// `service remove` without --purge keeps user state so a subsequent
	// install picks up where you left off; the tuning override is part of
	// that state.
	if _, err := os.Stat(tuningPath); err != nil {
		t.Errorf("tuning override must survive RemoveData=false, stat err = %v", err)
	}
}

// The rendered preset files are derived from the definition being deleted, so
// they go with it whether or not the data does. Left behind, the next install
// of the same preset inherits them, including one podman re-owned through :U
// that this user can no longer read.
func TestRemoveService_ClearsRenderedPresetFiles(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "pgadmin")

	filesDir := mkTestServiceFiles(t, "pgadmin")

	if err := RemoveService("pgadmin", RemoveOptions{RemoveData: false}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	if _, err := os.Stat(filesDir); !os.IsNotExist(err) {
		t.Errorf("rendered preset files should be gone, stat err = %v", err)
	}
}

// A service that never rendered any preset file has no directory to clear, and
// that is not a failure.
func TestRemoveService_NoRenderedFilesSucceeds(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)

	if err := RemoveService("redis", RemoveOptions{}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
}

func TestRemoveService_StopFailureAborts_DataUntouched(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	rec := stubPodmanRemove(t)
	rec.stopErr = errors.New("systemctl stop boom")

	dir := mkTestDataDir(t, "postgres", "do not touch")

	err := RemoveService("postgres", RemoveOptions{RemoveData: true}, func(PhaseEvent) {})
	if err == nil {
		t.Fatal("expected error when StopUnit fails")
	}

	body, readErr := os.ReadFile(filepath.Join(dir, "marker.txt"))
	if readErr != nil || string(body) != "do not touch" {
		t.Errorf("data must be untouched on stop failure, body=%q err=%v", body, readErr)
	}
	if len(rec.removedQuadlets) != 0 {
		t.Errorf("quadlet must not be removed when stop failed: %v", rec.removedQuadlets)
	}
}

func TestRemoveService_DefaultPresetSucceeds(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	rec := stubPodmanRemove(t)

	mkTestDataDir(t, "postgres", "x")

	if !config.IsDefaultPreset("postgres") {
		t.Skip("postgres is not a default preset on this build")
	}

	if err := RemoveService("postgres", RemoveOptions{RemoveData: false}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService(postgres) for default preset: %v", err)
	}
	if got := rec.removed; len(got) != 1 || got[0] != "lerd-postgres" {
		t.Errorf("expected RemoveContainer(\"lerd-postgres\"), got %v", got)
	}
	if got := rec.removedQuadlets; len(got) != 1 || got[0] != "lerd-postgres" {
		t.Errorf("expected RemoveQuadlet(\"lerd-postgres\"), got %v", got)
	}
}

// TestRemoveService_OrphanQuadlet_NoYAML_Succeeds covers the recovery path for
// the orphan-quadlet bug: a service whose YAML config is missing but whose
// .container quadlet still exists must be removable so users can fully clean
// up the drift that motivated unifying installed-detection on the quadlet.
func TestRemoveService_OrphanQuadlet_NoYAML_Succeeds(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	rec := stubPodmanRemove(t)

	qdir := config.QuadletDir()
	if err := os.MkdirAll(qdir, 0o755); err != nil {
		t.Fatalf("mkdir quadlet dir: %v", err)
	}
	quadletPath := filepath.Join(qdir, "lerd-mysql.container")
	if err := os.WriteFile(quadletPath, []byte("[Container]\nImage=docker.io/library/mysql:8.4\n"), 0o644); err != nil {
		t.Fatalf("write quadlet: %v", err)
	}
	if !ServiceInstalled("mysql") {
		t.Fatalf("precondition: ServiceInstalled should report true with quadlet on disk")
	}
	if _, err := config.LoadCustomService("mysql"); err == nil {
		t.Fatalf("precondition: no YAML expected for mysql in this temp tree")
	}

	if err := RemoveService("mysql", RemoveOptions{RemoveData: false}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService for orphan quadlet should not error: %v", err)
	}
	if got := rec.removedQuadlets; len(got) != 1 || got[0] != "lerd-mysql" {
		t.Errorf("expected RemoveQuadlet(\"lerd-mysql\"), got %v", got)
	}
}

func TestRemoveService_InactiveUnit_SkipsStop(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	rec := stubPodmanRemove(t)
	rec.currentStatus = "inactive"

	if err := RemoveService("redis", RemoveOptions{}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
	if len(rec.stopped) != 0 {
		t.Errorf("StopUnit should not be invoked when status=inactive, got %v", rec.stopped)
	}
}

// Nothing is stopped for a unit that isn't running, so nothing may say so.
func TestRemoveService_NoStoppingEventWhenNothingRuns(t *testing.T) {
	for _, tc := range []struct{ name, status string }{
		{"inactive", "inactive"},
		{"external", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_DATA_HOME", tmp)
			t.Setenv("XDG_CONFIG_HOME", tmp)
			rec := stubPodmanRemove(t)
			rec.currentStatus = tc.status
			name := "redis"
			if tc.name == "external" {
				name = "dbngin80"
				svc := &config.CustomService{Name: name, Family: "mysql", External: &config.ExternalDB{Host: "host.containers.internal", Port: 3306, User: "root"}}
				if err := config.SaveCustomService(svc); err != nil {
					t.Fatalf("save external service: %v", err)
				}
			}

			var phases []string
			if err := RemoveService(name, RemoveOptions{}, func(e PhaseEvent) { phases = append(phases, e.Phase) }); err != nil {
				t.Fatalf("RemoveService: %v", err)
			}
			if slices.Contains(phases, "stopping_unit") {
				t.Errorf("stopping_unit emitted with nothing running: %v", phases)
			}
		})
	}
}

func TestRemoveService_PhaseOrder(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "mariadb")
	mkTestDataDir(t, "mariadb", "x")

	var events []PhaseEvent
	if err := RemoveService("mariadb", RemoveOptions{RemoveData: true}, func(e PhaseEvent) {
		events = append(events, e)
	}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}

	want := []string{"stopping_unit", "removing_container", "removing_data", "removing_quadlet", "removing_config", "regenerating_consumers", "done"}
	if len(events) != len(want) {
		t.Fatalf("phase count mismatch: got %d want %d (events=%v)", len(events), len(want), events)
	}
	for i, p := range want {
		if events[i].Phase != p {
			t.Errorf("phase[%d] = %q, want %q (events=%v)", i, events[i].Phase, p, events)
		}
	}
}

// Ensure the package documentation example for nil-safe emit holds: callers
// that pass nil for emit must not crash.
func TestRemoveService_NilEmit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("RemoveService panicked with nil emit: %v", r)
		}
	}()
	if err := RemoveService("redis", RemoveOptions{}, nil); err != nil {
		t.Fatalf("RemoveService nil-emit: %v", err)
	}
}

// TestRenameDataAside_CrossDeviceFallbackPreservesData simulates the EXDEV
// branch by faking the Rename so it always returns a *os.LinkError wrapping
// syscall.EXDEV, even though src and dst live on the same tmpfs. The
// fallback must copy the directory aside before deleting the source, not
// silently os.RemoveAll the data.
func TestRenameDataAside_CrossDeviceFallbackPreservesData(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)

	dir := mkTestDataDir(t, "redis", "preserve-me")

	// Force the rename to return EXDEV so we exercise the cross-device path.
	prev := osRenameFn
	osRenameFn = func(_, _ string) error {
		return &os.LinkError{Op: "rename", Old: "x", New: "y", Err: syscall.EXDEV}
	}
	t.Cleanup(func() { osRenameFn = prev })

	if err := renameDataAside(dir); err != nil {
		t.Fatalf("renameDataAside: %v", err)
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("source dir should be removed after copy, stat err=%v", err)
	}
	parent := filepath.Dir(dir)
	entries, _ := os.ReadDir(parent)
	var aside string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "redis.pre-remove-") {
			aside = filepath.Join(parent, e.Name())
		}
	}
	if aside == "" {
		t.Fatalf("expected rename-aside dir under %s, got %v", parent, entries)
	}
	body, err := os.ReadFile(filepath.Join(aside, "marker.txt"))
	if err != nil || string(body) != "preserve-me" {
		t.Errorf("EXDEV fallback must preserve content, got body=%q err=%v", body, err)
	}
}

// Sanity check: rename-aside timestamp suffix is unique enough that two
// successive removes don't collide on the same tick.
func TestRemoveService_RenameAside_DistinctTimestamps(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)

	for i := 0; i < 2; i++ {
		mkTestDataDir(t, "redis", fmt.Sprintf("run-%d", i))
		if err := RemoveService("redis", RemoveOptions{RemoveData: true}, func(PhaseEvent) {}); err != nil {
			t.Fatalf("RemoveService run %d: %v", i, err)
		}
	}

	parent := filepath.Dir(config.DataSubDir("redis"))
	entries, _ := os.ReadDir(parent)
	count := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "redis.pre-remove-") {
			count++
		}
	}
	if count != 2 {
		t.Errorf("expected 2 distinct rename-aside dirs, got %d (%v)", count, entries)
	}
}

// Removing the last service that uses a store preset prunes its cached
// definition, so it reverts from "local" to "store" (issue: orphaned cache).
func TestRemoveService_PrunesUnreferencedStorePreset(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubPodmanRemove(t)

	if err := config.SaveCustomService(&config.CustomService{
		Name: "phpmyadmin", Image: "docker.io/library/phpmyadmin:latest", Preset: "phpmyadmin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveStorePreset("phpmyadmin", []byte("name: phpmyadmin\nimage: docker.io/library/phpmyadmin:latest\n")); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(config.StorePresetsDir(), "phpmyadmin.yaml")
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("precondition: cached preset should exist: %v", err)
	}

	if err := RemoveService("phpmyadmin", RemoveOptions{}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Error("cached store preset should be pruned after removing the last service that used it")
	}
}

// A store preset still used by another installed service is not pruned.
func TestRemoveService_KeepsSharedStorePreset(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubPodmanRemove(t)

	for _, n := range []string{"mariadb-11-8", "mariadb-10-11"} {
		if err := config.SaveCustomService(&config.CustomService{Name: n, Image: "docker.io/library/mariadb:11.8", Preset: "mariadb"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.SaveStorePreset("mariadb", []byte("name: mariadb\nimage: docker.io/library/mariadb:11.8\n")); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(config.StorePresetsDir(), "mariadb.yaml")

	if err := RemoveService("mariadb-11-8", RemoveOptions{}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Error("a store preset still used by another service must not be pruned")
	}
}

// A reinstall removes the service and puts it straight back, so the cached
// store preset it is about to reinstall from must survive the remove. Pruned,
// the install step finds nothing local and goes to the network, and a preset the
// store does not serve, one still in review or published only to a newer schema,
// leaves the user with no service at all.
func TestRemoveService_KeepStorePresetSurvivesForReinstall(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubPodmanRemove(t)

	if err := config.SaveCustomService(&config.CustomService{Name: "solr", Image: "docker.io/library/solr:9", Preset: "solr"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveStorePreset("solr", []byte("name: solr\nimage: docker.io/library/solr:9\n")); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(config.StorePresetsDir(), "solr.yaml")

	if err := RemoveService("solr", RemoveOptions{KeepStorePreset: true}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Error("a reinstall's remove must leave the cached preset it reinstalls from in place")
	}
}

// A default service is offered by name whether installed or not, so removing an
// alternate version must not take the definition the default is served from.
func TestRemoveService_KeepsADefaultServicesDefinition(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubPodmanRemove(t)

	if err := config.SaveCustomService(&config.CustomService{Name: "mysql-5-7", Image: "docker.io/library/mysql:5.7", Preset: "mysql"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveStorePreset("mysql", []byte("name: mysql\ndefault: true\nimage: docker.io/library/mysql:8.4\n")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveService("mysql-5-7", RemoveOptions{}, func(PhaseEvent) {}); err != nil {
		t.Fatalf("RemoveService: %v", err)
	}
	if _, err := os.Stat(filepath.Join(config.StorePresetsDir(), "mysql.yaml")); err != nil {
		t.Error("removing mysql-5-7 took the definition of mysql with it")
	}
}
