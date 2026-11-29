package cli

import "testing"

// A move removes the nginx that was serving, so with autostart off install
// still owes a running one its start on the new home, and only a running one.
func TestPlaceNginxForInstall_owesARunningNginxItsRestart(t *testing.T) {
	for _, c := range []struct {
		name           string
		running, moved bool
		want           bool
	}{
		{"running and moved", true, true, true},
		{"stopped and moved", false, true, false},
		{"running and staying", true, false, false},
	} {
		prevRunning, prevPlace, prevOwed := installNginxRunningFn, installPlaceNginxFn, nginxRestartOwed
		nginxRestartOwed = false
		installNginxRunningFn = func() bool { return c.running }
		installPlaceNginxFn = func() (bool, error) { return c.moved, nil }
		if _, err := placeNginxForInstall(); err != nil {
			t.Fatal(err)
		}
		if nginxRestartOwed != c.want {
			t.Errorf("%s: restart owed = %v, want %v", c.name, nginxRestartOwed, c.want)
		}
		installNginxRunningFn, installPlaceNginxFn, nginxRestartOwed = prevRunning, prevPlace, prevOwed
	}
}
