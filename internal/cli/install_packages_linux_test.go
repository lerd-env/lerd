package cli

import (
	"slices"
	"strings"
	"testing"
)

func bareLinux(family string) linuxHost {
	return linuxHost{family: family, have: func(string) bool { return false }, resolver: true}
}

func pkgNames(pkgs []neededPackage) string {
	var out []string
	for _, p := range pkgs {
		out = append(out, p.name)
	}
	return strings.Join(out, " ")
}

func TestLinuxPackagesPerDistro(t *testing.T) {
	for family, want := range map[string]string{
		"arch":   "podman nss",
		"debian": "podman libnss3-tools",
		"fedora": "podman nss-tools",
		"suse":   "podman mozilla-nss-tools",
	} {
		if got := pkgNames(bareLinux(family).missing(true)); got != want {
			t.Errorf("%s: %q, want %q", family, got, want)
		}
	}
}

func TestLinuxPackagesFollowTheMachine(t *testing.T) {
	h := bareLinux("debian")
	if got := pkgNames(h.missing(false)); got != "podman" {
		t.Errorf("plain .localhost needs only Podman, got %q", got)
	}
	h.have = func(string) bool { return true }
	if got := h.missing(true); len(got) != 0 {
		t.Errorf("a ready machine: %v", got)
	}
	h.needsDnsmasq = true
	if got := pkgNames(h.missing(true)); got != "dnsmasq-base" {
		t.Errorf("Debian's dnsmasq package starts a resolver of its own, got %q", got)
	}
	h.family = "arch"
	if got := pkgNames(h.missing(true)); got != "dnsmasq" {
		t.Errorf("got %q", got)
	}
	h.needsDnsmasq, h.resolver = false, false
	if got := pkgNames(h.missing(true)); got != "networkmanager" {
		t.Errorf("no resolver: %q", got)
	}
	h.ownResolver = true // WSL and NixOS set theirs up another way
	if got := pkgNames(h.missing(true)); got != "" {
		t.Errorf("a machine with its own way: %q", got)
	}
}

// Layering a package needs a reboot, so an atomic image is only told about the
// one it cannot do without.
func TestAtomicImagesAreNotOfferedPackages(t *testing.T) {
	h := bareLinux("fedora")
	h.atomic = true
	got := h.missing(true)
	if pkgNames(got) != "podman" || !got[0].required {
		t.Errorf("%v", got)
	}
	if cmds := h.commands([]string{"podman"}); cmds != nil {
		t.Errorf("runs %v on an atomic image", cmds)
	}
	if hint := h.byHand([]string{"podman"}); !strings.Contains(hint, "rpm-ostree install podman") || !strings.Contains(hint, "reboot") {
		t.Errorf("%q", hint)
	}
}

func TestLinuxPackageCommands(t *testing.T) {
	for family, want := range map[string]string{
		"arch":   "sudo pacman -S --needed --noconfirm a b",
		"fedora": "sudo dnf install -y a b",
		"suse":   "sudo zypper --non-interactive install a b",
	} {
		cmds := bareLinux(family).commands([]string{"a", "b"})
		if len(cmds) != 1 || strings.Join(cmds[0], " ") != want {
			t.Errorf("%s: %v", family, cmds)
		}
	}
	deb := bareLinux("debian").commands([]string{"a"})
	if len(deb) != 2 || !slices.Contains(deb[0], "update") || !slices.Contains(deb[1], "DEBIAN_FRONTEND=noninteractive") {
		t.Errorf("debian: %v", deb)
	}
	unknown := bareLinux("")
	if unknown.commands([]string{"a"}) != nil || !strings.Contains(unknown.byHand([]string{"podman"}), "podman") {
		t.Error("an unknown distro has to be told what to install")
	}
}

// Each of these refuses when another package needs the one going, where apt and
// dnf would take that one along.
func TestLinuxPackageRemovalNeverCascades(t *testing.T) {
	for family, want := range map[string]string{"arch": "sudo pacman -R --noconfirm podman", "debian": "sudo dpkg --remove podman",
		"fedora": "sudo rpm -e podman", "suse": "sudo rpm -e podman", "": ""} {
		if got := strings.Join(linuxHost{family: family}.removeCommand("podman"), " "); got != want {
			t.Errorf("%s: %q, want %q", family, got, want)
		}
	}
	if (linuxHost{family: "fedora", atomic: true}).removeCommand("podman") != nil {
		t.Error("an atomic image takes no rpm -e")
	}
}

// One the user already removed must not be listed, nor reported as still there.
func TestAPackageThatIsGoneIsNotOffered(t *testing.T) {
	toolHome(t)
	was := packageInstalledFn
	t.Cleanup(func() { packageInstalledFn = was })
	packageInstalledFn = func(name string) bool { return name == "extra" }
	rememberPackages([]neededPackage{enginePkg, extraPkg})
	if got, _ := offeredPackages(); !slices.Equal(got, []string{"extra"}) {
		t.Errorf("offered %v, want only the one still installed", got)
	}
}

func TestInstalledIsAskedOfEachPackageManager(t *testing.T) {
	for family, want := range map[string]string{"arch": "pacman -Q nss", "debian": "dpkg-query -W -f ${db:Status-Status} nss", "fedora": "rpm -q nss", "suse": "rpm -q nss", "": ""} {
		if got := strings.Join(linuxHost{family: family}.queryCommand("nss"), " "); got != want {
			t.Errorf("%s: %q, want %q", family, got, want)
		}
	}
}
