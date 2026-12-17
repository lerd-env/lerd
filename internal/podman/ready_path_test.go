package podman

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// An engine can accept connections for seconds before it serves. One that names
// its health endpoint is ready when that answers, not when its unit is up.
func TestWaitReady_waitsForTheDeclaredPath(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var serving atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || !serving.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	if err := config.SaveCustomService(&config.CustomService{
		Name: "engine", Image: "example/engine", Ports: []string{u.Port() + ":8108"}, ReadyPath: "/health",
	}); err != nil {
		t.Fatal(err)
	}

	if err := WaitReady("engine", 300*time.Millisecond); err == nil {
		t.Fatal("ready while its health endpoint answers 503")
	}
	serving.Store(true)
	if err := WaitReady("engine", 2*time.Second); err != nil {
		t.Fatalf("not ready once its health endpoint answers: %v", err)
	}
}
