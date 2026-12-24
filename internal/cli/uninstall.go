package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/desktopapp"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	"github.com/spf13/cobra"
)

// NewUninstallCmd returns the uninstall command.
func NewUninstallCmd() *cobra.Command {
	var force, keepData bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove Lerd and all its components",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runUninstall(force, keepData)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompts and remove everything, data included")
	cmd.Flags().BoolVar(&keepData, "keep-data", false, "Skip confirmation prompts but keep config, databases and images for a later reinstall")
	return cmd
}

// uninstallPlan is what an uninstall removes beyond lerd itself.
type uninstallPlan struct {
	removeData, removeMCP, removeMkcertCA, purgeImages, removeDesktopApp bool
	// restoreEnvs are the project paths whose pre-lerd env file goes back.
	restoreEnvs []string
}

// uninstallPlanFor settles the plan from the flags, asking only when neither
// says what to do. A refusal is an error so a script never reads it as done.
func uninstallPlanFor(force, keepData bool) (uninstallPlan, error) {
	if keepData {
		return uninstallPlan{removeMCP: true, removeMkcertCA: true}, nil
	}
	if force {
		return uninstallPlan{removeData: true, removeMCP: true, removeMkcertCA: true, purgeImages: true, removeDesktopApp: desktopAppInstalled()}, nil
	}
	if !feedback.Confirm("This will stop all containers and remove lerd. Continue?", false) {
		return uninstallPlan{}, fmt.Errorf("uninstall aborted")
	}
	return uninstallPlan{
		removeData:       confirmRemoveData(),
		removeMCP:        confirmRemoveMCPIntegration(),
		removeMkcertCA:   confirmRemoveMkcertCA(),
		purgeImages:      confirmPurgeLerdImages(),
		removeDesktopApp: desktopAppInstalled() && confirmRemoveDesktopApp(),
		restoreEnvs:      confirmRestoreEnvs(),
	}, nil
}

