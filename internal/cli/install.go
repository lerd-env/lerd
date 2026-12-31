package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/composer"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dashboard"
	"github.com/geodro/lerd/internal/desktopapp"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/lifecycle"
	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/shims"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/store"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/tools"
	"github.com/geodro/lerd/internal/tray"
	"github.com/geodro/lerd/internal/version"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/geodro/lerd/internal/wsl"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// disableTrayUnit stops the tray and takes it out of the autostart set, then
// clears any failure it already recorded. A tray whose library is missing exits
// 127 on every start, and the leftover failed unit is what tips the systemd
// user session into "degraded".
func disableTrayUnit() {
	_ = services.Mgr.Stop("lerd-tray")
	_ = services.Mgr.Disable("lerd-tray")
	_ = exec.Command("systemctl", "--user", "reset-failed", "lerd-tray.service").Run()
}

// healPodmanUpgrade runs the podman-upgrade self-heal, renders its progress,
// and returns the containers it tore down so the caller can restart them. Both
// install and start enter the heal through here so the wording and error
// handling stay identical regardless of entry point.
func healPodmanUpgrade(containerDNS []string) []string {
	healed, restart, err := podman.HealPodmanUpgrade(containerDNS, func(msg string) { feedback.Note(msg) })
	if err != nil {
		feedback.Warn("podman upgrade heal: %v", err)
	} else if healed {
		feedback.Note("podman upgrade detected — migrated storage and rebuilt the lerd network")
	}
	return restart
}

// NewInstallCmd returns the install command.
func NewInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Run one-time Lerd setup",
		RunE:  runInstallCommand,
	}
	cmd.Flags().Bool("no-ipv6", false,
		"Force the lerd network to v4-only even if the host supports IPv6 (also: LERD_DISABLE_IPV6=1)")
	cmd.Flags().String("dns", "",
		"Preselect the DNS mode and skip the prompt: 'managed' (.test + HTTPS) or 'localhost' (.localhost, plain HTTP)")
	cmd.Flags().Int("http-port", 80, "Host port nginx serves HTTP on, for a machine where another program owns 80")
	cmd.Flags().Int("https-port", 443, "Host port nginx serves HTTPS on, for a machine where another program owns 443")
	cmd.Flags().Bool("check", false, "Only report what this machine is missing for Lerd, and change nothing")
	cmd.Flags().Bool("from-update", false, "")
	_ = cmd.Flags().MarkHidden("from-update")
	cmd.Flags().Bool("unattended", false,
		"Run non-interactively for package installs on Linux: no prompts, and skip the sudo-gated system steps that `lerd bootstrap` handles")
	return cmd
}

// step/ok render one install action in the shared feedback vocabulary: step
// prints a dim "→ label…" in place (no spinner, so steps that wrap verbose
// subprocess output don't fight an animation), ok finishes the line with a
// green check. There's no trailing newline after step, so on the error path a
// feedback.Warn completes the dangling line as "→ label… ⚠ msg" in place of the
// check; steps that print multi-line output first emit their own newline.
func step(label string) {
	feedback.Resume()
	fmt.Printf(" %s %s ", feedback.Dim("→"), feedback.Dim(label+"…"))
}
func ok() { fmt.Println(feedback.Green("✓")) }

// portPreflightConflicts returns the core host ports lerd needs to bind first
// (nginx HTTP/HTTPS and DNS) that are already held by a foreign process.
// portList is the host listener dump from PortListOutput; the seams mirror
// checkPortConflicts so lerd's own running container, an already-answering
// dnsmasq, and the macOS gvproxy forward are not reported as conflicts.
func portPreflightConflicts(portList string, containerRunning func(string) bool, dnsAnswering func() bool) []PortCheck {
	var conflicts []PortCheck
	for _, c := range CollectPortChecks([]string{podman.WebServerUnit, "lerd-dns"}) {
		if isPortConflict(c, portList, containerRunning, dnsAnswering) {
			conflicts = append(conflicts, c)
		}
	}
	return conflicts
}

// ensurePortsAvailable warns when a foreign process, usually a parallel stack such
// as Laravel Herd, holds a core port, and never blocks. ports is the pair the flags
// gave; with none and ask set, a busy 80 or 443 offers high ones.
func ensurePortsAvailable(ports *nginxPair, ask bool) ([]PortCheck, *nginxPair) {
	step("Checking required host ports")
	portList := PortListOutput()
	if portList == "" {
		ok()
		return nil, ports
	}
	conflicts := withoutMovedPorts(portPreflightConflicts(portList, podmanContainerRunning, lerdDNSAnswering), ports)
	// Checked even with no conflict: another user's dashboard and DNS outlive
	// their lerd stop, and their DNS answering looks like ours to the check above.
	other := OtherUserLerd()
	if len(conflicts) == 0 && other == "" {
		ok()
		return nil, ports
	}
	fmt.Println()
	for _, c := range conflicts {
		feedback.Warn("port %s (%s) is already in use, %s may fail to start", c.Port, c.Label, c.Container)
		feedback.Note("find it: " + FindListenerCmd(c.Port))
	}
	if other != "" {
		feedback.Warn("%s", otherUserLerdNote(other))
		return conflicts, ports
	}
	feedback.Note("another local stack such as Laravel Herd may be hosting sites; stop it to free these ports, then re-run lerd install")
	if ask && ports == nil {
		ports = offerHighPorts(conflicts, portList, askYesNoDefault)
	}
	return withoutMovedPorts(conflicts, ports), ports
}

// otherUserLerdNote tells a second user on the machine how to get the ports
// back. lerd quit, not stop, because stop leaves the dashboard and DNS running.
func otherUserLerdNote(name string) string {
	return fmt.Sprintf("the lerd of user %s is running and holds these ports; lerd serves one user at a time, so %s has to run lerd quit first", name, name)
}

// nginxStartError turns a failed lerd-nginx start into the install's final
// error, so the run no longer ends on "installation complete" with no site
// served. A port the preflight found busy is the likely cause, so it is named.
func nginxStartError(startErr error, conflicts []PortCheck, holder string) error {
	if startErr == nil {
		return nil
	}
	var ports []string
	for _, c := range conflicts {
		if c.Container == podman.WebServerUnit {
			ports = append(ports, c.Port)
		}
	}
	if len(ports) == 0 {
		return fmt.Errorf("lerd-nginx did not start, so no site is served; run lerd doctor to see why")
	}
	if holder == "" {
		holder = "another process"
	}
	// Without sudo, ss and lsof hide a root-owned listener such as a system nginx.
	return fmt.Errorf("lerd-nginx did not start, so no site is served: port %s is already in use by %s (find it: sudo %s); stop it, then run lerd install again",
		strings.Join(ports, "/"), holder, FindListenerCmd(ports[0]))
}

