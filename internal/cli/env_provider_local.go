package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// The provided env files live under config.ProvidedEnvDir: Linux's tmpfs
// runtime dir, or lerd's run dir for the macOS native runtime's instances.
// Without one they are in the Podman Machine, which only macOS has.

func storeProvidedEnv(key string, data []byte) error {
	if config.ProvidedEnvDir() == "" {
		return storeProvidedEnvInVM(key, data)
	}
	return writeProvidedEnv(config.ProvidedEnvFile(key), data)
}

// dropInstanceEnv removes the site's instance files other than keep.
func dropInstanceEnv(siteName string, keep []string) {
	dir := config.ProvidedEnvDir()
	if dir == "" {
		dropInstanceEnvInVM(siteName, keep)
		return
	}
	if !validProvidedEnvSite(siteName) {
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
	if config.ProvidedEnvDir() == "" {
		dropProvidedEnvInVM(siteName)
		return
	}
	_ = os.Remove(config.ProvidedEnvFile(siteName))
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
