//go:build !nogui

package tray

import (
	"bytes"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/platform"
)

// The icon tests assume a platform without template icons, so the default icon
// is the colour one; the tests that want the macOS behaviour set it themselves.
func init() { platform.Current.TemplateTrayIcon = false }

func withTemplateTrayIcon(t *testing.T, on bool) {
	t.Helper()
	prev := platform.Current.TemplateTrayIcon
	platform.Current.TemplateTrayIcon = on
	t.Cleanup(func() { platform.Current.TemplateTrayIcon = prev })
}

func TestPickColorIcon(t *testing.T) {
	tests := []struct {
		name         string
		running      bool
		light        bool
		highContrast bool
		wantKind     iconKind
		wantIcon     []byte
	}{
		{"stopped dark panel", false, false, false, iconKindStoppedDark, iconOffWhitePNG},
		{"stopped light panel", false, true, false, iconKindStoppedLight, iconOffDarkPNG},
		{"running dark panel", true, false, false, iconKindRunningDark, iconWhitePNG},
		{"running light panel", true, true, false, iconKindRunningLight, iconDarkPNG},
		{"high-contrast running dark panel", true, false, true, iconKindRunningHiC, iconGreenPNG},
		{"high-contrast running light panel", true, true, true, iconKindRunningHiC, iconGreenPNG},
		{"high-contrast stopped is red on any panel", false, true, true, iconKindStoppedHiC, iconOffRedPNG},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kind, icon := pickColorIcon(tc.running, tc.light, tc.highContrast)
			if kind != tc.wantKind {
				t.Errorf("kind = %d, want %d", kind, tc.wantKind)
			}
			if !bytes.Equal(icon, tc.wantIcon) {
				t.Errorf("icon mismatch for %s", tc.name)
			}
		})
	}
}

// Every state must have its own artwork, otherwise a state change shows nothing.
func TestTrayIconsAreDistinct(t *testing.T) {
	icons := map[string][]byte{
		"white": iconWhitePNG, "dark": iconDarkPNG, "green": iconGreenPNG,
		"off-white": iconOffWhitePNG, "off-dark": iconOffDarkPNG, "off-red": iconOffRedPNG,
		"mono": iconMonoPNG, "mono-off": iconMonoOffPNG,
	}
	seen := map[string]string{}
	for name, icon := range icons {
		if len(icon) == 0 {
			t.Fatalf("%s icon is empty", name)
		}
		if other, dup := seen[string(icon)]; dup {
			t.Errorf("%s and %s icons are identical", name, other)
		}
		seen[string(icon)] = name
	}
}

// Where the menu bar recolours template icons the default is one, since the
// colour icon has no light/dark signal to follow; elsewhere it is the colour
// icon that follows the panel.
func TestPickIconDefaultFollowsThePlatform(t *testing.T) {
	withTemplateTrayIcon(t, true)
	for _, light := range []bool{false, true} {
		kind, icon, template := pickIcon(true, light, false, false)
		if kind != iconKindMonoRunning || !bytes.Equal(icon, iconMonoPNG) || !template {
			t.Errorf("running default with template icons (light=%v) = %d, template=%v", light, kind, template)
		}
		kind, icon, template = pickIcon(false, light, false, false)
		if kind != iconKindMonoStopped || !bytes.Equal(icon, iconMonoOffPNG) || !template {
			t.Errorf("stopped default with template icons (light=%v) = %d, template=%v", light, kind, template)
		}
	}
	withTemplateTrayIcon(t, false)
	if _, icon, template := pickIcon(true, true, false, false); template || !bytes.Equal(icon, iconDarkPNG) {
		t.Error("default without template icons should follow the panel with a colour icon")
	}
}

// --mono is the plain white icon on every platform, never a template, and it
// still follows the running state since the slash is its only status cue.
func TestPickIconMonoIsWhiteEverywhere(t *testing.T) {
	for _, native := range []bool{true, false} {
		withTemplateTrayIcon(t, native)
		kind, icon, template := pickIcon(true, true, false, true)
		if kind != iconKindMonoRunning || !bytes.Equal(icon, iconMonoPNG) || template {
			t.Errorf("running mono (native=%v) = %d, template=%v", native, kind, template)
		}
		kind, icon, template = pickIcon(false, true, false, true)
		if kind != iconKindMonoStopped || !bytes.Equal(icon, iconMonoOffPNG) || template {
			t.Errorf("stopped mono (native=%v) = %d, template=%v", native, kind, template)
		}
	}
}

// High contrast is a saved choice, so it beats both the platform default and
// --mono, and it is never a template icon.
func TestPickIconHighContrastWins(t *testing.T) {
	for _, native := range []bool{true, false} {
		for _, mono := range []bool{true, false} {
			withTemplateTrayIcon(t, native)
			kind, icon, template := pickIcon(true, false, true, mono)
			if kind != iconKindRunningHiC || !bytes.Equal(icon, iconGreenPNG) || template {
				t.Errorf("high contrast (native=%v, mono=%v) = %d, template=%v", native, mono, kind, template)
			}
		}
	}
}

