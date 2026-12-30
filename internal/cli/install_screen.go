package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dashboard"
	"github.com/geodro/lerd/internal/desktopnotify"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/version"
)

// The phases runInstall goes through, as the progress screen lists them.
const (
	phaseMachine  = "Podman Machine"
	phasePrepare  = "Prepare"
	phaseTools    = "Tools"
	phaseDNS      = "DNS & HTTPS"
	phaseWeb      = "Web server"
	phasePHP      = "PHP"
	phaseServices = "Start Lerd"
	phaseFinish   = "Extras"
	phaseRuntimes = "PHP on your Mac"
	phasePicks    = "Services"
)

func installPhases(goos string) []installui.Phase {
	phases := []installui.Phase{
		{Name: phasePrepare, Weight: 1, Steps: 5},
		{Name: phaseTools, Weight: 2, Steps: 2},
		{Name: phaseDNS, Weight: 1, Steps: 2},
		{Name: phaseWeb, Weight: 1, Steps: 5},
		{Name: phasePHP, Weight: 6, Steps: 3},
		{Name: phaseServices, Weight: 3, Steps: 12},
		{Name: phaseFinish, Weight: 2, Steps: 6},
	}
	if goos == "darwin" {
		phases = append([]installui.Phase{{Name: phaseMachine, Weight: 3, Steps: 2}, phases[0], {Name: phaseRuntimes, Weight: 3, Steps: 2}}, phases[1:]...)
	}
	return append(phases, installui.Phase{Name: phasePicks, Weight: 4, Steps: 6})
}

// installScreenWanted reports whether this run gets the full-screen view: a
// person at a real terminal, not a script, a pipe or a reapply inside another command.
// width is 0 without a terminal, and on one that does not say how big it is.
func installScreenWanted(reapply, unattended bool, width int, termName string) bool {
	return !reapply && !unattended && width > 0 && termName != "" && termName != "dumb"
}

// isUpdate tells the install lerd update runs from the reapply dns:enable and a
// package manager's upgrade run, by the version the last install recorded. The lerd
// being replaced starts this one, so it cannot be asked for anything newer.
func isUpdate(fromUpdate bool, installed, running string) bool {
	return fromUpdate && installed != running
}

func updateWording(v string) *installui.Wording {
	return &installui.Wording{
		Window:      "Updating Lerd",
		Tagline:     "updating to v" + v,
		Stopped:     "The update stopped",
		Done:        "Lerd is updated to v" + v,
		Cancelled:   "The update is not finished. To finish it, run:",
		Interrupted: "The update is not finished. To finish it, run:",
		Start:       installui.Say("update"),
	}
}

func terminalWidth() int {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return 0
	}
	w, _, _ := term.GetSize(int(os.Stdout.Fd()))
	return w
}

func runInstallCommand(cmd *cobra.Command, _ []string) error {
	// Refused in plain sight, before the screen takes over.
	flagPorts, err := installPortFlags(cmd)
	if err != nil {
		return err
	}
	if check, _ := cmd.Flags().GetBool("check"); check {
		return checkPackages()
	}
	fromUpdate, _ := cmd.Flags().GetBool("from-update")
	unattended, _ := cmd.Flags().GetBool("unattended")
	updating := isUpdate(fromUpdate, readInstalledVersion(), version.Version)
	if !installScreenWanted(fromUpdate && !updating, unattended, terminalWidth(), os.Getenv("TERM")) {
		return runInstall(cmd, installChoices{})
	}
	// Both end the run whatever is answered, so no questions first.
	if installIsWSL() && !installSystemdBooted() {
		return runInstall(cmd, installChoices{})
	}
	if missing := requiredOnly(missingPackages(false)); !updating && len(missing) > 0 && !machinePackages.canInstall() {
		return checkPackages()
	}
	dnsFlag, _ := cmd.Flags().GetString("dns")
	var facts wizardFacts
	_ = os.MkdirAll(config.DataDir(), 0o755) // for the log; install reports a real failure itself
	opts := installui.Options{
		Phases:    installPhases(runtime.GOOS),
		LogFile:   filepath.Join(config.DataDir(), "install.log"),
		Dashboard: dashboard.VhostURL, // the ports are picked on the way
		OpenLabel: func() string {
			if desktopnotify.AppInstalled() {
				return "Open the Lerd app"
			}
			return "Open in the browser"
		},
		Welcome: readInstalledVersion() == "" || config.HasKeptServices(),
		Command: installCommand(),
		Questions: func() []installui.Page {
			facts = readWizardFacts(dnsFlag, flagPorts != nil)
			if updating {
				facts.nodeAt = "" // an update leaves an undecided Node.js alone
			}
			return installPages(facts)
		},
		Password: func(a installui.Answers) []string {
			return passwordReasons(facts.choices(a), dnsFlag)
		},
		Wait: !scriptHasMoreToDo(),
	}
	if updating {
		opts.Welcome, opts.Wording = false, updateWording(version.Version)
	}
	done, err := installui.Run(opts, func(a installui.Answers) error { return runInstall(cmd, facts.choices(a)) })
	if err != nil {
		return err
	}
	if done.OpenDashboard {
		return runDashboard(false)
	}
	return nil
}

// oldInstallScript is true under an install.sh from before lerd install took over
// its questions, packages and extras: that one has done, or will do, them itself.
func oldInstallScript() bool { _, set := os.LookupEnv("LERD_PHP_RUNTIME"); return set }

// scriptHasMoreToDo is true when an old install.sh still moves PHP to the host after
// this command, so a finish screen would claim Lerd is ready too soon.
func scriptHasMoreToDo() bool { return os.Getenv("LERD_PHP_RUNTIME") == config.PHPRuntimeNative }

// runOnScreen runs the jobs concurrently, each as a row of the install screen.
func runOnScreen(s *installui.Screen, jobs []BuildJob) error {
	feedback.Resume()
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		row := s.StartJob(j.Label)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = j.Run(row)
			row.Done(errs[i])
		}()
	}
	wg.Wait()
	var first error
	for i, err := range errs {
		if err == nil {
			continue
		}
		feedback.Warn("%s: %v", jobs[i].Label, err)
		if first == nil {
			first = err
		}
	}
	return first
}
