package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"bytes"
	"net/http"
	"net/url"

	"github.com/geodro/lerd/internal/activityping"
	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/cleanup"
	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/daemon"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/eventbus"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/lifecycle"
	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/store"
	"github.com/geodro/lerd/internal/supervisor"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/tools"
	"github.com/geodro/lerd/internal/ui"
	"github.com/geodro/lerd/internal/version"
	"github.com/geodro/lerd/internal/watcher"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
)

// notifyLerdUI posts to the lerd-ui loopback notifier so any unit lifecycle
// change from a CLI process propagates to the dashboard in real time. It
// runs synchronously with a tight timeout: the CLI process is about to
// exit, so a background goroutine would be killed before the POST hits the
// socket. 500ms is more than enough for a loopback round-trip and is barely
// perceptible. If lerd-ui isn't running the POST fails fast and the CLI
// command still succeeds.
func notifyLerdUI(unit string) {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:7073/api/internal/notify?unit="+url.QueryEscape(unit), bytes.NewReader(nil))
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

// noPull is bound to the root --no-pull flag and read once the flags are
// parsed, in PersistentPreRunE.
var noPull bool

func main() {
	// Cross-process bridge from CLI unit mutations to the running lerd-ui.
	// ui.Start reassigns this in its own process for a direct in-process
	// publish; in the CLI/MCP processes we HTTP-POST to the dashboard.
	podman.AfterUnitChange = notifyLerdUI
	// The host's nginx runs as a service unit, written through the same manager.
	webserver.UseServiceManager(services.Mgr.WriteServiceUnitIfChanged)
	// A tool install restarts nothing, so it says so itself; no unit means every
	// cached update answer in lerd-ui is dropped.
	tools.OnStampWritten = func() { notifyLerdUI("") }

	// A PHP image (re)build orphans the previous image. Flag it here and reclaim
	// once when the command finishes, so a multi-version install/update coalesces
	// into a single safe-tier sweep instead of one per built version.
	var imageRebuilt atomic.Bool
	podman.OnImageRebuilt = func() { imageRebuilt.Store(true) }

	root := &cobra.Command{
		Use:     "lerd",
		Short:   "Lerd — Podman-powered local PHP dev environment for Linux and macOS",
		Version: version.String(),
		// Errors are printed once below: a command that already surfaced its
		// failure through the feedback UI (a red ✗ line) is suppressed here so
		// cobra doesn't reprint the same message as a second "Error: …" line.
		SilenceErrors: true,
		// Cobra validates flags and args before PersistentPreRunE runs, so by the
		// time we get here the invocation is well-formed and any failure is a
		// runtime error, not misuse. Silencing usage now keeps the clean ✗ line
		// for runtime errors while still printing the usage block for a wrong
		// flag or arg count. No subcommand defines its own persistent hook, so
		// this runs for every command.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if noPull {
				imagepull.SetOffline(true)
			}
			// A package manager that upgraded lerd swapped the binary and ran
			// nothing else, so the environment step `lerd update` performs for a
			// self-updating install happens here instead. No-op otherwise.
			cli.ApplyPendingUpgrade(cmd)
			return nil
		},
		// After any command that rebuilt a PHP image, reclaim the now-orphaned
		// image (safe tier, gated by auto_cleanup). Runs once per command.
		PersistentPostRun: func(_ *cobra.Command, _ []string) {
			if imageRebuilt.Load() {
				cleanup.SweepSafe()
			}
		},
	}

	root.PersistentFlags().BoolVar(&noPull, "no-pull", false,
		"Skip image pulls and rebuilds unless the image is missing outright (same as LERD_OFFLINE=1)")

	// Register all subcommands
	root.AddCommand(cli.NewInstallCmd())
	root.AddCommand(cli.NewBootstrapCmd())
	root.AddCommand(cli.NewPostUpgradeCmd())
	root.AddCommand(cli.NewStartCmd())
	root.AddCommand(cli.NewStopCmd())
	root.AddCommand(cli.NewQuitCmd())
	root.AddCommand(cli.NewUpdateCmd(version.Version))
	root.AddCommand(cli.NewUpdateBetaCmd(version.Version))
	root.AddCommand(cli.NewToolsUpdateCmd())
	root.AddCommand(cli.NewUninstallCmd())
	root.AddCommand(cli.NewCleanupCmd())
	root.AddCommand(cli.NewParkCmd())
	root.AddCommand(cli.NewInitCmd())
	root.AddCommand(cli.NewLinkCmd())
	root.AddCommand(cli.NewUnlinkCmd())
	root.AddCommand(cli.NewRestartCmd())
	root.AddCommand(cli.NewRebuildCmd())
	root.AddCommand(cli.NewUnparkCmd())
	root.AddCommand(cli.NewSitesCmd())
	root.AddCommand(cli.NewSitesRestoreCmd())
	root.AddCommand(cli.NewSecureCmd())
	root.AddCommand(cli.NewUnsecureCmd())
	root.AddCommand(cli.NewUseCmd())
	root.AddCommand(cli.NewIsolateCmd())
	root.AddCommand(cli.NewIsolateNodeCmd())
	root.AddCommand(cli.NewDBIsolateCmd())
	root.AddCommand(cli.NewDBShareCmd())
	root.AddCommand(cli.NewWorktreeCmd())
	root.AddCommand(cli.NewRuntimeCmd())
	root.AddCommand(cli.NewNodeInstallCmd())
	root.AddCommand(cli.NewRuntimeInstallCmd())
	root.AddCommand(cli.NewRuntimeRemoveCmd())
	root.AddCommand(cli.NewRuntimeUseCmd())
	root.AddCommand(cli.NewRuntimeListCmd())
	root.AddCommand(cli.NewNodeUpdateCmd())
	root.AddCommand(cli.NewNodeUninstallCmd())
	root.AddCommand(cli.NewNodeUseCmd())
	root.AddCommand(cli.NewNodeManageCmd())
	root.AddCommand(cli.NewNodeUnmanageCmd())
	root.AddCommand(cli.NewNodeManagerCmd())
	root.AddCommand(cli.NewJSRuntimeCmd())
	root.AddCommand(cli.NewPhpListCmd())
	root.AddCommand(cli.NewPhpRebuildCmd())
	root.AddCommand(cli.NewPhpUpdateCmd())
	root.AddCommand(cli.NewPhpCmd())
	root.AddCommand(cli.NewPhpShellCmd())
	root.AddCommand(cli.NewConsoleCmd())
	root.AddCommand(cli.NewTestCmd())
	root.AddCommand(cli.NewVendorBinCmd())
	root.AddCommand(cli.NewNginxCmd())
	root.AddCommand(cli.NewNginxPortsCmd())
	root.AddCommand(cli.NewEnvCmd())
	root.AddCommand(cli.NewEnvRestoreCmd())
	root.AddCommand(cli.NewEnvOverrideCmd())
	root.AddCommand(cli.NewEnvCheckCmd())
	root.AddCommand(cli.NewNodeCmd())
	root.AddCommand(cli.NewNpmCmd())
	root.AddCommand(cli.NewNpxCmd())
	root.AddCommand(cli.NewComposerCmd())
	root.AddCommand(cli.NewCpxCmd())
	root.AddCommand(cli.NewAuthCmd())
	root.AddCommand(cli.NewServiceCmd())
	root.AddCommand(cli.NewStatusCmd())
	root.AddCommand(cli.NewTuiCmd())
	root.AddCommand(cli.NewWhichCmd())
	root.AddCommand(cli.NewCheckCmd())
	root.AddCommand(cli.NewRunCmd())
	root.AddCommand(cli.NewAboutCmd())
	root.AddCommand(cli.NewVersionCmd())
	root.AddCommand(cli.NewLicensesCmd())
	root.AddCommand(cli.NewWhatsnewCmd())
	root.AddCommand(cli.NewManCmd())
	root.AddCommand(cli.NewDoctorCmd())
	root.AddCommand(cli.NewSiteDoctorCmd())
	root.AddCommand(cli.NewMachineCmd())
	root.AddCommand(cli.NewBugReportCmd())
	root.AddCommand(cli.NewLogsCmd())
	root.AddCommand(cli.NewOpenCmd())
	root.AddCommand(cli.NewCodeCmd())
	root.AddCommand(cli.NewDashboardCmd())
	root.AddCommand(cli.NewOctaneCmd())
	root.AddCommand(cli.NewOctaneReloadCmd())
	root.AddCommand(cli.NewAutostartCmd())
	root.AddCommand(cli.NewMCPCmd())
	root.AddCommand(cli.NewLSPCmd())
	root.AddCommand(cli.NewMCPInjectCmd())
	root.AddCommand(cli.NewMCPEjectCmd())
	root.AddCommand(cli.NewMCPEnableGlobalCmd())
	root.AddCommand(cli.NewMCPDisableGlobalCmd())
	root.AddCommand(cli.NewFetchCmd())
	root.AddCommand(cli.NewDbCmd())
	root.AddCommand(cli.NewDbImportCmd())
	root.AddCommand(cli.NewS3ImportCmd())
	root.AddCommand(cli.NewDbExportCmd())
	root.AddCommand(cli.NewDbCreateCmd())
	root.AddCommand(cli.NewDbShellCmd())
	root.AddCommand(cli.NewDbSnapshotCmd())
	root.AddCommand(cli.NewDbSnapshotsCmd())
	root.AddCommand(cli.NewDbRestoreCmd())
	root.AddCommand(cli.NewDbSnapshotRmCmd())
	root.AddCommand(cli.NewDbSnapshotKeepCmd())
	root.AddCommand(cli.NewDbSnapshotAutoCmd())
	root.AddCommand(cli.NewDbMoveCmd())
	root.AddCommand(cli.NewDbUseCmd())
	root.AddCommand(cli.NewDbExtensionCmd())
	root.AddCommand(cli.NewClientExecCmd())
	root.AddCommand(cli.NewShimsCmd())
	root.AddCommand(cli.NewPathEnableCmd())
	root.AddCommand(cli.NewPathDisableCmd())
	root.AddCommand(cli.NewXdebugCmd())
	root.AddCommand(cli.NewDumpCmd())
	root.AddCommand(cli.NewIdleCmd())
	root.AddCommand(cli.NewStreamingCmd())
	root.AddCommand(cli.NewMultiUserCmd())
	root.AddCommand(cli.NewWSLSetupCmd())
	root.AddCommand(cli.NewWSLTermCmd())
	root.AddCommand(cli.NewProfileCmd())
	root.AddCommand(cli.NewBrowserLogsCmd())
	root.AddCommand(cli.NewNotifyCmd())
	root.AddCommand(cli.NewPhpExtCmd())
	root.AddCommand(cli.NewPhpBunCmd())
	root.AddCommand(cli.NewPhpPkgCmd())
	root.AddCommand(cli.NewPhpOdbcCmd())
	root.AddCommand(cli.NewPhpOnDemandCmd())
	root.AddCommand(cli.NewPhpTrustHostCACmd())
	root.AddCommand(cli.NewPhpPortsCmd())
	root.AddCommand(cli.NewPestBrowserCmd())
	root.AddCommand(cli.NewPhpIniCmd())
	for _, cmd := range cli.NewStripeCmds() {
		root.AddCommand(cmd)
	}
	root.AddCommand(cli.NewShareCmd())
	root.AddCommand(cli.NewShareToolCmd())
	root.AddCommand(cli.NewShareOptionCmd())
	root.AddCommand(cli.NewShareDomainCmd())
	root.AddCommand(cli.NewShareTokenCmd())
	root.AddCommand(cli.NewShareNgrokArgsCmd())
	root.AddCommand(cli.NewDomainCmd())
	root.AddCommand(cli.NewInstanceCmd())
	root.AddCommand(cli.NewProjectCmd())
	root.AddCommand(cli.NewGroupCmd())
	root.AddCommand(cli.NewWorkspaceCmd())
	root.AddCommand(cli.NewFrameworkCmd())
	root.AddCommand(cli.NewWorkerCmd())
	root.AddCommand(cli.NewWorkersCmd())
	root.AddCommand(cli.NewPHPRuntimeCmd())
	root.AddCommand(cli.NewNewCmd())
	root.AddCommand(cli.NewSetupCmd())
	root.AddCommand(cli.NewMinioMigrateCmd())
	root.AddCommand(cli.NewSailCmd())
	root.AddCommand(cli.NewPauseCmd())
	root.AddCommand(cli.NewUnpauseCmd())
	root.AddCommand(cli.NewTrayCmd())
	root.AddCommand(newDNSCheckCmd())
	root.AddCommand(cli.NewDNSEnableCmd())
	root.AddCommand(cli.NewDNSDisableCmd())
	root.AddCommand(cli.NewDNSRepairCmd())
	root.AddCommand(cli.NewDNSForwarderCmd())
	root.AddCommand(cli.NewPortForwardCmd())
	root.AddCommand(cli.NewDNSServeCmd())
	root.AddCommand(cli.NewDevServerFilesCmd())
	root.AddCommand(cli.NewDevServerRunCmd())
	root.AddCommand(cli.NewLANCmd())
	root.AddCommand(cli.NewLANExposeCmd())
	root.AddCommand(cli.NewLANUnexposeCmd())
	root.AddCommand(cli.NewLANStatusCmd())
	root.AddCommand(cli.NewLANShareCmd())
	root.AddCommand(cli.NewLANUnshareCmd())
	root.AddCommand(cli.NewLANServicesCmd())
	root.AddCommand(cli.NewRemoteSetupCmd())
	root.AddCommand(cli.NewRemoteControlCmd())
	root.AddCommand(cli.NewRemoteControlOnCmd())
	root.AddCommand(cli.NewRemoteControlOffCmd())
	root.AddCommand(cli.NewRemoteControlStatusCmd())
	root.AddCommand(cli.NewRemoteControlFullAccessCmd())
	root.AddCommand(newWatchCmd())
	root.AddCommand(newSuperviseCmd())
	root.AddCommand(newServeUICmd())
	root.AddCommand(cli.NewPluginCmd())

	// queue:start, horizon:reload and the rest are generated from the workers the
	// current project's framework declares, so a worker added to the store gets
	// its own commands without a binary release. Building them reads the
	// definition from disk and may refresh it from the store, so an invocation
	// that already matches a registered command never pays for it.
	if cli.WantsFrameworkWorkerCmds(root, os.Args[1:]) {
		for _, cmd := range cli.NewFrameworkWorkerCmds() {
			root.AddCommand(cmd)
		}
	}

	// Plugins register after every built-in, framework worker commands included,
	// so a plugin can never shadow one.
	cli.AddPluginCommands(root)

	maybeDispatchVendorBin(root)

	if err := root.Execute(); err != nil {
		// Only print errors the command didn't already show the user via a
		// feedback Fail line, so the same failure never appears twice.
		if !feedback.AlreadyShown(err) {
			feedback.Fail(err)
		}
		os.Exit(1)
	}
}

