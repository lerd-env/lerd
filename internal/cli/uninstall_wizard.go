package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/platform"
)

// What the uninstall screen asks, by answer key.
const (
	askData        = "data"
	askImages      = "images"
	askCA          = "ca"
	askAIFiles     = "ai"
	askDesktopGone = "desktop"
	askMise        = "mise"
	askInstalled   = "packages"
	askFound       = "found_packages"
	askVM          = "vm"
	askEnvs        = "envs"
	askGlobals     = "globals"
	askWhy         = "why"
	askWords       = "words"

	skipWhy = "skip"
)

const (
	phaseUndoSystem = "System setup"
	phaseUndoRun    = "Containers"
	phaseUndoApps   = "Apps"
	phaseUndoExtras = "Images & HTTPS"
	phaseUndoFiles  = "Files"
)

var uninstallPhases = []installui.Phase{
	{Name: phaseUndoSystem, Weight: 2, Steps: 1},
	{Name: phaseUndoRun, Weight: 5, Steps: 4},
	{Name: phaseUndoApps, Weight: 2, Steps: 2},
	{Name: phaseUndoExtras, Weight: 1, Steps: 2},
	{Name: phaseUndoFiles, Weight: 2, Steps: 3},
}

var uninstallWording = installui.Wording{
	Window:      "Uninstalling Lerd",
	Tagline:     "uninstall",
	Stopped:     "The uninstall stopped",
	Done:        "Lerd is uninstalled",
	Cancelled:   "Nothing was removed. If you change your mind, run:",
	Interrupted: "Uninstall stopped halfway. To finish it, run:",
	Start:       uninstallStart,
}

// uninstallFacts is what this machine has that lerd uninstall can take along.
type uninstallFacts struct {
	images, ca, desktopApp, survey bool

	envs    []string // projects with an env file from before lerd
	globals []string // npm packages living in lerd's data
	npm     string   // the user's own, to move them to

	mise      string   // lerd's own copy
	miseInUse bool     // by the user's shell as well
	miseTools []string // what goes with it
	packages  []string // system packages lerd installed
	found     []string // others it uses, with no record of who installed them
	vm        bool     // a Podman VM, on a Mac
	vmIsLerds bool     // created by lerd
}

func readUninstallFacts() uninstallFacts {
	images, _ := lerdBuiltImages() // no podman, no images
	f := uninstallFacts{
		images:     len(images) > 0,
		ca:         certs.CATrusted(),
		desktopApp: desktopAppInstalled(),
		survey:     uninstallSurveyWanted(),
		envs:       registeredEnvBackups(),
		globals:    nodeGlobalPackages(config.NodeGlobalDir()),
		npm:        systemNPMPath(),
		mise:       ownMise(),
		miseInUse:  miseInUse(),
		miseTools:  miseTools(),
	}
	f.vm, f.vmIsLerds = podmanVM()
	if machinePackages.remove != nil {
		ours, found := offeredPackages()
		f.packages, f.found = removablePackages(ours, runtimeContainers), removablePackages(found, runtimeContainers)
	}
	// Moving packages to an npm that goes with mise would lose them after all.
	if f.mise != "" && strings.Contains(f.npm, "/mise/") {
		f.npm = ""
	}
	return f
}

