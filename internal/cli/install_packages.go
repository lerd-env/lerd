package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/installui"
)

// neededPackage is something lerd uses that this machine does not have.
type neededPackage struct {
	name, why string
	required  bool // the install cannot go on without it
	stays     bool // the machine may come to depend on it, so an uninstall leaves it
}

// packageManager is how this machine gets packages, set per OS.
type packageManager struct {
	missing    func(wantDNS bool) []neededPackage
	canInstall func() bool
	byHand     func(names []string) string
	install    func(names []string) error
	// remove takes one away unless something else needs it. nil where lerd does not.
	remove       func(name string) error
	rootToRemove bool
}

func packageNames(pkgs []neededPackage) (out []string) {
	for _, p := range pkgs {
		out = append(out, p.name)
	}
	return
}

func requiredOnly(pkgs []neededPackage) (out []neededPackage) {
	for _, p := range pkgs {
		if p.required {
			out = append(out, p)
		}
	}
	return
}

// ensurePackages installs what lerd needs and this machine lacks, with consent
// from the screen or from ask. The optional ones only come up on a first install.
func (c installChoices) ensurePackages(wantDNS, first bool, ask func(string) (yes, answered bool)) error {
	missing := machinePackages.missing(wantDNS)
	if !first {
		missing = requiredOnly(missing)
	}
	if len(missing) == 0 {
		return nil
	}
	names, required := packageNames(missing), requiredOnly(missing)
	byHand := machinePackages.byHand(names)
	// without goes on when it can, naming what is not there.
	without := func(why string) error {
		if len(required) > 0 {
			return errors.New(why + byHand + ", then run lerd install again")
		}
		feedback.Warn("%s%s", why, byHand)
		return nil
	}
	yes := false
	if machinePackages.canInstall() {
		if pick := c.Answers[askPackages]; pick != "" {
			yes = pick == "install"
		} else {
			yes, _ = ask("Install the missing packages now: " + strings.Join(names, ", ") + "?")
		}
	}
	if !yes {
		return without("Missing " + strings.Join(names, ", ") + ": ")
	}
	if err := machinePackages.install(names); err != nil {
		return without(fmt.Sprintf("Could not install %s (%v): ", strings.Join(names, ", "), err))
	}
	rememberPackages(missing)
	return nil
}

// missingPackages is what this machine lacks for the way it is set up: with
// everything on Apple containers, Podman is not one of them.
func missingPackages(wantDNS bool) []neededPackage {
	if servicesOnAppleFn() && machineParkedFn() {
		return nil
	}
	return machinePackages.missing(wantDNS)
}

// ensureRequiredPackages installs what the engine needs on a machine set up without
// it, once something asks for it.
func ensureRequiredPackages() error {
	missing := requiredOnly(machinePackages.missing(false))
	names := packageNames(missing)
	if len(names) == 0 {
		return nil
	}
	list := strings.Join(names, ", ")
	if !machinePackages.canInstall() {
		return fmt.Errorf("this needs %s: %s", list, machinePackages.byHand(names))
	}
	feedback.Line("Installing " + list + ", which this needs and Lerd was set up without")
	if err := machinePackages.install(names); err != nil {
		return fmt.Errorf("could not install %s (%w): %s", list, err, machinePackages.byHand(names))
	}
	rememberPackages(missing)
	return nil
}

// browserTrustAvailable is a seam for tests.
var browserTrustAvailable = certs.BrowserTrustAvailable

// checkPackages is `lerd install --check`: it reports and changes nothing.
func checkPackages() error {
	missing := missingPackages(true)
	noTrust := ostreeBootedFn() && !browserTrustAvailable()
	if noTrust {
		feedback.Note(browserTrustGuidance(true))
	}
	if len(missing) == 0 {
		if noTrust {
			return nil
		}
		feedback.Done("everything Lerd needs is here")
		return nil
	}
	for _, p := range missing {
		feedback.Warn("%s is missing: %s", p.name, p.why)
	}
	feedback.Note(machinePackages.byHand(packageNames(missing)))
	if required := packageNames(requiredOnly(missing)); len(required) > 0 {
		return fmt.Errorf("lerd cannot run without %s", strings.Join(required, ", "))
	}
	return nil
}

func packagesPage(f wizardFacts) installui.Page {
	missing := func(a installui.Answers) []neededPackage {
		if f.packages == nil || (picksApple(a) && !f.needsPodman) {
			return nil
		}
		return f.packages(f.wantsDNS(a))
	}
	return installui.Page{Name: "Packages", Title: func(a installui.Answers) string {
		if len(missing(a)) == 1 {
			return "Lerd needs one more package"
		}
		return "Lerd needs a few packages"
	}, Items: []installui.Item{
		{Key: askPackages, Kind: installui.Radio, Show: func(a installui.Answers) bool { return len(missing(a)) > 0 }, Options: []installui.Option{
			{Key: "install", Title: "Install them for me", Help: func(a installui.Answers) string {
				var lines []string
				for _, p := range missing(a) {
					lines = append(lines, p.name+": "+p.why)
				}
				return strings.Join(lines, "\n")
			}},
			{Key: "skip", Title: "I'll do it myself", Help: func(a installui.Answers) string {
				by := machinePackages.byHand(packageNames(missing(a)))
				if len(requiredOnly(missing(a))) > 0 {
					return "Lerd cannot go on without them: " + by
				}
				return "Lerd goes on without them. Later: " + by
			}},
		}},
	}}
}
