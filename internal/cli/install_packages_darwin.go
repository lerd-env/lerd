package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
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
	remove: func(name string) error {
		brew := brewBin()
		if brew == "" {
			return errors.New("Homebrew is not there to remove it")
		}
		// Its launchd services would outlive the binary that stops them.
		if name == "container" {
			_ = exec.Command("container", "system", "stop").Run()
		}
		if out, err := exec.Command(brew, "uninstall", name).CombinedOutput(); err != nil {
			return fmt.Errorf("%w: %s", err, strings.Join(strings.Fields(string(out)), " "))
		}
		return nil
	},
}

var brewHasFn = func(formula string) bool {
	brew := brewBin()
	return brew != "" && exec.Command(brew, "list", "--formula", formula).Run() == nil
}

// offeredPackages names Homebrew's podman and container apart when there is no
// record of them: an older lerd put them there, or the user did.
func offeredPackages() (ours, found []string) {
	ours = installedOf(rememberedPackages(), brewHasFn)
	for _, f := range []string{"podman", "container"} {
		if !slices.Contains(ours, f) && brewHasFn(f) {
			found = append(found, f)
		}
	}
	return ours, found
}

// runtimeContainers names none for podman: the VM is checked when it is removed,
// and podman stays while any VM is left.
func runtimeContainers(pkg string) ([]string, error) {
	if pkg != "container" {
		return nil, nil
	}
	return services.AppleContainerNames()
}

// podmanVM reports whether there is a Podman Machine, and whether lerd created it.
func podmanVM() (there, lerds bool) {
	name := selectedMachineName()
	return name != "", lerdsMachine(name)
}

// podmanVMsLeft counts every machine, not just lerd's, and an unreadable list
// as one left.
func podmanVMsLeft() bool {
	out, err := machineQuery("machine", "list", "--format", "{{.Name}}")
	return err != nil || strings.TrimSpace(string(out)) != ""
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