// maybeDispatchVendorBin rewrites os.Args to invoke the hidden `vendor-bin`
// subcommand when the first positional arg doesn't match any registered cobra
// command but does match an executable in the project's `vendor/bin` directory.
// Real lerd commands always win — this only kicks in for unknown names.
func maybeDispatchVendorBin(root *cobra.Command) {
	if len(os.Args) < 2 {
		return
	}
	first := os.Args[1]
	if first == "" || strings.HasPrefix(first, "-") {
		return
	}
	if isKnownCommand(root, first) {
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	if !cli.VendorBinExists(cwd, first) && !cli.HasVendorBinTool(cwd, first) {
		if err := cli.MissingVendorBin(cwd, first); err != nil {
			feedback.Fail(err)
			os.Exit(1)
		}
		return
	}
	rest := os.Args[2:]
	newArgs := make([]string, 0, len(rest)+3)
	newArgs = append(newArgs, os.Args[0], "vendor-bin", first)
	newArgs = append(newArgs, rest...)
	os.Args = newArgs
}

func isKnownCommand(root *cobra.Command, name string) bool {
	for _, c := range root.Commands() {
		if c.Name() == name {
			return true
		}
		for _, a := range c.Aliases {
			if a == name {
				return true
			}
		}
	}
	return false
}

// newServeUICmd returns the serve-ui command.
func newServeUICmd() *cobra.Command {
	return &cobra.Command{
		Use:    "serve-ui",
		Short:  "Start the Lerd UI dashboard server",
		Hidden: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			daemon.TuneRuntime()
			return ui.Start(version.Version)
		},
	}
}

