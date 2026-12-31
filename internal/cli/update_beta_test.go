package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Anything but on or off is refused rather than read as off, so a typo cannot
// quietly drop an install back to stable releases.
func TestUpdateBetaRefusesAnUnknownValue(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	run := func(arg string) error {
		cmd := NewUpdateBetaCmd("v1.35.0")
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{arg})
		return cmd.Execute()
	}
	betaOn := func() bool {
		cfg, err := config.LoadGlobal()
		if err != nil {
			t.Fatalf("LoadGlobal: %v", err)
		}
		return cfg.IsBetaChannel()
	}

	if err := run("on"); err != nil {
		t.Fatalf("on: %v", err)
	}
	for _, arg := range []string{"status", "ON", "of", ""} {
		if err := run(arg); err == nil {
			t.Errorf("%q was accepted", arg)
		}
		if !betaOn() {
			t.Fatalf("%q turned beta updates off", arg)
		}
	}
	if err := run("off"); err != nil {
		t.Fatalf("off: %v", err)
	}
	if betaOn() {
		t.Error("off left beta updates on")
	}
}

// The update notice reads a day-long cache of the latest release on the line
// the install follows, so switching lines has to drop it or the notice keeps
// answering for the old line until tomorrow.
func TestSetBetaChannelForgetsTheCachedLatest(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	if err := os.MkdirAll(filepath.Dir(config.UpdateCheckFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.UpdateCheckFile(), []byte(`{"latest_version":"v1.35.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := setBetaChannel(true); err != nil {
		t.Fatalf("setBetaChannel: %v", err)
	}
	if _, err := os.Stat(config.UpdateCheckFile()); !os.IsNotExist(err) {
		t.Errorf("the cached latest release survived the switch, stat err = %v", err)
	}
}

// The bare command is where a user finds out the setting can be changed, so
// each status names the command that flips it.
func TestReportBetaChannelSaysHowToChangeIt(t *testing.T) {
	const turnOn, turnOff = "turn on with: lerd update:beta on", "turn off with: lerd update:beta off"
	for _, tc := range []struct {
		name, version string
		on            bool
		want, not     string
	}{
		{"on", "v1.35.0", true, turnOff, turnOn},
		{"off", "v1.35.0", false, turnOn, turnOff},
		{"off on a beta build", "v1.36.0-beta.1", false, turnOn, turnOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
			if err := setBetaChannel(tc.on); err != nil {
				t.Fatalf("setBetaChannel: %v", err)
			}
			got := captureStdout(t, func() {
				if err := reportBetaChannel(tc.version); err != nil {
					t.Errorf("reportBetaChannel: %v", err)
				}
			})
			if !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
				t.Errorf("want %q and not %q, got:\n%s", tc.want, tc.not, got)
			}
		})
	}
}
