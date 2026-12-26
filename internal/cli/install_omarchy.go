package cli

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/geodro/lerd/internal/feedback"
)

const glancePluginRepo = "https://github.com/lerd-env/lerd-omarchy-glance"

// omarchyTrayOff is a seam: the real one reaches the desktop's tray.
var omarchyTrayOff = func() error { _, err := ApplyTray(false); return err }

// setupOmarchy swaps the tray for the Glance bar plugin, as Omarchy's bar already
// has a place for lerd's state. Off Omarchy it does nothing.
func setupOmarchy() {
	if _, err := exec.LookPath("omarchy-plugin-add"); err != nil {
		return
	}
	step("Adding Lerd Glance to the Omarchy bar")
	if err := omarchyTrayOff(); err != nil {
		feedback.Warn("turning the tray off: %v", err)
	}
	home, _ := os.UserHomeDir()
	// omarchy-plugin-add refuses one already there, and a disabled one stays so.
	if _, err := os.Stat(filepath.Join(home, ".config/omarchy/plugins", glancePluginID)); err == nil {
		ok()
		return
	}
	if err := runOmarchy("omarchy-plugin-add", glancePluginRepo, "--enable", "--yes"); err != nil {
		feedback.Warn("could not add it: %v, add it later with: omarchy-plugin-add %s --enable --yes", err, glancePluginRepo)
		return
	}
	ok()
}