// Seams for tests.
var (
	installIsWSL         = wsl.IsWSL
	installSystemdBooted = wsl.SystemdBooted
	enableSystemd        = func() error { _, err := enableWSLConfSystemd(os.Stderr); return err }
	systemdInstalled     = func() bool {
		for _, p := range []string{"/usr/lib/systemd/systemd", "/lib/systemd/systemd"} {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
		return false
	}
	shutdownWSL = func() error { return exec.Command(wsl.WindowsTool("wsl.exe"), "--shutdown").Run() }
)

// enableWSLSystemd turns systemd on in a WSL distro that runs without it, which
// lerd's user services need. WSL has to restart for that, taking this install
// with it, so it always ends the run with what to do next.
func enableWSLSystemd(unattended bool) error {
	if !installIsWSL() || installSystemdBooted() {
		return nil
	}
	if unattended {
		return errors.New("systemd is not running in this WSL distro, and lerd runs as systemd user services: set [boot] systemd=true in /etc/wsl.conf, run `wsl --shutdown` from Windows, then install again")
	}
	// WSL boots its own init when systemd=true has no systemd to start, so
	// turning it on and restarting would loop.
	if !systemdInstalled() {
		return errors.New("systemd is not installed in this WSL distro, and lerd runs as systemd user services: install the systemd package, then run `lerd install` again")
	}
	feedback.Sudo("Turning on systemd in /etc/wsl.conf, which lerd's user services need")
	if err := enableSystemd(); err != nil {
		return fmt.Errorf("turning on systemd in /etc/wsl.conf: %w", err)
	}
	feedback.Note("Restarting WSL so systemd starts. Reopen your distro and run `lerd install` again.")
	// Installing the systemd package without it running clears WSL's interop
	// registration, and with it wsl.exe, until WSL restarts.
	if err := shutdownWSL(); err != nil {
		return errors.New("systemd is turned on, and WSL has to restart for it: run `wsl --shutdown` from Windows, reopen your distro and run `lerd install` again")
	}
	return errors.New("WSL is restarting: reopen your distro and run `lerd install` again")
}

func runInstall(cmd *cobra.Command, choices installChoices) error {
	// First, so a bad port is refused with nothing changed.
	ports, err := installPortFlags(cmd)
	if err != nil {
		return err
	}
	markInstallInProgress()
	fromUpdate, _ := cmd.Flags().GetBool("from-update")
	if isUpdate(fromUpdate, readInstalledVersion(), version.Version) {
		feedback.Header("Updating Lerd")
	} else {
		feedback.Header("Installing Lerd")
	}

	noIPv6, _ := cmd.Flags().GetBool("no-ipv6")
	if !noIPv6 && os.Getenv("LERD_DISABLE_IPV6") == "1" {
		noIPv6 = true
	}
	unattended, _ := cmd.Flags().GetBool("unattended")
	dnsFlag, _ := cmd.Flags().GetString("dns")
	// Captured before any step writes config: a missing file means this is a
	// first install, the only time the DNS question is asked. Every later run
	// honours the saved choice, which is flipped afterward with dns:enable /
	// dns:disable rather than by re-prompting.
	_, cfgStatErr := os.Stat(config.GlobalConfigFile())
	configExisted := cfgStatErr == nil
	// A package maintainer script drives unattended runs and does the sudo
	// steps itself, `lerd bootstrap --system` before and `--trust-ca` after,
	// so this path only reuses the non-interactive prompts.
	if err := checkUnattendedSupported(unattended); err != nil {
		return err
	}
	if unattended {
		fromUpdate = true
	}
	if err := enableWSLSystemd(unattended); err != nil {
		return err
	}
	first := readInstalledVersion() == "" && !fromUpdate
	if !fromUpdate {
		addLerdToPath()
	}
	if noIPv6 {
		podman.MarkIPv6Disabled("lerd")
		feedback.Line("IPv6 disabled by user, lerd network will be v4-only")
		feedback.Note("delete " + podman.IPv6DisabledMarkerPath("lerd") + " and re-run `lerd install` to re-enable")
	}

	// Sample LastUp before ensure so an internal stop+start isn't mistaken
	// for an external machine restart by healMachineRestartIfNeeded below.
	installui.Enter(phaseMachine)
	askPackages := func(q string) (bool, bool) { return askYesNo(q) }
	if fromUpdate { // unattended too
		askPackages = func(string) (bool, bool) { return false, false }
	}
	startMachine := func() error {
		// The machine is Podman's, so there it comes first. Elsewhere the list
		// depends on the DNS answer.
		if platform.Current.UsesMachineVM {
			if err := choices.ensurePackages(false, (first || choices.kept != nil) && !oldInstallScript(), askPackages); err != nil {
				return err
			}
		}
		preEnsureLastUp := currentMachineLastUp()
		if err := ensurePodmanMachineRunning(); err != nil {
			return err
		}
		healMachineRestartIfNeeded(preEnsureLastUp)
		return nil
	}
	runtimesFirst, withoutPodman := choices.runtimesFirst(), choices.skipsPodman()
	if withoutPodman {
		installui.Skip(phaseMachine)
	} else {
		choices.useMachineChoice()
		if err := startMachine(); err != nil {
			return err
		}
	}
	installui.Enter(phasePrepare)
	choices.settleContainers()

	picked, portsAsked := choices.ports()
	if picked != nil {
		ports = picked
	}
	portConflicts, ports := ensurePortsAvailable(ports, !portsAsked && mayOfferHighPorts(fromUpdate))

	// Resolved before the root pass below, which needs to know whether to
	// install the resolver sudoers grant. The side effects of a changed answer
	// (TLD rename, persistence) stay further down, once the directories and
	// network this run depends on exist.
	wantDNS, haveDNSConfig, prevEnabled, prevTLD := resolveDNSChoice(fromUpdate, configExisted, dnsFlag, choices)

	oldHTTP, oldHTTPS := config.NginxPorts()
	if err := saveInstallChoices(ports, !configExisted, wantDNS); err != nil {
		return fmt.Errorf("saving the install choices: %w", err)
	}
	// Right away: a try that stops later on leaves no trace of the old ports.
	if http, https := config.NginxPorts(); choices.kept != nil && (http != oldHTTP || https != oldHTTPS) {
		portsFollowFn(oldHTTP, oldHTTPS)
	}
	if err := choices.saveMachineChoice(); err != nil {
		feedback.Warn("could not save the Podman Machine's memory: %v", err)
	}

	if !platform.Current.UsesMachineVM {
		if err := choices.ensurePackages(wantDNS, (first || choices.kept != nil) && !oldInstallScript(), askPackages); err != nil {
			return err
		}
	}

	// Skipped under --unattended: this escalates to root, which a package
	// maintainer script cannot answer for. `lerd bootstrap --system` already
	// applied the same steps beforehand.
	if !unattended {
		if err := runSystemSetup(wantDNS); err != nil {
			return err
		}
	}
	if !withoutPodman {
		if err := ensurePortForwarding(); err != nil {
			return err
		}
	}
	if !unattended {
		if err := joinUserSession(); err != nil {
			return err
		}
	}

	// 1. Directories
	step("Creating directories")
	dirs := []string{
		config.ConfigDir(), config.DataDir(), config.BinDir(),
		config.NginxDir(), config.NginxConfD(), config.NginxCustomD(), config.CertsDir(),
		filepath.Join(config.CertsDir(), "sites"),
		config.DnsmasqDir(), config.QuadletDir(), config.SystemdUserDir(),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("creating %s: %w", d, err)
		}
	}
	ok()

	// First, since everything below asks which services are the defaults.
	step("Fetching the default services")
	if err := store.NewServiceClient().RefreshDefaultPresets(true); err == nil {
		ok()
	} else if config.DefaultPresetsCached() {
		feedback.Warn("could not refresh the default services, using the copies already here: %v", err)
	} else {
		feedback.Warn(defaultServicesMissing)
	}

	choices.dropUnpicked()

	step("Creating service data directories")
	for _, svc := range config.DefaultPresetNames() {
		if err := config.EnsureServiceDataDir(svc); err != nil {
			return fmt.Errorf("creating the %s data directory: %w", svc, err)
		}
	}
	ok()

	// Before anything is built or pulled, so none of it is for the runtime not picked.
	nativeFirst, nginxPlaced := false, false
	if runtimesFirst {
		if nativeFirst, nginxPlaced, err = choices.startOnRuntimes(); err != nil {
			return err
		}
	}
	if withoutPodman && !servicesOnAppleFn() {
		withoutPodman = false
		if nativeFirst { // containers for PHP too need the bigger machine lerd picks itself
			choices.useMachineChoice()
		}
		if err := startMachine(); err != nil {
			return err
		}
		if err := ensurePortForwarding(); err != nil {
			return err
		}
	}

	// 2. Podman network
	// Containers removed by recreate are restarted AFTER the quadlet refresh
	// phase below so they come up on the freshly written quadlets.
	var migrated []string
	desiredDNS := dns.ReadContainerDNS()

	// 2a. Self-heal a podman upgrade. A major-version or backend change since
	// the last install reshuffles rootless storage and networking, which
	// otherwise surfaces as the cryptic "rootless netns" container start
	// failure (#635). Runs before the network step since it recreates it; any
	// containers it tears down join the unconditional restart loop below.
	migrated = append(migrated, healPodmanUpgrade(desiredDNS)...)

	// 2b. Podman orders every rootless quadlet after its network-online wait
	// unit, which can only time out on hosts where network-online.target is
	// never pulled in (Fedora Silverblue and other atomic images). Left alone
	// it stalls every container start, and the boot, by 90s.
	if applied, err := lerdSystemd.EnsureNoNetworkWaitStall(); err != nil {
		feedback.Note(fmt.Sprintf("could not skip podman's network-online wait: %v", err))
	} else if applied {
		feedback.Note("skipping podman's network-online wait (this host never reaches that target)")
	}

	if !withoutPodman {
		step("Creating lerd podman network")
	}
	if err := ensureNetworkUnlessParked(withoutPodman, desiredDNS); err != nil {
		if errors.Is(err, podman.ErrNetworkNeedsMigration) {
			fmt.Println()
			restored, dualStack, mErr := podman.RecreateNetwork("lerd", desiredDNS)
			if mErr != nil {
				return mErr
			}
			if dualStack {
				feedback.Note("recreated lerd network as dual-stack v4+v6")
			} else {
				feedback.Note("recreated lerd network as v4-only (IPv6 not available for containers)")
			}
			feedback.Note("existing containers on this network were recreated")
			// Union, don't overwrite: `migrated` already holds the containers the
			// upgrade heal tore down (line above). Replacing it with `restored`
			// here dropped those from the restart loop, leaving services stopped
			// after a run that triggered both heal and a network migration.
			migrated = mergeMigrationRestarts(migrated, restored)
			step("Creating lerd podman network")
		} else {
			return err
		}
	}
	if !withoutPodman {
		if err := podman.EnsureNetworkDNS("lerd", desiredDNS); err != nil {
			return err
		}
		ok()
	}

	installui.Enter(phaseTools)
	// Resolve Node management and which version manager to drive BEFORE
	// downloadBinaries, which skips mise when node.manager is "nvm".
	bunPath := nodeDet.BunPath()
	if bunPath != "" {
		feedback.Line(fmt.Sprintf("bun detected at %s, lerd will use it automatically for projects that use bun", bunPath))
	}

	var savedNode *bool
	savedManager := ""
	savedNvmDir := ""
	if nodeCfg, err := config.LoadGlobal(); err == nil && nodeCfg != nil {
		if v, set := nodeCfg.NodeManagedPref(); set {
			savedNode = &v
		}
		savedManager = nodeCfg.Node.Manager
		savedNvmDir = nodeCfg.NodeNvmDir()
	}
	systemNode := detectSystemNode()
	userManager := detectUserManager()
	wantLerdNode, promptNode, nodeDefault := nodeManageDecision(fromUpdate, unattended, savedNode, systemNode != "", userManager != "", lerdManagesNode())
	if yes, asked := choices.Yes(askNode); asked && (promptNode || choices.kept != nil) {
		if yes != wantLerdNode && !promptNode {
			savedManager = "" // it went with the answer that was just changed
		}
		wantLerdNode = yes
	} else if promptNode {
		if systemNode != "" {
			feedback.Line("Node.js detected at " + systemNode)
		} else {
			at := nodeDet.UserFnm()
			if userManager == "nvm" {
				at = nodeDet.DiscoverNvmDir()
			}
			feedback.Line(userManager + " detected at " + at)
		}
		prompt := "Let lerd manage Node.js versions (installs shims, may override system node)?"
		switch {
		case userManager != "":
			prompt += " Decline to leave Node to your existing " + userManager + "."
		case bunPath != "":
			prompt += " Decline to keep your system Node and use bun."
		}
		wantLerdNode = confirmInstallPromptDefault(prompt, nodeDefault)
	}

	// Only on the run that actually makes the choice: once persisted, savedManager
	// is set and neither line comes back.
	nodeManager := nodeManagerChoice(savedManager, wantLerdNode, userManager, nodeDet.FnmBinary() != "", nodeDet.UserFnm() != "")
	if savedManager == "" && userManager != "" {
		if notice := nodeManagerNotice(nodeManager, userManager); notice != "" {
			feedback.Line(notice)
		}
	}

	nvmDirToSave := savedNvmDir
	if nodeManager == "nvm" {
		if nvmDirToSave == "" {
			nvmDirToSave = nodeDet.DiscoverNvmDir()
		}
	} else {
		nvmDirToSave = ""
	}

	if nodeCfg, err := config.LoadGlobal(); err == nil && nodeCfg != nil {
		changed := false
		if v, set := nodeCfg.NodeManagedPref(); !set || v != wantLerdNode {
			nodeCfg.SetNodeManaged(wantLerdNode)
			changed = true
		}
		if nodeCfg.Node.Manager != nodeManager {
			nodeCfg.SetNodeManager(nodeManager)
			changed = true
		}
		if nodeDet.RecordFnm(nodeCfg) {
			changed = true
		}
		if nodeCfg.NodeNvmDir() != nvmDirToSave {
			nodeCfg.SetNodeNvmDir(nvmDirToSave)
			changed = true
		}
		if changed {
			if err := config.SaveGlobal(nodeCfg); err != nil {
				fmt.Printf("    WARN: persist Node-management choice: %v\n", err)
			}
		}
	}

	choices.autostartBefore()
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil && cfg.AdoptOmarchyTheme() {
		step("Dressing the dashboard in the Omarchy theme")
		if err := config.SaveGlobal(cfg); err != nil {
			fmt.Printf("\n    WARN: persist the Omarchy theme: %v\n", err)
		} else {
			ok()
		}
	}

	if found, err := installNoctaliaTemplate(); found {
		step("Registering the Noctalia theme template")
		if err != nil {
			fmt.Printf("\n    WARN: register the Noctalia template: %v\n", err)
		} else {
			ok()
		}
	}

	// Before the first download: a distro whose resolved package relinked
	// resolv.conf has no working DNS until resolved gets WSL's proxy upstream.
	if platform.Current.WindowsSide && wantDNS && !dns.HostOwnsResolver() {
		if err := dns.EnsureWSLResolver(); err != nil {
			feedback.Warn("%v", err)
		}
	}

	// 3. Binaries (composer, mise) — after manager is persisted so an
	// nvm choice skips the mise download.
	step("Downloading binaries")
	if err := downloadBinaries(os.Stdout); err != nil {
		return err
	}
	ok()

	// 3b. Framework store index, before the vhost pass below, which resolves a
	// definition per site. A fresh machine has no index, and the only thing that
	// refreshes it is the long-running watcher on a six-hour cadence, so until
	// that first tick the only frameworks lerd can detect are the two compiled
	// into the binary. The definitions it lists are fetched later in the run, once
	// the containers that serve them are up. Best effort: an install with no
	// network keeps working on the built-ins and picks the index up next time.
	step("Fetching framework store index")
	storeIndex, indexErr := store.NewClient().RefreshIndex()
	if indexErr != nil {
		feedback.Warn("could not reach the framework store, framework detection uses the built-in definitions until the next refresh")
	} else {
		ok()
	}

	// Apply what the DNS answer resolved above implies for existing sites and
	// for the saved config.
	if haveDNSConfig {
		// Only flip TLD on a real toggle and only when the current TLD is the
		// canonical default for the previous state; preserves any custom TLD
		// the user has set in config.yaml.
		newTLD := tldAfter(prevTLD, prevEnabled, wantDNS)

		if newTLD != prevTLD {
			if affected := sitesWithTLD(prevTLD); len(affected) > 0 {
				feedback.Line(fmt.Sprintf("TLD change: %d site(s) currently on .%s -> .%s", len(affected), prevTLD, newTLD))
				feedback.Note(strings.Join(affected, ", "))
				migrate, asked := choices.Yes(askTLD)
				if !asked {
					migrate = fromUpdate || confirmInstallPromptDefault(
						fmt.Sprintf("Rewrite domains, .env APP_URL, and vhosts to .%s?", newTLD),
						true,
					)
				}
				if migrate {
					migrateSiteTLD(prevTLD, newTLD, !wantDNS)
				} else {
					feedback.Note("skipped, sites still reference ." + prevTLD)
				}
			}
		} else if prevEnabled != wantDNS {
			// A DNS toggle with no canonical rename (a custom TLD): HTTPS still
			// tracks DNS, so drop/restore it in place like the dns: commands.
			// Idempotent, so a re-exec from those commands is a no-op.
			adjustSitesSecuredForDNS(prevTLD, wantDNS)
		}

		// Persist on any real change, and always on a first install so the
		// remembered choice exists on disk for the next run to honour, even when
		// the user just accepted the enabled default. Re-read rather than reusing
		// the copy the decision was made from: the Node-management steps above
		// save their own, and writing back a pre-Node snapshot would drop it.
		if !configExisted || prevEnabled != wantDNS || newTLD != prevTLD {
			cur, err := config.LoadGlobal()
			if err != nil || cur == nil {
				fmt.Printf("    WARN: persist DNS choice: %v\n", err)
			} else {
				cur.DNS.Enabled = wantDNS
				cur.DNS.TLD = newTLD
				if err := config.SaveGlobal(cur); err != nil {
					fmt.Printf("    WARN: persist DNS choice: %v\n", err)
				}
			}
		}
	}

	// Reconcile DNS service state to the saved choice on every install.
	// Idempotent: teardownDNS Stops/Removes via underlying calls that
	// no-op against missing units, so this is cheap on a system that
	// already matches the desired state (e.g. fresh install with no
	// lerd-dns yet, or rerun where the unit is already gone).
	if !wantDNS {
		feedback.Line("tearing down lerd-dns service")
		teardownDNS()
	}

	if wantDNS {
		installui.Enter(phaseDNS)
		// 4. Root CA.
		ensureCA(unattended)

		// The browser NSS stores need certutil. Without it .test HTTPS works for
		// tooling but not the browser, so say how to fix or side-step it.
		if !certs.BrowserTrustAvailable() {
			feedback.Note(browserTrustGuidance(ostreeBootedFn()))
		}

		// 5. DNS config
		step("Writing DNS configuration")
		if err := dns.WriteDnsmasqConfig(config.DnsmasqDir()); err != nil {
			return err
		}
		ok()

		// Platform-dependent: on Linux the root pass already installed the grant
		// and this is a no-op, while macOS writes it here because its rule names
		// the TLD, which is only settled once the choice above was persisted.
		if !unattended {
			ensureResolverSudoers()
		}
	} else {
		installui.Skip(phaseDNS)
		feedback.Line("DNS disabled, skipping the local CA, lerd-dns and sudoers")
	}

	installui.Enter(phaseWeb)
	// 6. Nginx
	// Before any nginx file is written, so each is written for the nginx that runs it.
	nginxMoved, err := placeNginxForInstall()
	if err != nil {
		return fmt.Errorf("placing nginx: %w", err)
	}
	nginxMoved = nginxMoved || nginxPlaced
	if !nginxMoved {
		noteNginxHeld()
	}
	step("Writing nginx configuration")
	if err := webserver.EnsureConfig(); err != nil {
		return err
	}
	if err := webserver.EnsureDefaultSite(); err != nil {
		return err
	}
	if err := webserver.EnsureDashboard(); err != nil {
		return err
	}
	if err := webserver.EnsureProfiler(); err != nil {
		return err
	}
	// The lerd-nginx quadlet bind-mounts RunDir so the lerd.localhost vhost
	// can reach lerd-ui over a unix socket. Must exist before nginx starts.
	if err := os.MkdirAll(config.RunDir(), 0755); err != nil {
		return err
	}
	ok()

	// Ahead of the regen pass, which reads the registry below: a secondary left
	// on plain HTTP under a secured main has no 443 block and the main's
	// wildcard answers its subdomain. This is the reconcile dns:enable re-execs.
	secured, securedErr := siteops.EnforceGroupSecondaries()
	if len(secured) > 0 {
		feedback.Note("restored https for group secondaries: " + strings.Join(secured, ", "))
	}
	if securedErr != nil {
		feedback.Warn("securing group secondaries: %v", securedErr)
	}

	step("Regenerating vhosts")
	reg, err := config.LoadSites()
	if err == nil {
		for _, site := range reg.Sites {
			// Skip paused and ignored sites — they have their own vhosts
			// (landing page or none) that should not be overwritten.
			if site.Paused || site.Ignored {
				continue
			}
			if err := webserver.ApplySite(site); err != nil {
				fmt.Printf("\n    WARN %s: %v", site.PrimaryDomain(), err)
			}
		}
		rewakeSleepingSites(reg.Sites)
		// A move leaves no file in the old home's form: one worktree, paused page or
		// service domain that kept it stops the host's nginx starting.
		if nginxMoved {
			followNginxMove(reg.Sites)
		} else if webserver.OnHost() {
			rewriteUnmovedConfigs(reg.Sites)
		}
	}
	ok()

	// WriteQuadlet centrally applies the unit-aware LAN policy. Nginx follows
	// cfg.LAN.Exposed; managed services also require cfg.LAN.ServicesExposed.
	// WriteQuadletDiff lets this install restart only units whose binds changed.
	// This also repairs drift from older releases without starting inactive
	// services.
	changedQuadlets := []string{}
	extraVolumes := podman.ExtraVolumePaths()
	// rewriteEmbedded handles the remaining embedded-template quadlets:
	// nginx (lives at the network edge, gets extra volumes for sites outside $HOME).
	rewriteEmbedded := func(name string) error {
		content, err := podman.GetQuadletTemplate(name + ".container")
		if err != nil {
			return nil //nolint:nilerr // missing template = nothing to write
		}
		content = podman.InjectExtraVolumes(content, extraVolumes)
		changed, err := podman.WriteQuadletDiff(name, content)
		if err != nil {
			return err
		}
		if changed {
			changedQuadlets = append(changedQuadlets, name)
		}
		return nil
	}
	// rewriteDefaultPreset handles the YAML-driven default services (mysql,
	// postgres, redis, meilisearch, rustfs, mailpit). The shared serviceops
	// path applies user image / extra-port overrides and the platform image
	// override, so the install pass produces byte-identical output to the
	// runtime service path (no perpetual "PublishPort changed" diff).
	rewriteDefaultPreset := func(svc string) error {
		path := filepath.Join(config.QuadletDir(), "lerd-"+svc+".container")
		before, _ := os.ReadFile(path)
		if err := serviceops.EnsureDefaultPresetQuadlet(svc); err != nil {
			return err
		}
		after, _ := os.ReadFile(path)
		if string(before) != string(after) {
			changedQuadlets = append(changedQuadlets, "lerd-"+svc)
		}
		return nil
	}

	if webserver.OnHost() {
		step("Writing nginx service unit")
		changed, err := webserver.RewriteUnit()
		if err != nil {
			return err
		}
		if changed {
			changedQuadlets = append(changedQuadlets, podman.WebServerUnit)
		}
		// Clears a disabled marker an older uninstall could leave behind.
		if lerdSystemd.IsAutostartEnabled() {
			_ = services.Mgr.Enable(podman.WebServerUnit)
		}
	} else {
		step("Writing nginx quadlet")
		if err := rewriteEmbedded(podman.WebServerUnit); err != nil {
			return err
		}
	}
	ok()

	if wantDNS {
		step("Writing DNS service unit")
		if err := installDNSService(); err != nil {
			return err
		}
		ok()
	}

	step("Refreshing service quadlets")
	kept := map[string]bool{}
	for _, svc := range config.KeptServices() {
		kept[svc] = true
	}
	for _, svc := range defaultPresetsToRefresh(config.DefaultPresetNames(), podman.QuadletInstalled, kept, config.ServiceIsRemoved) {
		_ = rewriteDefaultPreset(svc)
	}
	ok()

	if nativeFirst { // PHP is in already, under its own phase
		installui.Skip(phasePHP)
	} else {
		installui.Enter(phasePHP)
	}
	// Always ensure the default PHP-FPM is available (needed for lerd new on fresh installs).
	// Then restore quadlets for any additional PHP versions and services from registered sites.
	{
		seenSvc := map[string]bool{}

		reg, regErr := config.LoadSites()
		ensureFPMQuadlets(ensuredFPMVersions())

		if regErr == nil {

			for _, s := range reg.Sites {
				if s.Paused || s.Ignored {
					continue
				}

				// Restore service quadlets from .lerd.yaml.
				proj, _ := config.LoadProjectConfig(s.Path)
				if proj == nil {
					continue
				}
				for _, svc := range proj.Services {
					if seenSvc[svc.Name] {
						continue
					}
					seenSvc[svc.Name] = true
					if config.ServiceIsRemoved(svc.Name) {
						continue // removed on purpose; a site listing it does not undo that
					}
					// Diff the quadlet so the safety net restarts a running
					// custom service whose content changed this run, e.g. a
					// family/tuning service gaining the new tuning Volume= mount
					// on a v1.22.1 upgrade. Without this the mount lands on disk
					// but the live container keeps its old config until a manual
					// restart, like rewriteDefaultPreset already handles.
					path := filepath.Join(config.QuadletDir(), "lerd-"+svc.Name+".container")
					before, _ := os.ReadFile(path)
					if svc.Custom != nil {
						restoreInlineService(svc.Name, svc.Custom) //nolint:errcheck
					} else {
						ensureServiceQuadlet(svc.Name) //nolint:errcheck
					}
					if after, _ := os.ReadFile(path); string(before) != string(after) {
						changedQuadlets = append(changedQuadlets, "lerd-"+svc.Name)
					}
				}
			}
		}

		changedQuadlets = append(changedQuadlets, refreshUnreferencedCustomQuadlets(seenSvc, reg)...)

		// Make sure every installed PHP version (not just the default and
		// registered-site versions) picks up the current FPM template — the
		// debug bridge moved to an always-mounted layout in v1.20 and existing
		// quadlets need one rewrite to gain the new Volume= lines. Cheap
		// no-op for versions that are already up to date.
		if err := podman.RewriteFPMQuadlets(); err != nil {
			fmt.Printf("  WARN: refreshing FPM quadlets: %v\n", err)
		}
		// Always write the debug bridge assets to disk so the always-mounted
		// FPM volumes have valid bind-mount sources even on a fresh install
		// where the user hasn't toggled the bridge yet.
		if err := podman.EnsureDumpAssets(); err != nil {
			fmt.Printf("  WARN: writing debug bridge assets: %v\n", err)
		}
		if err := podman.EnsureProfilerAssets(); err != nil {
			fmt.Printf("  WARN: writing profiler assets: %v\n", err)
		}
		if err := podman.EnsureDevtoolsAssets(); err != nil {
			fmt.Printf("  WARN: writing devtools assets: %v\n", err)
		}
		if err := podman.EnsureMailAssets(); err != nil {
			fmt.Printf("  WARN: writing mail assets: %v\n", err)
		}
	}

	installui.Enter(phaseServices)
	// 7. Pull images before touching DNS so registry lookups use the system
	// resolver. On macOS ConfigureResolver() redirects .test queries through
	// lerd-dns; doing pulls first ensures the system DNS is intact for all
	// registry traffic (docker.io, ghcr.io, etc.).
	// The nginx image is declared once, in the quadlet template.
	nginxImage := podman.ServiceImage(podman.WebServerUnit)
	var pullJobs []BuildJob
	// The host's nginx comes from Homebrew, so there is no image to pull.
	if !webserver.OnHost() {
		pullJobs = append(pullJobs, BuildJob{Label: "Pulling " + nginxImage, Run: podman.PullNginxImage})
		webServerPullPlan(nginxImage).Fill().Report(os.Stdout)
	}
	for _, job := range pullJobs {
		step(job.Label)
		if err := job.Run(io.Discard); err != nil {
			fmt.Printf("WARN: %v\n", err)
			continue
		}
		ok()
	}

	// Pull/build all service and FPM images before touching DNS. On macOS,
	// ConfigureResolver() redirects .test DNS through lerd-dns; any registry
	// pull after that point uses the overridden resolver which may not yet
	// forward non-.test queries correctly on a fresh install.
	if lerdSystemd.IsAutostartEnabled() {
		_, changed := prepareImages()
		changedQuadlets = append(changedQuadlets, changed...)
	}

	// 8. Systemd / services
	step("Reloading service manager")
	if err := services.Mgr.DaemonReload(); err != nil {
		return err
	}
	ok()

	// Read once: with autostart disabled, install must not enable or start a
	// unit the user keeps off, or `lerd update` would flip them all back on.
	autostartOn := lerdSystemd.IsAutostartEnabled()

	// On macOS dns, nginx, the watcher and the UI all run under the supervisor,
	// so it has to exist before any of them is started below.
	if platform.Current.WorkerSupervisor {
		if err := installSupervisor(autostartOn); err != nil {
			return err
		}
	}

	// Start containers removed by the network recreate. Runs after the
	// quadlet refresh + DaemonReload so they come up on fresh quadlets.
	migratedSet := make(map[string]bool, len(migrated))
	for _, c := range migrated {
		migratedSet[c] = true
		step("starting " + c + " (network migration)")
		if err := podman.StartUnit(c); err != nil {
			feedback.Warn("%v", err)
		} else {
			ok()
		}
	}

	// Workers run inside a custom container, and with autostart off nothing
	// below would start one that its restart left down.
	var runningWorkers []string
	if len(changedQuadlets) > 0 {
		runningWorkers = runningInContainerWorkers()
	}

	// Migration safety net: restart any container whose quadlet content
	// actually changed during this install run, EXCEPT lerd-nginx /
	// lerd-dns (handled separately) and anything we just started above.
	for _, name := range changedQuadlets {
		if name == podman.WebServerUnit || name == "lerd-dns" || migratedSet[name] {
			continue
		}
		if running, _ := podman.ContainerRunning(name); !running {
			continue
		}
		step("restarting " + name + " (its quadlet changed)")
		if err := services.Mgr.Restart(name); err != nil {
			feedback.Warn("%v", err)
		} else {
			ok()
		}
	}
	restoreInContainerWorkers(runningWorkers)

	if wantDNS {
		// Always restart: lerd-dns runs the lerd binary, so this is what moves it
		// onto the version just installed, and a native restart takes milliseconds.
		step("Starting lerd-dns")
		if err := services.Mgr.Restart("lerd-dns"); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()

		step("Waiting for lerd-dns to be ready")
		if err := dns.WaitReady(15 * time.Second); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()

		feedback.Line("configuring DNS resolver")
		dns.NoteNixOSOwnsResolver()
		if !dns.HostOwnsResolver() && !dns.SudoIsQuiet() {
			// Without lerd's sudo rule a step below may ask with no notice of its own.
			feedback.Sudo("Pointing this machine's resolver at lerd-dns")
		}
		if err := dns.ConfigureResolver(); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
	}

	var nginxErr error
	if autostartOn || nginxRestartOwed {
		running := webserver.Running()
		unitChanged := loopbackRedirectAdded || slices.Contains(changedQuadlets, podman.WebServerUnit)
		// The host's nginx has no image to fall behind, only a unit to rewrite.
		restart := !running || unitChanged
		if !webserver.OnHost() {
			restart = nginxNeedsRestart(running, unitChanged, podman.ContainerImageID(podman.WebServerUnit), podman.LocalImageID(nginxImage))
		}
		if restart {
			step("Starting lerd-nginx")
			if nginxErr = services.Mgr.Restart(podman.WebServerUnit); nginxErr != nil {
				fmt.Printf("    WARN: %v\n", nginxErr)
			} else {
				ok()
			}
		} else {
			step("Reloading lerd-nginx")
			if err := webserver.Reload(); err != nil {
				fmt.Printf("    WARN: %v\n", err)
			} else {
				ok()
			}
		}
	}
	if nginxMoved {
		if err := writeContainerHostsUnlessParked(withoutPodman); err != nil {
			feedback.Warn("pointing containers at nginx: %v", err)
		}
	}

	step("Writing watcher service")
	if content, err := lerdSystemd.GetUnit("lerd-watcher"); err == nil {
		if err := writeUserServiceWithReload("lerd-watcher", content); err != nil {
			return err
		}
		if autostartOn {
			if err := services.Mgr.Enable("lerd-watcher"); err != nil {
				fmt.Printf("    WARN: %v\n", err)
			}
		}
	}
	ok()

	if shouldRestartDaemon("lerd-watcher", autostartOn) {
		step("Restarting watcher service")
		if err := services.Mgr.Restart("lerd-watcher"); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()
	}

	step("Writing UI service")
	if content, err := lerdSystemd.GetUnit("lerd-ui"); err == nil {
		if err := writeUserServiceWithReload("lerd-ui", content); err != nil {
			return err
		}
		if autostartOn {
			if err := services.Mgr.Enable("lerd-ui"); err != nil {
				fmt.Printf("    WARN: %v\n", err)
			}
		}
	}
	ok()

	if shouldRestartDaemon("lerd-ui", autostartOn) {
		step("Starting lerd-ui")
		if err := services.Mgr.Restart("lerd-ui"); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()
	}

	step("Writing tray service")
	if content, err := lerdSystemd.GetUnit("lerd-tray"); err == nil {
		if err := writeUserServiceWithReload("lerd-tray", content); err != nil {
			return err
		}
		// The helper dies on every start when its appindicator library is
		// absent, which an immutable image can't install without layering a
		// package and rebooting. Leave the unit on disk but don't run it, or
		// the failures drag the whole systemd user session to "degraded".
		if !trayEnabled() {
			// Turned off on purpose, or on WSL, where the Windows desktop app
			// owns the tray: why it couldn't run is not worth a note.
			disableTrayUnit()
		} else if reason := tray.Unavailable(tray.HelperPath()); reason != "" {
			disableTrayUnit()
			feedback.Note("system tray unavailable: " + reason)
		} else if autostartOn {
			if err := services.Mgr.Enable("lerd-tray"); err != nil {
				fmt.Printf("    WARN: %v\n", err)
			}
		}
	}
	ok()

	installui.Enter(phaseFinish)
	// Asked before the launcher, which steps aside once the app is there.
	app := defaultDesktopAppOffer()
	app.ask = choices.asker(askApp, app.ask)
	if yes, asked := choices.Yes(askApp); asked && choices.kept != nil {
		app.declined = func() bool { return !yes && choices.kept.appOff }
	}
	offerDesktopApp(unattended, app)
	if native, asked := choices.Yes(askNotify); asked {
		target := config.NotifyTargetBrowser
		if native {
			target = config.NotifyTargetNative
		}
		if err := runNotifyTarget(target); err != nil {
			feedback.Warn("could not save where notifications go: %v", err)
		}
	}

	// The clickable launcher, so starting lerd and opening the dashboard needs
	// no terminal: an app bundle in ~/Applications on macOS, a desktop entry on
	// Linux. `lerd update` re-execs this install, which is what repoints an
	// entry written by an older version at the binary that is live now.
	if desktopapp.Path() != "" {
		step("Writing the " + desktopapp.Name + " launcher")
		if _, err := desktopapp.Install(); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()
	}

	// Restore worker / queue / schedule unit FILES from .lerd.yaml so the
	// systemd state is repaired regardless of the autostart setting — the
	// files have to exist for the user to be able to flip autostart back
	// on later. restoreSiteInfrastructure only writes files for units
	// that don't already exist, so this is a no-op for ordinary updates.
	restoreSiteInfrastructure()

	// Ensure all globally configured services have unit files on disk.
	// On macOS this writes launchd plists for any service that has a config
	// entry but no plist (e.g. services installed before the macOS port, or
	// after a clean install from config backup).
	migrateServiceUnits()

	// Build any missing derived FrankenPHP image regardless of autostart: the
	// quadlet refresh above already rewrote FrankenPHP quadlets to point at the
	// localhost derived image, so the image must exist or the next container
	// restart (reboot, manual, a php.ini save) would reference a missing image.
	// It never restarts a container, so it's safe with autostart disabled.
	if jobs := frankenPHPBuildJobs(activeFrankenPHPVersions()); len(jobs) > 0 {
		feedback.Header("Building FrankenPHP images")
		RunParallel(jobs) //nolint:errcheck
	}

	// Start service containers and workers only when autostart is on.
	// When the user has explicitly disabled autostart we leave them
	// stopped — `lerd update` running install via re-exec must not flip
	// disabled units back on.
	if autostartOn {
		// Rebuild FPM images when the embedded Containerfile changed since
		// the last build — BuildFPMImage no-ops when the image already
		// exists, so `brew upgrade && lerd install` would otherwise ship
		// new binary against stale images. Gated by autostartOn because
		// php:rebuild restarts FPM and worker units unconditionally.
		activeFPM, _ := phpDet.ListInstalled()
		// A rebuild is an image operation, and php:rebuild refuses outright on
		// the native runtime, so an install there ended on a failure for work
		// that should never have been attempted.
		// Judged against the versions install actually builds. An installed
		// version nothing serves is never ensured here, so its image keeps an
		// older recipe for as long as it stays unused, and checking it turned
		// every install into a full rebuild of the ones just built.
		if lifecycle.FPMContainersWanted() &&
			(podman.NeedsFPMRebuild(ensuredFPMVersions()) || podman.NeedsFrankenPHPRebuild(activeFrankenPHPVersions())) {
			rebuildStalePHPImages(runPHPRebuild)
		}

		// Start the installed PHP FPM containers whose images are now available,
		// or take them down where PHP runs on the host and they serve nothing.
		fpmStart, fpmStop := fpmVersionsToSettle(activeFPM, lifecycle.FPMContainersWanted())
		if len(fpmStart) > 0 {
			var fpmJobs []BuildJob
			for _, v := range fpmStart {
				short := strings.ReplaceAll(v, ".", "")
				if podman.RunSilent("image", "exists", "lerd-php"+short+"-fpm:local") != nil {
					continue // image still missing, skip
				}
				unit := podman.FPMUnitName(v)
				fpmJobs = append(fpmJobs, BuildJob{
					Label: "php" + short + "-fpm",
					Run:   func(_ io.Writer) error { return podman.StartUnit(unit) },
				})
			}
			if len(fpmJobs) > 0 {
				feedback.Header("Starting PHP-FPM")
				RunParallel(fpmJobs) //nolint:errcheck
			}
		}
		// The native counterpart: uninstall removes the pools' units, so bring
		// them back the way lerd start does. Does nothing in container mode.
		startNativeRuntime()
		// Left running by an install that predates this, and revived by the
		// quadlet's restart policy ever since.
		for _, v := range fpmStop {
			unit := podman.FPMUnitName(v)
			if !podman.ContainerRunningQuiet(unit) {
				continue
			}
			if err := podman.StopUnit(unit); err != nil {
				feedback.Warn("stopping %s: %v", unit, err)
			}
		}

		startRestoredServices()
		startPerSiteContainers()
		// Same pin as lerd start: an install brings the bridge up fresh.
		if err := podman.PinBridgeMAC("lerd"); err != nil {
			feedback.Warn("pin the lerd bridge address: %v", err)
		}
	}

	// Pull the current preset for every installed service and re-render what it
	// changed. A store preset that adds a file mount or moves a dashboard behind
	// the lerd-ui proxy reaches a running container only through this pass, and
	// the surfaces that read the preset itself switch over the moment it lands,
	// so a service left on its old unit answers nowhere the dashboard looks.
	// After the start above, not before: the family-discovery pass that follows a
	// start rewrites a consumer's unit too, and a reconcile that ran first would
	// have its restart undone by a unit written after it.
	refreshPresetsThenReconcile()

	if (first || choices.kept != nil) && !oldInstallScript() {
		setupOmarchy()
	}
	killTray()
	if trayEnabled() {
		_ = launchTray()
	}

	installAutostart()
	choices.autostartAfter()
	installCleanupScript()

	choices.saveChangedShims()
	step("Adding shell PATH configuration")
	if err := addShellShims(wantLerdNode); err != nil {
		fmt.Printf("    WARN: %v\n", err)
	}
	if err := shims.Reconcile(choices.shims(clientShimPrompter())); err != nil {
		fmt.Printf("    WARN: %v\n", err)
	}
	if platform.Current.WindowsSide {
		if err := restoreOrRefreshWindowsSide(); err != nil {
			fmt.Printf("    WARN: Windows side: %v\n", err)
		}
	}
	ok()
	noteShadowedComposer()

	if wantLerdNode {
		ensureDefaultNode()
	}

	// Re-sync host workers to the current JS runtime once the Node-management
	// state is finalized. This makes "install bun, then `lerd update`" switch
	// Vite and friends onto bun with no manual re-link, and makes answering the
	// management question move existing workers onto the manager that answer
	// selects, the way node:manage / node:unmanage already do. Gated on autostart
	// (don't start units the user disabled); change-detection inside means only
	// workers whose command actually changes get restarted. It runs on every
	// install because a unit written by another binary, 1.35.0 after a rollback,
	// can still name the fnm this install just removed.
	if autostartOn {
		regenerateHostWorkers()
	}

	refreshStoreFrameworks(storeIndex)
	refreshGlobalMCPSkills()
	mcp := defaultGlobalMCPOffer()
	mcp.ask = choices.asker(askMCP, mcp.ask)
	if yes, asked := choices.Yes(askMCP); asked && choices.kept != nil {
		mcp.declined = func() bool { return !yes && choices.kept.mcpOff }
	}
	offerGlobalMCP(unattended, mcp)
	refreshProjectMCPSkills()

	if !runtimesFirst {
		choices.applyRuntimes()
	}
	choices.installServices()
	if len(choices.services()) > 0 {
		if err := shims.Reconcile(choices.shims(clientShimPrompter())); err != nil {
			feedback.Warn("client shims: %v", err)
		}
	}

	// A service whose preset declares a domain takes it here as well as at start.
	// An update runs this path, and plenty of machines never see a `lerd start`
	// between one release and the next, so leaving it to start alone would mean
	// the fix arrives for some users and not others.
	adoptDefaultServiceDomains()

	// Record which version this environment is set up for, so a binary a
	// package manager swaps underneath it is recognised on the next command.
	writeInstalledVersion(version.Version)
	// Not before: an install that stopped halfway asks its questions again.
	_ = config.ClearKeptServices()

	if nginxErr != nil {
		if other := OtherUserLerd(); other != "" {
			feedback.Begin()
			return fmt.Errorf("lerd-nginx did not start, so no site is served: %s, then run lerd install again", otherUserLerdNote(other))
		}
	}
	if err := nginxStartError(nginxErr, portConflicts, nginxPortHolder(portConflicts)); err != nil {
		feedback.Begin()
		return err
	}
	feedback.Begin()
	feedback.Done("lerd installation complete")
	feedback.Begin()
	feedback.Note("Dashboard: " + feedback.Val(dashboard.VhostURL()))
	feedback.Note("Terminal:  " + feedback.Val("lerd tui"))
	feedback.Begin()
	return nil
}

