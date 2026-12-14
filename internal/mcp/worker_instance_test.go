package mcp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
)

// The framework worker actions pass instance on to the worker path, so they
// reach that instance's unit alone.
func TestFrameworkWorkerActions_passTheInstance(t *testing.T) {
	siteWithTunableQueue(t)
	var calls []string
	prev, prevLC, prevReload := runIn, podman.UnitLifecycle, podman.DaemonReloadFn
	t.Cleanup(func() { runIn, podman.UnitLifecycle, podman.DaemonReloadFn = prev, prevLC, prevReload })
	podman.UnitLifecycle = instanceStatusLifecycle{}
	podman.DaemonReloadFn = func() error { return nil }
	runIn = func(_, _ string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "", nil
	}
	for _, w := range []string{"queue", "horizon", "reverb", "schedule"} {
		for _, verb := range []string{"start", "stop"} {
			calls = nil
			if _, rpcErr := groupDispatch["worker"][w+"_"+verb](map[string]any{"site": "shop", "instance": "eu"}); rpcErr != nil {
				t.Fatal(rpcErr)
			}
			if want := []string{"worker " + verb + " " + w + " -i eu"}; !slices.Equal(calls, want) {
				t.Errorf("%s_%s ran %v, want %v", w, verb, calls, want)
			}
		}
	}
}

type instanceStatusLifecycle struct{ active map[string]bool }

func (instanceStatusLifecycle) Start(string) error   { return nil }
func (instanceStatusLifecycle) Stop(string) error    { return nil }
func (instanceStatusLifecycle) Restart(string) error { return nil }
func (l instanceStatusLifecycle) UnitStatus(name string) (string, error) {
	if l.active[name] {
		return "active", nil
	}
	return "inactive", nil
}
func (instanceStatusLifecycle) AllUnitStates() map[string]string { return nil }

