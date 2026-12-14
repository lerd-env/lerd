//go:build linux

package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// lerd start starts an instance's worker by its unit file, so a worker that
// runs per instance adds no unit of the site's own, nor one for an instance
// whose unit does not exist, here us. A worker that runs once keeps its own.
func TestRegisteredFrameworkWorkerUnits_listsInstanceUnits(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	if err := config.SaveFramework(&config.Framework{Name: "testfw", Workers: map[string]config.FrameworkWorker{
		"horizon": {Command: "php artisan horizon"},
		"reverb":  {Command: "php artisan reverb:start"},
		"vite":    {Command: "npm run dev", Host: true},
	}}); err != nil {
		t.Fatal(err)
	}
	dir, solo := filepath.Join(tmp, "acme"), filepath.Join(tmp, "solo")
	for path, body := range map[string]string{
		filepath.Join(dir, ".lerd.yaml"):                                       "workers: [horizon, vite]\ninstances:\n  eu: {}\n  us: {}\n  ap:\n    workers: [reverb]\n",
		filepath.Join(solo, ".lerd.yaml"):                                      "workers: [horizon]\n",
		filepath.Join(config.SystemdUserDir(), "lerd-horizon-acme-eu.service"): "[Unit]\n",
		filepath.Join(config.SystemdUserDir(), "lerd-reverb-acme-ap.service"):  "[Unit]\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []config.Site{{Name: "acme", Path: dir, Domains: []string{"acme.test"}, Framework: "testfw"}, {Name: "solo", Path: solo, Domains: []string{"solo.test"}, Framework: "testfw"}} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	got := RegisteredFrameworkWorkerUnits()
	if slices.Contains(got, "lerd-horizon-acme") || slices.Contains(got, "lerd-reverb-acme") {
		t.Errorf("units = %v, want no unit of acme's own for a worker run per instance", got)
	}
	if !slices.Contains(got, "lerd-vite-acme") || !slices.Contains(got, "lerd-horizon-solo") {
		t.Errorf("units = %v, want lerd-vite-acme, run once, and lerd-horizon-solo, of a site without instances", got)
	}
	if !slices.Contains(got, "lerd-horizon-acme-eu") || slices.Contains(got, "lerd-horizon-acme-us") {
		t.Errorf("units = %v, want lerd-horizon-acme-eu and no unit for us", got)
	}
	if !slices.Contains(got, "lerd-reverb-acme-ap") {
		t.Errorf("units = %v, want lerd-reverb-acme-ap, which only ap's workers: list names", got)
	}
}