// rebuildStalePHPImages force-rebuilds the PHP images after the ensure pass.
// Offline it only says how to: the ensure pass already built any image that was
// missing, and a forced rebuild skips the offline gate and re-downloads each base.
func rebuildStalePHPImages(rebuild func() error) {
	if imagepull.Offline() {
		feedback.Note("offline: keeping the current PHP images, run `lerd php:rebuild` to refresh them")
		return
	}
	feedback.Header("Rebuilding PHP images")
	if err := rebuild(); err != nil {
		fmt.Printf("  WARN: php:rebuild failed: %v\n", err)
	}
}

// runPHPRebuild runs `lerd php:rebuild` in a child, so the rebuild happens with
// the binary install just put in place.
func runPHPRebuild() error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating lerd binary for php:rebuild: %w", err)
	}
	rebuildCmd := exec.Command(self, "php:rebuild")
	rebuildCmd.Stdout = os.Stdout
	rebuildCmd.Stderr = os.Stderr
	rebuildCmd.Stdin = os.Stdin
	return rebuildCmd.Run()
}

// nginxNeedsRestart reports whether install must restart lerd-nginx. A restart
// drops the ports, which may not come back if something else grabbed :80, so a
// container already running the local image (whoever pulled it) gets a reload.
func nginxNeedsRestart(running, quadletChanged bool, containerImage, localImage string) bool {
	return !running || quadletChanged || localImage == "" || containerImage != localImage
}

