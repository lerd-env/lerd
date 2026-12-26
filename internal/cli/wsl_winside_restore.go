package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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

// restoreOrRefreshWindowsSide sets the Windows side up again after an uninstall
// that kept data, else refreshes it. The marker stays until a setup completes,
// since a declined admin prompt still writes the config.
func restoreOrRefreshWindowsSide() error {
	if windowsSideOwner() != "" {
		return nil // another distro's, wsl:setup here takes it over
	}
	if _, err := os.Stat(windowsSideMarkerPath()); err != nil {
		return refreshWindowsSideFn()
	}
	if err := setupWindowsSide(); err != nil {
		return windowsSideSetupErr(err)
	}
	if err := os.Remove(windowsSideMarkerPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// windowsSideSetupErr names what to do next. A declined administrator prompt
// comes back as PowerShell's raw error, which says nothing useful to a user.
func windowsSideSetupErr(err error) error {
	if strings.Contains(err.Error(), "canceled by the user") {
		return errors.New("the administrator prompt was declined, so Windows does not resolve .test yet; run lerd wsl:setup to finish")
	}
	return fmt.Errorf("%w; run lerd wsl:setup to finish", err)
}
