package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strings"

	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/wsl"
	"github.com/geodro/lerd/pkg/distro"
)

const userCacheDir = ".cache" // in the home directory

var machinePackages = packageManager{
	missing:      func(wantDNS bool) []neededPackage { return thisLinux().missing(wantDNS) },
	canInstall:   func() bool { return thisLinux().commands([]string{"x"}) != nil },
	byHand:       func(names []string) string { return thisLinux().byHand(names) },
	install:      installLinuxPackages,
	remove:       removeLinuxPackage,
	rootToRemove: true,
}

var packageInstalledFn = linuxPackageInstalled

// offeredPackages skips what the user has removed since.
func offeredPackages() (ours, found []string) {
	return installedOf(rememberedPackages(), packageInstalledFn), nil
}

// runtimeContainers is what podman's removal waits on: any container not lerd's.
// Podman is shared on Linux, so another user set up for it keeps it too.
func runtimeContainers(string) ([]string, error) {
	if me, err := user.Current(); err != nil || othersRunPodman("/etc/subuid", me.Username, me.Uid) {
		return nil, errors.New("another user may run podman here")
	}
	out, err := podman.Cmd("ps", "-a", "--format", "{{.Names}}").Output()
	return strings.Fields(string(out)), err
}

// Podman runs without a VM on Linux.
func podmanVM() (there, lerds bool) { return false, false }
func podmanVMsLeft() bool           { return false }
func removeLerdsMachine() error     { return nil }

// linuxHost is what the package list depends on.
type linuxHost struct {
	family       string // arch, debian, fedora, suse, or "" when unknown
	atomic       bool   // packages are layered, and need a reboot
	have         func(cmd string) bool
	ownResolver  bool // .test is set up without the packages below
	resolver     bool // NetworkManager or systemd-resolved runs
	needsDnsmasq bool
}

func thisLinux() linuxHost {
	h := linuxHost{atomic: ostreeBootedFn(), ownResolver: wsl.IsWSL() || dns.HostOwnsResolver(),
		resolver: dns.HasResolver(), needsDnsmasq: dns.NeedsDnsmasq(),
		have: func(cmd string) bool { _, err := exec.LookPath(cmd); return err == nil }}
	if d, err := distro.Detect(); err == nil {
		h.family = distroFamily(d)
	}
	return h
}

func distroFamily(d *distro.Distro) string {
	switch {
	case d.IsArch():
		return "arch"
	case d.IsDebian():
		return "debian"
	case d.IsFedora():
		return "fedora"
	case strings.Contains(d.ID+" "+d.IDLike, "suse"), d.ID == "sles":
		return "suse"
	}
	return ""
}

// pkg is a package's name on this distro, or fallback where it is the same.
func (h linuxHost) pkg(fallback string, byFamily map[string]string) string {
	if name := byFamily[h.family]; name != "" {
		return name
	}
	return fallback
}

func (h linuxHost) missing(wantDNS bool) (out []neededPackage) {
	if !h.have("podman") {
		out = append(out, neededPackage{name: "podman", why: "runs the containers", required: true})
	}
	// Everything else is about .test and HTTPS. certutil on an atomic image is
	// explained by the install itself.
	if !wantDNS || h.atomic {
		return out
	}
	if !h.have("certutil") {
		out = append(out, neededPackage{name: h.pkg("nss-tools", map[string]string{"arch": "nss", "debian": "libnss3-tools", "suse": "mozilla-nss-tools"}),
			why: "lets Chrome and Firefox trust your sites' HTTPS"})
	}
	if h.ownResolver {
		return out
	}
	switch {
	case !h.resolver:
		out = append(out, neededPackage{name: h.pkg("NetworkManager", map[string]string{"arch": "networkmanager", "debian": "network-manager"}),
			why: "sends .test domains to Lerd", stays: true})
	case h.needsDnsmasq:
		out = append(out, neededPackage{name: h.pkg("dnsmasq", map[string]string{"debian": "dnsmasq-base"}),
			why: "sends .test domains to Lerd", stays: true}) // libvirt and hotspots use it without depending on it
	}
	return out
}