// newDNSCheckCmd returns the dns:check command.
func newDNSCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "dns:check",
		Short: "Check that .test DNS resolution is working (with layered breakdown on failure)",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := config.LoadGlobal()
			if err != nil {
				return err
			}

			tld := dns.ConfiguredTLD()
			if !cfg.DNS.Enabled {
				fmt.Printf("DNS managed externally: lerd-dns is disabled, sites use *.%s.\n", tld)
				return nil
			}

			diag := dns.Diagnose(tld)
			printDNSDiagnostic(os.Stdout, diag)
			if diag.FirstFailure >= 0 {
				os.Exit(1)
			}
			return nil
		},
	}
}

// printDNSDiagnostic writes the human-facing dns:check report for one
// Diagnostic to w. Extracted from newDNSCheckCmd so the renderer (top
// line, marker prefixes, hint-printing on Fail+Warn) can be exercised
// in tests without spawning the CLI process.
func printDNSDiagnostic(w io.Writer, diag dns.Diagnostic) {
	if diag.FirstFailure < 0 {
		fmt.Fprintf(w, "DNS is working: *.%s resolves to 127.0.0.1\n\n", diag.TLD)
	} else {
		fmt.Fprintf(w, "DNS is NOT working for .%s\n\n", diag.TLD)
	}
	for _, s := range diag.Steps {
		marker := "  "
		switch s.Status {
		case dns.StepOK:
			marker = "✓ "
		case dns.StepFail:
			marker = "✗ "
		case dns.StepWarn:
			marker = "! "
		case dns.StepSkip:
			marker = "  "
		}
		if s.Detail != "" {
			fmt.Fprintf(w, "%s%-34s %s\n", marker, s.Name, s.Detail)
		} else {
			fmt.Fprintf(w, "%s%s\n", marker, s.Name)
		}
		if (s.Status == dns.StepFail || s.Status == dns.StepWarn) && s.Hint != "" {
			fmt.Fprintf(w, "    hint: %s\n", s.Hint)
		}
	}
}

// shutdownOnSignal blocks until a termination signal arrives, runs the teardown,
// then cancels the watch loop so the process exits normally rather than being
// killed with containers still writing. Signals after the first are ignored;
// the teardown is already under way.
//
// A signal alone does not mean the machine is going away. `lerd install`,
// `lerd update` and `lerd quit` all stop the watcher too, and both launchd and
// systemd deliver those as the same SIGTERM a logout does. Tearing the whole
// environment down there would stop the containers and the Podman Machine VM in
// the middle of an install, so lerd marks its own stops and we exit quietly.
//
// Only SIGTERM is read as a logout. launchd and systemd never signal a shutdown
// with SIGINT, so the only thing that sends one is a person who ran `lerd watch`
// in a terminal and pressed Ctrl-C, who wants their shell back and not their
// containers and Podman Machine stopped.
//
// A nil quit means this platform has nothing a logout can cost it, so the
// watcher just exits. See lifecycle.TeardownOnLogout.
func shutdownOnSignal(sigs <-chan os.Signal, quit func() error, cancel context.CancelFunc) {
	sig, ok := <-sigs
	if !ok {
		return
	}
	if sig == syscall.SIGINT {
		fmt.Printf("lerd watcher: received %s from a terminal, exiting without teardown\n", sig)
		cancel()
		return
	}
	if quit == nil {
		fmt.Printf("lerd watcher: received %s, exiting\n", sig)
		cancel()
		return
	}
	if config.ConsumeWatcherManagedStop() {
		fmt.Printf("lerd watcher: received %s from lerd itself, exiting without teardown\n", sig)
		cancel()
		return
	}
	fmt.Printf("lerd watcher: received %s, stopping lerd\n", sig)
	if err := quit(); err != nil {
		feedback.Warn("shutdown: %v", err)
	}
	cancel()
}

// newSuperviseCmd returns the command lerd-supervisor runs on macOS: it keeps
// every worker running until launchd or lerd stops it.
func newSuperviseCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "supervise",
		Short:  "Supervise workers (macOS daemon)",
		Hidden: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			if !platform.Current.WorkerSupervisor {
				return fmt.Errorf("lerd supervise runs on macOS only; systemd supervises workers here")
			}
			sigs := make(chan os.Signal, 1)
			signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
			defer signal.Stop(sigs)
			supervisor.Run(sigs)
			return nil
		},
	}
}