// Going from the template icon back to a colour one has to say so, or macOS
// keeps recolouring the colour icon.
func TestIconStateSwapsBetweenTemplateAndColour(t *testing.T) {
	withTemplateTrayIcon(t, true)
	var templates []bool
	s := newIconState(false)
	s.apply = func(_ []byte, template bool) { templates = append(templates, template) }

	s.setRunning(true)
	s.setHighContrast(true)
	s.setHighContrast(false)

	want := []bool{true, false, true}
	if len(templates) != len(want) {
		t.Fatalf("applied %v, want %v", templates, want)
	}
	for i := range want {
		if templates[i] != want[i] {
			t.Fatalf("applied %v, want %v", templates, want)
		}
	}
}

// A stopped stack must follow the panel too, now that the stopped icon is a
// tinted slash rather than a red L that read everywhere.
func TestIconStateStoppedFollowsPanel(t *testing.T) {
	var applied [][]byte
	s := newIconState(false)
	s.apply = func(icon []byte, _ bool) { applied = append(applied, icon) }

	s.setLight(true)
	if s.last != iconKindStoppedLight || !bytes.Equal(applied[len(applied)-1], iconOffDarkPNG) {
		t.Error("stopped on a light panel should show the dark slashed icon")
	}
}

// setHighContrast must swap the running icon to green regardless of the panel's
// light/dark preference, and clearing it must fall back to the theme-adaptive
// icon, proving the opt-in takes effect live.
func TestIconStateHighContrastSwitch(t *testing.T) {
	var applied [][]byte
	s := newIconState(false)
	s.apply = func(icon []byte, _ bool) { applied = append(applied, icon) }

	s.setRunning(true)
	s.setLight(true)
	s.setHighContrast(true)
	if s.last != iconKindRunningHiC || !bytes.Equal(applied[len(applied)-1], iconGreenPNG) {
		t.Fatal("high-contrast on should show the green icon even on a light panel")
	}
	s.setHighContrast(false)
	if s.last != iconKindRunningLight || !bytes.Equal(applied[len(applied)-1], iconDarkPNG) {
		t.Error("high-contrast off should restore the theme-adaptive icon")
	}
}

// setLight must flip the running icon between the white and dark variants
// without a running-state change, proving live theme switches take effect.
func TestIconStateLightSwitch(t *testing.T) {
	var applied [][]byte
	s := newIconState(false)
	s.apply = func(icon []byte, _ bool) { applied = append(applied, icon) }

	s.setRunning(true)
	if !bytes.Equal(applied[len(applied)-1], iconWhitePNG) {
		t.Fatal("running on default dark panel should show the white icon")
	}
	s.setLight(true)
	if s.last != iconKindRunningLight || !bytes.Equal(applied[len(applied)-1], iconDarkPNG) {
		t.Error("light panel should swap the running icon to dark")
	}
	s.setLight(false)
	if s.last != iconKindRunningDark || !bytes.Equal(applied[len(applied)-1], iconWhitePNG) {
		t.Error("back to dark panel should restore the white icon")
	}
}

// Redundant updates must not re-issue SetIcon, so the systray isn't thrashed on
// every 5s poll tick.
func TestIconStateSkipsRedundant(t *testing.T) {
	var calls int
	s := newIconState(false)
	s.apply = func([]byte, bool) { calls++ }

	s.setRunning(true)
	s.setRunning(true)
	s.setLight(false)
	if calls != 1 {
		t.Errorf("apply called %d times, want 1", calls)
	}
}

// While a start or stop runs the icon blinks between the stopped and running
// icons, whatever lerd's state is, and settles on the real state afterwards.
func TestIconStatePulseAlternatesThenSettles(t *testing.T) {
	var applied [][]byte
	s := newIconState(false)
	s.apply = func(icon []byte, _ bool) { applied = append(applied, icon) }

	s.setPulsing(true)
	s.pulseStep()
	if !bytes.Equal(applied[len(applied)-1], iconWhitePNG) {
		t.Fatal("first pulse step should light the running icon")
	}
	s.pulseStep()
	if !bytes.Equal(applied[len(applied)-1], iconOffWhitePNG) {
		t.Fatal("second pulse step should go back to the stopped icon")
	}
	s.pulseStep()
	s.setRunning(false)
	s.setPulsing(false)
	if s.last != iconKindStoppedDark || !bytes.Equal(applied[len(applied)-1], iconOffWhitePNG) {
		t.Error("ending the pulse should settle on the real stopped state")
	}
}

// With lerd-ui down the snapshot is empty, but the high-contrast choice is saved
// locally and must still hold, or the stopped icon can vanish on a mixed theme.
func TestHighContrastSurvivesUnreachableUI(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetHighContrastTrayIcon(true)
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	var applied [][]byte
	s := newIconState(false)
	s.apply = func(icon []byte, _ bool) { applied = append(applied, icon) }

	applyIcon(s, &Snapshot{})

	if len(applied) == 0 || !bytes.Equal(applied[len(applied)-1], iconOffRedPNG) {
		t.Error("a stopped lerd with high contrast saved should show the red slashed icon")
	}
}