func runUninstall(force, keepData bool) error {
	feedback.Begin()
	feedback.Line("uninstalling lerd")

	plan, err := uninstallPlanFor(force, keepData)
	if err != nil {
		return err
	}
	// Asked once the uninstall is confirmed, while the person is still reading;
	// --force and --keep-data promise no prompts, so only a plain run asks.
	if !force && !keepData {
		offerUninstallFeedback()
	}
	removeData := plan.removeData

	// Global npm packages the npm shim captured into lerd's prefix would
	// silently vanish with the data dir — nobody expects uninstalling a dev
	// tool to take their globals with it. Offer to move them back to the
	// user's own npm before anything is deleted.
	var strandedGlobals []string
	var reinstallNPM string
	if removeData {
		strandedGlobals = nodeGlobalPackages(config.NodeGlobalDir())
		if len(strandedGlobals) > 0 && !force {
			if npm := systemNPMPath(); npm != "" && feedback.Confirm(
				fmt.Sprintf("Reinstall %d global npm package(s) (%s) with your own npm?",
					len(strandedGlobals), formatNodeGlobalsNote(strandedGlobals)), true) {
				reinstallNPM = npm
			}
		}
	}

	removeMCP := plan.removeMCP
	removeMkcertCA := plan.removeMkcertCA
	purgeImages := plan.purgeImages

	// DNS teardown runs outside the step runner because it may prompt for sudo;
	// the lock glyph warns that the password prompt below is expected.
	feedback.Sudo("Removing DNS configuration")
	if err := stopWatcherThenTeardownDNS(podman.StopUnit, unitStopped, dns.Teardown); err != nil {
		return err
	}
	removePortDropIn()
	removeLoopbackRedirect()

	if !removeData {
		_ = config.SetKeptServices(installedDefaultServices(knownServices(), podman.QuadletInstalled))
	}

	step("Stopping containers and services")
	{
		// Use the service manager so this works on both Linux (systemd/quadlet)
		// and macOS (launchd plists).
		stopNativePools(nativephp.ListInstalled(), nativephp.Stop)
		seen := map[string]bool{}
		for _, unit := range services.Mgr.ListContainerUnits("lerd-*") {
			seen[unit] = true
			status, _ := podman.UnitStatus(unit)
			if status == "active" || status == "activating" {
				_ = podman.StopUnit(unit)
			}
			_ = services.Mgr.Disable(unit)
		}
		for _, unit := range services.Mgr.ListServiceUnits("lerd-*") {
			if seen[unit] {
				continue
			}
			status, _ := podman.UnitStatus(unit)
			if status == "active" || status == "activating" {
				_ = podman.StopUnit(unit)
			}
			_ = services.Mgr.Disable(unit)
		}
		for _, unit := range services.Mgr.ListTimerUnits("lerd-*") {
			_ = podman.StopUnit(unit)
			_ = services.Mgr.Disable(unit)
		}
		// Kill any running tray process. The tray may be running standalone
		// (launched from the desktop file or `lerd tray`) without a unit,
		// in which case the unit teardown above misses it.
		killTray()
	}
	ok()

	step("Removing service units")
	removeServiceUnits()
	forgetWorktreeDevServers()
	ok()

	if desktopapp.Path() != "" {
		step("Removing the " + desktopapp.Name + " launcher")
		_ = desktopapp.Remove()
		ok()
	}

	if plan.removeDesktopApp {
		step("Removing the Lerd desktop app")
		if err := removeDesktopApp(removeData); err != nil {
			fmt.Println(feedback.Amber("!"))
			feedback.Note(err.Error())
		} else {
			ok()
		}
	}

	if found, err := removeOmarchyGlance(); found {
		step("Removing the Lerd Glance plugin from the Omarchy bar")
		if err != nil {
			fmt.Println(feedback.Amber("!"))
			feedback.Note("remove it with: omarchy-plugin-remove " + glancePluginID + " --yes")
		} else {
			ok()
		}
	}

	if found, err := removeNoctaliaTemplate(); found {
		step("Removing the Noctalia theme template")
		if err != nil {
			fmt.Println(feedback.Amber("!"))
			feedback.Note(err.Error())
		} else {
			ok()
		}
	}

	if platform.Current.WindowsSide {
		step("Removing lerd from Windows")
		// Data kept for a reinstall keeps the Windows side's place too.
		if !removeData && windowsSideConfigured() {
			if err := rememberWindowsSide(); err != nil {
				fmt.Printf("\n    WARN: could not note the Windows side for a reinstall (%v); run lerd wsl:setup after it\n", err)
			}
		}
		if err := removeWindowsSide(); err != nil {
			fmt.Printf(" %v\n", err)
		} else {
			ok()
		}
	}

	step("Reloading service manager")
	_ = podman.DaemonReloadFn()
	ok()

	step("Removing lerd Podman network")
	_ = podman.RemoveNetwork("lerd")
	ok()

	if purgeImages {
		feedback.Line("purging lerd-built container images")
		removeLerdImages()
	}

	if removeMkcertCA {
		certs.RemoveBrowserTrust()
		removeSystemTrustAnchor()
	}

	if removeMCP {
		feedback.Line("removing MCP integration (global)")
		if home, err := os.UserHomeDir(); err == nil {
			_ = RemoveGlobalAISkills(home, true)
		}
		removeWindowsAIClients(true)
		feedback.Line("removing MCP integration (registered sites)")
		if reg, err := config.LoadSites(); err == nil {
			for _, s := range reg.Sites {
				if err := RemoveProjectAISkills(s.Path, false); err == nil {
					feedback.Note("cleaned " + s.Path)
				}
			}
		}
	}

	// Before the config goes: it names the sites and their frameworks.
	restoreSiteEnvs(plan.restoreEnvs)
	for _, path := range registeredEnvBackups() {
		feedback.Note("the env file from before lerd is still in " + path)
	}

	step("Removing shell PATH entry")
	removeShellEntry()
	ok()

	step("Removing lerd binaries")
	// A binary someone else owns is left where it is: deleting a file out of a
	// Homebrew Cellar or a package's file list leaves that manager believing
	// lerd is still installed.
	if self, err := selfPath(); err == nil && (isSystemPackageManaged(self) || isHomebrewManaged(self)) {
		removeScriptInstalledBinaries(self)
		fmt.Println(feedback.Dim("kept, package-managed"))
		feedback.Note("remove the binaries with your package manager, e.g. " + packageManagerRemoveHint(self))
	} else {
		if err == nil {
			removeInstalledBinaries(self)
		}
		ok()
	}

	if removeData {
		if reinstallNPM != "" {
			feedback.Line("reinstalling global npm packages with your own npm")
			if err := reinstallNodeGlobals(reinstallNPM, strandedGlobals); err != nil {
				feedback.Warn("npm install -g failed: %v", err)
				feedback.Note("reinstall them yourself with: npm install -g " + strings.Join(strandedGlobals, " "))
			}
		} else if len(strandedGlobals) > 0 {
			feedback.Note("global npm packages removed with lerd: " + formatNodeGlobalsNote(strandedGlobals))
			feedback.Note("reinstall them with: npm install -g " + strings.Join(strandedGlobals, " "))
		}
		step("Removing config and data directories")
		os.RemoveAll(config.ConfigDir())
		os.RemoveAll(config.CacheDir())
		if kept := removeDataDir(config.DataDir()); kept != "" {
			fmt.Println(feedback.Amber("!"))
			feedback.Note("could not remove " + kept + ", remove it with: podman unshare rm -rf " + kept)
		} else {
			ok()
		}
	} else {
		feedback.Note("config kept at " + config.ConfigDir())
		feedback.Note("data kept at " + config.DataDir())
	}

	feedback.Done("lerd uninstalled")
	return nil
}

