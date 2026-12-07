package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/winshim"
)

// windowsSideMarker is left in the kept config by an uninstall that keeps data,
// saying lerd.exe was set up, so the reinstall on top brings it back.
const windowsSideMarker = "windows-side"

// Seams so the decision is tested without Windows interop.
var (
	windowsSideConfigured = func() bool {
		local, err := windowsEnvPath("LOCALAPPDATA")
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(local, "lerd", "bin", winshim.ConfigName))
		return err == nil
	}
	setupWindowsSide     = func() error { return installWindowsSide(io.Discard) }
	refreshWindowsSideFn = refreshWindowsSide
)

func windowsSideMarkerPath() string { return filepath.Join(config.ConfigDir(), windowsSideMarker) }

// rememberWindowsSide records that the Windows side was set up, before an
// uninstall that keeps data removes it.
func rememberWindowsSide() error {
	if err := os.MkdirAll(config.ConfigDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(windowsSideMarkerPath(), nil, 0o644)
}

// restoreOrRefreshWindowsSide sets the Windows side up again when an uninstall
// that kept data took it, and otherwise refreshes the one in place.
func restoreOrRefreshWindowsSide() error {
	_, err := os.Stat(windowsSideMarkerPath())
	marked := err == nil
	if !marked || windowsSideConfigured() {
		if marked {
			os.Remove(windowsSideMarkerPath()) //nolint:errcheck // a stale marker only costs a refresh
		}
		return refreshWindowsSideFn()
	}
	if err := setupWindowsSide(); err != nil {
		return err
	}
	if err := os.Remove(windowsSideMarkerPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