func uninstallPages(f uninstallFacts) []installui.Page {
	say := installui.Say
	when := func(b bool) func(installui.Answers) bool { return func(installui.Answers) bool { return b } }
	why := []installui.Option{{Key: skipWhy, Title: "Skip"}}
	for _, r := range uninstallReasons {
		why = append(why, installui.Option{Key: r.key, Title: r.label})
	}
	return []installui.Page{
		{Name: "Data", Title: say("What should happen to your data?"), Items: []installui.Item{
			{Key: askData, Kind: installui.Radio, Options: []installui.Option{
				{Key: "keep", Title: "Keep it for a reinstall", Help: say("Your databases, settings and certificates stay on this computer. Installing Lerd again brings them back.")},
				{Key: "delete", Title: "Delete it", Help: say("Your databases, settings and certificates are deleted for good. Your projects' code is not touched.")},
			}},
		}},
		{Name: "Extras", Title: say("What else should go?"), Note: "Anything left unticked stays.", Items: []installui.Item{
			{Key: askImages, Title: "PHP images Lerd built", On: true, Show: when(f.images), Help: say("Frees disk space. A reinstall has to build them again.")},
			{Key: askCA, Title: "Trust in Lerd's HTTPS certificate", On: true, Show: when(f.ca), Help: say("Your system and browsers stop trusting the certificate Lerd made for local HTTPS sites.")},
			{Key: askAIFiles, Title: "AI assistant setup", On: true, Help: say("Takes Lerd out of Claude Code, Cursor and the others, here and in your linked projects.")},
			{Key: askDesktopGone, Title: "The Lerd desktop app", On: true, Show: when(f.desktopApp), Help: say("Closes the app and removes it.")},
			{Key: askMise, Title: "mise, which runs Node", On: !f.miseInUse && onlyNode(f.miseTools), Show: when(f.mise != ""), Help: say(miseHelp(f))},
			{Key: askVM, Title: "The Podman VM", On: f.vmIsLerds, Show: when(f.vm), Help: say(vmHelp(f.vmIsLerds))},
			{Key: askInstalled, Title: "System packages Lerd installed", On: true, Show: when(len(f.packages) > 0),
				Help: say("Removes " + firstFew(f.packages) + ". One that something else needs stays.")},
			{Key: askFound, Title: "Container tools from Homebrew", Show: when(len(f.found) > 0),
				Help: say("May be yours, Lerd has no record of installing them. Removes " + firstFew(f.found) + ".")},
		}},
		{Name: "Projects", Title: say("Your projects"), Items: []installui.Item{
			{Key: askEnvs, Title: "Put back the .env from before Lerd", Show: when(len(f.envs) > 0),
				Help: say("In " + projectNames(f.envs) + ". Keys you added since are kept.")},
			{Key: askGlobals, Title: "Move global npm packages to your npm", On: true,
				Show: func(a installui.Answers) bool { return a[askData] == "delete" && f.npm != "" && len(f.globals) > 0 },
				Help: say("They live in Lerd's data and would go with it: " + firstFew(f.globals) + ".")},
		}},
		{Name: "Why", Title: say("Why are you leaving?"), Note: "Optional, sent anonymously.", Items: []installui.Item{
			{Key: askWhy, Kind: installui.Radio, Show: when(f.survey), Options: why},
			{Key: askWords, Title: "Anything you'd like to add?", Kind: installui.Text, Max: maxUninstallComment,
				Show: func(a installui.Answers) bool { return f.survey && a[askWhy] != skipWhy }, Help: say("Optional, enter goes on without it.")},
		}},
		{Name: "Summary", Title: say("Ready to uninstall Lerd"), Summary: uninstallSummary},
	}
}

// onlyNode is false when mise holds something that may be the user's own.
func onlyNode(held []string) bool {
	return !slices.ContainsFunc(held, func(t string) bool { return !strings.HasPrefix(t, "node ") })
}

func vmHelp(lerds bool) string {
	s := "Deletes the VM Podman ran the containers in, with every image in it. It stays if it holds a container or volume Lerd did not create."
	if !lerds {
		s = "May be yours, Lerd has no record of creating it. " + s
	}
	return s
}

func miseHelp(f uninstallFacts) string {
	s := "Lerd installed it."
	if f.miseInUse {
		s = "Lerd installed it, your shell loads it too."
	}
	if len(f.miseTools) > 0 {
		s += " Removes " + firstFew(f.miseTools) + " with it."
	}
	return s
}

func projectNames(paths []string) string {
	var names []string
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	return firstFew(names)
}