// newWatchCmd returns the watch command (used by the watcher systemd service).
func newWatchCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "watch",
		Short:  "Watch parked directories for new projects (daemon)",
		Hidden: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			daemon.TuneRuntime()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			sigChan := make(chan os.Signal, 1)
			signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
			defer signal.Stop(sigChan)
			var quit func() error
			if lifecycle.TeardownOnLogout {
				quit = func() error {
					return lifecycle.ShutdownForLogout(lifecycle.SimpleRunner)
				}
			}
			go shutdownOnSignal(sigChan, quit, cancel)

			if os.Getenv("LERD_DEBUG") != "" {
				watcher.SetLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
					Level: slog.LevelDebug,
				})))
			}

			cfg, err := config.LoadGlobal()
			if err != nil {
				return err
			}

			fmt.Println("Lerd watcher started, monitoring:", cfg.ParkedDirectories)

			if platform.Current.WorkerSupervisor {
				go func() {
					if err := cli.EnsureSupervisor(); err != nil {
						fmt.Printf("[WARN] lerd-supervisor: %v\n", err)
					}
				}()
			}

			go func() {
				if err := watcher.ServePprof(); err != nil {
					fmt.Printf("[WARN] watcher pprof socket: %v\n", err)
				}
			}()

			// Ensure the catch-all default vhost is always present.
			if err := webserver.EnsureDefaultSite(); err != nil {
				fmt.Printf("[WARN] default vhost: %v\n", err)
			}

			// A quadlet written while a host path existed still names it after
			// that path goes, and podman refuses the container rather than
			// skipping the mount, so every site on that version answers 502 in a
			// restart loop. Rewriting drops what is gone; the units retry every
			// two seconds, so they come up on their own from here.
			if stale := podman.StaleQuadletMounts(); len(stale) > 0 {
				fmt.Printf("[WARN] dropping mounts that no longer exist: %s\n", strings.Join(stale, ", "))
				if _, err := podman.HealStaleQuadletMounts(); err != nil {
					fmt.Printf("[WARN] rewriting quadlets: %v\n", err)
				}
			}

			// The provided-env files live on tmpfs, and nothing else refills
			// them after a reboot: systemd brings the sites back up without
			// lerd start. A provider can hang, so it must not hold up readiness.
			go cli.RestoreProvidedEnv()

			// Periodically catch deletions that happen while the watcher is busy.
			go func() {
				for range time.Tick(30 * time.Second) {
					if removeStale(cfg) {
						if err := siteops.FinishSiteRemoval(); err != nil {
							fmt.Printf("[WARN] nginx reload: %v\n", err)
						}
						// Tell the UI and anyone else subscribed that the
						// sites list changed. Without this the browser keeps
						// showing the deleted site until a manual refresh.
						eventbus.Default.Publish(eventbus.KindSites)
					}
				}
			}()

			// Recover worktrees whose UI-driven install crashed mid-flight.
			go func() {
				for range time.Tick(60 * time.Second) {
					rescanWorktreeInstalls()
				}
			}()

			// Deleting a checkout directly leaves git's worktrees/ entry in place,
			// so the watcher below never hears about it and its worker units keep
			// retrying against a directory that has gone. Reconcile on the same
			// cadence instead, so an agent that removes its own worktree costs a
			// restart loop that lasts a minute rather than one that lasts forever.
			go func() {
				for range time.Tick(60 * time.Second) {
					if n := cli.PruneOrphanedWorkers(); n > 0 {
						fmt.Printf("[INFO] pruned %d orphaned worker unit(s) whose worktree was removed\n", n)
					}
				}
			}()

			// Login starts every installed FPM, used or not, and only lerd start,
			// pause and unlink stop the unused ones. Wait a minute so the login's
			// units are up before looking, then stop those no active site needs.
			time.AfterFunc(time.Minute, cli.StopUnusedFPMs)

			// A paused site must do no background work, but a worker can come back
			// behind the pause (an older lerd's idle wake, a hand-run start), so
			// sweep for those on the same cadence.
			go func() {
				for range time.Tick(60 * time.Second) {
					if n := cli.SweepPausedSites(); n > 0 {
						fmt.Printf("[INFO] stopped %d worker(s) left running on a paused site\n", n)
					}
				}
			}()

			// Watch for git worktree additions/removals.
			go func() {
				err := watcher.WatchWorktrees(
					func() []string {
						return mainRepoSitePaths()
					},
					func(sitePath, worktreeName string) {
						if syncWorktree(sitePath, worktreeName, "added", false) {
							if err := webserver.Reload(); err != nil {
								fmt.Printf("[WARN] nginx reload: %v\n", err)
							}
						}
						// Containers resolve a worktree's domains only through this file.
						if err := podman.WriteContainerHosts(); err != nil {
							fmt.Printf("[WARN] container hosts file: %v\n", err)
						}
						// Teach the access feed the new domain now, so the worktree's
						// first request lands in its request timing rather than nowhere.
						watcher.RefreshWorktreeIndex()
						emitWorktreeEvent(plugins.EventWorktreeAdded, sitePath, worktreeName)
					},
					func(sitePath, worktreeName string) {
						if syncWorktree(sitePath, worktreeName, "changed", true) {
							if err := webserver.Reload(); err != nil {
								fmt.Printf("[WARN] nginx reload: %v\n", err)
							}
							eventbus.Default.Publish(eventbus.KindSites)
						}
						watcher.RefreshWorktreeIndex()
					},
					func(sitePath, worktreeName string) {
						defer watcher.RefreshWorktreeIndex()
						site, err := config.FindSiteByPath(sitePath)
						if err != nil {
							return
						}
						// Cleanup order on plain `git worktree remove`:
						// stop per-worktree worker units first so they
						// don't restart-loop against the deleted dir, then
						// vhost (URL stops resolving), then LAN share.
						// Isolated databases are intentionally NOT dropped
						// here — `lerd worktree remove` prompts the user
						// about the DB explicitly, and the daemon's
						// startup scanWorktrees pass catches any orphans
						// left by direct git users.
						if worktreeName != "" {
							if err := cli.StopAllWorkersForWorktree(site.Name, worktreeName); err != nil {
								fmt.Printf("[WARN] stopping worktree workers for %s/%s: %v\n", site.Name, worktreeName, err)
							}
							if err := config.ReleaseWorktreeHostPort(site.Name, worktreeName); err != nil {
								fmt.Printf("[WARN] releasing worktree port for %s/%s: %v\n", site.Name, worktreeName, err)
							}
						}
						if cleanupWorktreeVhosts(site) {
							if err := webserver.Reload(); err != nil {
								fmt.Printf("[WARN] nginx reload: %v\n", err)
							}
						}
						if err := podman.WriteContainerHosts(); err != nil {
							fmt.Printf("[WARN] container hosts file: %v\n", err)
						}
						cli.DropOrphanedWorktreeLANShares(site, liveBranchesForSite(site))
						refreshFrankenPHPWorktreeMounts(site)
						emitWorktreeEvent(plugins.EventWorktreeRemoved, sitePath, worktreeName)
					},
				)
				if err != nil {
					fmt.Printf("[WARN] worktree watcher: %v\n", err)
				}
			}()

			// Watch DNS health and re-apply resolver config if .test breaks.
			go watcher.WatchDNS(30*time.Second, cfg.DNS.TLD)

			// Watch host gateway reachability. A laptop that changes networks
			// (home wifi → coffee shop → mobile hotspot) ends up with a stale
			// LAN IP for host.containers.internal in the shared /etc/hosts,
			// and Xdebug silently times out until the next lerd start. The
			// watcher verifies the current entry every tick and reprobes
			// only when it stops responding. On a change, host-proxy vhosts
			// (which bake the gateway IP into proxy_pass on Linux) are
			// regenerated so they don't point at the old, now-dead address.
			watcher.OnGatewayIPChange = cli.RegenerateHostProxyVhostsOnGatewayChange
			watcher.RepointStaleHostProxy = cli.RepointStaleHostProxySites
			go watcher.WatchHostGateway(30*time.Second, nil)

			// Restart a running dev server after its packages are installed again,
			// from the dashboard or a terminal: npm ci deletes the config it runs on.
			go watcher.WatchDevServerInstalls(10 * time.Second)

			// Re-apply the reload watcher's poll cadence when the machine is
			// plugged in or unplugged. The interval is baked into a worker's
			// unit and read once at watcher startup, so an unplugged laptop
			// would otherwise keep polling at the mains rate. No-op where the
			// reload watcher doesn't have to poll.
			go watcher.WatchPower(30 * time.Second)

			// Turn streaming mode on while the screen is shared, for users who
			// opted in. Returns at once on hosts without PipeWire.
			go watcher.WatchScreenShare(10 * time.Second)

			// Hand lerd's ports between users of one machine, for those who
			// opted in with lerd multi-user enable.
			go watcher.WatchSeat(5 * time.Second)

			// Reclaim orphaned lerd images (safe tier) on a slow daily cadence,
			// so rebuild leftovers and stale base images don't pile up. Gated by
			// the auto_cleanup config; never touches service images (--deep).
			go watcher.WatchCleanup(time.Hour)

			// A lerd killed outright leaves its container commands running.
			go watcher.WatchExecGuard(time.Minute)

			// Keep the cached framework store index fresh so offline detection and
			// listing resolve the full catalogue without a network round trip.
			go store.WatchIndex(6 * time.Hour)

			// Cache the mark of every preset the service store publishes, so the
			// discovery grid draws a service's own logo before it is installed, and
			// re-read the definition of every service already installed here.
			go store.WatchServiceStore(6 * time.Hour)

			// Idle-suspend: suspends/resumes workers by activity. The whole session,
			// including the source-file watcher passed here, only runs while the
			// feature is enabled; off, the watcher only binds the control socket.
			watcher.StartIdle(
				func() { notifyLerdUI("idle") },
				func(stop <-chan struct{}) error {
					return watcher.WatchSourceFiles(
						func() []watcher.SourceTarget {
							reg, err := config.LoadSites()
							if err != nil {
								return nil
							}
							var targets []watcher.SourceTarget
							for _, s := range reg.Sites {
								if s.Ignored || s.Paused {
									continue
								}
								fw, _ := config.GetFrameworkForDir(s.Framework, s.Path)
								if dirs := config.SourceWatchRoots(fw, s.Path); len(dirs) > 0 {
									targets = append(targets, watcher.SourceTarget{Key: s.Name, Dirs: dirs})
								}
								wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
								for _, wt := range wts {
									key := s.Name + "/" + config.WorktreeUnitSlug(filepath.Base(wt.Path))
									if dirs := config.SourceWatchRoots(fw, wt.Path); len(dirs) > 0 {
										targets = append(targets, watcher.SourceTarget{Key: key, Dirs: dirs})
									}
								}
							}
							return targets
						},
						5*time.Second,
						activityping.Site,
						stop,
					)
				},
			)

			// Take the scheduled database snapshots of every site the
			// automatic-snapshot policy covers, and prune what retention has
			// expired. Off unless the user turns it on; the hourly tick only
			// decides whether the configured schedule is due. Started after the
			// idle engine exists, since its first pass may have to wake a
			// sleeping database through it.
			go watcher.WatchAutoSnapshot(time.Hour)

			// Watch key site config files and signal queue:restart on change.
			go func() {
				var instances cli.InstanceWatch
				var projects cli.ProjectWatch
				err := watcher.WatchSiteFiles(
					func() []string {
						reg, err := config.LoadSites()
						if err != nil {
							return nil
						}
						paths := make([]string, 0, len(reg.Sites))
						for _, s := range reg.Sites {
							if !s.Ignored {
								paths = append(paths, s.Path)
								instances.Seed(s)
							}
						}
						return append(paths, projects.Roots()...)
					},
					2*time.Second,
					func(sitePath string) {
						// An edit to a project's apps: applies as lerd link at its root would.
						if changed, err := projects.Apply(sitePath); err != nil {
							fmt.Printf("[WARN] applying the apps of the project at %s: %v\n", sitePath, err)
						} else if changed {
							eventbus.Default.Publish(eventbus.KindSites)
						}
						site, err := config.FindSiteByPath(sitePath)
						if err != nil {
							return
						}
						siteChanged := false

						// Custom container and host-proxy sites don't use PHP/Node
						// version detection — skip re-detection to avoid overwriting
						// the empty values with defaults.
						if !site.IsCustomContainer() && !site.IsHostProxy() {
							// Re-detect PHP version in case .lerd.yaml or .php-version changed.
							// A paused site's PHP may be uninstalled; resuming settles it.
							if !site.Paused {
								phpMin, phpMax := "", ""
								if site.Framework != "" {
									if fw, fwOk := config.GetFrameworkForDir(site.Framework, sitePath); fwOk {
										phpMin, phpMax = fw.PHP.Min, fw.PHP.Max
									}
								}
								detected := phpDet.DetectVersionKeeping(sitePath, phpMin, phpMax, site.PHPVersion)
								if !acceptDetectedPHP(site.Name, site.PHPVersion, detected, phpDet.IsInstalled, os.Stdout) {
									detected = site.PHPVersion
								}
								if detected != site.PHPVersion {
									fmt.Printf("PHP version changed for %s: %s -> %s\n", site.Name, site.PHPVersion, detected)
									site.PHPVersion = detected
									siteChanged = true
									_ = webserver.ApplySite(*site)
									if err := webserver.Reload(); err != nil {
										fmt.Printf("[WARN] nginx reload after php version change for %s: %v\n", site.Name, err)
									}
								}
							}

							// Re-detect Node version in case .lerd.yaml or a Node version file changed.
							if detected, detErr := nodeDet.DetectVersion(sitePath); detErr == nil && detected != site.NodeVersion {
								fmt.Printf("Node version changed for %s: %s -> %s\n", site.Name, site.NodeVersion, detected)
								site.NodeVersion = detected
								siteChanged = true
							}
						}

						if siteChanged {
							_ = config.AddSite(*site)
						}
						// A pull can add a service to .lerd.yaml; start it and point the env at it.
						if applied := cli.WirePulledServices(site); len(applied) > 0 {
							fmt.Printf("Wired new services for %s: %s\n", site.Name, strings.Join(applied, ", "))
							eventbus.Default.Publish(eventbus.KindSites)
						}
						// A pull can add, remove or rename an instance; apply it as lerd instance add and remove do.
						if changed, err := instances.Apply(site); err != nil {
							fmt.Printf("[WARN] applying the instances of %s: %v\n", site.Name, err)
						} else if changed {
							eventbus.Default.Publish(eventbus.KindSites)
						}
						if err := cli.QueueRestartForSite(site.Name, sitePath, site.PHPVersion); err != nil {
							fmt.Printf("[WARN] queue restart for %s: %v\n", site.Name, err)
						}
						announceSiteFilesChanged()
					},
				)
				if err != nil {
					fmt.Printf("[WARN] site file watcher: %v\n", err)
				}
			}()

			// Goroutines are live; tell systemd we're ready so Type=notify
			// unit starts unblock for any dependent startup sequence
			// (lerd-ui, lerd-tray, test harnesses), then reconcile.
			notifyReadyThenScan(lerdSystemd.NotifyReady, func() { bootScan(cfg) })

			parked := func() []string {
				if c, err := config.LoadGlobal(); err == nil {
					return c.ParkedDirectories
				}
				return cfg.ParkedDirectories
			}
			return watcher.Watch(ctx, parked, func(projectPath string) {
				fmt.Printf("New project detected: %s\n", projectPath)
				registered, err := cli.RegisterProject(projectPath, cfg)
				if err != nil {
					fmt.Printf("[WARN] registering %s: %v\n", projectPath, err)
				} else if registered {
					if err := webserver.Reload(); err != nil {
						fmt.Printf("[WARN] nginx reload: %v\n", err)
					}
					eventbus.Default.Publish(eventbus.KindSites)
				}
			}, func(removedPath string) {
				site, err := config.FindSiteByPath(removedPath)
				if err != nil {
					return // not a registered site
				}
				fmt.Printf("Project deleted: %s (%s)\n", site.Name, removedPath)
				_ = siteops.UnlinkSiteCore(site, nil)
				eventbus.Default.Publish(eventbus.KindSites)
			})
		},
	}
}

