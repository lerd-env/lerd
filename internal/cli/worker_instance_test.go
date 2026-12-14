package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/services"
)

func instanceSite(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmp, "run"))
	dir := filepath.Join(tmp, "acme")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n  us:\n    workers: [horizon]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// -i is refused, with the reason, wherever it would start or stop nothing, and
// takes an instance whose workers: list leaves the worker out, which it then starts.
func TestCheckWorkerInstance(t *testing.T) {
	dir := instanceSite(t)
	site, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	once := false
	for _, inst := range []string{"eu", "us"} {
		if err := checkWorkerInstance(site, dir, "queue", queue, inst); err != nil {
			t.Errorf("%s may run its own queue: %v", inst, err)
		}
	}
	for _, c := range []struct {
		name, dir, worker, instance, want string
		w                                 config.FrameworkWorker
	}{
		{"undeclared", dir, "queue", "ap", `no instance "ap"`, queue},
		{"runs once", dir, "assets", "eu", "runs once", config.FrameworkWorker{PerInstance: &once}},
	} {
		if err := checkWorkerInstance(site, c.dir, c.worker, c.w, c.instance); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to say %q", c.name, err, c.want)
		}
	}
}

// lerd worker stop queue turns it off for the site, yet -i still starts any
// instance's own copy.
func TestCheckWorkerInstance_afterTheSiteStoppedIt(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(config.LocalOverridePath(dir), []byte("worker_overrides:\n  queue: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	site, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	if err := checkWorkerInstance(site, dir, "queue", queue, "eu"); err != nil {
		t.Errorf("eu inherits the site's queue, stopped or not: %v", err)
	}
	if err := checkWorkerInstance(site, dir, "queue", queue, "us"); err != nil {
		t.Errorf("us may start its own queue: %v", err)
	}
}

// instanceWorktree is app acme, a git checkout on a framework with a queue,
// whose instance us runs horizon alone, with a worktree on branch feat.
func instanceWorktree(t *testing.T) (*config.Site, string) {
	t.Helper()
	site := gitRepo(t, "")
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", xdg)
	if err := config.SaveFramework(&config.Framework{Name: "testfw", Workers: map[string]config.FrameworkWorker{
		"queue":   {Command: "php artisan queue:work"},
		"horizon": {Command: "php artisan horizon"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, ".lerd.yaml"), []byte("framework: testfw\nworkers: [queue]\ninstances:\n  eu: {}\n  us:\n    workers: [horizon]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := addWorktree(t, site, "feat")
	if err := config.AddSite(config.Site{Name: "acme", Path: site, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "testfw"}); err != nil {
		t.Fatal(err)
	}
	s, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	return s, wt
}

// A worktree runs each instance's worker as a unit of its own, named for the
// worktree too, so it never takes over the main checkout's unit for that instance.
func TestCheckWorkerInstance_worktree(t *testing.T) {
	s, wt := instanceWorktree(t)
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	if err := checkWorkerInstance(s, wt, "queue", queue, "eu"); err != nil {
		t.Errorf("eu runs queue in the worktree: %v", err)
	}
	if err := checkWorkerInstance(s, wt, "queue", queue, "us"); err == nil {
		t.Error("us leaves queue out in the worktree too, want a refusal")
	}
	slug := config.WorktreeUnitSlug(filepath.Base(wt))
	if unit, _ := instanceWorkerNames("acme", wt, "eu", "queue"); unit != "lerd-queue-acme-eu-"+slug {
		t.Errorf("unit = %q, want lerd-queue-acme-eu-%s", unit, slug)
	}
	if got := instanceEnvFlag(wt, "eu"); got != " --env=LERD_INSTANCE=eu --env=LERD_BRANCH=feat" {
		t.Errorf("env flag = %q, want the instance and the branch", got)
	}
}

// An instance's proxied worker takes the port its own values name; one that
// would share a port with another instance is refused with what to set.
func TestWithInstanceProxyPort(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu:\n    env_overrides: {WS_PORT: \"6002\"}\n  us: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := config.FrameworkWorker{Proxy: &config.WorkerProxy{PortEnvKey: "WS_PORT", DefaultPort: 6001}}
	if got, err := withInstanceProxyPort("acme", "eu", "ws", ws, "php artisan ws"); err != nil || got != "php artisan ws --port=6002" {
		t.Errorf("eu: %q, %v; want its own port", got, err)
	}
	if _, err := withInstanceProxyPort("acme", "us", "ws", ws, "php artisan ws"); err == nil || !strings.Contains(err.Error(), "WS_PORT") {
		t.Errorf("us: err = %v, want a refusal naming WS_PORT", err)
	}
	pinned := config.FrameworkWorker{Proxy: &config.WorkerProxy{Port: "pinned", PortEnvKey: "WS_PORT"}}
	if _, err := withInstanceProxyPort("acme", "eu", "ws", pinned, "php artisan ws"); err == nil || !strings.Contains(err.Error(), "per_instance: false") {
		t.Errorf("pinned: err = %v, want a refusal naming per_instance: false", err)
	}
}

// Two instances that run a proxied worker may not name one port for it, since
// only one of them could listen there.
func TestWithInstanceProxyPort_refusesAPortAnotherInstanceRunsOn(t *testing.T) {
	dir := instanceSite(t)
	write := func(usPort string) {
		t.Helper()
		body := "workers: [ws]\ninstances:\n  eu:\n    workers: [ws]\n    env_overrides: {WS_PORT: \"6002\"}\n  us:\n    workers: [ws]\n    env_overrides: {WS_PORT: \"" + usPort + "\"}\n"
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := config.FrameworkWorker{Proxy: &config.WorkerProxy{PortEnvKey: "WS_PORT", DefaultPort: 6001}}
	write("6002")
	if _, err := withInstanceProxyPort("acme", "eu", "ws", ws, "php artisan ws"); err == nil || !strings.Contains(err.Error(), "eu and us") {
		t.Errorf("shared port: err = %v, want a refusal naming eu and us", err)
	}
	// A port of another length, so the rewritten .lerd.yaml cannot read as unchanged.
	write("16003")
	if got, err := withInstanceProxyPort("acme", "eu", "ws", ws, "php artisan ws"); err != nil || got != "php artisan ws --port=6002" {
		t.Errorf("own ports: %q, %v; want eu on 6002", got, err)
	}
}

// An instance's port may come from the framework's instance_env, which nginx
// routes to, so the worker listens there too unless it is the checkout's.
func TestWithInstanceProxyPort_readsTheInstancesValues(t *testing.T) {
	dir := instanceSite(t)
	if err := config.SaveStoreFramework(&config.Framework{
		Name:        "acme",
		Detect:      []config.FrameworkRule{{File: "acme.lock"}},
		InstanceEnv: map[string]string{"WS_PORT": "6003"},
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"acme.lock": "", ".env": "WS_PORT=6001\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := config.FrameworkWorker{Proxy: &config.WorkerProxy{PortEnvKey: "WS_PORT", DefaultPort: 6001}}
	if got, err := withInstanceProxyPort("acme", "eu", "ws", ws, "php artisan ws"); err != nil || got != "php artisan ws --port=6003" {
		t.Errorf("eu: %q, %v; want the port its instance_env gives it", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("WS_PORT=6003\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := withInstanceProxyPort("acme", "eu", "ws", ws, "php artisan ws"); err == nil || !strings.Contains(err.Error(), "WS_PORT") {
		t.Errorf("eu on the checkout's port: err = %v, want a refusal naming WS_PORT", err)
	}
}

// On an app with instances a worker runs as its instances' units, so a failed
// lerd-queue-acme-eu is left to worker-healing, not read as idle-suspended.
func TestAppendLostSuspended_seesTheInstancesUnits(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ncustom_workers:\n  queue: {command: php artisan queue:work}\ninstances:\n  eu:\n    workers: [queue]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := unitStatesOKFn
	t.Cleanup(func() { unitStatesOKFn = prev })
	unitStatesOKFn = func() (map[string]string, bool) { return map[string]string{"lerd-queue-acme-eu": "failed"}, true }

	site := &config.Site{Name: "acme", Framework: "laravel", Path: dir}
	if !idleWorkerResumable(site, "queue") {
		t.Fatal("queue should be resumable, or the test proves nothing")
	}
	if got := appendLostSuspended(site, nil); len(got) != 0 {
		t.Errorf("suspended = %v, want none, since eu's queue unit is there", got)
	}
}

// A changed .env or composer.lock restarts each instance's queue, as itself,
// since an app with instances runs no queue unit of its own.
func TestQueueRestartForSite_restartsEachInstancesQueue(t *testing.T) {
	dir := instanceSite(t)
	if err := config.SaveStoreFramework(&config.Framework{
		Name:    "acme",
		Detect:  []config.FrameworkRule{{File: "acme.lock"}},
		Workers: map[string]config.FrameworkWorker{"queue": {Command: "php artisan queue:work", RestartCommand: "php artisan queue:restart"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(dir, "acme.lock"):                                      "",
		filepath.Join(config.SystemdUserDir(), "lerd-queue-acme-eu.service"): "[Service]\nRestart=always\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "podman.log")
	script := "#!/bin/sh\ncase \"$1\" in\n  ps) printf 'lerd-php84-fpm\\tid\\n' ;;\n  inspect) echo true ;;\n  exec) echo \"$*\" >> " + log + " ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := QueueRestartForSite("acme", dir, "8.4"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	if !strings.Contains(string(got), "LERD_INSTANCE=eu") || !strings.Contains(string(got), "queue:restart") {
		t.Errorf("podman ran %q, want eu's queue:restart, as eu", got)
	}
}

// lerd worktree add refuses, before git runs, a directory whose name would give
// the worktree instance eu's units.
func TestWorktreeAddCmd_refusesADirectoryNamedLikeAnInstance(t *testing.T) {
	site, _ := instanceWorktree(t)
	t.Chdir(site.Path)

	cmd := newWorktreeAddCmd()
	cmd.SetArgs([]string{"-b", "other", filepath.Join(t.TempDir(), "eu")})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "instance eu") {
		t.Fatalf("lerd worktree add = %v, want a refusal naming instance eu", err)
	}
	if out, _ := exec.Command("git", "-C", site.Path, "branch", "--list", "other").Output(); len(out) > 0 {
		t.Error("git created the worktree's branch before the refusal")
	}
}

// One instance's stop on the main checkout is kept in its worker_overrides, so
// lerd start leaves it down; a worktree's is not, as it runs its list as is.
func TestStopInstanceWorker_recordsTheChoice(t *testing.T) {
	s, wt := instanceWorktree(t)
	prev := services.Mgr
	services.Mgr = &stopTrackingMgr{}
	t.Cleanup(func() { services.Mgr = prev })
	if err := StopInstanceWorker(s, wt, "eu", "queue"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{s.Path, wt} {
		if _, err := os.Stat(config.LocalOverridePath(dir)); !os.IsNotExist(err) {
			t.Errorf("a worktree's stop wrote %s: %v", config.LocalOverridePath(dir), err)
		}
	}
	if err := StopInstanceWorker(s, s.Path, "eu", "queue"); err != nil {
		t.Fatal(err)
	}
	if insts, _ := s.WorkerInstances("queue", config.FrameworkWorker{}); len(insts) != 0 {
		t.Errorf("queue still runs on %v after eu's stop", config.InstanceNames(insts))
	}
}

// A restore records the site's worker and keeps eu's own stop; a start or stop
// the user asks of the whole site drops it, so eu falls back to its own list.
func TestResetInstanceWorkerChoices_onlyForTheUsersChoice(t *testing.T) {
	s, _ := instanceWorktree(t)
	euStop := "instances:\n  eu:\n    worker_overrides: {queue: false}\n"
	if err := os.WriteFile(config.LocalOverridePath(s.Path), []byte(euStop), 0o644); err != nil {
		t.Fatal(err)
	}
	recordProjectWorker(s.Path, "queue", nil)
	if insts, _ := s.WorkerInstances("queue", config.FrameworkWorker{}); len(insts) != 0 {
		t.Errorf("a restore brought back queue on %v, want eu's stop kept", config.InstanceNames(insts))
	}
	ResetInstanceWorkerChoices(s, "queue")
	if local, _ := os.ReadFile(config.LocalOverridePath(s.Path)); strings.Contains(string(local), "eu:") {
		t.Errorf(".lerd.local.yaml = %q, want the site's start to drop eu's choice", local)
	}
	if err := os.WriteFile(config.LocalOverridePath(s.Path), []byte(euStop), 0o644); err != nil {
		t.Fatal(err)
	}
	RecordWorkerStopped(s, "queue")
	if local, _ := os.ReadFile(config.LocalOverridePath(s.Path)); strings.Contains(string(local), "eu:") {
		t.Errorf(".lerd.local.yaml = %q, want the site's stop to drop eu's choice", local)
	}
}

// The main checkout's own stop and start, as instance "", reach its unit alone:
// eu, which started its own queue, keeps running it across both.
func TestInstanceWorker_theMainActsAlone(t *testing.T) {
	s, _ := instanceWorktree(t)
	mgr := &stopTrackingMgr{}
	swapMgr(t, mgr)
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	if err := recordInstanceWorker(s, s.Path, "eu", "queue", true); err != nil {
		t.Fatal(err)
	}

	if err := StopInstanceWorker(s, s.Path, "", "queue"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(mgr.removeServiceCalls, []string{"lerd-queue-acme"}) {
		t.Errorf("stopped %v, want the main's lerd-queue-acme alone", mgr.removeServiceCalls)
	}
	if s.MainRunsWorker("queue") {
		t.Error("lerd start would bring the main's queue back")
	}
	if insts, _ := s.WorkerInstances("queue", queue); !slices.Equal(config.InstanceNames(insts), []string{"eu"}) {
		t.Errorf("queue runs on %v after the main's stop, want eu kept", config.InstanceNames(insts))
	}

	if err := recordInstanceWorker(s, s.Path, "", "queue", true); err != nil {
		t.Fatal(err)
	}
	if !s.MainRunsWorker("queue") {
		t.Error("the main's start was not kept")
	}
	if insts, _ := s.WorkerInstances("queue", queue); !slices.Equal(config.InstanceNames(insts), []string{"eu"}) {
		t.Errorf("queue runs on %v after the main's start, want eu alone, as before", config.InstanceNames(insts))
	}
}