var installImageInStore = podman.ImageExists

// loopbackRedirectAdded is set when this run installed the pf redirect. The
// quadlet is unchanged then, but nginx must re-publish on its loopback ports.
var loopbackRedirectAdded bool

// nginxRestartOwed is set when this run stopped a running nginx or moved its
// publish, so it starts again even with autostart off.
var nginxRestartOwed bool

// Seams so a test places nginx without touching the developer's own.
var (
	installNginxRunningFn = webserver.Running
	installPlaceNginxFn   = webserver.Place
)

// placeNginxForInstall decides where nginx runs. A move removes the nginx that
// was serving, so one that was up is owed its start on the new home even with
// autostart off, or every site stays down until it is started by hand.
func placeNginxForInstall() (bool, error) {
	wasRunning := installNginxRunningFn()
	moved, err := installPlaceNginxFn()
	if err == nil && moved && wasRunning {
		nginxRestartOwed = true
	}
	return moved, err
}

// webServerPullPlan is the disclosure for install's nginx pull. The pull still
// runs to refresh a local image, but that moves few or no bytes, so only a
// first download is announced.
func webServerPullPlan(image string) imagepull.Plan {
	plan := imagepull.Plan{imagepull.Pull(image, "the lerd web server image")}
	return withoutKeptImages(plan, installImageInStore)
}

