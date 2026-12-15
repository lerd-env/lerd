package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const teamWorkersYAML = "framework: laravel\nworkers:\n  - horizon\n  - vite\n"

func writeTeamConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	commitTeamConfig(t, dir)
	return dir
}

// commitTeamConfig commits .lerd.yaml, which is what makes it the team's file. Git
// runs without the global and system config or the default ignore file, so a
// contributor's own gitignore, signing or hooks cannot refuse the commit.
func commitTeamConfig(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", ".lerd.yaml"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "team"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.excludesFile=" + os.DevNull}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// Ignoring .lerd.yaml globally is a reasonable thing for a lerd user to do, through
// core.excludesFile or git's default ignore file, and must not stop the commit.
func TestCommitTeamConfig_ignoresTheContributorsGlobalGitignore(t *testing.T) {
	home := t.TempDir()
	ignore := filepath.Join(home, "gitignore")
	global := filepath.Join(home, "gitconfig")
	if err := os.MkdirAll(filepath.Join(home, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		ignore:                               ".lerd.yaml\n",
		filepath.Join(home, "git", "ignore"): ".lerd.yaml\n",
		global:                               "[core]\n\texcludesfile = " + ignore + "\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("XDG_CONFIG_HOME", home)

	if got := wantedWorkers(t, writeTeamConfig(t, teamWorkersYAML)); !slices.Equal(got, []string{"horizon", "vite"}) {
		t.Errorf("workers = %v, want the committed team list", got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func wantedWorkers(t *testing.T, dir string) []string {
	t.Helper()
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.WantedWorkers()
}

func TestSetProjectWorkerWanted_leavesCommittedFileAlone(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)

	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "horizon", false); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); got != teamWorkersYAML {
		t.Errorf(".lerd.yaml changed:\n%s", got)
	}
	if got, want := wantedWorkers(t, dir), []string{"schedule", "vite"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
}

func TestSetProjectWorkerWanted_matchingTeamDefaultDropsTheEntry(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)

	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "schedule", false); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "horizon", true); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, LocalOverridePath(dir)); got != "" && got != "{}\n" {
		t.Errorf(".lerd.local.yaml should hold no overrides, got:\n%s", got)
	}
}

// Setup can start workers before anything has written .lerd.yaml; the start
// writes the file so the workers still reach the team.
func TestSetProjectWorkerWanted_startWithoutProjectFileWritesIt(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(LocalOverridePath(dir)); !os.IsNotExist(err) {
		t.Errorf("a project without .lerd.yaml should get no .lerd.local.yaml, stat err = %v", err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"schedule"}; !slices.Equal(cfg.Workers, want) {
		t.Errorf("team workers = %v, want %v", cfg.Workers, want)
	}
}

func TestSetProjectWorkerWanted_stopWithoutProjectFileWritesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectWorkerWanted(dir, "schedule", false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(dir, ".lerd.yaml"), LocalOverridePath(dir)} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s was written, stat err = %v", filepath.Base(f), err)
		}
	}
}

func TestSetProjectWorkerWanted_rejectsMangledName(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)
	if err := SetProjectWorkerWanted(dir, "horizon - schedule", true); err == nil {
		t.Error("a name with spaces should be refused")
	}
}

func TestWantedWorkers_teamAdditionStillReachesEveryone(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)
	if err := SetProjectWorkerWanted(dir, "horizon", false); err != nil {
		t.Fatal(err)
	}

	// A teammate adds the queue worker to the committed list later.
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(teamWorkersYAML+"  - queue\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got, want := wantedWorkers(t, dir), []string{"queue", "vite"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
}

func TestSaveProjectConfig_keepsCommittedWorkersWithOverrides(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)
	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectPHPVersion(dir, "8.4"); err != nil {
		t.Fatal(err)
	}

	committed, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if mappingValue(committed, "worker_overrides") != nil {
		t.Error("an unrelated save copied worker_overrides into .lerd.yaml")
	}
	var names []string
	for _, n := range mappingValue(committed, "workers").Content {
		names = append(names, n.Value)
	}
	if want := []string{"horizon", "vite"}; !slices.Equal(names, want) {
		t.Errorf("committed workers = %v, want %v", names, want)
	}
}