// mainRepoSitePaths returns the paths of non-ignored sites whose .git is a directory.
// liveBranchesForSite returns the set of sanitized branches that currently
// have a worktree on disk for the given site. Used by the watcher's
// onRemoved hook so it can hand the live set to the LAN-cleanup helper.
func liveBranchesForSite(site *config.Site) map[string]bool {
	out := map[string]bool{}
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return out
	}
	for _, w := range wts {
		out[w.Branch] = true
	}
	return out
}

// emitWorktreeEvent tells plugins about a worktree of a linked site. worktree
// is git's name for it, the directory under .git/worktrees.
func emitWorktreeEvent(event, sitePath, worktree string) {
	site, err := config.FindSiteByPath(sitePath)
	if err != nil {
		return
	}
	payload := plugins.SitePayload(site)
	payload["worktree"] = worktree
	plugins.Emit(event, payload)
}

func mainRepoSitePaths() []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var paths []string
	for _, s := range reg.Sites {
		if s.Ignored {
			continue
		}
		if gitpkg.IsMainRepo(s.Path) {
			paths = append(paths, s.Path)
		}
	}
	return paths
}

// notifyReadyThenScan signals watcher readiness and then runs the boot scan in
// the background. The order matters: the scan provisions worktrees, composer
// install included, and that has no duration worth guessing at, while `lerd
// watch` runs under a Type=notify unit with a start timeout. Signalling first
// leaves a slow install as a slow install, instead of a SIGTERM before
// readiness and a restart that begins the same install from scratch.
func notifyReadyThenScan(notifyReady, scan func()) {
	notifyReady()
	go scan()
}

