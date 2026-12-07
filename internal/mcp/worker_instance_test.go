package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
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
	var required *config.InstanceRequiredError
	if db, err := dbDatabaseArg(dir, map[string]any{}); !errors.As(err, &required) {
		t.Errorf("db = %q, err = %v; want a refusal naming no instance", db, err)
	}
}