// resetFailedUnit is podman.ResetFailedUnit, indirected so a test can watch the
// removal reset what it removed without a systemd to reset it on.
var resetFailedUnit = podman.ResetFailedUnit

// installedDefaultServices lists the built-in services that have a unit.
func installedDefaultServices(names []string, installed func(unit string) bool) []string {
	var out []string
	for _, n := range names {
		if installed("lerd-" + n) {
			out = append(out, n)
		}
	}
	return out
}

// stopWatcherThenTeardownDNS stops the watcher first: it heals DNS it finds
// broken, and mid-uninstall rebuilt lerd0 for a lerd-dns about to be gone. A
// failed stop is fine only when the watcher is confirmed down.
func stopWatcherThenTeardownDNS(stop func(string) error, stopped func(string) bool, teardown func() error) error {
	if err := stop("lerd-watcher"); err != nil && !stopped("lerd-watcher") {
		return fmt.Errorf("could not stop lerd-watcher before removing the DNS setup, stop it and run lerd uninstall again: %w", err)
	}
	// Going on would delete the saved copy with the data directory.
	if err := teardown(); err != nil {
		return fmt.Errorf("%w; fix that or delete the copy, then run lerd uninstall again", err)
	}
	return nil
}

func unitStopped(unit string) bool { return confirmedStopped(podman.UnitStatus(unit)) }

// confirmedStopped reads a unit state as stopped only when the service manager
// answered and said so; "unknown" is what an unreachable bus reports.
func confirmedStopped(state string, err error) bool {
	return err == nil && (state == "inactive" || state == "failed")
}

// stopNativePools takes the native FPM pools down by their own launchd label.
// The sweep below addresses jobs as com.lerd.<file>, which these are not, so it
// would delete their plists and leave the pools running.
func stopNativePools(versions []string, stop func(string) error) {
	for _, v := range versions {
		_ = stop(v)
	}
}

// forgetWorktreeDevServers clears the started marks left in the sites' repos, or
// a reinstall would take every worktree dev server for one the user stopped.
func forgetWorktreeDevServers() {
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	for _, s := range reg.Sites {
		gitpkg.ForgetDevServersStarted(s.Path)
	}
}

// removeServiceUnits deletes every lerd unit file and clears the failed state
// systemd keeps for it, which the installer script has always done and this path
// did not: a unit already failed when its file goes is listed as failed and
// not-found for good, on a machine with no lerd left to clear it.
func removeServiceUnits() {
	seen := map[string]bool{}
	for _, unit := range services.Mgr.ListContainerUnits("lerd-*") {
		seen[unit] = true
		_ = services.Mgr.RemoveContainerUnit(unit)
		resetFailedUnit(unit)
	}
	for _, unit := range services.Mgr.ListServiceUnits("lerd-*") {
		if seen[unit] {
			continue
		}
		_ = services.Mgr.RemoveServiceUnit(unit)
		resetFailedUnit(unit)
	}
	for _, unit := range services.Mgr.ListTimerUnits("lerd-*") {
		name := strings.TrimSuffix(unit, ".timer")
		_ = services.Mgr.RemoveTimerUnit(name)
		resetFailedUnit(name)
	}
}

// removeDataDir removes the lerd data directory and returns the path if it
// survived. Containers write files as a subuid, so os.RemoveAll fails; podman
// unshare rm -rf enters the user namespace where they are removable.
func removeDataDir(dir string) string {
	if err := os.RemoveAll(dir); err == nil {
		return ""
	}
	_ = podman.Cmd("unshare", "rm", "-rf", dir).Run()
	if _, err := os.Stat(dir); err == nil {
		return dir
	}
	return ""
}

func confirmRemoveMCPIntegration() bool {
	return feedback.Confirm("Remove MCP integration (global skills + per-site .mcp/.claude/.cursor/.junie files)?", false)
}

func confirmRemoveMkcertCA() bool {
	return feedback.Confirm("Uninstall the lerd CA from system and browser trust stores?", false)
}

func confirmPurgeLerdImages() bool {
	return feedback.Confirm("Purge lerd-built container images (lerd-php*-fpm, lerd-custom-*)? Databases and app files are unaffected.", false)
}

// removeLerdImages removes locally-built lerd images. Upstream pulls
// (mysql/redis/postgres/etc.) are left alone since they're expensive to
// re-pull and not lerd-owned.
func removeLerdImages() {
	out, err := podman.Cmd("images", "--format", "{{.Repository}}:{{.Tag}}").Output()
	if err != nil {
		feedback.Warn("listing images: %v", err)
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !isLerdBuiltImage(line) {
			continue
		}
		if err := podman.Cmd("image", "rm", "-f", line).Run(); err != nil {
			feedback.Warn("removing %s: %v", line, err)
			continue
		}
		feedback.Note("removed " + line)
	}
}