// bootScan is the watcher's one-shot reconciliation: register projects parked
// while it was down, drop sites whose directory has gone, and provision the
// worktrees found on disk. Nothing here is a precondition for serving, so it
// runs off the startup path; the periodic passes cover whatever it misses.
func bootScan(cfg *config.GlobalConfig) {
	reloadNeeded := false
	for _, dir := range cfg.ParkedDirectories {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			registered, err := cli.RegisterProject(filepath.Join(dir, entry.Name()), cfg)
			if err != nil {
				fmt.Printf("[WARN] %s: %v\n", entry.Name(), err)
			} else if registered {
				reloadNeeded = true
			}
		}
	}

	// Remove stale sites (deleted while we were offline or during the scan above).
	if removeStale(cfg) {
		if err := siteops.FinishSiteRemoval(); err != nil {
			fmt.Printf("[WARN] nginx reload: %v\n", err)
		}
	}

	// Generate vhosts for any existing worktrees. The heavy per-worktree work
	// comes back as deferred jobs so the reload below, and with it every
	// worktree subdomain, does not queue behind the first composer install.
	provision, generated := scanWorktrees()
	if generated {
		reloadNeeded = true
	}

	if reloadNeeded {
		if err := webserver.Reload(); err != nil {
			fmt.Printf("[WARN] nginx reload: %v\n", err)
		}
	}

	gitpkg.ResetJSInstallFailures()
	runProvisioning(provision, worktreeProvisionLimit())
}

// maxProvisionSlots caps how many worktrees are provisioned at once however
// many cores the machine has. Past a handful the wait is the network and the
// package caches rather than the CPU, so more installs only compete.
const maxProvisionSlots = 4

// provisionSlots is how many worktrees a machine with numCPU cores provisions
// at once. A composer install and a JS install each saturate a core, and this
// runs unattended at daemon start, so two cores are left for the rest of the
// machine: the daemons, the containers serving every other site, and whatever
// the user is in the middle of. A machine too small to spare them runs one.
func provisionSlots(numCPU int) int {
	return max(1, min(numCPU-2, maxProvisionSlots))
}

func worktreeProvisionLimit() int {
	return provisionSlots(runtime.NumCPU())
}

// runProvisioning runs the deferred half of the boot scan, at most limit jobs
// at a time. Worktrees are independent of one another, so the scan that used to
// take one install after another now takes as long as the slowest few.
func runProvisioning(jobs []func(), limit int) {
	if limit < 1 {
		limit = 1
	}
	slots := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, job := range jobs {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			job()
		}()
	}
	wg.Wait()
}

// scanWorktrees generates vhosts for all existing worktrees across all
// main-repo sites, and returns the provisioning each one still needs alongside
// whether any vhost was generated. Writing every vhost first is what keeps a
// repo's last worktree from 404ing for as long as all the earlier installs
// take: routing needs nothing but the vhost, so nothing that serving does not
// depend on runs before the whole set is written.
func scanWorktrees() ([]func(), bool) {
	reg, err := config.LoadSites()
	if err != nil {
		return nil, false
	}
	// Per-worktree worker units whose checkout is gone, once for the whole
	// install rather than per site, since one detection pass covers every unit.
	// The watcher's onRemoved hook only fires when git's own worktrees/ entry
	// disappears, so a checkout deleted directly leaves a unit that restart-loops
	// on a missing WorkingDirectory until something reconciles it. This is that
	// something, which is also what recovers an install already stuck that way.
	if n := cli.PruneOrphanedWorkers(); n > 0 {
		fmt.Printf("[INFO] pruned %d orphaned worker unit(s) whose worktree was removed\n", n)
	}

	generated := false
	var provision []func()
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused {
			continue
		}
		// Catch up on isolated-DB cleanup for any worktree removed while
		// the watcher was offline (event-driven cleanup needs fsnotify).
		site := s
		cli.DropOrphanedWorktreeDBs(&site)
		refreshFrankenPHPWorktreeMounts(&site)
		worktrees, err := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		if err != nil {
			continue
		}
		// Drop any *.<site>.conf vhost that doesn't correspond to a live
		// worktree any more — branch renames and detached→named transitions
		// leave the previous name behind, and that orphan still routes to
		// the same checkout, masking the new vhost.
		if len(removeStaleWorktreeVhosts(&site, worktrees)) > 0 {
			generated = true
		}
		releaseRemovedWorktreeHostState(site, worktrees)
		if len(worktrees) > 0 {
			if err := webserver.RefuseWorktree(site); err != nil {
				fmt.Printf("[WARN] worktrees of %s not served: %v\n", site.Name, err)
				continue
			}
		}
		if len(worktrees) == 0 {
			// A plain secured site never hits the worktree reissue below, so
			// self-heal its leaf cert here: EnsureCert reuses a still-valid one
			// and only reissues when it's aging, missing, or unparseable.
			if s.Secured {
				if err := certs.EnsureCert(s); err != nil {
					fmt.Printf("[WARN] ensure cert for %s: %v\n", s.PrimaryDomain(), err)
				}
			}
			continue
		}
		// Reissue once per site so the cert covers the wildcard SAN for every
		// worktree even after a daemon restart that picked up worktrees added
		// before the wildcard-SAN feature shipped.
		if s.Secured {
			if reissueErr := certs.ReissueCertForWorktree(s); reissueErr != nil {
				fmt.Printf("[WARN] reissue cert for %s: %v\n", s.PrimaryDomain(), reissueErr)
			}
		}
		for _, wt := range worktrees {
			// Host-proxy sites mirror the parent dev command on a per-worktree
			// port behind the worktree domain; no PHP vhost or framework workers.
			if site.IsHostProxy() {
				if err := cli.GenerateHostProxyWorktreeVhost(site, wt.Path, wt.Domain); err != nil {
					fmt.Printf("[WARN] worktree host-proxy for %s: %v\n", wt.Domain, err)
					continue
				}
				fmt.Printf("Worktree vhost: %s -> %s (host proxy)\n", wt.Branch, wt.Domain)
			} else {
				// Inheritance is intentionally NOT run on the boot rescan: it only
				// fires on genuine creation (the "added" watcher event in
				// syncWorktree). Re-seeding here would resurrect an override the
				// user deliberately reset, on every daemon restart.
				// A worktree can pin its own PHP version, and the vhost has to
				// name that version's FPM container or the branch is served by
				// the parent's PHP.
				effectivePHP := config.WorktreePHPVersion(wt.Path, s.PHPVersion)
				if err := webserver.ApplyWorktree(wt.Domain, wt.Path, effectivePHP, s.PrimaryDomain(), s.Name, wt.Branch, s.Secured); err != nil {
					fmt.Printf("[WARN] worktree vhost for %s: %v\n", wt.Domain, err)
					continue
				}
				fmt.Printf("Worktree vhost: %s -> %s\n", wt.Branch, wt.Domain)
			}
			generated = true
			provision = append(provision, func() { provisionWorktree(site, wt) })
		}
	}
	return provision, generated
}

