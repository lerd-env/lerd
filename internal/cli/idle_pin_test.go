package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A pin from the CLI or the TUI changes which services a site keeps awake, so
// the open dashboard is told at once instead of waiting out its cached lists.
func TestIdlePin_TellsTheDashboard(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	if err := config.AddSite(config.Site{Name: "myapp", Path: "/srv/myapp", Domains: []string{"myapp.test"}}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	notified := 0
	orig := notifyDashboard
	notifyDashboard = func() { notified++ }
	t.Cleanup(func() { notifyDashboard = orig })

	for i, step := range []struct {
		verb   string
		pinned bool
	}{{"pin", true}, {"unpin", false}} {
		cmd := newIdlePinCmd(step.verb, step.pinned)
		cmd.SetArgs([]string{"myapp"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", step.verb, err)
		}
		site, err := config.FindSite("myapp")
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if site.Pinned != step.pinned {
			t.Errorf("after %s, pinned = %v", step.verb, site.Pinned)
		}
		if notified != i+1 {
			t.Errorf("after %s, the dashboard was told %d times, want %d", step.verb, notified, i+1)
		}
	}
}

func TestIdlePin_LeavesTheDashboardAloneForAnUnknownSite(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	notified := 0
	orig := notifyDashboard
	notifyDashboard = func() { notified++ }
	t.Cleanup(func() { notifyDashboard = orig })

	cmd := newIdlePinCmd("pin", true)
	cmd.SetArgs([]string{"nope"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil {
		t.Fatal("pinning an unknown site succeeded")
	}
	if notified != 0 {
		t.Errorf("the dashboard was told %d times about a pin that failed", notified)
	}
}
