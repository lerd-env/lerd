package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/tools"
)

// toolHome is a home of its own, with what mise leaves in one.
func toolHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_DATA_HOME": home + "/.local/share", "XDG_CONFIG_HOME": home + "/.config",
		"XDG_CACHE_HOME": home + "/.cache", "XDG_STATE_HOME": home + "/.local/state", "MISE_DATA_DIR": ""} {
		t.Setenv(k, v)
	}
	for _, f := range []string{".local/bin/mise", ".local/bin/other", ".local/share/mise/installs/node/22/bin/node", ".cache/mise/x", ".local/state/mise/x", ".config/mise/config.toml"} {
		p := filepath.Join(home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestOnlyLerdsOwnMiseIsOffered(t *testing.T) {
	home := toolHome(t)
	if ownMise() != "" {
		t.Fatal("offered to remove a mise the user installed")
	}
	if err := tools.WriteStamp("mise", "1"); err != nil {
		t.Fatal(err)
	}
	if ownMise() != filepath.Join(home, ".local/bin/mise") {
		t.Fatalf("lerd's own mise is %q", ownMise())
	}
	t.Setenv("PATH", "/usr/bin")
	if miseInUse() {
		t.Error("in use with nothing using it")
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("eval \"$(mise activate zsh)\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !miseInUse() {
		t.Error("a shell that loads mise does not count as using it")
	}
}

// fish keeps PATH in its own variables, so no shell file mentions mise there.
func TestMisesToolsOnPATHCountAsUsingIt(t *testing.T) {
	home := toolHome(t)
	shims := filepath.Join(home, miseShims)
	t.Setenv("PATH", "/usr/bin"+string(os.PathListSeparator)+shims)
	if !miseInUse() {
		t.Error("mise's tools are on PATH and it does not count as using it")
	}
	t.Setenv("PATH", "/usr/bin"+string(os.PathListSeparator)+shims+"-old")
	if miseInUse() {
		t.Error("another folder counts as mise's")
	}
}

func TestRemovingMiseTakesItsToolsAndNothingElse(t *testing.T) {
	home := toolHome(t)
	_ = tools.WriteStamp("mise", "1")
	if err := removeOwnMise(); err != nil {
		t.Fatal(err)
	}
	for f, stays := range map[string]bool{".local/bin/mise": false, ".local/share/mise": false, ".cache/mise": false, ".local/state/mise": false,
		".local/bin/other": true, ".config/mise/config.toml": true} {
		if _, err := os.Stat(filepath.Join(home, f)); (err == nil) != stays {
			t.Errorf("%s: there = %v, want %v", f, err == nil, stays)
		}
	}
	if tools.LerdOwned("mise") {
		t.Error("the next mise found there would count as lerd's")
	}
	// A second try after a stopped uninstall finds nothing of lerd's to remove.
	if err := os.WriteFile(filepath.Join(home, ".local/bin/mise"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := removeOwnMise(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local/bin/mise")); err != nil {
		t.Error("removed a mise that is not lerd's")
	}
}

// Only what lerd installed is ever offered, and never what a machine comes to
// depend on.
func TestInstalledPackagesAreRemembered(t *testing.T) {
	toolHome(t)
	network := neededPackage{name: "network", why: "finds sites", stays: true}
	fakePackages(t, true, enginePkg, extraPkg, network)
	if err := (installChoices{Answers: installui.Answers{askPackages: "install"}}).ensurePackages(true, true, noAsk(t)); err != nil {
		t.Fatal(err)
	}
	if got := rememberedPackages(); !slices.Equal(got, []string{"engine", "extra"}) {
		t.Fatalf("remembered %v", got)
	}
	rememberPackages([]neededPackage{enginePkg})
	if got := rememberedPackages(); len(got) != 2 {
		t.Errorf("the same package twice: %v", got)
	}

	fakePackages(t, true, enginePkg)
	machinePackages.install = func([]string) error { return errors.New("no") }
	forgetPackages([]string{"engine", "extra"})
	_ = ensureRequiredPackages()
	if got := rememberedPackages(); len(got) != 0 {
		t.Errorf("remembered a package that failed to install: %v", got)
	}
}

func TestAContainerRuntimeStaysWhileOthersUseIt(t *testing.T) {
	has := []string{"podman", "container", "nss-tools"}
	for name, c := range map[string]struct {
		podman, apple string
		err           error
		want          []string
	}{
		"only lerd's":       {podman: "lerd-nginx lerd-mysql", apple: "lerd-redis", want: has},
		"none":              {want: has},
		"others on podman":  {podman: "lerd-nginx toolbox", want: []string{"container", "nss-tools"}},
		"others on Apple's": {apple: "lerd-redis my-app", want: []string{"podman", "nss-tools"}},
		"cannot tell":       {err: errors.New("no"), want: []string{"nss-tools"}},
	} {
		containers := func(pkg string) ([]string, error) {
			return strings.Fields(map[string]string{"podman": c.podman, "container": c.apple}[pkg]), c.err
		}
		if got := removablePackages(has, containers); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestAPackageThatWillNotGoIsNamedAndTheRestGoes(t *testing.T) {
	toolHome(t)
	rememberPackages([]neededPackage{enginePkg, extraPkg})
	was := machinePackages
	t.Cleanup(func() { machinePackages = was })
	machinePackages.remove = func(name string) error {
		if name == "engine" {
			return errors.New("needed by something")
		}
		return nil
	}
	left := removePackages([]string{"engine", "extra"})
	if len(left) != 1 || !strings.Contains(left[0], "engine") {
		t.Errorf("left = %q", left)
	}
	if got := rememberedPackages(); !slices.Equal(got, []string{"engine"}) {
		t.Errorf("still remembered: %v", got)
	}
}

func TestUninstallWizard_OffersTheToolsLerdInstalled(t *testing.T) {
	f := uninstallFacts{mise: "/home/me/.local/bin/mise", packages: []string{"podman", "nss-tools"}}
	p := uninstallPlanFrom(f, uninstallPicks(f, nil))
	if !p.removeMise || !slices.Equal(p.removePackages, f.packages) {
		t.Errorf("plan = %+v, want both ticked", p)
	}
	f.miseInUse = true
	if p := uninstallPlanFrom(f, uninstallPicks(f, nil)); p.removeMise {
		t.Error("a mise the shell loads goes by default")
	}
	gone, _ := summaryText(uninstallPicks(uninstallFacts{mise: "x", packages: []string{"podman"}}, nil))
	if !strings.Contains(gone, "mise") || !strings.Contains(gone, "ackages") {
		t.Errorf("the last page does not name the tools: %q", gone)
	}
	a := uninstallPicks(uninstallFacts{}, nil)
	if _, asked := a[askMise]; asked {
		t.Error("asked about a mise that is not lerd's")
	}
	if _, asked := a[askInstalled]; asked {
		t.Error("asked about packages lerd did not install")
	}
}

func TestMiseSaysWhatGoesWithIt(t *testing.T) {
	home := toolHome(t)
	_ = tools.WriteStamp("mise", "1")
	installs := filepath.Join(home, ".local/share/mise/installs")
	_ = os.Symlink("22", filepath.Join(installs, "node/latest"))
	held := miseTools()
	if !slices.Equal(held, []string{"node 22"}) {
		t.Fatalf("holds %q", held)
	}
	f := uninstallFacts{mise: "x", miseTools: held}
	if p := uninstallPlanFrom(f, uninstallPicks(f, nil)); !p.removeMise {
		t.Error("a mise with only Node is not ticked")
	}
	if err := os.MkdirAll(filepath.Join(installs, "go/1.25.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.miseTools = miseTools()
	if p := uninstallPlanFrom(f, uninstallPicks(f, nil)); p.removeMise {
		t.Error("tools that may be the user's go by default")
	}
	if h := miseHelp(f); !strings.Contains(h, "go 1.25.1") || !strings.Contains(h, "node 22") {
		t.Errorf("help does not name them: %q", h)
	}
}

// Taking podman while one of its VMs is left would strand that VM's disk.
func TestPodmanStaysWhileAVMIsLeft(t *testing.T) {
	got, said := withoutPodmanWhileVMs([]string{"podman", "container"}, true)
	if !slices.Equal(got, []string{"container"}) || len(said) != 1 {
		t.Errorf("with a VM left: %v, said %v", got, said)
	}
	got, said = withoutPodmanWhileVMs([]string{"podman", "container"}, false)
	if !slices.Equal(got, []string{"podman", "container"}) || said != nil {
		t.Errorf("with no VM left: %v, said %v", got, said)
	}
}

// Homebrew removes without root, so its packages add no reason for a password.
func TestRemovingPackagesAsksForThePasswordOnlyWhenItNeedsRoot(t *testing.T) {
	was, ready := machinePackages, sudoReadyFn
	t.Cleanup(func() { machinePackages, sudoReadyFn = was, ready })
	sudoReadyFn = func() bool { return false }
	for _, root := range []bool{true, false} {
		machinePackages.rootToRemove = root
		why := strings.Join(uninstallPasswordReasons(installui.Answers{askInstalled: "yes"}), "\n")
		if strings.Contains(why, "packages") != root {
			t.Errorf("needs root %v, reasons: %q", root, why)
		}
	}
}

// Not ticked without a record: on a Mac that had Podman before Lerd they are the
// user's own, with every image built there.
func TestUninstallWizard_WhatMayBeTheUsersStartsUnticked(t *testing.T) {
	f := uninstallFacts{vm: true, found: []string{"podman"}, packages: []string{"nginx"}}
	p := uninstallPlanFrom(f, uninstallPicks(f, nil))
	if p.removeVM || !slices.Equal(p.removePackages, []string{"nginx"}) {
		t.Errorf("enter takes away what Lerd has no record of: %+v", p)
	}
	p = uninstallPlanFrom(f, uninstallPicks(f, installui.Answers{askVM: "yes", askFound: "yes"}))
	if !p.removeVM || !slices.Equal(p.removePackages, []string{"nginx", "podman"}) {
		t.Errorf("ticked, but stays: %+v", p)
	}
	f = uninstallFacts{vm: true, vmIsLerds: true}
	if p := uninstallPlanFrom(f, uninstallPicks(f, nil)); !p.removeVM {
		t.Error("the VM Lerd created stays")
	}
}

func TestOnlyTheMachineLerdCreatedIsItsOwn(t *testing.T) {
	toolHome(t)
	if lerdsMachine("default") || lerdsMachine("") {
		t.Error("a machine without a record is taken for Lerd's")
	}
	rememberMachine("default")
	if !lerdsMachine("default") || lerdsMachine("other") {
		t.Error("the record names another machine")
	}
	rememberMachine("")
	if lerdsMachine("default") {
		t.Error("a removed machine is still on record")
	}
}

func TestAnUninstallRunAgainKeepsTheServicesItListed(t *testing.T) {
	toolHome(t)
	listKeptServices([]string{"alphadb", "box"})
	listKeptServices([]string{"box"}) // the units of the rest went the first time
	if got := config.KeptServices(); !slices.Equal(got, []string{"alphadb", "box"}) {
		t.Errorf("%v, want what was there before the first run", got)
	}
}

func TestThePackageRecordOutlivesTheDataUntilTheyAreGone(t *testing.T) {
	toolHome(t)
	rememberPackages([]neededPackage{{name: "engine"}, {name: "extra"}})
	restore := holdPackageRecord([]string{"engine", "yours"})
	if err := os.RemoveAll(config.DataDir()); err != nil {
		t.Fatal(err)
	}
	restore()
	if got := rememberedPackages(); !slices.Equal(got, []string{"engine"}) {
		t.Errorf("on record: %v, want what is about to be removed and was Lerd's", got)
	}
}

func TestPodmanIsSharedWhenAnotherUserIsSetUpForIt(t *testing.T) {
	subuid := filepath.Join(t.TempDir(), "subuid")
	cases := map[string]struct {
		file string
		want bool
	}{
		"only this user":      {"alice:100000:65536\n", false},
		"this user by uid":    {"1000:100000:65536\n", false},
		"another user":        {"alice:100000:65536\nbob:165536:65536\n", true},
		"no file":             {"", false},
		"comments and blanks": {"# made by useradd\n\nalice:100000:65536\n", false},
	}
	for name, c := range cases {
		os.Remove(subuid)
		if c.file != "" {
			os.WriteFile(subuid, []byte(c.file), 0o644)
		}
		if got := othersRunPodman(subuid, "alice", "1000"); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
