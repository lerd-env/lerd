//go:build !darwin

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

func providedEnvSupported() error {
	if config.ProvidedEnvDir() == "" {
		return errors.New("env_provider needs a tmpfs runtime dir (XDG_RUNTIME_DIR)")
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

func storeProvidedEnv(key string, data []byte) error {
	return writeProvidedEnv(config.ProvidedEnvFile(key), data)
}

// dropInstanceEnv removes the site's instance files other than keep.
func dropInstanceEnv(siteName string, keep []string) {
	dir := config.ProvidedEnvDir()
	if dir == "" || !validProvidedEnvSite(siteName) {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(dir, config.ProvidedEnvKey(siteName, "*", "")+".env"))
	for _, m := range matches {
		if !slices.Contains(keep, strings.TrimSuffix(filepath.Base(m), ".env")) {
			_ = os.Remove(m)
		}
	}
}

func dropProvidedEnv(siteName string) {
	if f := config.ProvidedEnvFile(siteName); f != "" {
		_ = os.Remove(f)
	}
}

// writeProvidedEnv replaces the file atomically with owner-only permissions, so
// PHP never reads a half-written file and no other user can read it.
func writeProvidedEnv(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".provided-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
