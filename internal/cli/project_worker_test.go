package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestAddProjectWorker(t *testing.T) {
	t.Run("writes the worker to .lerd.yaml", func(t *testing.T) {
		dir := siteWithTunableQueue(t)
		if err := AddProjectWorker("shop", dir, "queue-long", "Long queue", " php artisan queue:work --queue=long "); err != nil {
			t.Fatalf("AddProjectWorker: %v", err)
		}
		proj, _ := config.LoadProjectConfig(dir)
		w, ok := proj.CustomWorkers["queue-long"]
		if !ok {
			t.Fatalf("custom_workers: got %v, want queue-long", proj.CustomWorkers)
		}
		if w.Label != "Long queue" || w.Command != "php artisan queue:work --queue=long" {
			t.Errorf("got label %q command %q", w.Label, w.Command)
		}
	})

	refused := map[string]struct{ name, command string }{
		"a framework worker's name":   {"queue", "php artisan queue:work"},
		"a name with a space":         {"long queue", "php artisan queue:work"},
		"a name with a slash":         {"../x", "php artisan queue:work"},
		"a plugin process's prefix":   {"plugin-x", "php artisan queue:work"},
		"the Stripe listener's name":  {"stripe", "php artisan queue:work"},
		"the host-proxy dev server's": {"app", "php artisan queue:work"},
		"an empty name":               {"", "php artisan queue:work"},
		"an empty command":            {"long", "   "},
	}
	for what, in := range refused {
		t.Run("refuses "+what, func(t *testing.T) {
			dir := siteWithTunableQueue(t)
			if err := AddProjectWorker("shop", dir, in.name, "", in.command); err == nil {
				t.Fatal("want an error")
			}
			proj, _ := config.LoadProjectConfig(dir)
			if len(proj.CustomWorkers) != 0 {
				t.Errorf("nothing should be written, got %v", proj.CustomWorkers)
			}
		})
	}

	t.Run("refuses a name the project already added", func(t *testing.T) {
		dir := siteWithTunableQueue(t)
		if err := AddProjectWorker("shop", dir, "long", "", "php artisan queue:work --queue=long"); err != nil {
			t.Fatal(err)
		}
		if err := AddProjectWorker("shop", dir, "long", "", "php artisan other"); err == nil {
			t.Fatal("want an error for a second worker of the same name")
		}
		proj, _ := config.LoadProjectConfig(dir)
		if got := proj.CustomWorkers["long"].Command; got != "php artisan queue:work --queue=long" {
			t.Errorf("first worker was replaced: %q", got)
		}
	})
}

func TestUpdateProjectWorker(t *testing.T) {
	t.Run("changes label and command and keeps the rest", func(t *testing.T) {
		dir := siteWithTunableQueue(t)
		if err := config.SetProjectCustomWorker(dir, "long", config.FrameworkWorker{Command: "old", Restart: "on-failure"}); err != nil {
			t.Fatal(err)
		}
		if err := UpdateProjectWorker("shop", dir, "8.4", "long", "Long", "php artisan queue:work --queue=long"); err != nil {
			t.Fatalf("UpdateProjectWorker: %v", err)
		}
		w := mustLoadCustomWorker(t, dir, "long")
		if w.Label != "Long" || w.Command != "php artisan queue:work --queue=long" || w.Restart != "on-failure" {
			t.Errorf("got %+v", w)
		}
	})

	t.Run("refuses a framework worker", func(t *testing.T) {
		dir := siteWithTunableQueue(t)
		if err := UpdateProjectWorker("shop", dir, "8.4", "queue", "", "php artisan other"); err == nil {
			t.Fatal("want an error: queue comes from the framework, not the project")
		}
	})

	t.Run("refuses an empty command", func(t *testing.T) {
		dir := siteWithTunableQueue(t)
		if err := config.SetProjectCustomWorker(dir, "long", config.FrameworkWorker{Command: "old"}); err != nil {
			t.Fatal(err)
		}
		if err := UpdateProjectWorker("shop", dir, "8.4", "long", "", " "); err == nil {
			t.Fatal("want an error")
		}
		if got := mustLoadCustomWorker(t, dir, "long").Command; got != "old" {
			t.Errorf("command changed to %q", got)
		}
	})
}

// stubWorkerStops records the workers a remove stops instead of stopping units.
func stubWorkerStops(t *testing.T) *[]string {
	t.Helper()
	var stopped []string
	prev := StopWorkerEverywhereFn
	StopWorkerEverywhereFn = func(_ *config.Site, name string) { stopped = append(stopped, name) }
	t.Cleanup(func() { StopWorkerEverywhereFn = prev })
	return &stopped
}

func TestRemoveProjectWorker(t *testing.T) {
	dir := siteWithTunableQueue(t)
	stopped := stubWorkerStops(t)
	if err := config.SetProjectCustomWorker(dir, "long", config.FrameworkWorker{Command: "php artisan queue:work"}); err != nil {
		t.Fatal(err)
	}
	site := &config.Site{Name: "shop", Path: dir}
	if err := RemoveProjectWorker(site, "long"); err != nil {
		t.Fatalf("RemoveProjectWorker: %v", err)
	}
	proj, _ := config.LoadProjectConfig(dir)
	if _, ok := proj.CustomWorkers["long"]; ok {
		t.Error("worker still in .lerd.yaml")
	}
	if len(*stopped) != 1 || (*stopped)[0] != "long" {
		t.Errorf("stopped %v, want [long]", *stopped)
	}
	if err := RemoveProjectWorker(site, "queue"); err == nil {
		t.Error("want an error removing a framework worker")
	}
}

func mustLoadCustomWorker(t *testing.T, dir, name string) config.FrameworkWorker {
	t.Helper()
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	w, ok := proj.CustomWorkers[name]
	if !ok {
		t.Fatalf("custom worker %q missing", name)
	}
	return w
}

// A worker .lerd.local.yaml defines is put back on every save to .lerd.yaml,
// so an edit or remove there would report success and change nothing.
func TestProjectWorkerInTheLocalFileIsRefused(t *testing.T) {
	dir := siteWithTunableQueue(t)
	stubWorkerStops(t)
	local := "custom_workers:\n  mine:\n    command: php artisan queue:work --queue=mine\n"
	if err := os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte(local), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateProjectWorker("shop", dir, "8.4", "mine", "", "php other"); err == nil || !strings.Contains(err.Error(), ".lerd.local.yaml") {
		t.Errorf("edit: got %v, want a refusal naming .lerd.local.yaml", err)
	}
	if err := RemoveProjectWorker(&config.Site{Name: "shop", Path: dir}, "mine"); err == nil || !strings.Contains(err.Error(), ".lerd.local.yaml") {
		t.Errorf("remove: got %v, want a refusal naming .lerd.local.yaml", err)
	}
}

// A worker read from .lerd.yaml is the project's, so the start that follows an
// edit asks for approval before a host: true command runs.
func TestOwnedProjectWorkerIsMarkedAsTheProjects(t *testing.T) {
	dir := siteWithTunableQueue(t)
	if err := config.SetProjectCustomWorker(dir, "hostjob", config.FrameworkWorker{Command: "make watch", Host: true}); err != nil {
		t.Fatal(err)
	}
	w, err := ownedProjectWorker(dir, "hostjob")
	if err != nil {
		t.Fatal(err)
	}
	if !w.ProjectOrigin {
		t.Error("ProjectOrigin not set, approveHostCommand would be skipped")
	}
}