// withoutKeptImages drops the pulls of images already in the store, so the
// disclosure names only the downloads that really happen.
func withoutKeptImages(plan imagepull.Plan, kept func(string) bool) imagepull.Plan {
	var out imagepull.Plan
	for _, it := range plan {
		if !it.Build && kept(it.Ref) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// installSupervisor writes lerd-supervisor, the macOS job workers run under,
// and restarts it onto the new binary; its workers ride the restart.
func installSupervisor(autostartOn bool) error {
	step("Writing supervisor service")
	if content, err := lerdSystemd.GetUnit(services.SupervisorUnit); err == nil {
		if err := writeUserServiceWithReload(services.SupervisorUnit, content); err != nil {
			return err
		}
		if autostartOn {
			if err := services.Mgr.Enable(services.SupervisorUnit); err != nil {
				fmt.Printf("    WARN: %v\n", err)
			}
		}
	}
	ok()
	if shouldRestartDaemon(services.SupervisorUnit, autostartOn) {
		step("Restarting supervisor service")
		if err := services.RestartSupervisor(); err != nil {
			fmt.Printf("    WARN: %v\n", err)
		}
		ok()
	}
	return nil
}

// EnsureSupervisor installs and starts lerd-supervisor when it is missing or
// down, for the watcher's boot on macOS: an upgrade that only swaps the binary
// (make install, brew) never runs install, and workers would have no supervisor.
func EnsureSupervisor() error {
	content, err := lerdSystemd.GetUnit(services.SupervisorUnit)
	if err != nil {
		return err
	}
	changed, err := services.Mgr.WriteServiceUnitIfChanged(services.SupervisorUnit, content)
	if err != nil {
		return err
	}
	// launchd keeps running the plist it loaded; a changed one needs a reload.
	if changed && services.Mgr.IsActive(services.SupervisorUnit) {
		return services.Mgr.Restart(services.SupervisorUnit)
	}
	if config.IsStopped() || services.Mgr.IsActive(services.SupervisorUnit) {
		return nil
	}
	if lerdSystemd.IsAutostartEnabled() {
		return services.Mgr.Enable(services.SupervisorUnit)
	}
	return services.Mgr.Start(services.SupervisorUnit)
}

// shouldRestartDaemon reports whether install has to bounce one of the
// long-running lerd units onto the binary it just laid down. Autostart off
// means install never starts a unit the user keeps stopped, but one they are
// still running by hand would otherwise stay on the old binary for the rest of
// the session, which is what `lerd update` used to fix on its own afterwards.
func shouldRestartDaemon(name string, autostartOn bool) bool {
	return autostartOn || services.Mgr.IsActive(name)
}

// writeUserServiceWithReload writes a user service unit file and reloads
// systemd when the on-disk content changed, so the next Start/Restart
// picks up the new directives instead of the cached pre-write copy.
func writeUserServiceWithReload(name, content string) error {
	changed, err := services.Mgr.WriteServiceUnitIfChanged(name, content)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if err := services.Mgr.DaemonReload(); err != nil {
		fmt.Printf("    WARN: daemon-reload after %s: %v\n", name, err)
	}
	return nil
}

// startPerSiteContainers starts units for per-site custom containers and
// FrankenPHP runtimes. startRestoredServices only covers global services, so
// without this, uninstall+reinstall leaves these quadlets stopped on disk.
func startPerSiteContainers() {
	units := lifecycle.InstalledCustomContainerUnits()
	if len(units) == 0 {
		return
	}
	jobs := make([]BuildJob, len(units))
	for i, u := range units {
		unit := u
		label := strings.TrimPrefix(unit, "lerd-")
		jobs[i] = BuildJob{
			Label: label,
			Run:   func(_ io.Writer) error { return podman.StartUnit(unit) },
		}
	}
	feedback.Header("Starting per-site containers")
	RunParallel(jobs) //nolint:errcheck
}

// refreshUnreferencedCustomQuadlets rewrites quadlets for globally installed
// custom services, per-site custom containers, and per-site FrankenPHP
// containers the earlier per-site walk would skip, so schema changes reach every managed container.
// writeCustomFPMQuadletFn is the seam tests override to assert the refresh
// routes a custom-FPM site to its writer without spawning podman.
var writeCustomFPMQuadletFn = podman.WriteCustomFPMQuadlet

// It returns the custom containers whose quadlet changed, for the caller to restart.
func refreshUnreferencedCustomQuadlets(seenSvc map[string]bool, reg *config.SiteRegistry) (changedUnits []string) {
	if customs, err := config.ListCustomServices(); err == nil {
		for _, svc := range customs {
			if seenSvc[svc.Name] {
				continue
			}
			seenSvc[svc.Name] = true
			ensureCustomServiceQuadlet(svc) //nolint:errcheck
		}
	}
	if reg == nil {
		return nil
	}
	for _, s := range reg.Sites {
		if s.Paused || s.Ignored {
			continue
		}
		switch {
		case s.IsCustomContainer():
			unit := podman.CustomContainerName(s.Name)
			changed, err := podman.WriteCustomContainerQuadlet(s.Name, s.Path, s.ContainerPort)
			if err != nil {
				fmt.Printf("  WARN: refreshing %s quadlet: %v\n", unit, err)
			}
			if changed {
				changedUnits = append(changedUnits, unit)
			}
		case s.IsFrankenPHP():
			// A site stuck on a sub-8.2 PHP with the FrankenPHP runtime (only
			// reachable on registries written before the version guards landed)
			// would otherwise be rebuilt at a normalized-up image every refresh,
			// silently running a different PHP than it reports. Heal it to FPM.
			if !config.IsFrankenPHPVersion(s.PHPVersion) {
				site := s
				if err := siteops.DemoteFrankenPHPToFPM(&site); err != nil {
					fmt.Printf("  WARN: switching %s off FrankenPHP (no PHP %s image): %v\n", s.Name, s.PHPVersion, err)
				}
				continue
			}
			entrypoint, env := s.FrankenPHPQuadletSpec()
			if err := podman.WriteFrankenPHPQuadlet(s.Name, s.Path, s.PHPVersion, entrypoint, env); err != nil {
				fmt.Printf("  WARN: refreshing %s quadlet: %v\n", podman.FrankenPHPContainerName(s.Name), err)
			}
		case s.IsCustomFPM():
			// Without this branch a custom-FPM site's quadlet is only rewritten on
			// link, so an upgrade never back-fills additions to the FPM template
			// (the shared php.ini mount from #944), and `php:ini shared` reports
			// success while the setting silently never reaches the container.
			if err := writeCustomFPMQuadletFn(s.Name, s.PHPVersion); err != nil {
				fmt.Printf("  WARN: refreshing %s quadlet: %v\n", podman.CustomFPMContainerName(s.Name), err)
			}
		}
	}
	return changedUnits
}

// ensureSystemdLinger checks whether systemd user linger is enabled for the
// current user and runs `sudo loginctl enable-linger` if not. Without linger
// the rootless Podman containers (lerd-dns, lerd-nginx, PHP-FPM, …) get torn
// down by systemd-logind when the session goes inactive — screen blank,
// lock, switch user, logout — and lerd appears to silently stop working
// until the user manually re-runs `lerd install` or restarts the units.
//
// We only act on a clear "Linger=no" reading. If loginctl is missing or its
// output is unparseable (non-systemd init, container without logind, …) we
// silently skip rather than fail the install.
func ensureSystemdLinger() error {
	if !defaultLingerNeeded() {
		return nil
	}
	user := currentUserName()

	feedback.Warn("systemd user linger is disabled for this account")
	feedback.Note("without it, lerd's containers (DNS, nginx, PHP-FPM) are torn down by")
	feedback.Note("systemd-logind on screen blank, lock, or logout, and lerd will appear")
	feedback.Note("to stop working until you manually restart it")
	feedback.Sudo("Enabling linger via `sudo loginctl enable-linger " + user + "`")

	cmd := exec.Command("sudo", "loginctl", "enable-linger", user)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println()
		return fmt.Errorf("enabling linger: %w", err)
	}
	ok()
	return nil
}

// currentUserName resolves the login name the per-user setup steps apply to.
func currentUserName() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return os.Getenv("LOGNAME")
}

