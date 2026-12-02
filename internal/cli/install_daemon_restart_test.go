package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/services"
)

// daemonMgr answers whether the long-running lerd units are up.
type daemonMgr struct {
	services.ServiceManager
	active bool
}

func (m *daemonMgr) IsActive(string) bool { return m.active }

func useDaemonMgr(t *testing.T, active bool) {
	t.Helper()
	prev := services.Mgr
	services.Mgr = &daemonMgr{active: active}
	t.Cleanup(func() { services.Mgr = prev })
}

// Install owns the restart onto the binary it just laid down, including the
// autostart-off case `lerd update` used to cover with a second pass of its own.
func TestShouldRestartDaemon(t *testing.T) {
	cases := []struct {
		name        string
		autostartOn bool
		active      bool
		want        bool
	}{
		{"autostart on", true, false, true},
		{"autostart off, unit stopped", false, false, false},
		{"autostart off, unit running by hand", false, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			useDaemonMgr(t, c.active)
			if got := shouldRestartDaemon("lerd-ui", c.autostartOn); got != c.want {
				t.Errorf("shouldRestartDaemon = %v, want %v", got, c.want)
			}
		})
	}
}

// supervisorMgr records what EnsureSupervisor asks of the service manager.
type supervisorMgr struct {
	services.ServiceManager
	changed, active bool
	calls           []string
}

func (m *supervisorMgr) WriteServiceUnitIfChanged(string, string) (bool, error) {
	return m.changed, nil
}
func (m *supervisorMgr) DaemonReload() error    { return nil }
func (m *supervisorMgr) IsActive(string) bool   { return m.active }
func (m *supervisorMgr) Restart(n string) error { m.calls = append(m.calls, "restart"); return nil }
func (m *supervisorMgr) Start(n string) error   { m.calls = append(m.calls, "start"); return nil }
func (m *supervisorMgr) Enable(n string) error  { m.calls = append(m.calls, "enable"); return nil }

// make install restarts the supervisor from launchd's cached plist, so a
// changed one (a longer exit grace for the watcher's teardown) only takes
// effect if the watcher's boot reloads it.
func TestEnsureSupervisorReloadsAChangedPlist(t *testing.T) {
	isolateConfigForSupervisor(t)
	for _, c := range []struct {
		changed, active bool
		want            string
	}{
		{true, true, "restart"},
		{false, true, ""},
		{false, false, "enable"},
	} {
		m := &supervisorMgr{changed: c.changed, active: c.active}
		prev := services.Mgr
		services.Mgr = m
		if err := EnsureSupervisor(); err != nil {
			t.Fatal(err)
		}
		services.Mgr = prev
		got := ""
		if len(m.calls) > 0 {
			got = m.calls[0]
		}
		if got != c.want {
			t.Errorf("changed=%v active=%v: calls %v, want %q", c.changed, c.active, m.calls, c.want)
		}
	}
}

func isolateConfigForSupervisor(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}
