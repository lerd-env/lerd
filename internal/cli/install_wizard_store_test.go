package cli

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/presetfixtures"
)

// stallingStore points lerd at a service store that never answers and shortens
// the wizard's wait for it. Registered last, its cleanup runs first: it lets the
// store answer and waits for the wizard's fetch before anything is restored.
func stallingStore(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Setenv("LERD_SERVICES_BASE_URL", srv.URL)
	wait := defaultStoreWait
	defaultStoreWait = 200 * time.Millisecond
	t.Cleanup(func() { defaultStoreWait = wait })
	t.Cleanup(func() { close(release); wizardStoreWork.Wait() })
}

// A store that stalls past the wait must not cost the database question when
// an earlier install already cached the default services.
func TestWizardPresetsFallsBackToTheCacheWhenTheStoreStalls(t *testing.T) {
	stallingStore(t)
	var names []string
	for _, p := range wizardPresets() {
		names = append(names, p.Name)
	}
	for _, want := range config.DefaultPresetNames() {
		if !slices.Contains(names, want) {
			t.Errorf("wizardPresets() = %v, missing the cached default %q", names, want)
		}
	}
}

func TestWizardPresetsGivesNothingWhenTheStoreStallsAndNothingIsCached(t *testing.T) {
	config.SetExtraPresetsForTest(nil)
	t.Cleanup(func() { config.SetExtraPresetsForTest(presetfixtures.FS()) })
	stallingStore(t)
	if got := wizardPresets(); len(got) != 0 {
		t.Errorf("wizardPresets() = %v, want nothing on a machine that never reached the store", got)
	}
}
