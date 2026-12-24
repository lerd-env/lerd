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
	phaseServices = "Services"
	phaseFinish   = "Finish"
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
	}
	return phases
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

func runInstallCommand(cmd *cobra.Command, args []string) error {
	// Refused in plain sight, before the screen takes over.
	if _, err := installPortFlags(cmd); err != nil {
		return err
	}
	fromUpdate, _ := cmd.Flags().GetBool("from-update")
	unattended, _ := cmd.Flags().GetBool("unattended")
	if !installScreenWanted(fromUpdate, unattended, terminalWidth(), os.Getenv("TERM")) {
		return runInstall(cmd, args)
	}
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
		Wait: !scriptHasMoreToDo(),
	}, func() error { return runInstall(cmd, args) })
	if err != nil {
		return err
	}
	if done.OpenDashboard {
		return runDashboard(false)
	}
	return nil
}

// scriptHasMoreToDo is true when install.sh still moves PHP to the host after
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