// commands installs the packages, nil where lerd cannot do it.
func (h linuxHost) commands(names []string) [][]string {
	if h.atomic {
		return nil
	}
	switch h.family {
	case "arch":
		return [][]string{append([]string{"sudo", "pacman", "-S", "--needed", "--noconfirm"}, names...)}
	case "debian":
		// A fresh Ubuntu is often still running its own updates, hence the wait.
		apt := []string{"sudo", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "-o", "DPkg::Lock::Timeout=120"}
		return [][]string{append(apt[:len(apt):len(apt)], "update", "-q"), append(append(apt[:len(apt):len(apt)], "install", "-y"), names...)}
	case "fedora":
		return [][]string{append([]string{"sudo", "dnf", "install", "-y"}, names...)}
	case "suse":
		return [][]string{append([]string{"sudo", "zypper", "--non-interactive", "install"}, names...)}
	}
	return nil
}

// removeCommand refuses by itself when another package needs this one, where
// apt-get and dnf would remove that one too.
func (h linuxHost) removeCommand(name string) []string {
	if h.atomic {
		return nil
	}
	switch h.family {
	case "arch":
		return []string{"sudo", "pacman", "-R", "--noconfirm", name}
	case "debian":
		return []string{"sudo", "dpkg", "--remove", name}
	case "fedora", "suse":
		return []string{"sudo", "rpm", "-e", name}
	}
	return nil
}

func removeLinuxPackage(name string) error {
	args := thisLinux().removeCommand(name)
	if args == nil {
		return errors.New("remove it with your package manager")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = os.Stdin
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.Join(strings.Fields(string(out)), " "))
	}
	return nil
}

func (h linuxHost) byHand(names []string) string {
	list := strings.Join(names, " ")
	if h.atomic {
		return "run rpm-ostree install " + list + " and reboot"
	}
	verb := map[string]string{"arch": "pacman -S", "debian": "apt install", "fedora": "dnf install", "suse": "zypper install"}[h.family]
	if verb == "" {
		return "install " + list + " with your package manager"
	}
	return "run sudo " + verb + " " + list
}

func installLinuxPackages(names []string) error {
	h := thisLinux()
	cmds := h.commands(names)
	if !sudoReadyFn() {
		// Asked in the open: the package manager's own output is held back below.
		feedback.Sudo("Installing " + strings.Join(names, ", "))
		cmd := exec.Command("sudo", "-v")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	err := RunParallel([]BuildJob{{Label: "Installing " + strings.Join(names, ", "), Run: func(w io.Writer) error {
		for i, args := range cmds {
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Stdout, cmd.Stderr = w, w
			// A broken third-party source fails apt's update, not the install after it.
			if err := cmd.Run(); err != nil && i == len(cmds)-1 {
				return err
			}
		}
		return nil
	}}})
	if err != nil {
		return err
	}
	if !h.have("podman") {
		return errors.New("podman is still not on PATH")
	}
	// Sets up the storage of a Podman that was only just installed.
	_ = podman.RunSilent("system", "migrate")
	return nil
}

// queryCommand asks for a package's state, nil where lerd cannot tell.
func (h linuxHost) queryCommand(name string) []string {
	switch h.family {
	case "arch":
		return []string{"pacman", "-Q", name}
	case "debian":
		// A removed package keeps its record while its config files stay.
		return []string{"dpkg-query", "-W", "-f", "${db:Status-Status}", name}
	case "fedora", "suse":
		return []string{"rpm", "-q", name}
	}
	return nil
}

func linuxPackageInstalled(name string) bool {
	h := thisLinux()
	args := h.queryCommand(name)
	if args == nil {
		return true
	}
	out, err := exec.Command(args[0], args[1:]...).Output()
	return err == nil && (h.family != "debian" || string(out) == "installed")
}
