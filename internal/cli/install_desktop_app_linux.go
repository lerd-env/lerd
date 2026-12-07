package cli

import (
	"os"
	"os/exec"

	"github.com/geodro/lerd/internal/wsl"
)

const desktopAppDownloadHint = "flatpak install --user https://lerd.sh/lerd.flatpakref"

// desktopAppAvailable needs flatpak, and not WSL, where the Flatpak cannot run.
func desktopAppAvailable() bool {
	_, err := exec.LookPath("flatpak")
	return err == nil && !wsl.IsWSL()
}

// installDesktopApp installs the user Flatpak. Its stdin is closed so flatpak
// never waits on a prompt mid-install.
func installDesktopApp() error {
	cmd := exec.Command("flatpak", "install", "--user", "-y", "https://lerd.sh/lerd.flatpakref")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