// unprivilegedPortStart reads the sysctl gating rootless binds of 80/443. ok is
// false on a kernel that does not expose it, where there is nothing to set.
var unprivilegedPortStart = func() (int, bool) {
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err != nil {
		return 0, false
	}
	val := 1024
	fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &val)
	return val, true
}

// nginxUsesPrivilegedPorts reports whether rootless Podman needs the lowered
// limit at all: it publishes a port at 1024 or above without it.
func nginxUsesPrivilegedPorts() bool {
	httpPort, httpsPort := config.NginxPorts()
	return httpPort < 1024 || httpsPort < 1024
}

func defaultUnprivPortsNeeded() bool {
	val, available := unprivilegedPortStart()
	return available && val > 80 && nginxUsesPrivilegedPorts()
}

// defaultLingerNeeded acts only on a clear "Linger=no". A missing or
// unparseable loginctl reads as nothing to do rather than as a failure.
func defaultLingerNeeded() bool {
	user := currentUserName()
	if user == "" {
		return false
	}
	if _, err := exec.LookPath("loginctl"); err != nil {
		return false
	}
	out, err := exec.Command("loginctl", "show-user", user).Output()
	if err != nil {
		// logind does not know a user reached with su. Only linger gives that
		// one the session lerd's services run in.
		_, lingers := os.Stat("/var/lib/systemd/linger/" + user)
		return installSystemdBooted() && os.IsNotExist(lingers)
	}
	return strings.Contains(string(out), "Linger=no")
}

// ensureUnprivilegedPorts checks net.ipv4.ip_unprivileged_port_start and
// offers to set it to 80 so rootless Podman can bind to ports 80 and 443.
func ensureUnprivilegedPorts() error {
	if !defaultUnprivPortsNeeded() {
		return nil
	}
	val, _ := unprivilegedPortStart()

	feedback.Warn("port 80/443 require net.ipv4.ip_unprivileged_port_start ≤ 80 (current: %d)", val)
	feedback.Note("this is needed for rootless Podman to run Nginx on standard HTTP/HTTPS ports")

	feedback.Sudo("Setting net.ipv4.ip_unprivileged_port_start=80")
	cmds := [][]string{
		{"sudo", "sysctl", "-w", "net.ipv4.ip_unprivileged_port_start=80"},
		{"sudo", "sh", "-c", "echo 'net.ipv4.ip_unprivileged_port_start=80' > /etc/sysctl.d/99-lerd-ports.conf"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("setting unprivileged port start: %w", err)
		}
	}
	ok()
	return nil
}

// downloadBinaries is implemented per-platform in install_linux.go / install_darwin.go.

// lerdManagesNode reports whether lerd is managing Node for this host
// (persisted node.managed preference, or the historical node PATH shim).
func lerdManagesNode() bool {
	return nodeDet.Managed()
}

