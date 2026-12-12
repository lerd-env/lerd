//go:build !darwin

package cli

import (
	"errors"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

func providedEnvSupported() error {
	if config.ProvidedEnvDir() == "" {
		return errors.New("env_provider needs a tmpfs runtime dir (XDG_RUNTIME_DIR)")
	}
	return nil
}

// providedEnvStoreReady reports whether lerd can write an instance's values.
func providedEnvStoreReady() error {
	if config.ProvidedEnvDir() == "" {
		return errors.New("instances need a tmpfs runtime dir (XDG_RUNTIME_DIR) for their values")
	}
	return nil
}

// ensureProvidedEnvDir is a no-op here: the FPM unit's ExecStartPre creates
// the dir, since systemd starts FPM on boot without lerd.
func ensureProvidedEnvDir() {}

// beginProvidedEnvPass is a no-op here: dropping a local file costs no ssh.
func beginProvidedEnvPass() func() { return func() {} }

// RestoreProvidedEnv runs every active site's env_provider. systemd starts FPM
// and the workers on boot without lerd start, so the watcher calls this on its
// own start to refill the files a reboot emptied from tmpfs.
func RestoreProvidedEnv() {
	reg, err := config.LoadSites()
	if err != nil {
		feedback.Warn("env_provider restore: %v", err)
		return
	}
	for _, s := range reg.Sites {
		if s.Paused || s.Ignored {
			continue
		}
		if err := refreshProvidedEnv(s, false); err != nil {
			feedback.Warn("%s: %v", s.Name, err)
		}
	}
}

// There is no Podman Machine here, so without a runtime dir there is nothing to
// write to, and refreshProvidedEnv refuses before it gets this far.

func storeProvidedEnvInVM(string, []byte) error { return providedEnvStoreReady() }

func dropInstanceEnvInVM(string, []string) {}

func dropProvidedEnvInVM(string) {}
