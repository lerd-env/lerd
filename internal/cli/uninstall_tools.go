package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/tools"
)

// ownMise is the mise lerd put in ~/.local/bin, or "" when there is none or it
// is the user's.
func ownMise() string {
	home, err := os.UserHomeDir()
	if err != nil || !tools.LerdOwned("mise") {
		return ""
	}
	bin := filepath.Join(home, ".local", "bin", "mise")
	if _, err := os.Stat(bin); err != nil {
		return ""
	}
	return bin
}

// miseInUse reports signs that the user runs lerd's mise for more than lerd.
func miseInUse() bool {
	if os.Getenv("MISE_DATA_DIR") != "" {
		return true
	}
	home, _ := os.UserHomeDir()
	if slices.Contains(filepath.SplitList(os.Getenv("PATH")), filepath.Join(home, miseShims)) {
		return true
	}
	for _, rc := range []string{".bashrc", ".bash_profile", ".profile", ".zshrc", ".zprofile", ".config/fish/config.fish"} {
		if b, err := os.ReadFile(filepath.Join(home, rc)); err == nil && strings.Contains(string(b), "mise activate") {
			return true
		}
	}
	return false
}

// miseTools names what mise holds, as "node 22.12.0". Its aliases are links.
func miseTools() (out []string) {
	home, _ := os.UserHomeDir()
	installs := filepath.Join(miseDirs(home)[0], "installs")
	held, _ := os.ReadDir(installs)
	for _, tool := range held {
		versions, _ := os.ReadDir(filepath.Join(installs, tool.Name()))
		for _, v := range versions {
			if v.IsDir() && !strings.HasPrefix(v.Name(), ".") {
				out = append(out, tool.Name()+" "+v.Name())
			}
		}
	}
	return out
}

func miseDirs(home string) []string {
	dir := func(env, fallback string) string {
		if v := os.Getenv(env); v != "" {
			return filepath.Join(v, "mise")
		}
		return filepath.Join(home, fallback, "mise")
	}
	return []string{dir("XDG_DATA_HOME", ".local/share"), dir("XDG_STATE_HOME", ".local/state"), dir("XDG_CACHE_HOME", userCacheDir)}
}

// removeOwnMise deletes by hand, as mise implode also takes a directory every
// user of the machine shares. mise's config stays, the user may have written it.
func removeOwnMise() error {
	bin := ownMise()
	if bin == "" {
		return nil
	}
	home, _ := os.UserHomeDir()
	var errs []error
	for _, p := range append(miseDirs(home), bin) {
		errs = append(errs, os.RemoveAll(p))
	}
	return errors.Join(append(errs, tools.ForgetStamp("mise"))...)
}

// packagesFile lists the system packages lerd installed, one per line.
func packagesFile() string { return filepath.Join(config.DataDir(), "installed-packages") }

func rememberedPackages() []string {
	b, _ := os.ReadFile(packagesFile())
	return strings.Fields(string(b))
}

func installedOf(names []string, installed func(string) bool) []string {
	return slices.DeleteFunc(names, func(n string) bool { return !installed(n) })
}

func saveRememberedPackages(names []string) error {
	if len(names) == 0 {
		if err := os.Remove(packagesFile()); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(packagesFile(), []byte(strings.Join(names, "\n")+"\n"), 0o644)
}

// rememberPackages notes what lerd installed, so an uninstall can offer to take
// it back. Not worth failing an install over.
func rememberPackages(pkgs []neededPackage) {
	names := rememberedPackages()
	for _, p := range pkgs {
		if !p.stays && !slices.Contains(names, p.name) {
			names = append(names, p.name)
		}
	}
	_ = saveRememberedPackages(names)
}

// holdPackageRecord returns what puts the record of these packages back once the
// data is gone, so an uninstall stopped before removing them can be run again.
func holdPackageRecord(removing []string) (restore func()) {
	names := slices.DeleteFunc(rememberedPackages(), func(n string) bool { return !slices.Contains(removing, n) })
	return func() { _ = saveRememberedPackages(names) }
}

// machineFile names the Podman Machine lerd created, on a Mac.
func machineFile() string { return filepath.Join(config.DataDir(), "created-podman-machine") }

func lerdsMachine(name string) bool {
	b, _ := os.ReadFile(machineFile())
	return name != "" && strings.TrimSpace(string(b)) == name
}

// rememberMachine notes the machine lerd created, "" once it is gone. Without the
// note an uninstall takes it for the user's, so a failure here is harmless.
func rememberMachine(name string) {
	if name == "" {
		_ = os.Remove(machineFile())
		return
	}
	if err := os.MkdirAll(config.DataDir(), 0o755); err == nil {
		_ = os.WriteFile(machineFile(), []byte(name+"\n"), 0o644)
	}
}

// listKeptServices records the built-in services for the next install. A record
// still there is from an uninstall that stopped halfway, with some units gone.
func listKeptServices(installed []string) {
	_ = config.SetKeptServices(append(config.KeptServices(), installed...))
}

func forgetPackages(gone []string) {
	_ = saveRememberedPackages(slices.DeleteFunc(rememberedPackages(), func(n string) bool { return slices.Contains(gone, n) }))
}

// removablePackages leaves out podman and Apple's container while they have
// containers that are not lerd's, or cannot say.
func removablePackages(installed []string, containers func(pkg string) ([]string, error)) (out []string) {
	for _, name := range installed {
		if name == "podman" || name == "container" {
			names, err := containers(name)
			if err != nil || slices.ContainsFunc(names, func(n string) bool { return !strings.HasPrefix(n, "lerd-") }) {
				continue
			}
		}
		out = append(out, name)
	}
	return out
}

// othersRunPodman is whether /etc/subuid sets up a user other than this one for
// rootless podman: their containers are out of this user's sight.
func othersRunPodman(subuid, self, uid string) bool {
	data, _ := os.ReadFile(subuid)
	for _, line := range strings.Split(string(data), "\n") {
		name, _, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && name != self && name != uid && !strings.HasPrefix(name, "#") {
			return true
		}
	}
	return false
}

// withoutPodmanWhileVMs keeps podman while one of its VMs is left, as nothing
// could remove that VM's disk once podman is gone.
func withoutPodmanWhileVMs(names []string, vmLeft bool) ([]string, []string) {
	if !vmLeft || !slices.Contains(names, "podman") {
		return names, nil
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "podman" }), []string{"podman stays, a Podman VM is still there"}
}

// removePackages takes them one by one, as one that something else needs must
// not keep the others, and returns what to say about those that stayed.
func removePackages(names []string) (left []string) {
	for _, name := range names {
		if machinePackages.rootToRemove {
			feedback.Sudo("Removing " + name)
		} else {
			feedback.Line("removing " + name)
		}
		if err := machinePackages.remove(name); err != nil {
			feedback.Warn("removing %s: %v", name, err)
			left = append(left, name+" is still installed, something else may need it")
			continue
		}
		forgetPackages([]string{name})
		if images := filepath.Join(filepath.Dir(config.DataDir()), "containers"); name == "podman" && fileExists(images) {
			feedback.Note("the container images Podman downloaded are still in " + images)
		}
	}
	return left
}