// nodeManageDecision reports whether lerd manages Node and whether to ask. A saved
// choice or an existing shim wins silently, an update keeps what it finds, and an
// unattended install, with nobody to ask, defers only to a user's own manager.
func nodeManageDecision(fromUpdate, unattended bool, saved *bool, systemNodeDetected, userManagerDetected, shimPresent bool) (want, needPrompt, promptDefault bool) {
	if saved != nil {
		return *saved, false, *saved
	}
	if shimPresent {
		return true, false, true
	}
	if unattended {
		return !userManagerDetected, false, !userManagerDetected
	}
	if fromUpdate {
		return false, false, false
	}
	if systemNodeDetected || userManagerDetected {
		return true, true, true
	}
	return true, false, true
}

// nodeManagerChoice picks the Node version manager to drive. A saved choice is
// never revisited, except an fnm that is gone. Otherwise lerd-managed Node uses
// mise, and declining hands Node back to the user's nvm or fnm.
func nodeManagerChoice(saved string, wantLerdNode bool, userManager string, fnmPresent, fnmIsUsers bool) string {
	if saved != "" && (saved != "fnm" || fnmPresent) {
		return saved
	}
	if !wantLerdNode && userManager != "" {
		return userManager
	}
	// An fnm already in lerd's bin dir is an install from before node.manager
	// existed, and it was driving fnm. Updates leave it there; moving it to mise
	// is the user's call, with `lerd node:manager mise`.
	if fnmPresent && !fnmIsUsers {
		return "fnm"
	}
	// New installs get mise: it is signed under a stable Developer ID, so macOS
	// keeps a folder grant across version bumps where fnm loses it (#1906). A
	// config that already names a manager is left alone above.
	return "mise"
}

// nodeManagerNotice is the line an install next to the user's own manager prints
// about the one it chose. An fnm kept from an older install is not news.
func nodeManagerNotice(manager, userManager string) string {
	switch manager {
	case userManager:
		return "leaving Node to your " + manager + ", lerd will run npm and npx through it"
	case "fnm":
		return ""
	}
	return "using " + manager + " for lerd-managed Node, switch with: lerd node:manager " + userManager
}

// ensureNodeManaged is called by the node:install/use/uninstall commands to
// guard against running version-manager operations while the user has opted out of
// lerd-managed Node. Prompts for confirmation and writes shims on accept.
// Returns an error when stdin is not a TTY so scripted callers fail loudly
// instead of silently flipping the user's choice.
func ensureNodeManaged() error {
	if lerdManagesNode() {
		return nil
	}
	if fi, err := os.Stdin.Stat(); err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
		return fmt.Errorf("lerd is not managing Node.js; run 'lerd install' to enable it")
	}
	fmt.Println("Lerd is currently using your system Node.js.")
	if nodeDet.WritesPathShims(nodeDet.Active()) {
		fmt.Println("Continuing will install lerd-managed shims into", config.BinDir(), "and override your system node, npm and npx in PATH.")
	} else {
		fmt.Println("Continuing will let lerd drive your existing nvm for install/use/default (your shell's nvm keeps owning node/npm/npx on PATH).")
	}
	if !confirmInstallPromptDefault("Switch to lerd-managed Node.js?", false) {
		return fmt.Errorf("aborted")
	}
	if err := addShellShims(true); err != nil {
		return fmt.Errorf("writing shims: %w", err)
	}
	persistNodeManaged(true)
	return nil
}

// ensureDefaultNode installs the configured default Node.js version via the
// active version manager and pins it as the default if no version is already set
// up. Skips when the manager already has a working default so reruns of
// `lerd install` stay quiet.
func ensureDefaultNode() {
	mgr := nodeDet.Active()
	if !mgr.Available() {
		fmt.Printf("    WARN: %s not found, skipping default Node install\n", mgr.Name())
		return
	}
	if mgr.HasDefault() {
		return
	}
	version := "22"
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil && cfg.Node.DefaultVersion != "" {
		version = cfg.Node.DefaultVersion
	}
	step(fmt.Sprintf("Installing Node.js %s", version))
	if err := mgr.Install(version); err != nil {
		fmt.Printf("    WARN: %v\n", err)
		return
	}
	if err := mgr.SetDefault(version); err != nil {
		fmt.Printf("    WARN: %v\n", err)
		return
	}
	ok()
}

// detectSystemNode returns a hint about an existing node install outside of
// lerd's own bin dir, or "" if none can be found. Probes node/npm/npx in PATH
// and well-known version-manager directories (nvm, volta, mise, asdf, fnm),
// since most version managers inject node via a shell hook rather than a
// static PATH entry and would otherwise be invisible here.
func detectSystemNode() string {
	lerdBin := config.BinDir()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == lerdBin {
			continue
		}
		for _, bin := range []string{"node", "npm", "npx"} {
			candidate := filepath.Join(dir, bin)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		for _, rel := range []string{
			".nvm/versions/node",
			".volta/bin",
			".local/share/mise/installs/node",
			".asdf/installs/nodejs",
			".local/share/fnm/node-versions",
			"Library/Application Support/fnm/node-versions",
		} {
			p := filepath.Join(home, rel)
			if entries, err := os.ReadDir(p); err == nil && len(entries) > 0 {
				return p
			}
		}
	}
	return ""
}

// detectUserManager names the version manager the user installed themselves, so
// declining lerd-managed Node can hand Node back to it. An nvm wins over an fnm.
func detectUserManager() string {
	if nodeDet.ScriptPresent() {
		return "nvm"
	}
	if nodeDet.UserFnm() != "" {
		return "fnm"
	}
	return ""
}

// parseDNSMode maps the --dns flag to a wantDNS bool. It lets the installer
// script ask the .test/.localhost question up front (so it can skip the
// HTTPS-only prerequisites for localhost mode) and hand the answer to
// `lerd install` instead of prompting twice. An empty or unrecognised value
// returns ok=false so the caller falls back to the interactive prompt.
func parseDNSMode(flag string) (enabled bool, ok bool) {
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "managed", "enabled", "test", "on", "yes", "true":
		return true, true
	case "localhost", "disabled", "off", "no", "false":
		return false, true
	default:
		return false, false
	}
}

// dnsManageDecision resolves whether lerd should manage DNS for this install
// run, and whether the question must be asked. The choice is asked once and then
// remembered: the --dns flag always wins, an update honours the saved choice
// silently, and any run over an existing config honours the saved choice without
// re-prompting. Only a genuine first install (no config file yet) asks, and it
// defaults to managed. After that the mode is flipped with dns:enable /
// dns:disable, not by re-running the installer. When needPrompt is true the
// caller runs the prompt and overrides want with the answer.
func dnsManageDecision(fromUpdate, configExisted bool, flag *bool, savedEnabled bool) (want, needPrompt bool) {
	if flag != nil {
		return *flag, false
	}
	if fromUpdate || configExisted {
		return savedEnabled, false
	}
	return true, true
}

// resolveDNSChoice decides whether lerd manages local DNS for this run, and
// prompts when the answer is not already settled. It runs early because the
// answer decides whether the root pass installs the resolver sudoers grant.
// haveConfig is false when the config could not be read, in which case the
// caller skips the TLD and persistence side effects and proceeds with DNS on.
func resolveDNSChoice(fromUpdate, configExisted bool, dnsFlag string, choices installChoices) (want, haveConfig, prevEnabled bool, prevTLD string) {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		if err != nil {
			fmt.Printf("    WARN: load config (%v); proceeding with DNS enabled\n", err)
		}
		return true, false, true, "test"
	}
	prevEnabled = cfg.DNS.Enabled
	prevTLD = "test"
	// Ahead of the saved choice, which a try that failed halfway may have left.
	if site := choices.Answers[askSites]; site != "" {
		return site == "dns", true, prevEnabled, cmp.Or(cfg.DNS.TLD, prevTLD)
	}
	if cfg.DNS.TLD != "" {
		prevTLD = cfg.DNS.TLD
	}
	var flagDNS *bool
	if v, ok := parseDNSMode(dnsFlag); ok {
		flagDNS = &v
	}
	want, needPrompt := dnsManageDecision(fromUpdate, configExisted, flagDNS, prevEnabled)
	if needPrompt {
		want = confirmInstallPromptDefault(
			"Let lerd manage DNS for local sites (No: use *.localhost, no lerd-dns, no HTTPS)?",
			true,
		)
	}
	return want, true, prevEnabled, prevTLD
}

// tldAfter is the domain ending once DNS goes from was to want. Only the ending
// that belongs to the old state moves, so a custom one stays.
func tldAfter(tld string, was, want bool) string {
	switch {
	case was && !want && tld == "test":
		return "localhost"
	case !was && want && tld == "localhost":
		return "test"
	}
	return tld
}

// confirmInstallPromptDefault asks a yes/no question with a default for an empty
// answer, so a re-run can mirror the previous choice. It falls back to /dev/tty
// when lerd is piped, e.g. `curl ... | bash` -> `lerd install`.
func confirmInstallPromptDefault(question string, defaultYes bool) bool {
	src, closer, ok := promptSource()
	if !ok {
		ans := "yes"
		if !defaultYes {
			ans = "no"
		}
		feedback.Prompt(question, defaultYes)
		fmt.Println(feedback.Dim("(no terminal, defaulting to " + ans + ")"))
		return defaultYes
	}
	if closer != nil {
		defer closer.Close()
	}
	return readConfirmAnswer(src, question, defaultYes)
}

// promptSource returns a reader suitable for interactive prompts. It prefers
// os.Stdin when it is a TTY, otherwise opens /dev/tty. The returned closer is
// non-nil only for /dev/tty and must be closed by the caller.
func promptSource() (io.Reader, io.Closer, bool) {
	if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
		return os.Stdin, nil, true
	}
	if tty, err := os.Open("/dev/tty"); err == nil {
		return tty, tty, true
	}
	return nil, nil, false
}

// askYesNo asks only on a real terminal: promptSource takes any character
// device, and /dev/null's EOF would read as the default yes.
func askYesNo(question string) (yes, answered bool) { return askYesNoDefault(question, true) }

func askYesNoDefault(question string, defaultYes bool) (yes, answered bool) {
	r := io.Reader(os.Stdin)
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		tty, err := os.Open("/dev/tty")
		if err != nil {
			return false, false
		}
		defer tty.Close()
		if !term.IsTerminal(int(tty.Fd())) {
			return false, false
		}
		r = tty
	}
	feedback.Prompt(question, defaultYes)
	return readYesNo(r, defaultYes)
}

func readConfirmAnswer(r io.Reader, question string, defaultYes bool) bool {
	feedback.Prompt(question, defaultYes)
	answer := strings.TrimSpace(strings.ToLower(readLine(r)))
	if answer == "" {
		return defaultYes
	}
	return answer != "n" && answer != "no"
}

// readLine reads a single line, one byte at a time, stopping after the first
// newline. Reading unbuffered is deliberate: successive prompts share the
// terminal, so a buffered reader would pull typed-ahead input past this line and
// discard it, making the next prompt block. Byte-at-a-time leaves the rest in
// the terminal buffer for the following prompt.
func readLine(r io.Reader) string {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if buf[0] == '\n' {
				break
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			break
		}
	}
	return b.String()
}

