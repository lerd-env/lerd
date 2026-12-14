package cli

import (
	"strings"
	"testing"
)

// Under the native runtime there is no image to look for and no container to
// start, so a status built from those reported every version as broken while
// the host pools were serving.
func TestNativePHPStatusReportsThePools(t *testing.T) {
	out := captureStdout(t, func() {
		printNativePHPStatus([]string{"8.2", "8.4"}, func(v string) bool { return v == "8.4" }, map[string]bool{"8.2": true, "8.4": true})
	})

	if !strings.Contains(out, "PHP 8.4") {
		t.Errorf("out = %q, want a line for the running pool", out)
	}
	if !strings.Contains(out, "pool not running") {
		t.Errorf("out = %q, want the stopped pool named as a pool", out)
	}
	for _, unwanted := range []string{"image missing", "php:rebuild", "container"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("out = %q, want nothing naming container work", out)
		}
	}
}

func TestNativePHPStatusWithNothingInstalled(t *testing.T) {
	out := captureStdout(t, func() {
		printNativePHPStatus(nil, func(string) bool { return true }, nil)
	})
	if !strings.Contains(out, "none installed") {
		t.Errorf("out = %q, want the empty case reported", out)
	}
}

// A stopped pool is started by bringing lerd up, not by rebuilding an image.
func TestNativePHPStatusHintsAtStart(t *testing.T) {
	out := captureStdout(t, func() {
		printNativePHPStatus([]string{"8.2"}, func(string) bool { return false }, map[string]bool{"8.2": true})
	})
	if !strings.Contains(out, "lerd start") {
		t.Errorf("out = %q, want the hint to name lerd start", out)
	}
}

// lerd start stops a pool no site needs, so its hint could never clear a red
// row for one; such a pool reads as idle, as an unused FPM container does.
func TestNativePHPStatusShowsAnUnneededPoolAsIdle(t *testing.T) {
	out := captureStdout(t, func() {
		printNativePHPStatus([]string{"8.4", "8.5"}, func(v string) bool { return v == "8.5" }, map[string]bool{"8.5": true})
	})
	if !strings.Contains(out, "PHP 8.4") || !strings.Contains(out, "idle") {
		t.Errorf("out = %q, want 8.4 shown as idle", out)
	}
	for _, unwanted := range []string{"pool not running", "lerd start"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("out = %q, want no %q for a pool nothing needs", out, unwanted)
		}
	}
}
