package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/podman"
)

const userCacheDir = "Library/Caches" // in the home directory

var machinePackages = packageManager{
	missing: func(bool) []neededPackage {
		if filepath.IsAbs(podman.PodmanBin()) {
			return nil
		}
		return []neededPackage{{name: "podman", why: "runs the containers", required: true}}
	},
	canInstall: func() bool { return brewBin() != "" },
	byHand: func(names []string) string {
		if brewBin() == "" {
			return "get Homebrew from https://brew.sh and run brew install " + strings.Join(names, " ")
		}
		return "run brew install " + strings.Join(names, " ")
	},
	install: func(names []string) error {
		return RunParallel([]BuildJob{{Label: "Installing " + strings.Join(names, ", "), Run: func(w io.Writer) error {
			cmd := exec.Command(brewBin(), append([]string{"install"}, names...)...)
			cmd.Stdout, cmd.Stderr = w, w
			return cmd.Run()
		}}})
	},
}

// brewBin finds Homebrew also in a shell that has not loaded its PATH yet.
func brewBin() string {
	if p, err := exec.LookPath("brew"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
