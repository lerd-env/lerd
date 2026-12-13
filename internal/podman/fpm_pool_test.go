package podman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestFPMQuadletMountsTheOnDemandPoolWhenOn(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.FPMOnDemand = true }); err != nil {
		t.Fatalf("UpdateGlobal: %v", err)
	}

	content, err := renderFPMQuadletContent("8.4")
	if err != nil {
		t.Fatalf("renderFPMQuadletContent: %v", err)
	}
	want := "Volume=" + config.FPMPoolFile() + ":" + fpmPoolTarget + ":ro\n"
	if !strings.Contains(content, want) {
		t.Fatalf("FPM quadlet does not mount the ondemand pool (%s):\n%s", want, content)
	}
	// The mount source has to be a file before podman starts the container, or
	// it puts a directory there and php-fpm refuses the include.
	got, err := os.ReadFile(config.FPMPoolFile())
	if err != nil {
		t.Fatalf("pool file not written: %v", err)
	}
	if !strings.Contains(string(got), "pm = ondemand") {
		t.Errorf("pool file does not switch the pool to ondemand:\n%s", got)
	}
}

// Off is what every existing install has, so its quadlet must come out exactly
// as before: a stray blank line would restart every FPM container on upgrade.
func TestFPMQuadletIsUnchangedWhenOff(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	content, err := renderFPMQuadletContent("8.4")
	if err != nil {
		t.Fatalf("renderFPMQuadletContent: %v", err)
	}
	if strings.Contains(content, fpmPoolTarget) || strings.Contains(content, "FPMPoolMountLine") {
		t.Errorf("quadlet mounts the pool while the setting is off:\n%s", content)
	}
	if strings.Contains(content, "{{.ComposerMountLine}}") {
		t.Fatalf("template placeholders left unrendered:\n%s", content)
	}
	if _, err := os.Stat(config.FPMPoolFile()); err == nil {
		t.Errorf("pool file written while the setting is off")
	}
}

func TestOnDemandPoolFollowsTheIdleTimeout(t *testing.T) {
	for _, tc := range []struct{ idle, want string }{
		{"5m", "300s"},
		{"", "1800s"}, // idle-suspend's own default
		{"1s", "10s"}, // floored: shorter forks a child for nearly every request
	} {
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", tmp)
		t.Setenv("XDG_DATA_HOME", tmp)
		if err := config.UpdateGlobal(func(c *config.GlobalConfig) {
			c.PHP.FPMOnDemand = true
			c.IdleSuspend.Timeout = tc.idle
		}); err != nil {
			t.Fatalf("UpdateGlobal: %v", err)
		}
		if _, err := renderFPMQuadletContent("8.4"); err != nil {
			t.Fatalf("renderFPMQuadletContent: %v", err)
		}
		got, err := os.ReadFile(config.FPMPoolFile())
		if err != nil {
			t.Fatalf("pool file not written: %v", err)
		}
		if !strings.Contains(string(got), "pm.process_idle_timeout = "+tc.want+"\n") {
			t.Errorf("idle %q: want pm.process_idle_timeout = %s, got:\n%s", tc.idle, tc.want, got)
		}
	}
}

// A changed idle timeout reaches running pools by a USR2 reload of each FPM
// master, which leaves the container and the workers running in it alone.
func TestReloadFPMPoolsSignalsEveryRunningFPMWhenOn(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) {
		c.PHP.FPMOnDemand = true
		c.IdleSuspend.Timeout = "2m"
	}); err != nil {
		t.Fatalf("UpdateGlobal: %v", err)
	}
	var signalled []string
	stubFPMReload(t, []string{"lerd-php84-fpm", "lerd-nginx", "lerd-cfpm-shop", "lerd-mysql"}, &signalled)

	if err := ReloadFPMPools(); err != nil {
		t.Fatalf("ReloadFPMPools: %v", err)
	}
	if strings.Join(signalled, ",") != "lerd-php84-fpm,lerd-cfpm-shop" {
		t.Errorf("signalled %v, want the two FPM containers", signalled)
	}
	got, _ := os.ReadFile(config.FPMPoolFile())
	if !strings.Contains(string(got), "pm.process_idle_timeout = 120s") {
		t.Errorf("pool file not rewritten before the reload:\n%s", got)
	}
}

func TestReloadFPMPoolsDoesNothingWhileOff(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	var signalled []string
	stubFPMReload(t, []string{"lerd-php84-fpm"}, &signalled)

	if err := ReloadFPMPools(); err != nil {
		t.Fatalf("ReloadFPMPools: %v", err)
	}
	if len(signalled) != 0 {
		t.Errorf("signalled %v while ondemand is off", signalled)
	}
}

func stubFPMReload(t *testing.T, running []string, signalled *[]string) {
	t.Helper()
	oldList, oldSignal := runningContainerNames, signalFPMReload
	runningContainerNames = func() ([]string, error) { return running, nil }
	signalFPMReload = func(name string) error { *signalled = append(*signalled, name); return nil }
	t.Cleanup(func() { runningContainerNames, signalFPMReload = oldList, oldSignal })
}

// A pool file that cannot be written must fail the render, not quietly drop the
// mount and leave FPM on pm = dynamic while the setting says ondemand.
func TestFPMQuadletFailsWhenThePoolFileCannotBeWritten(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.FPMOnDemand = true }); err != nil {
		t.Fatalf("UpdateGlobal: %v", err)
	}
	blocker := filepath.Dir(config.FPMPoolFile())
	if err := os.MkdirAll(filepath.Dir(blocker), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("not a directory"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := renderFPMQuadletContent("8.4"); err == nil {
		t.Fatal("render succeeded although the pool file could not be written")
	}
}
