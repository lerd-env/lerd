package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

// lerdPathMarker heads the block that puts lerd itself on PATH. install.sh used
// to write it, and uninstall still looks for it.
const lerdPathMarker = "# Added by Lerd installer"

// lerdDirOffPath is the folder of a lerd in the user's home the shell does not
// run by name, "" when it does or a package manager placed it.
func lerdDirOffPath(home string) string { return binaryDirOffPath(config.LerdBinary(), home) }

func binaryDirOffPath(bin, home string) string {
	dir := filepath.Dir(bin)
	if home == "" || !strings.HasPrefix(dir, home+string(filepath.Separator)) {
		return ""
	}
	found, err := exec.LookPath("lerd")
	if err != nil {
		return dir
	}
	// Another lerd answers. Only the installed one goes in front of it, not a
	// build run from its own folder.
	if sameFile(found, bin) || dir != filepath.Join(home, ".local", "bin") {
		return ""
	}
	return dir
}

func sameFile(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// installCommand is what to type to run the install again from this shell.
func installCommand() string {
	home, _ := os.UserHomeDir()
	if dir := lerdDirOffPath(home); dir != "" {
		return "~" + strings.TrimPrefix(filepath.Join(dir, "lerd"), home) + " install"
	}
	return "lerd install"
}

// addLerdToPath makes a new shell find lerd. It runs before anything that can
// fail, so a stopped install can be started again by name.
func addLerdToPath() {
	home, _ := os.UserHomeDir()
	dir := lerdDirOffPath(home)
	if dir == "" {
		return
	}
	if err := writeLerdPath(home, dir, os.Getenv("SHELL")); err != nil {
		feedback.Warn("could not put %s on your PATH: %v", dir, err)
	}
}

func writeLerdPath(home, dir, shell string) error {
	rc, line := bashRCPath(home), fmt.Sprintf("export PATH=\"%s:$PATH\"", dir)
	switch {
	case isShell(shell, "fish"):
		rc, line = fishPathFile(home), "fish_add_path --move "+dir
	case isShell(shell, "zsh"):
		rc = filepath.Join(home, ".zshrc")
	}
	data, err := os.ReadFile(rc)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if strings.Contains(string(data), lerdPathMarker) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(rc, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "\n%s\n%s\n", lerdPathMarker, line)
	return err
}

func fishPathFile(home string) string {
	return filepath.Join(home, ".config", "fish", "conf.d", "lerd.fish")
}