// isLerdBuiltImage matches the locally-built tags lerd owns. podman reports a
// local build fully qualified, as localhost/lerd-dnsmasq:local, so the registry
// is stripped before matching; comparing against the whole reference matched
// nothing at all and the purge quietly kept every image it said it removed.
func isLerdBuiltImage(ref string) bool {
	ref = strings.TrimPrefix(ref, "localhost/")
	switch {
	case strings.HasPrefix(ref, "lerd-php") && strings.HasSuffix(ref, "-fpm:local"):
		return true
	case strings.HasPrefix(ref, "lerd-custom-") && strings.HasSuffix(ref, ":local"):
		return true
	case ref == "lerd-dnsmasq:local":
		return true
	}
	return false
}

func confirmRemoveData() bool {
	return feedback.Confirm("Remove all config and data (~/.config/lerd, ~/.local/share/lerd)?", false)
}

// shellRCMarkers lists every marker comment lerd's install pipelines
// ever wrote into a user shell rc, paired with the number of follow-up
// lines belonging to that block. Each entry is a separate writer:
//
//   - "# Added by Lerd installer" → install.sh; 1 trailing line
//     (`export PATH=...` or fish `fish_add_path …`)
//   - "# Lerd"                    → install.go appendShellRC; 1 trailing
//     line (`export PATH=...`)
//   - "# Lerd completions"        → install.go ensureZshFpath; 2 trailing
//     lines (`fpath=(...)` + `autoload -Uz compinit && compinit`)
//
// uninstall used to match only the first marker, which left the other
// two blocks behind on every install path that went through `lerd
// install` (which is most of them). User-visible: `# Lerd … export
// PATH …` lingering in `~/.zshrc` after a clean uninstall.
var shellRCMarkers = []struct {
	marker    string
	skipAfter int
}{
	{"# Added by Lerd installer", 1},
	{"# Lerd completions", 2}, // must be before "# Lerd" — longer prefix wins
	{"# Lerd", 1},
}

// removeInstalledBinaries deletes lerd and the tray and lerd.exe beside it; a
// tray left behind could still be launched from its desktop entry.
func removeInstalledBinaries(self string) {
	os.Remove(self) //nolint:errcheck
	for _, name := range []string{"lerd-tray", "lerd.exe"} {
		os.Remove(filepath.Join(filepath.Dir(self), name)) //nolint:errcheck
	}
}

// removeScriptInstalledBinaries clears the pair lerd's own installers write to
// ~/.local/bin. It runs when the binary being uninstalled is package-managed,
// where the guard above declines to delete anything: that guard is about files
// brew, apt or nix own, and ~/.local/bin is owned by none of them, so a machine
// carrying both installs would otherwise keep a script-installed lerd on PATH
// pointing at a data directory the same run has just deleted. The running
// binary is never touched, since that one is the package manager's to remove.
func removeScriptInstalledBinaries(self string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	for _, name := range []string{"lerd", "lerd-tray", "lerd.exe"} {
		p := filepath.Join(home, ".local", "bin", name)
		if p == self {
			continue
		}
		os.Remove(p) //nolint:errcheck
	}
}

func removeShellEntry() {
	home, _ := os.UserHomeDir()

	candidates := []string{
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".config", "fish", "conf.d", "lerd.fish"),
	}

	for _, rc := range candidates {
		for _, m := range shellRCMarkers {
			removeMarkedBlock(rc, m.marker, m.skipAfter)
		}
		// The fish path is lerd-dedicated — if our removals left only
		// whitespace behind, delete the file rather than leave an empty
		// conf.d entry that fish still sources on every shell start.
		if strings.HasSuffix(rc, "lerd.fish") {
			if data, err := os.ReadFile(rc); err == nil && strings.TrimSpace(string(data)) == "" {
				os.Remove(rc) //nolint:errcheck
			}
		}
	}
}

// removeMarkedBlock removes the marker line plus skipAfter follow-up
// lines. The marker match is exact (after TrimSpace) so a comment that
// happens to contain "# Lerd" as a substring (e.g. "# Lerd-related
// notes") isn't touched.
func removeMarkedBlock(path, marker string, skipAfter int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}

	lines := strings.Split(string(data), "\n")
	out := make([]string, 0, len(lines))
	skip := 0
	for _, line := range lines {
		if skip > 0 {
			skip--
			continue
		}
		if strings.TrimSpace(line) == marker {
			skip = skipAfter
			continue
		}
		out = append(out, line)
	}

	// Only rewrite if something changed
	result := strings.Join(out, "\n")
	if result != string(data) {
		os.WriteFile(path, []byte(result), 0644) //nolint:errcheck
	}
}