// provisionWorktree is the part of a worktree's boot reconcile that its vhost
// does not wait on: the dependency install, the isolated database, and the
// workers, in that order because each one needs what the previous put in place.
// The vhost is already written and reloaded by the time this runs.
func provisionWorktree(site config.Site, wt gitpkg.Worktree) {
	seedWorktreeSQLite(&site, wt)
	// Skip the install when the UI/CLI holds the cross-process lock: it is
	// running composer/npm install with streamed output and would race the
	// watcher's vendor seed otherwise.
	if release, ok, _ := gitpkg.TryLockInstall(wt.Path); ok {
		gitpkg.EnsureWorktreeDeps(site.Path, wt.Path, wt.Domain, site.Secured, nil)
		release()
	}
	// Provision the isolated DB for a worktree that committed db_isolated: true
	// but was never run through `lerd worktree add` (e.g. linked with the
	// worktree already present). No-op otherwise.
	if created, err := cli.EnsureWorktreeIsolatedDB(&site, wt.Branch, wt.Path); err != nil {
		fmt.Printf("[WARN] isolated DB for worktree %s: %v\n", wt.Branch, err)
	} else if created {
		fmt.Printf("Worktree DB: created isolated database for %s\n", wt.Branch)
	}
	if site.IsHostProxy() {
		if err := cli.RestoreHostProxyWorktreeServer(site, wt.Path); err != nil {
			fmt.Printf("[WARN] worktree dev server for %s: %v\n", wt.Domain, err)
		}
		return
	}
	// Per-worktree host workers (e.g. vite) need to be (re)started at daemon
	// boot too, not just when fsnotify fires onAdded. Without this, units
	// stopped during downtime never come back.
	cli.AutoStartOptedInWorktreeWorkers(&site, wt.Path, config.WorktreePHPVersion(wt.Path, site.PHPVersion))
}

func seedWorktreeSQLite(site *config.Site, wt gitpkg.Worktree) {
	if seeded, err := cli.SeedWorktreeSQLite(site, wt.Path); err != nil {
		fmt.Printf("[WARN] SQLite database for worktree %s: %v\n", wt.Branch, err)
	} else if seeded {
		fmt.Printf("Worktree DB: copied the SQLite database into %s\n", wt.Branch)
	}
}

// rescanWorktreeInstalls re-runs EnsureWorktreeDeps for any worktree whose
// composer/JS install never completed. Covers the case where the UI's
// streamed install crashed between `git worktree add` and EnsureWorktreeDeps
// (the watcher's onAdded already fired and skipped because the UI held the
// install lock at the time).
func rescanWorktreeInstalls() {
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	// Each pass gets a clean slate: a lockfile the user has fixed since the last
	// one, or one whose install only failed on an unreachable registry, is due
	// another attempt.
	gitpkg.ResetJSInstallFailures()
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused || !gitpkg.IsMainRepo(s.Path) {
			continue
		}
		wts, err := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		if err != nil {
			continue
		}
		for _, wt := range wts {
			if !gitpkg.NeedsInstall(wt.Path) {
				continue
			}
			release, ok, _ := gitpkg.TryLockInstall(wt.Path)
			if !ok {
				continue
			}
			fmt.Printf("Rescan: re-running install for %s (%s)\n", wt.Branch, wt.Path)
			gitpkg.EnsureWorktreeDeps(s.Path, wt.Path, wt.Domain, s.Secured, nil)
			release()
		}
	}
}

func syncWorktree(sitePath, worktreeName, action string, pruneStale bool) bool {
	site, err := config.FindSiteByPath(sitePath)
	if err != nil {
		return false
	}
	if site.Paused {
		return false
	}
	// A plain git worktree add reaches here without the refusal lerd's own add gives.
	if err := webserver.RefuseWorktree(*site); err != nil {
		fmt.Printf("[WARN] worktree %s not served: %v\n", worktreeName, err)
		return false
	}
	worktrees, err := gitpkg.DetectWorktrees(sitePath, site.PrimaryDomain())
	if err != nil {
		return false
	}
	if pruneStale {
		removeStaleWorktreeVhosts(site, worktrees)
	}
	for _, wt := range worktrees {
		if wt.Name != worktreeName {
			continue
		}
		// Ahead of the install so the site answers its first request. Only on
		// creation: a database the user deleted from the worktree stays deleted.
		if shouldProvisionWorktreeDBOnSync(action) {
			seedWorktreeSQLite(site, wt)
		}
		// Skip the install when the UI/CLI holds the cross-process lock:
		// it is running composer/npm install with streamed output and
		// would race the watcher's vendor seed otherwise.
		if release, ok, _ := gitpkg.TryLockInstall(wt.Path); ok {
			// A new worktree gets its own attempt; a checkout in one keeps
			// the memo, so a failing install is not rerun on every HEAD write.
			if action == "added" {
				gitpkg.EnsureNewWorktreeDeps(sitePath, wt.Path, wt.Domain, site.Secured, nil)
			} else {
				gitpkg.EnsureWorktreeDeps(sitePath, wt.Path, wt.Domain, site.Secured, nil)
			}
			release()
		}
		// Provision the isolated DB for a worktree that committed
		// db_isolated: true but was never run through `lerd worktree add`.
		// Gated to genuine creation like the worker/nginx seeding below: on
		// "changed" (a commit/checkout) an already-provisioned worktree would
		// no-op anyway, and a misconfigured one would re-warn on every HEAD
		// write. The boot rescan catches worktrees that opt in while offline.
		if shouldProvisionWorktreeDBOnSync(action) {
			if created, err := cli.EnsureWorktreeIsolatedDB(site, wt.Branch, wt.Path); err != nil {
				fmt.Printf("[WARN] isolated DB for worktree %s: %v\n", wt.Branch, err)
			} else if created {
				fmt.Printf("Worktree DB: created isolated database for %s\n", wt.Branch)
			}
		}
		// Host-proxy worktrees run their own dev server behind the worktree
		// domain; wire that instead of a PHP vhost + framework workers.
		if site.IsHostProxy() {
			// A HEAD write keeps the checkout and its port, so only creation starts a dev server.
			setup := setupHostProxyWorktree
			if !shouldAutoStartWorkersOnSync(action) {
				setup = cli.GenerateHostProxyWorktreeVhost
			}
			if err := setup(*site, wt.Path, wt.Domain); err != nil {
				fmt.Printf("[WARN] worktree host-proxy for %s: %v\n", wt.Domain, err)
				return false
			}
			if site.Secured {
				if reissueErr := certs.ReissueCertForWorktree(*site); reissueErr != nil {
					fmt.Printf("[WARN] reissue cert for worktree %s: %v\n", wt.Domain, reissueErr)
				}
			}
			fmt.Printf("Worktree %s: %s -> %s (host proxy)\n", action, wt.Branch, wt.Domain)
			return true
		}
		effectivePHP := config.WorktreePHPVersion(wt.Path, site.PHPVersion)
		vhostErr := webserver.ApplyWorktree(wt.Domain, wt.Path, effectivePHP, site.PrimaryDomain(), site.Name, wt.Branch, site.Secured)
		if site.Secured {
			if reissueErr := certs.ReissueCertForWorktree(*site); reissueErr != nil {
				fmt.Printf("[WARN] reissue cert for worktree %s: %v\n", wt.Domain, reissueErr)
			}
		}
		if vhostErr != nil {
			fmt.Printf("[WARN] worktree vhost for %s: %v\n", wt.Domain, vhostErr)
			return false
		}
		// Seed the worktree's override from the main branch's, but only on
		// genuine creation ("added"). On "changed" (a commit/checkout in the
		// worktree) re-seeding would undo a deliberate reset of the override.
		if shouldInheritNginxOnSync(action) {
			_ = siteops.InheritCustomNginxConfig(site.PrimaryDomain(), wt.Domain)
		}
		fmt.Printf("Worktree %s: %s -> %s\n", action, wt.Branch, wt.Domain)
		if shouldProvisionWorktreeDBOnSync(action) {
			cli.RefreshInstanceValues(site)
		}

		if shouldAutoStartWorkersOnSync(action) {
			cli.AutoStartOptedInWorktreeWorkers(site, wt.Path, effectivePHP)
		}

		return true
	}
	return false
}

