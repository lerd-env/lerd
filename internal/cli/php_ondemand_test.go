package cli

import (
	"errors"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

type ondemandFake struct {
	restarted, wrote, restored []string
	failRestart                bool
}

func stubOnDemand(t *testing.T, running map[string]bool) *ondemandFake {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	f := &ondemandFake{}
	old := []any{ondemandVersions, ondemandRunning, ondemandWriteQuadlet, ondemandWriteCustom, ondemandRestart, ondemandWorkers, ondemandRestoreWorkers}
	ondemandVersions = func() []string { return []string{"8.4", "8.5"} }
	ondemandRunning = func(name string) bool { return running[name] }
	ondemandWriteQuadlet = func(v string) error { f.wrote = append(f.wrote, v); return nil }
	ondemandWriteCustom = func(site, _ string) error { f.wrote = append(f.wrote, site); return nil }
	ondemandRestart = func(name string) error {
		if f.failRestart {
			return errors.New("unit failed")
		}
		f.restarted = append(f.restarted, name)
		return nil
	}
	ondemandWorkers = func() []string { return []string{"lerd-queue-shop"} }
	ondemandRestoreWorkers = func(units []string) { f.restored = append(f.restored, units...) }
	t.Cleanup(func() {
		ondemandVersions = old[0].(func() []string)
		ondemandRunning = old[1].(func(string) bool)
		ondemandWriteQuadlet = old[2].(func(string) error)
		ondemandWriteCustom = old[3].(func(string, string) error)
		ondemandRestart = old[4].(func(string) error)
		ondemandWorkers = old[5].(func() []string)
		ondemandRestoreWorkers = old[6].(func([]string))
	})
	return f
}

// The switch restarts only the FPM containers that are up, custom images
// included, leaves FrankenPHP sites alone since they mount no FPM pool, and
// brings back the workers the restart stopped through BindsTo.
func TestSetFPMOnDemandRestartsRunningFPMOnlyAndRestoresWorkers(t *testing.T) {
	f := stubOnDemand(t, map[string]bool{"lerd-php84-fpm": true, "lerd-cfpm-shop": true, "lerd-fp-blog": true})
	for _, s := range []config.Site{
		{Name: "shop", Path: t.TempDir(), Domains: []string{"shop.test"}, PHPVersion: "8.4", Runtime: "fpm-custom"},
		{Name: "blog", Path: t.TempDir(), Domains: []string{"blog.test"}, PHPVersion: "8.4", Runtime: "frankenphp"},
	} {
		if err := config.AddSite(s); err != nil {
			t.Fatalf("AddSite: %v", err)
		}
	}

	if err := SetFPMOnDemand(true); err != nil {
		t.Fatalf("SetFPMOnDemand: %v", err)
	}
	if !slices.Equal(f.restarted, []string{"lerd-php84-fpm", "lerd-cfpm-shop"}) {
		t.Errorf("restarted %v, want the running shared and custom FPM only", f.restarted)
	}
	if !slices.Equal(f.wrote, []string{"8.4", "8.5", "shop"}) {
		t.Errorf("rewrote %v, want every version's quadlet and the custom site's", f.wrote)
	}
	if !slices.Equal(f.restored, []string{"lerd-queue-shop"}) {
		t.Errorf("restored workers %v, want the snapshot taken before the restart", f.restored)
	}
}

// A switch that failed half way is finished by running it again, rather than
// being answered as already done because the flag was saved first.
func TestSetFPMOnDemandFinishesAFailedSwitchOnRetry(t *testing.T) {
	f := stubOnDemand(t, map[string]bool{"lerd-php84-fpm": true})
	f.failRestart = true
	if err := SetFPMOnDemand(true); err == nil {
		t.Fatal("failed restart reported no error")
	}
	if !slices.Equal(f.restored, []string{"lerd-queue-shop"}) {
		t.Errorf("workers not restored after the failure: %v", f.restored)
	}

	f.failRestart = false
	if err := SetFPMOnDemand(true); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !slices.Equal(f.restarted, []string{"lerd-php84-fpm"}) {
		t.Errorf("retry restarted %v, want lerd-php84-fpm", f.restarted)
	}
}