// worker list reports each instance's copy of a worker, since the site's own
// unit never runs on an app with instances.
func TestWorkerList_reportsEachInstancesCopy(t *testing.T) {
	dir := siteWithTunableQueue(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: tinyfw\nworkers: [queue]\ninstances:\n  eu: {}\n  us: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := podman.UnitLifecycle
	t.Cleanup(func() { podman.UnitLifecycle = prev })
	podman.UnitLifecycle = instanceStatusLifecycle{active: map[string]bool{"lerd-queue-shop-eu": true}}

	res, _ := execWorkerList(map[string]any{"site": "shop"})
	var workers []struct {
		Name      string `json:"name"`
		Running   bool   `json:"running"`
		Instances []struct {
			Name    string `json:"name"`
			Unit    string `json:"unit"`
			Running bool   `json:"running"`
		} `json:"instances"`
	}
	if err := json.Unmarshal([]byte(mcpText(t, res)), &workers); err != nil {
		t.Fatalf("decoding worker list: %v", err)
	}
	for _, w := range workers {
		if w.Name != "queue" {
			continue
		}
		if !w.Running || len(w.Instances) != 2 || w.Instances[0].Unit != "lerd-queue-shop-eu" || !w.Instances[0].Running || w.Instances[1].Running {
			t.Errorf("queue = %+v, want running from eu's copy, with eu and us listed", w)
		}
		return
	}
	t.Fatalf("queue not listed: %s", mcpText(t, res))
}

// The shell's LERD_INSTANCE is the CLI's fallback; the MCP server's own
// environment must never pick an instance's database for an action naming none.
func TestDbDatabaseArg_ignoresTheServersLERDInstance(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("LERD_INSTANCE", "eu")
	def := "name: acme\nlabel: Acme\ndetect:\n  - file: acme.lock\nenv:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DB_CONNECTION\n          value_prefix: mysql\n      vars: [DB_HOST=lerd-mysql, \"DB_DATABASE={{site}}\"]\n"
	dir := filepath.Join(t.TempDir(), "acme")
	for path, body := range map[string]string{
		filepath.Join(config.StoreFrameworksDir(), "acme.yaml"): def,
		filepath.Join(dir, "acme.lock"):                         "",
		filepath.Join(dir, ".env"):                              "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n",
		filepath.Join(dir, ".lerd.yaml"):                        "framework: acme\ninstances:\n  eu: {}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	if db, err := dbDatabaseArg(dir, map[string]any{}); err != nil || db != "" {
		t.Errorf("db = %q, err = %v; want the checkout's own database", db, err)
	}
}

// The setup tool runs a per_instance step on the main checkout and as each
// instance, as lerd setup does, and any other step once on the checkout.
func TestExecSetup_perInstanceRunsAsEachInstance(t *testing.T) {
	dir := siteWithTunableQueue(t)
	def := filepath.Join(config.StoreFrameworksDir(), "tinyfw.yaml")
	body, _ := os.ReadFile(def)
	setup := "setup:\n  - {label: link, command: php artisan storage:link, default: true}\n  - {label: migrate, command: php artisan migrate, default: true, per_instance: true}\n"
	if err := os.WriteFile(def, append(body, setup...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: tinyfw\ninstances:\n  eu: {}\n  us: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	version, err := phpDet.VersionForDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	container := phpDet.FPMContainerForDir(dir, version)
	// A podman whose FPM container is up, logging each exec.
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "podman.log")
	script := "#!/bin/sh\ncase \"$1\" in\n  ps) printf '" + container + "\\t1\\n' ;;\n  inspect) echo true ;;\n  exec) echo \"$*\" >>" + log + " ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, rpcErr := execSetup(map[string]any{"path": dir}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	raw, _ := os.ReadFile(log)
	// execguard tags each exec with its own LERD_EXEC, which says nothing here.
	got := regexp.MustCompile(`--env LERD_EXEC=\S+ `).ReplaceAllString(string(raw), "")
	want := "exec -i -w " + dir + " " + container + " php artisan storage:link\n" +
		"exec -i -w " + dir + " " + container + " php artisan migrate\n" +
		"exec -i -w " + dir + " --env LERD_SITE=shop --env LERD_INSTANCE=eu " + container + " php artisan migrate\n" +
		"exec -i -w " + dir + " --env LERD_SITE=shop --env LERD_INSTANCE=us " + container + " php artisan migrate\n"
	if got != want {
		t.Errorf("podman ran:\n%s\nwant:\n%s", got, want)
	}
}

// worker list on a branch reports each instance's copy in that worktree, named
// for its checkout, as the worktree's own unit never runs either.
func TestWorkerList_onABranchReportsTheWorktreesInstanceCopies(t *testing.T) {
	dir := siteWithTunableQueue(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: tinyfw\nworkers: [queue]\ninstances:\n  eu: {}\n  us: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "shop-feat")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "-b", "feat", wt},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	euCopy := config.WorktreeInstanceWorkerUnit("queue", "shop", "eu", "shop-feat")
	prev := podman.UnitLifecycle
	t.Cleanup(func() { podman.UnitLifecycle = prev })
	podman.UnitLifecycle = instanceStatusLifecycle{active: map[string]bool{euCopy: true}}

	res, _ := execWorkerList(map[string]any{"site": "shop", "branch": "feat"})
	var workers []struct {
		Name      string `json:"name"`
		Running   bool   `json:"running"`
		Instances []struct {
			Name    string `json:"name"`
			Unit    string `json:"unit"`
			Running bool   `json:"running"`
		} `json:"instances"`
	}
	if err := json.Unmarshal([]byte(mcpText(t, res)), &workers); err != nil {
		t.Fatalf("decoding worker list: %v", err)
	}
	for _, w := range workers {
		if w.Name != "queue" {
			continue
		}
		if !w.Running || len(w.Instances) != 2 || w.Instances[0].Unit != euCopy || !w.Instances[0].Running || w.Instances[1].Running {
			t.Errorf("queue = %+v, want running from eu's worktree copy %s, with eu and us listed", w, euCopy)
		}
		return
	}
	t.Fatalf("queue not listed: %s", mcpText(t, res))
}
