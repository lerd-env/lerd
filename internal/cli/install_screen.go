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
		phases = append([]installui.Phase{{Name: phaseMachine, Weight: 3, Steps: 2}}, phases...)
		phases = append(phases, installui.Phase{Name: phaseRuntimes, Weight: 3, Steps: 2})
	}
	return append(phases, installui.Phase{Name: phasePicks, Weight: 4, Steps: 6})
}

// installScreenWanted reports whether this run gets the full-screen view: a
// person at a real terminal, not a script, a pipe or a re-exec by lerd update.
// width is 0 without a terminal, and on one that does not say how big it is.
func installScreenWanted(fromUpdate, unattended bool, width int, termName string) bool {
	return !fromUpdate && !unattended && width > 0 && termName != "" && termName != "dumb"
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
	if !installScreenWanted(fromUpdate, unattended, terminalWidth(), os.Getenv("TERM")) {
		return runInstall(cmd, installChoices{})
	}
	// Both end the run whatever is answered, so no questions first.
	if installIsWSL() && !installSystemdBooted() {
		return runInstall(cmd, installChoices{})
	}
	if missing := requiredOnly(machinePackages.missing(false)); len(missing) > 0 && !machinePackages.canInstall() {
		return checkPackages()
	}
	dnsFlag, _ := cmd.Flags().GetString("dns")
	var facts wizardFacts
	_ = os.MkdirAll(config.DataDir(), 0o755) // for the log; install reports a real failure itself
	done, err := installui.Run(installui.Options{
		Phases:    installPhases(runtime.GOOS),
		LogFile:   filepath.Join(config.DataDir(), "install.log"),
		Dashboard: dashboard.VhostURL(),
		OpenLabel: func() string {
			if desktopnotify.AppInstalled() {
				return "Open the Lerd app"
			}
			return "Open in the browser"
		},
		Welcome: readInstalledVersion() == "",
		Command: installCommand(),
		Questions: func() []installui.Page {
			facts = readWizardFacts(dnsFlag, flagPorts != nil)
			return installPages(facts)
		},
		Password: func(a installui.Answers) []string {
			return passwordReasons(installChoices{a, facts.highPorts}, dnsFlag)
		},
		Wait: !scriptHasMoreToDo(),
	}, func(a installui.Answers) error { return runInstall(cmd, installChoices{a, facts.highPorts}) })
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
