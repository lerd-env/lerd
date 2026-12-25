package cli

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/installui"
)

// fakePackages stands in for the machine: installing a package takes it off the list.
func fakePackages(t *testing.T, canInstall bool, missing ...neededPackage) *[]string {
	t.Helper()
	// Installing writes the package record, which must not land in the real data.
	if !strings.HasPrefix(os.Getenv("XDG_DATA_HOME"), os.TempDir()) {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
	}
	was := machinePackages
	t.Cleanup(func() { machinePackages = was })
	var installed []string
	machinePackages = packageManager{
		missing:    func(bool) []neededPackage { return missing },
		canInstall: func() bool { return canInstall },
		byHand:     func(n []string) string { return "get " + strings.Join(n, " ") },
		install: func(n []string) error {
			installed = append(installed, n...)
			missing = nil
			return nil
		},
	}
	return &installed
}

var (
	enginePkg = neededPackage{name: "engine", why: "runs it all", required: true}
	extraPkg  = neededPackage{name: "extra", why: "is nice"}
)

func noAsk(t *testing.T) func(string) (bool, bool) {
	return func(q string) (bool, bool) { t.Errorf("asked %q", q); return false, false }
}

func TestPickedPackagesAreInstalled(t *testing.T) {
	got := fakePackages(t, true, enginePkg, extraPkg)
	c := installChoices{Answers: installui.Answers{askPackages: "install"}}
	if err := c.ensurePackages(true, true, noAsk(t)); err != nil || strings.Join(*got, " ") != "engine extra" {
		t.Fatalf("%v %v", *got, err)
	}
}

func TestDeclinedPackagesOnlyStopTheInstallWhenRequired(t *testing.T) {
	c := installChoices{Answers: installui.Answers{askPackages: "skip"}}
	got := fakePackages(t, true, extraPkg)
	if err := c.ensurePackages(true, true, noAsk(t)); err != nil {
		t.Errorf("an optional one stopped it: %v", err)
	}
	fakePackages(t, true, enginePkg)
	if err := c.ensurePackages(true, true, noAsk(t)); err == nil || !strings.Contains(err.Error(), "get engine") {
		t.Errorf("%v", err)
	}
	if len(*got) != 0 {
		t.Errorf("installed %v", *got)
	}
}

// Without a terminal nothing is installed that nobody agreed to.
func TestNoTerminalInstallsNoPackages(t *testing.T) {
	nobody := func(string) (bool, bool) { return false, false }
	got := fakePackages(t, true, enginePkg)
	if err := (installChoices{}).ensurePackages(true, true, nobody); err == nil || len(*got) != 0 {
		t.Errorf("%v %v", *got, err)
	}
	fakePackages(t, true, extraPkg)
	if err := (installChoices{}).ensurePackages(true, true, nobody); err != nil {
		t.Error(err)
	}
}

// A re-run and an update do not bring up again what someone went without, and
// an update never asks for the one lerd cannot run without either.
func TestOptionalPackagesAreAskedOnce(t *testing.T) {
	fakePackages(t, true, extraPkg)
	if err := (installChoices{}).ensurePackages(true, false, noAsk(t)); err != nil {
		t.Error(err)
	}
	var asked string
	fakePackages(t, true, extraPkg, enginePkg)
	if err := (installChoices{}).ensurePackages(true, false, func(q string) (bool, bool) { asked = q; return true, true }); err != nil {
		t.Error(err)
	}
	if !strings.Contains(asked, "engine") || strings.Contains(asked, "extra") {
		t.Errorf("asked %q", asked)
	}
}

func TestFailedPackageInstallSaysHow(t *testing.T) {
	fakePackages(t, true, enginePkg)
	machinePackages.install = func([]string) error { return errors.New("mirror down") }
	yes := func(string) (bool, bool) { return true, true }
	err := (installChoices{}).ensurePackages(true, true, yes)
	if err == nil || !strings.Contains(err.Error(), "mirror down") || !strings.Contains(err.Error(), "get engine") {
		t.Errorf("%v", err)
	}
	fakePackages(t, true, extraPkg)
	machinePackages.install = func([]string) error { return errors.New("mirror down") }
	if err := (installChoices{}).ensurePackages(true, true, yes); err != nil {
		t.Errorf("an optional one stopped it: %v", err)
	}
}

func TestPackagesPage(t *testing.T) {
	f := freshFacts()
	f.packages = func(dns bool) []neededPackage {
		if dns {
			return []neededPackage{enginePkg, extraPkg}
		}
		return nil
	}
	if a := answersFor(f, nil); a[askPackages] != "install" {
		t.Errorf("default: %v", a)
	}
	if a := answersFor(f, installui.Answers{askSites: "localhost"}); a[askPackages] != "" {
		t.Errorf("asked with nothing missing for .localhost: %v", a)
	}
}

func TestCheckFailsOnlyWithoutARequiredPackage(t *testing.T) {
	fakePackages(t, true, extraPkg)
	if err := checkPackages(); err != nil {
		t.Error(err)
	}
	fakePackages(t, true, enginePkg)
	if err := checkPackages(); err == nil {
		t.Error("a machine without Podman passed")
	}
}

// certutil cannot be offered on an atomic image, which is no reason to keep quiet.
func TestCheckMentionsBrowserTrustOnAtomicImages(t *testing.T) {
	fakePackages(t, true)
	wasAtomic, wasTrust := ostreeBootedFn, browserTrustAvailable
	t.Cleanup(func() { ostreeBootedFn, browserTrustAvailable = wasAtomic, wasTrust })
	ostreeBootedFn = func() bool { return true }
	browserTrustAvailable = func() bool { return false }
	out := captureStdout(t, func() { _ = checkPackages() })
	if !strings.Contains(out, "rpm-ostree install nss-tools") || strings.Contains(out, "everything") {
		t.Errorf("%q", out)
	}
}