// shimPreamble opens a shim with the lerd binary it should run: the path
// recorded when the shim was written, or plain `lerd` from PATH when that path
// has gone. A package manager that moves the binary under lerd's feet (a
// Homebrew upgrade retires the previous version's keg) would otherwise leave
// every shim pointing at a file that is no longer there.
func shimPreamble(lerdBin string) string {
	return fmt.Sprintf("#!/bin/sh\nLERD=%q\n[ -x \"$LERD\" ] || LERD=lerd\n", lerdBin)
}

// toolShimScript runs a pinned tool on lerd's php and composer, or a composer
// global of the same name while the tool is missing.
func toolShimScript(lerdBin, binDir, composerHome, name string, shim tools.Shim) string {
	pinCache := ""
	if c := shim.PinCache; c.File != "" {
		pinCache = fmt.Sprintf(`  if [ "$1" = %q ]; then
    mkdir -p "$HOME/%s" && cp "$TOOL.version" "$HOME/%s"
  fi 2>/dev/null
`, c.Before, filepath.Dir(c.File), c.File)
	}
	return shimPreamble(lerdBin) + fmt.Sprintf(`TOOL=%q
if [ -x "$TOOL" ]; then
%s  PATH=%q:"$PATH" exec "$TOOL" "$@"
fi
exec "$LERD" php %q "$@"
`, filepath.Join(binDir, name), pinCache, binDir, filepath.Join(composerHome, "vendor", "bin", shim.Command))
}

func addShellShims(manageNode bool) error {
	home, _ := os.UserHomeDir()
	binDir := config.BinDir()
	// Use the running binary so shims work regardless of install method
	// (Homebrew at /opt/homebrew/opt/lerd/bin/lerd, manual at ~/.local/bin/lerd).
	lerdBin := config.LerdBinary()

	// Write php shim
	phpShim := shimPreamble(lerdBin) + "exec \"$LERD\" php \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "php"), []byte(phpShim), 0755); err != nil {
		return fmt.Errorf("writing php shim: %w", err)
	}

	// Write composer shim. Routes through `lerd composer` so global installs
	// land in lerd's bin dir as wrappers (mirroring the npm flow), falling
	// back to a direct `lerd php composer.phar` invocation when the lerd
	// binary is not reachable (containers where the glibc binary can't run).
	composerShim := shimPreamble(lerdBin) + fmt.Sprintf("if [ -x \"$LERD\" ]; then\n  exec \"$LERD\" composer \"$@\"\nfi\nexec \"$LERD\" php %q \"$@\"\n", composer.PharPath())
	if err := os.WriteFile(filepath.Join(binDir, "composer"), []byte(composerShim), 0755); err != nil {
		return fmt.Errorf("writing composer shim: %w", err)
	}

	for _, name := range tools.ShimmedNames() {
		shim, _ := tools.ShimFor(name)
		script := toolShimScript(lerdBin, binDir, composerHomeDir(), name, shim)
		if err := os.WriteFile(filepath.Join(binDir, shim.Command), []byte(script), 0755); err != nil {
			return fmt.Errorf("writing %s shim: %w", shim.Command, err)
		}
	}

	// Shims only where the manager needs them: lerd ones ahead of nvm make `nvm ls`
	// hang, and a user's own fnm owns PATH too. Otherwise stale shims are removed, so
	// a prior managed install stops masking the user's node.
	if manageNode && nodeDet.WritesPathShims(nodeDet.Active()) {
		mgr := nodeDet.Active()
		for _, bin := range []string{"node", "npm", "npx"} {
			shim := mgr.ShimScript(lerdBin, bin)
			if err := os.WriteFile(filepath.Join(binDir, bin), []byte(shim), 0755); err != nil {
				return fmt.Errorf("writing %s shim: %w", bin, err)
			}
		}
	} else {
		for _, bin := range []string{"node", "npm", "npx"} {
			if err := os.Remove(filepath.Join(binDir, bin)); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("removing %s shim: %w", bin, err)
			}
		}
	}

	if pathShimDisabled() {
		removeShellPathEntry(home)
	} else if err := writeShellPathEntry(home, binDir); err != nil {
		return err
	}
	installShellCompletions(home, lerdBin)
	return nil
}

// pathShimDisabled reports whether the user opted out of the shell PATH entry
// (`lerd path:disable`). Best-effort: an unreadable config keeps the default.
func pathShimDisabled() bool {
	cfg, err := config.LoadGlobal()
	return err == nil && cfg != nil && cfg.Shims.PathDisabled
}

// writeShellPathEntry puts lerd's bin dir on the PATH of the user's shell:
// an rc export for bash/zsh, a dedicated conf.d file for fish.
func writeShellPathEntry(home, binDir string) error {
	shell := os.Getenv("SHELL")
	switch {
	case isShell(shell, "fish"):
		fishConfigDir := filepath.Join(home, ".config", "fish", "conf.d")
		if err := os.MkdirAll(fishConfigDir, 0755); err != nil {
			return err
		}
		// The same file can hold the line that puts lerd itself on PATH.
		data, err := os.ReadFile(fishPathFile(home))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		line := fmt.Sprintf("set -gx PATH %s $PATH\n", binDir)
		if strings.Contains(string(data), line) {
			return nil
		}
		return os.WriteFile(fishPathFile(home), append(data, line...), 0644)
	case isShell(shell, "zsh"):
		return appendShellRC(filepath.Join(home, ".zshrc"), binDir)
	default:
		return appendShellRC(bashRCPath(home), binDir)
	}
}

// removeShellPathEntry removes the PATH entry writeShellPathEntry wrote, in
// every shell's location so a shell switch leaves nothing behind: the "# Lerd"
// block in bash/zsh rc files and the PATH line in fish's conf.d/lerd.fish
// (deleting the file when nothing else remains). The installer's "# Added by
// Lerd installer" block is left alone — it puts the lerd binary itself on
// PATH, not the shims.
func removeShellPathEntry(home string) {
	for _, rc := range []string{
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".zshrc"),
	} {
		removeMarkedBlock(rc, "# Lerd", 1)
	}
	fishConf := filepath.Join(home, ".config", "fish", "conf.d", "lerd.fish")
	data, err := os.ReadFile(fishConf)
	if err != nil {
		return
	}
	var kept []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "set -gx PATH ") &&
			strings.Contains(line, config.BinDir()) {
			continue
		}
		kept = append(kept, line)
	}
	rest := strings.Join(kept, "\n")
	if strings.TrimSpace(rest) == "" {
		os.Remove(fishConf) //nolint:errcheck
		return
	}
	if rest != string(data) {
		os.WriteFile(fishConf, []byte(rest), 0644) //nolint:errcheck
	}
}

// installShellCompletions installs the completion script for the user's shell.
// Kept separate from the PATH entry so completions for `lerd` itself survive
// path:disable.
func installShellCompletions(home, lerdBin string) {
	shell := os.Getenv("SHELL")
	switch {
	case isShell(shell, "fish"):
		installCompletion(lerdBin, "fish", filepath.Join(home, ".config", "fish", "completions"), "lerd.fish")
	case isShell(shell, "zsh"):
		zshFunctionsDir := filepath.Join(home, ".local", "share", "zsh", "site-functions")
		if err := os.MkdirAll(zshFunctionsDir, 0755); err == nil {
			installCompletion(lerdBin, "zsh", zshFunctionsDir, "_lerd")
			ensureZshFpath(filepath.Join(home, ".zshrc"), zshFunctionsDir)
		}
	default:
		bashCompDir := filepath.Join(home, ".local", "share", "bash-completion", "completions")
		if err := os.MkdirAll(bashCompDir, 0755); err == nil {
			installCompletion(lerdBin, "bash", bashCompDir, "lerd")
		}
	}
}

func appendShellRC(rcFile, binDir string) error {
	data, _ := os.ReadFile(rcFile)
	line := fmt.Sprintf("export PATH=\"%s:$PATH\"", binDir)
	if strings.Contains(string(data), line) {
		return nil
	}
	f, err := os.OpenFile(rcFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(fmt.Sprintf("\n# Lerd\n%s\n", line))
	return err
}

func isShell(shell, name string) bool {
	return len(shell) > 0 && filepath.Base(shell) == name
}

// installCompletion generates and writes a shell completion script for lerd.
func installCompletion(lerdBin, shell, dir, filename string) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	// Skip if lerdBin looks like a test binary to avoid re-entering test code.
	if strings.HasSuffix(lerdBin, ".test") || strings.Contains(lerdBin, "/tmp/") {
		return
	}
	out, err := exec.Command(lerdBin, "completion", shell).Output()
	if err != nil {
		return
	}
	os.WriteFile(filepath.Join(dir, filename), out, 0644) //nolint:errcheck
}

// ensureZshFpath appends a fpath line for dir to the zshrc if not already present.
func ensureZshFpath(zshrc, dir string) {
	data, _ := os.ReadFile(zshrc)
	line := fmt.Sprintf("fpath=(%s $fpath)", dir)
	if strings.Contains(string(data), line) {
		return
	}
	f, err := os.OpenFile(zshrc, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "\n# Lerd completions\n%s\nautoload -Uz compinit && compinit\n", line)
}

// frankenPHPBuildJobs returns a spinner job per FrankenPHP version whose derived
// image is missing or stale. Buffering the build behind RunParallel keeps a
// several-minute podman build from spilling its whole log over the install
// output, the way the PHP-FPM builds already do.
func frankenPHPBuildJobs(versions []string) []BuildJob {
	var jobs []BuildJob
	for _, v := range versions {
		ver := v
		if !needsFrankenPHPRebuild([]string{ver}) {
			continue
		}
		jobs = append(jobs, BuildJob{
			Label: "FrankenPHP " + ver,
			Run:   func(w io.Writer) error { return podman.BuildFrankenPHPImage(ver, false, w) },
		})
	}
	return jobs
}

var needsFrankenPHPRebuild = podman.NeedsFrankenPHPRebuild

// defaultPresetsToRefresh picks the built-in services whose unit install writes:
// the installed ones, plus those a keep-data uninstall recorded and nobody has
// removed since.
func defaultPresetsToRefresh(names []string, installed func(unit string) bool, kept map[string]bool, removed func(string) bool) []string {
	var out []string
	for _, n := range names {
		if installed("lerd-"+n) || (kept[n] && !removed(n)) {
			out = append(out, n)
		}
	}
	return out
}

// nginxPortHolder names the first process found on one of lerd-nginx's busy ports.
func nginxPortHolder(conflicts []PortCheck) string {
	for _, c := range conflicts {
		if c.Container != podman.WebServerUnit {
			continue
		}
		if h := PortHolder(c.Port); h != "" {
			return h
		}
	}
	return ""
}