func TestWantedWorkers_appliesOverLegacyLocalList(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)
	// Worktrees written by older lerd carry a full local workers: list.
	if err := os.WriteFile(LocalOverridePath(dir), []byte("workers:\n  - queue\n  - vite\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "vite", false); err != nil {
		t.Fatal(err)
	}
	if got, want := wantedWorkers(t, dir), []string{"queue"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
}

// A developer who locked .lerd.local.yaml down keeps it that way.
func TestSetProjectWorkerWanted_keepsTheLocalFileMode(t *testing.T) {
	dir := writeTeamConfig(t, teamWorkersYAML)
	if err := os.WriteFile(LocalOverridePath(dir), []byte("db_isolated: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(LocalOverridePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

// Before .lerd.yaml is committed the workers started are the team default
// being written, and no .lerd.local.yaml exists yet to be committed with it.
func TestSetProjectWorkerWanted_uncommittedProjectWritesTheTeamList(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SetProjectWorkerWanted(dir, "queue", true); err != nil {
		t.Fatal(err)
	}
	if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(LocalOverridePath(dir)); !os.IsNotExist(err) {
		t.Errorf(".lerd.local.yaml was written: %s", readFile(t, LocalOverridePath(dir)))
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"queue", "schedule"}; !slices.Equal(cfg.Workers, want) {
		t.Errorf("team workers = %v, want %v", cfg.Workers, want)
	}

	// Once committed, a stop is personal.
	commitTeamConfig(t, dir)
	if err := SetProjectWorkerWanted(dir, "schedule", false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); !strings.Contains(got, "schedule") {
		t.Errorf("stop edited the team list:\n%s", got)
	}
	if got, want := wantedWorkers(t, dir), []string{"queue"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
}

// A project set up by rc.1 already carries its workers as overrides; a stop
// before the first commit must still keep the worker down.
func TestSetProjectWorkerWanted_uncommittedProjectDropsAnEarlierOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LocalOverridePath(dir), []byte("worker_overrides:\n  queue: true\n  schedule: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SetProjectWorkerWanted(dir, "schedule", false); err != nil {
		t.Fatal(err)
	}

	if got, want := wantedWorkers(t, dir), []string{"queue"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
	if got := readFile(t, LocalOverridePath(dir)); strings.Contains(got, "schedule") {
		t.Errorf("the stopped worker's override stayed:\n%s", got)
	}
}

// An older local workers list outranks .lerd.yaml's, so an uncommitted
// project carrying one keeps recording choices as overrides over it.
func TestSetProjectWorkerWanted_uncommittedProjectWithLegacyLocalList(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LocalOverridePath(dir), []byte("workers:\n  - queue\n  - vite\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SetProjectWorkerWanted(dir, "vite", false); err != nil {
		t.Fatal(err)
	}

	if got, want := wantedWorkers(t, dir), []string{"queue"}; !slices.Equal(got, want) {
		t.Errorf("WantedWorkers() = %v, want %v", got, want)
	}
}

// With no .lerd.yaml yet, a start goes through the same rules as with one: a
// local workers list keeps it an override, and an earlier override gives way.
func TestSetProjectWorkerWanted_startWithoutProjectFileKeepsLocalRules(t *testing.T) {
	cases := map[string]string{
		"local workers list":    "workers:\n  - queue\n",
		"earlier stop recorded": "worker_overrides:\n  schedule: false\n",
	}
	for name, local := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(LocalOverridePath(dir), []byte(local), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := SetProjectWorkerWanted(dir, "schedule", true); err != nil {
				t.Fatal(err)
			}
			if got := wantedWorkers(t, dir); !slices.Contains(got, "schedule") {
				t.Errorf("WantedWorkers() = %v, want schedule in it", got)
			}
		})
	}
}

const instancesYAML = "workers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n  us:\n    workers: [horizon]\n"

func queueInstances(t *testing.T, site *Site) []string {
	t.Helper()
	insts, _ := site.InstancesRunningWorker("queue", FrameworkWorker{})
	return InstanceNames(insts)
}

// After the site stopped the queue, eu's own start is kept for lerd start and
// every surface, and its stop drops the entry, as eu would not run it anyway.
func TestSetInstanceWorkerWanted_recordsOnlyWhatDiffers(t *testing.T) {
	setConfigDir(t)
	dir := writeTeamConfig(t, instancesYAML)
	site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if err := SetProjectWorkerWanted(dir, "queue", false); err != nil {
		t.Fatal(err)
	}
	if err := SetInstanceWorkerWanted(dir, "eu", "queue", true); err != nil {
		t.Fatal(err)
	}
	if got := queueInstances(t, site); !slices.Equal(got, []string{"eu"}) {
		t.Errorf("queue runs on %v, want eu alone", got)
	}
	if local := readFile(t, LocalOverridePath(dir)); !strings.Contains(local, "instances:\n    eu:\n        worker_overrides:\n            queue: true") {
		t.Errorf(".lerd.local.yaml = %q, want eu's start under its worker_overrides", local)
	}
	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); got != instancesYAML {
		t.Errorf(".lerd.yaml changed:\n%s", got)
	}
	if err := SetInstanceWorkerWanted(dir, "eu", "queue", false); err != nil {
		t.Fatal(err)
	}
	if local := readFile(t, LocalOverridePath(dir)); strings.Contains(local, "instances") {
		t.Errorf(".lerd.local.yaml = %q, want eu's entry dropped", local)
	}
	if err := SetInstanceWorkerWanted(dir, "ap", "queue", true); err == nil || !strings.Contains(err.Error(), `no instance "ap"`) {
		t.Errorf("err = %v, want a refusal naming ap", err)
	}
}

// An instance's own list loses what the site turned off, and its own
// worker_overrides win over both.
func TestInstanceWorkers_resolveInOrder(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeLocalFixture(t, dir, instancesYAML, "worker_overrides:\n  horizon: false\n")
	site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if insts, _ := site.WorkerInstances("horizon", FrameworkWorker{}); len(insts) != 0 {
		t.Errorf("horizon runs on %v, want none after the site turned it off", InstanceNames(insts))
	}
	writeLocalFixture(t, dir, "", "worker_overrides:\n  horizon: false\ninstances:\n  us:\n    worker_overrides: {horizon: true, queue: true}\n")
	invalidateProjectConfigCache(dir)
	if insts, _ := site.WorkerInstances("horizon", FrameworkWorker{}); !slices.Equal(InstanceNames(insts), []string{"us"}) {
		t.Errorf("horizon runs on %v, want us by its own override", InstanceNames(insts))
	}
	if got := queueInstances(t, site); !slices.Equal(got, []string{"eu", "us"}) {
		t.Errorf("queue runs on %v, want eu by the list and us by its override", got)
	}
}

// Recording a site's worker, as a restore does, keeps each instance's own
// choice; clearing it, for a start the user asks of the site, drops only that worker.
func TestClearInstanceWorkerOverrides(t *testing.T) {
	setConfigDir(t)
	dir := writeTeamConfig(t, instancesYAML)
	writeLocalFixture(t, dir, "", "instances:\n  eu:\n    worker_overrides: {queue: false, horizon: true}\n")
	site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if err := SetProjectWorkerWanted(dir, "queue", true); err != nil {
		t.Fatal(err)
	}
	if got := queueInstances(t, site); len(got) != 0 {
		t.Errorf("queue runs on %v after a recorded start, want eu's stop kept", got)
	}
	if err := ClearInstanceWorkerOverrides(dir, "queue"); err != nil {
		t.Fatal(err)
	}
	local := readFile(t, LocalOverridePath(dir))
	if strings.Contains(local, "queue") || !strings.Contains(local, "horizon: true") {
		t.Errorf(".lerd.local.yaml = %q, want eu's queue entry gone and its horizon kept", local)
	}
	if got := queueInstances(t, site); !slices.Equal(got, []string{"eu"}) {
		t.Errorf("queue runs on %v, want eu", got)
	}
}

// A start of the whole site keeps the copy an instance's own start turned on,
// which stopping the site then drops.
func TestClearInstanceWorkerStops_keepsAnInstancesStart(t *testing.T) {
	setConfigDir(t)
	dir := writeTeamConfig(t, "instances:\n  eu: {}\n  us:\n    workers: [queue]\n")
	writeLocalFixture(t, dir, "", "instances:\n  eu:\n    worker_overrides: {queue: true}\n  us:\n    worker_overrides: {queue: false}\n")
	site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if err := ClearInstanceWorkerStops(dir, "queue"); err != nil {
		t.Fatal(err)
	}
	if got := queueInstances(t, site); !slices.Equal(got, []string{"eu", "us"}) {
		t.Errorf("queue runs on %v, want eu kept and us back", got)
	}
	if err := ClearInstanceWorkerOverrides(dir, "queue"); err != nil {
		t.Fatal(err)
	}
	if got := queueInstances(t, site); !slices.Equal(got, []string{"us"}) {
		t.Errorf("queue runs on %v, want us alone by its list", got)
	}
}

// A local entry holding only worker_overrides declares no instance, and the
// save never writes the local choice into the committed file.
func TestInstanceWorkerOverrides_declareNothing(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeLocalFixture(t, dir, instancesYAML, "instances:\n  ap:\n    worker_overrides: {queue: true}\n  eu:\n    worker_overrides: {queue: false}\n")
	site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if got := instanceNamesOf(t, site); !slices.Equal(got, []string{"eu", "us"}) {
		t.Errorf("instances = %v, want the committed eu and us", got)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveProjectConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); strings.Contains(got, "worker_overrides") || strings.Contains(got, "ap") {
		t.Errorf(".lerd.yaml = %q, want no local choice in it", got)
	}
	if err := site.RemoveInstance("eu"); err != nil {
		t.Fatalf("an entry of worker_overrides alone refused the removal: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, ".lerd.yaml")); strings.Contains(got, "eu:") {
		t.Errorf(".lerd.yaml = %q, want eu removed and not put back from the local entry", got)
	}
	if local := readFile(t, LocalOverridePath(dir)); strings.Contains(local, "eu:") {
		t.Errorf(".lerd.local.yaml = %q, want eu's worker_overrides gone with it", local)
	}
}

// An instance .lerd.local.yaml alone declares would vanish once its entry held
// only worker_overrides, so -i refuses it and leaves the file as it was.
func TestSetInstanceWorkerWanted_refusesALocalOnlyInstance(t *testing.T) {
	for _, local := range []string{"instances:\n  dev: {}\n", "instances:\n  dev:\n"} {
		setConfigDir(t)
		dir := t.TempDir()
		writeLocalFixture(t, dir, instancesYAML, local)
		site := &Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
		if !slices.Contains(instanceNamesOf(t, site), "dev") {
			t.Fatalf("%q: dev is not declared", local)
		}
		if err := SetInstanceWorkerWanted(dir, "dev", "queue", false); err == nil || !strings.Contains(err.Error(), "workers: list") {
			t.Errorf("%q: err = %v, want a refusal naming the workers: list", local, err)
		}
		if got := readFile(t, LocalOverridePath(dir)); got != local {
			t.Errorf("%q: .lerd.local.yaml changed to %q", local, got)
		}
		if !slices.Contains(instanceNamesOf(t, site), "dev") {
			t.Errorf("%q: dev was dropped", local)
		}
	}
}

// A pull that drops eu from .lerd.yaml takes its worker_overrides with it, and
// leaves the choices of an instance it still declares.
func TestForgetInstanceWorkerOverrides(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	local := "instances:\n  eu:\n    worker_overrides: {queue: false}\n  us:\n    worker_overrides: {queue: true}\n"
	writeLocalFixture(t, dir, "instances:\n  us: {}\n", local)
	for _, name := range []string{"us", "eu"} {
		if err := ForgetInstanceWorkerOverrides(dir, name); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, LocalOverridePath(dir)); strings.Contains(got, "eu:") || !strings.Contains(got, "us:") {
		t.Errorf(".lerd.local.yaml = %q, want eu's entry gone and us's kept", got)
	}
}
