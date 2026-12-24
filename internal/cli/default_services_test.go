package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/presetfixtures"
)

// A package upgrade that ran offline leaves lerd without the default services,
// and the next command a person runs has to bring them back.
func TestEnsureDefaultServices(t *testing.T) {
	for name, tc := range map[string]struct {
		command       string
		setUp, cached bool
		want          int
	}{
		"missing":          {"status", true, false, 1},
		"already cached":   {"status", true, true, 0},
		"not installed":    {"status", false, false, 0},
		"a shimmed tool":   {"php", true, false, 0},
		"shell completion": {"__complete", true, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			config.SetExtraPresetsForTest(nil)
			t.Cleanup(func() { config.SetExtraPresetsForTest(presetfixtures.FS()) })
			if tc.setUp {
				if err := os.MkdirAll(filepath.Dir(config.GlobalConfigFile()), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(config.GlobalConfigFile(), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.cached {
				if err := config.MarkDefaultPresetsCached(); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			prev := refreshDefaultPresetsFn
			refreshDefaultPresetsFn = func() error { calls++; return errors.New("offline") }
			t.Cleanup(func() { refreshDefaultPresetsFn = prev })

			root := &cobra.Command{Use: "lerd"}
			cmd := &cobra.Command{Use: tc.command}
			root.AddCommand(cmd)
			EnsureDefaultServices(cmd)
			if calls != tc.want {
				t.Errorf("asked the store %d times, want %d", calls, tc.want)
			}
		})
	}
}

// A service publishing more than one port has each of them checked before start.
func TestCollectPortChecks_CoversASecondPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var ports []string
	for _, c := range CollectPortChecks([]string{"lerd-mailpit"}) {
		ports = append(ports, c.Port)
	}
	if !slices.Equal(ports, []string{"1025", "8025"}) {
		t.Errorf("checked %v, want 1025 and 8025", ports)
	}
}

// A store that hangs must not hold up a command like stop or status.
func TestEnsureDefaultServices_DoesNotWaitOnAStuckStore(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	config.SetExtraPresetsForTest(nil)
	t.Cleanup(func() { config.SetExtraPresetsForTest(presetfixtures.FS()) })
	if err := os.MkdirAll(filepath.Dir(config.GlobalConfigFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.GlobalConfigFile(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stuck := make(chan struct{})
	prevFn, prevWait := refreshDefaultPresetsFn, defaultServicesWait
	refreshDefaultPresetsFn = func() error { <-stuck; return nil }
	defaultServicesWait = 10 * time.Millisecond
	t.Cleanup(func() { close(stuck); refreshDefaultPresetsFn, defaultServicesWait = prevFn, prevWait })

	done := make(chan struct{})
	go func() { EnsureDefaultServices(&cobra.Command{Use: "status"}); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting on the store")
	}
}
