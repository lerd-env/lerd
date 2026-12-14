package nativephp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUnitLabel(t *testing.T) {
	if got := UnitLabel("8.4"); got != "lerd-native-php84" {
		t.Errorf("UnitLabel(8.4) = %q, want lerd-native-php84", got)
	}
	if UnitLabel("8.4") == UnitLabel("8.5") {
		t.Error("each version needs its own unit")
	}
	// Must not collide with the containerised FPM unit names.
	if strings.Contains(UnitLabel("8.4"), "-fpm") {
		t.Errorf("label %q is too close to the container unit name", UnitLabel("8.4"))
	}
}

// The pool runs under lerd-supervisor with its ini scan dir in its env, so
// the argv carries it through env(1) rather than needing the runner to.
func TestFPMArgvCarriesTheScanDir(t *testing.T) {
	got := fpmArgv("/bin/php-fpm", "/conf/php-fpm.conf", "/a:/b")
	want := []string{"/usr/bin/env", "PHP_INI_SCAN_DIR=/a:/b", "/bin/php-fpm", "-y", "/conf/php-fpm.conf"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fpmArgv = %v, want %v", got, want)
	}
}

type fakeSupervisor struct {
	changed, running bool
	calls            []string
}

func useFakeSupervisor(t *testing.T, f *fakeSupervisor) {
	t.Helper()
	prevW, prevS, prevR, prevX := WriteUnitFn, StartUnitFn, RestartUnitFn, StopUnitFn
	WriteUnitFn = func(name string, _ []string) (bool, error) {
		f.calls = append(f.calls, "write "+name)
		return f.changed, nil
	}
	StartUnitFn = func(name string) error { f.calls = append(f.calls, "start "+name); return nil }
	RestartUnitFn = func(name string) error { f.calls = append(f.calls, "restart "+name); return nil }
	StopUnitFn = func(name string) error { f.calls = append(f.calls, "stop "+name); return nil }
	t.Cleanup(func() { WriteUnitFn, StartUnitFn, RestartUnitFn, StopUnitFn = prevW, prevS, prevR, prevX })
}

// Ensure runs on every start: a pool already serving what is on disk is left
// alone, a moved unit or config replaces it, and a pool that is down starts.
func TestSuperviseStartsOnlyWhenNeeded(t *testing.T) {
	for _, c := range []struct {
		name                           string
		unitChanged, confChanged, runs bool
		wantStart                      bool
	}{
		{"up to date", false, false, true, false},
		{"unit moved", true, false, true, true},
		{"config moved", false, true, true, true},
		{"down", false, false, false, true},
	} {
		f := &fakeSupervisor{changed: c.unitChanged}
		useFakeSupervisor(t, f)
		started, err := supervise("lerd-native-php84", []string{"/bin/x"}, c.confChanged, func() bool { return c.runs })
		if err != nil {
			t.Fatal(err)
		}
		if started != c.wantStart {
			t.Errorf("%s: started = %v, want %v (calls %v)", c.name, started, c.wantStart, f.calls)
		}
	}
}

func TestSuperviseWithoutASupervisorFailsLoudly(t *testing.T) {
	prev := WriteUnitFn
	WriteUnitFn = nil
	t.Cleanup(func() { WriteUnitFn = prev })
	if _, err := supervise("lerd-native-php84", []string{"/bin/x"}, false, func() bool { return false }); err == nil {
		t.Fatal("with nothing to run the pool under, supervise must say so")
	}
}

// An upgrade can change only the override ini, such as adding the instances'
// values dir. A running pool read the old one when it started, so ensure has
// to restart it, as it does for a changed php-fpm.conf.
func TestEnsureRestartsAPoolWhoseOverridesChanged(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("CAROOT", filepath.Join(tmp, "missing"))
	if err := os.MkdirAll(filepath.Dir(FPMBinaryPath("8.4")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(FPMBinaryPath("8.4"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	f := &fakeSupervisor{}
	useFakeSupervisor(t, f)
	prev := runningFn
	runningFn = func(string) bool { return true }
	t.Cleanup(func() { runningFn = prev })

	if _, err := ensure("8.4"); err != nil {
		t.Fatal(err)
	}
	if started, err := ensure("8.4"); err != nil || started {
		t.Fatalf("nothing changed, so the pool should be left alone: started %v, %v", started, err)
	}
	ini := filepath.Join(OverrideDir("8.4"), "zz-native.ini")
	if err := os.WriteFile(ini, []byte("; an older lerd's overrides\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if started, err := ensure("8.4"); err != nil || !started {
		t.Errorf("the overrides changed, so the pool must restart: started %v, %v (calls %v)", started, err, f.calls)
	}
}
