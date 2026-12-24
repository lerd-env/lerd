package store

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// defaultStackServer publishes two defaults, one of which it cannot serve, and
// an add-on, counting how often each definition is asked for.
func defaultStackServer(t *testing.T) (*Client, map[string]int) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write([]byte(`{"services":[{"name":"broken","default":true},{"name":"addon"},{"name":"queuebox","default":true}]}`))
		case "/queuebox.yaml":
			_, _ = w.Write([]byte("name: queuebox\ndefault: true\nimage: example/queuebox:1\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL}, asked
}

func TestRefreshDefaultPresets_CachesOnlyTheDefaults(t *testing.T) {
	c, asked := defaultStackServer(t)
	if err := c.RefreshDefaultPresets(false); err == nil {
		t.Error("a default the store could not serve went unreported")
	}
	if !config.IsDefaultPreset("queuebox") {
		t.Error("the default after the broken one was not cached")
	}
	if config.DefaultPresetsCached() {
		t.Error("the set counts as complete with a default missing")
	}
	if asked["/addon.yaml"] != 0 {
		t.Error("an add-on nobody installed was fetched")
	}
}

func TestRefreshDefaultPresets_AsksAgainOnlyWhenStaleOrForced(t *testing.T) {
	c, asked := defaultStackServer(t)
	for _, force := range []bool{false, false, true} {
		_ = c.RefreshDefaultPresets(force)
	}
	if got := asked["/queuebox.yaml"]; got != 2 {
		t.Errorf("fetched %d times, want 2: once when missing and once when forced", got)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(config.StorePresetsDir(), "queuebox.yaml"), old, old); err != nil {
		t.Fatal(err)
	}
	_ = c.RefreshDefaultPresets(false)
	if got := asked["/queuebox.yaml"]; got != 3 {
		t.Errorf("a stale copy was not fetched again, %d fetches", got)
	}
}

func TestRefreshDefaultPresets_KeepsTheCachedCopyWhenTheStoreIsDown(t *testing.T) {
	c, _ := defaultStackServer(t)
	_ = c.RefreshDefaultPresets(false)
	down := httptest.NewServer(http.NotFoundHandler())
	defer down.Close()
	if err := (&Client{BaseURL: down.URL}).RefreshDefaultPresets(true); err == nil {
		t.Error("an unreachable store went unreported")
	}
	if !config.IsDefaultPreset("queuebox") {
		t.Error("the cached default was lost")
	}
}

// The set is complete once every default this binary can run is cached. One it
// refuses must not leave it incomplete for good, and a store that lists none
// says nothing about which services are defaults.
func TestRefreshDefaultPresets_KnowsWhenTheSetIsComplete(t *testing.T) {
	for name, tc := range map[string]struct {
		index string
		want  bool
	}{
		"all cached":     {`{"services":[{"name":"queuebox","default":true}]}`, true},
		"one refused":    {`{"services":[{"name":"queuebox","default":true},{"name":"newer","default":true}]}`, true},
		"none marked":    {`{"services":[{"name":"queuebox"}]}`, false},
		"index unusable": {`not json`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index.json":
					_, _ = w.Write([]byte(tc.index))
				case "/queuebox.yaml":
					_, _ = w.Write([]byte("name: queuebox\ndefault: true\nimage: example/queuebox:1\n"))
				case "/newer.yaml":
					_, _ = w.Write([]byte("name: newer\ndefault: true\n"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			_ = (&Client{BaseURL: srv.URL}).RefreshDefaultPresets(true)
			if got := config.DefaultPresetsCached(); got != tc.want {
				t.Errorf("complete = %v, want %v", got, tc.want)
			}
		})
	}
}

// An older lerd may have installed a default whose definition this one refuses. It
// stays a known service, or reconcile would delete its unit while it is stopped.
func TestRefreshDefaultPresets_KeepsAnInstalledServiceItsDefinitionIsRefusedFor(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"newer", "retired"} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), "lerd-"+name+".container"), []byte(config.ManagedServiceMarker+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write([]byte(`{"services":[{"name":"newer","default":true}]}`))
		case "/newer.yaml":
			_, _ = w.Write([]byte("name: newer\ndefault: true\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if err := (&Client{BaseURL: srv.URL}).RefreshDefaultPresets(true); err == nil {
		t.Error("the refused definition went unreported")
	}
	if !config.DefaultPresetsCached() {
		t.Fatal("a refused definition left the set incomplete for good")
	}
	if !config.IsDefaultPreset("newer") {
		t.Error("the installed service is no longer known")
	}
	if config.IsDefaultPreset("retired") {
		t.Error("a unit the store lists no default for counts as one")
	}
}

// A definition that arrived but could not be written is as missing as one that
// never arrived.
func TestRefreshDefaultPresets_IsIncompleteWhenACopyCannotBeWritten(t *testing.T) {
	c, _ := defaultStackServer(t)
	// A directory where the file belongs makes only this write fail.
	if err := os.MkdirAll(filepath.Join(config.StorePresetsDir(), "queuebox.yaml", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write([]byte(`{"services":[{"name":"queuebox","default":true}]}`))
		case "/queuebox.yaml":
			_, _ = w.Write([]byte("name: queuebox\ndefault: true\nimage: example/queuebox:1\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c.BaseURL = srv.URL
	if err := c.RefreshDefaultPresets(true); err == nil {
		t.Fatal("the failed write went unreported")
	}
	if config.DefaultPresetsCached() {
		t.Error("the set counts as complete without a copy of queuebox")
	}
}