// firstFew keeps a list short enough for a help text.
func firstFew(all []string) string {
	if len(all) <= 4 {
		return strings.Join(all, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(all[:3], ", "), len(all)-3)
}

func uninstallSummary(a installui.Answers) []installui.Group {
	gone := installui.Group{Title: "Will be removed", Gone: true, Lines: []string{"Lerd, its containers and its DNS setup"}}
	stays := installui.Group{Title: "Will stay", Lines: []string{"The code in your projects"}}
	sort := func(goes bool, what string) {
		if goes {
			gone.Lines = append(gone.Lines, what)
		} else {
			stays.Lines = append(stays.Lines, what)
		}
	}
	sort(a[askData] == "delete", "Databases, settings and certificates")
	for _, it := range []struct{ key, what string }{
		{askImages, "PHP images"}, {askCA, "HTTPS certificate trust"}, {askAIFiles, "AI assistant setup"}, {askDesktopGone, "The desktop app"},
		{askMise, "mise and the tools in it"}, {askVM, "The Podman VM"}, {askInstalled, "System packages Lerd installed"},
		{askFound, "Container tools from Homebrew"},
	} {
		if yes, asked := a.Yes(it.key); asked {
			sort(yes, it.what)
		}
	}
	if yes, _ := a.Yes(askEnvs); yes {
		stays.Lines[0] += ", with the old .env"
	}
	if yes, _ := a.Yes(askGlobals); yes {
		stays.Lines = append(stays.Lines, "Global npm packages, in your own npm")
	}
	return []installui.Group{gone, stays}
}

func uninstallStart(a installui.Answers) string {
	if a[askData] == "delete" {
		return "uninstall and delete my data"
	}
	return "uninstall"
}

func uninstallPlanFrom(f uninstallFacts, a installui.Answers) uninstallPlan {
	yes := func(key string) bool { return a[key] == "yes" }
	p := uninstallPlan{removeData: a[askData] == "delete", removeMCP: yes(askAIFiles), removeMkcertCA: yes(askCA),
		purgeImages: yes(askImages), removeDesktopApp: yes(askDesktopGone)}
	p.removeMise, p.removeVM = yes(askMise), yes(askVM)
	if yes(askInstalled) {
		p.removePackages = f.packages
	}
	if yes(askFound) {
		p.removePackages = append(slices.Clone(p.removePackages), f.found...)
	}
	if yes(askEnvs) {
		p.restoreEnvs = f.envs
	}
	if yes(askGlobals) {
		p.reinstallNPM = f.npm
	}
	if why := a[askWhy]; why != skipWhy {
		p.reason, p.comment = why, capComment(a[askWords])
	}
	return p
}

// uninstallPasswordReasons lists what root is needed for, none when sudo would
// not ask.
func uninstallPasswordReasons(a installui.Answers) (why []string) {
	if dns.TeardownNeedsRoot() {
		why = append(why, "Take back Lerd's DNS and system setup")
	}
	if portSetupPresent() {
		why = append(why, "Take back the setup for ports 80 and 443")
	}
	if yes, _ := a.Yes(askCA); yes {
		why = append(why, "Stop trusting Lerd's certificate")
	}
	if yes, _ := a.Yes(askInstalled); yes && machinePackages.rootToRemove {
		why = append(why, "Remove the packages Lerd installed")
	}
	if len(why) == 0 || sudoReadyFn() {
		return nil
	}
	return why
}

// uninstallOnScreen asks and uninstalls full screen.
func uninstallOnScreen() error {
	var facts uninstallFacts
	var left []string
	sent := false
	_, err := installui.Run(installui.Options{
		Phases:  uninstallPhases,
		LogFile: uninstallLogFile(),
		Command: "lerd uninstall",
		Questions: func() []installui.Page {
			facts = readUninstallFacts()
			return uninstallPages(facts)
		},
		Password: uninstallPasswordReasons,
		Wait:     true,
		Wording:  &uninstallWording,
		Leaving:  true,
		Closing:  func() []string { return left },
	}, func(a installui.Answers) error {
		if a == nil { // no screen after all
			return runUninstall(false, false)
		}
		plan := uninstallPlanFrom(facts, a)
		if plan.reason != "" && !sent {
			sent = true
			reportUninstallReason(uninstallFeedback{Reason: plan.reason, Comment: plan.comment})
		}
		var err error
		left, err = uninstall(plan)
		return err
	})
	return err
}

// uninstallLogFile is outside lerd's own folders, which may be about to go.
func uninstallLogFile() string {
	f, err := os.CreateTemp("", "lerd-uninstall-*.log")
	if err != nil {
		return ""
	}
	defer f.Close()
	return f.Name()
}

// windowsSideStays names the distro whose Windows side this uninstall leaves.
func windowsSideStays() string {
	if !platform.Current.WindowsSide {
		return ""
	}
	return windowsSideOwner()
}