// releaseRemovedWorktreeHostState forgets the host-proxy port and started mark
// of each worktree removed while the watcher was down.
func releaseRemovedWorktreeHostState(site config.Site, worktrees []gitpkg.Worktree) {
	for _, base := range site.WorktreeHostStarted {
		if !slices.ContainsFunc(worktrees, func(wt gitpkg.Worktree) bool { return filepath.Base(wt.Path) == base }) {
			if err := config.ReleaseWorktreeHostPort(site.Name, base); err != nil {
				fmt.Printf("[WARN] releasing worktree port %s/%s: %v\n", site.Name, base, err)
			}
		}
	}
}

// setupHostProxyWorktree is a seam so tests see which syncs start a dev server.
var setupHostProxyWorktree = cli.SetupHostProxyWorktree

// "changed" fires on every HEAD write (commit, checkout, rebase);
// worktree path is stable so existing units need no kick. Resurrecting
// them clobbered user stops — issue #375.
func shouldAutoStartWorkersOnSync(action string) bool {
	return action == "added"
}

// shouldProvisionWorktreeDBOnSync gates isolated-DB creation to genuine
// worktree creation. On "changed" an already-isolated worktree is a registry
// no-op, and a worktree that can't isolate (no lerd-managed parent DB) would
// otherwise log a warning on every commit/checkout. The boot rescan still
// picks up worktrees that opted in while the watcher was offline.
func shouldProvisionWorktreeDBOnSync(action string) bool {
	return action == "added"
}

// shouldInheritNginxOnSync gates one-time inheritance of the main branch's
// nginx override to genuine worktree creation. On "changed" (or the boot
// rescan) the worktree override may have been deliberately reset, so re-seeding
// it would silently resurrect config the user removed.
func shouldInheritNginxOnSync(action string) bool {
	return action == "added"
}

// refreshFrankenPHPWorktreeMounts drops a removed worktree's mount from a
// FrankenPHP site's quadlet. The container runs on, but its next start would
// fail on the missing source and take the main site down with it.
func refreshFrankenPHPWorktreeMounts(site *config.Site) {
	if !site.IsFrankenPHP() {
		return
	}
	if _, err := podman.RefreshFrankenPHPQuadlet(*site); err != nil {
		fmt.Printf("[WARN] refreshing %s worktree mounts: %v\n", podman.FrankenPHPContainerName(site.Name), err)
	}
}

// cleanupWorktreeVhosts drops the vhost, nginx override and certificate name of
// every worktree no longer on disk. Survivors are left as they are: theirs may
// be a proxy vhost or a paused page, which a rebuild here would lose.
func cleanupWorktreeVhosts(site *config.Site) bool {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		fmt.Printf("[WARN] reading worktrees of %s: %v\n", site.PrimaryDomain(), err)
		return false
	}
	removed := removeStaleWorktreeVhosts(site, worktrees)
	for _, domain := range removed {
		_ = siteops.RemoveCustomNginxConfig(domain)
	}
	// Shrink the cert SAN list to just the surviving worktrees so removed
	// branches drop their wildcard SAN.
	if site.Secured {
		if err := certs.ReissueCertForWorktree(*site); err != nil {
			fmt.Printf("[WARN] reissue cert for %s: %v\n", site.PrimaryDomain(), err)
			return len(removed) > 0
		}
		return true
	}
	return len(removed) > 0
}

// removeStaleWorktreeVhosts removes the site's worktree vhosts that match none
// of worktrees, and the instances' values for them, and returns their domains.
func removeStaleWorktreeVhosts(site *config.Site, worktrees []gitpkg.Worktree) []string {
	keep := make([]string, len(worktrees))
	for i, wt := range worktrees {
		keep[i] = wt.Domain
	}
	removed := siteops.RemoveWorktreeVhosts(site.PrimaryDomain(), keep...)
	if len(removed) > 0 {
		cli.RefreshInstanceValues(site)
	}
	return removed
}

// removeStale removes registered sites whose paths no longer exist on disk.
// Covers both parked-dir projects (caught by the fast fsnotify path when it
// fires) and manually site_link'd projects outside any park. Returns true if
// any sites were removed so the caller can reload nginx and publish events.
//
//nolint:unparam // cfg reserved for future per-park gating
func removeStale(_ *config.GlobalConfig) bool {
	reg, err := config.LoadSites()
	if err != nil {
		return false
	}

	removed := false
	for _, site := range reg.Sites {
		if site.Ignored {
			continue
		}
		if _, statErr := os.Stat(site.Path); os.IsNotExist(statErr) {
			fmt.Printf("Removing stale site: %s (%s)\n", site.Name, site.Path)
			s := site
			// Same teardown an explicit unlink performs, so a deleted project
			// leaves nothing behind: its workers, per-site container, certs,
			// shares and recorded state all go with the registry entry. The
			// install-wide tail is batched by the caller.
			siteops.TeardownSite(&s, nil)
			removed = true
		}
	}
	return removed
}

// acceptDetectedPHP reports whether the watcher may move a site onto the PHP
// version its files now ask for. A version with no FPM container would leave
// the vhost pointing at nothing, so the site keeps what it is served with and
// the install is left to lerd link, which builds it first.
func acceptDetectedPHP(site, current, detected string, installed func(string) bool, w io.Writer) bool {
	if detected == current || installed(detected) {
		return true
	}
	fmt.Fprintf(w, "[WARN] %s asks for PHP %s, which is not installed; still serving %s (run lerd link to install it)\n", site, detected, current)
	return false
}

// notifyUI is notifyLerdUI, swappable for tests.
var notifyUI = notifyLerdUI

// announceSiteFilesChanged tells both the watcher's own subscribers and lerd-ui
// that a site's files changed. The event bus is per process, so without the
// POST an open dashboard only saw a new composer package, and the service it
// suggests, once its snapshot expired.
func announceSiteFilesChanged() {
	eventbus.Default.Publish(eventbus.KindSites)
	notifyUI("sites")
}
