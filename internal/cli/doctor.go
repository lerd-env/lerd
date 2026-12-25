package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/cleanup"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/origin"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/portforward"
	"github.com/geodro/lerd/internal/services"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/tools"
	lerdUpdate "github.com/geodro/lerd/internal/update"
	"github.com/geodro/lerd/internal/version"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/geodro/lerd/internal/wsl"
	"github.com/spf13/cobra"
)

// NewDoctorCmd returns the doctor command.
func NewDoctorCmd() *cobra.Command {
	var fix, yes, dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose your Lerd environment and report issues",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runDoctor(fix, yes, dryRun, asJSON)
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "Offer to apply the automatic repairs for any findings")
	cmd.Flags().BoolVar(&yes, "yes", false, "With --fix, apply fixes without prompting (heavy fixes still confirm)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "With --fix, show what would be repaired without changing anything")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the findings as JSON (each carries a fix tier), instead of the human report")
	return cmd
}

func runDoctor(fix, yes, dryRun, asJSON bool) error {
	if asJSON {
		rep, err := RunDoctorReport()
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	useColor := feedback.Animated()
	rep, err := runDoctorInto(os.Stdout, useColor)
	if err != nil {
		return err
	}
	if !fix {
		return nil
	}
	return runDoctorFix(os.Stdout, rep, yes, dryRun)
}

// RunDoctorTo runs the full doctor diagnostic, writing human-readable output
// to w. When useColor is false ANSI escapes are stripped so the output is
// safe to embed in a plain-text file (used by `lerd bug-report`). Returns
// the failure and warning counts for callers that want to summarise.
func RunDoctorTo(w io.Writer, useColor bool) (fails, warns int, err error) {
	rep, err := runDoctorInto(w, useColor)
	return rep.Failures, rep.Warnings, err
}

// RunDoctorReport runs the full diagnostic without printing and returns the
// structured findings, used by `lerd doctor --fix` and the MCP diag tool.
func RunDoctorReport() (DoctorReport, error) {
	return runDoctorInto(io.Discard, false)
}

func runDoctorInto(w io.Writer, useColor bool) (DoctorReport, error) {
	rep := &DoctorReport{Version: version.String()}
	section := ""
	ok := func(label string) {
		fmt.Fprintf(w, "  %s %s\n", feedback.GreenIf(useColor, feedback.GlyphOK), label)
		rep.add(Finding{Section: section, Name: label, Status: "ok"})
	}
	fail := func(label, msg, hint string) {
		rep.Failures++
		fmt.Fprintf(w, "  %s %s  %s\n    hint: %s\n", feedback.RedIf(useColor, feedback.GlyphFail), label, msg, hint)
		rep.add(Finding{Section: section, Name: label, Status: "fail", Message: msg, Hint: hint})
	}
	warn := func(label, msg string) {
		rep.Warnings++
		fmt.Fprintf(w, "  %s %s  %s\n", feedback.AmberIf(useColor, feedback.GlyphWarn), label, msg)
		rep.add(Finding{Section: section, Name: label, Status: "warn", Message: msg})
	}
	info := func(label, val string) {
		fmt.Fprintf(w, "  %-34s %s\n", label, val)
		rep.add(Finding{Section: section, Name: strings.TrimSpace(label), Status: "info", Message: val})
	}

	fmt.Fprintf(w, "Lerd Doctor  (version %s)\n", version.String())
	fmt.Fprintln(w, "══════════════════════════════════════════════")

	// ── Prerequisites ───────────────────────────────────────────────────────
	section = "Prerequisites"
	fmt.Fprintln(w, "\n[Prerequisites]")

	if _, lookErr := exec.LookPath("podman"); lookErr != nil {
		switch status, msg, hint := podmanMissingFinding(servicesOnAppleFn() && machineParkedFn()); status {
		case "info":
			info("podman", msg)
		default:
			fail("podman binary", msg, hint)
			rep.fixLast(manualFix)
		}
	} else if runErr := podman.RunSilent("info"); runErr != nil {
		switch status, msg, hint := podmanUnreachableFinding(machineStoppedByChoice()); status {
		case "info":
			info("podman", msg)
		default:
			fail("podman", msg, hint)
			rep.fixLast(manualFix)
		}
	} else {
		ok("podman")
	}

	if config.AppleContainers() {
		if err := appleRuntimeStatusFn(); err != nil {
			fail("Apple container runtime", "not running", "run: container system start")
			rep.fixLast(manualFix)
		} else {
			ok("Apple container runtime")
		}
		if msg := appleNetworkFinding(appleForwardingFn()); msg != "" {
			warn("Apple container network", msg)
		}
	}

	// podman 4.5 is lerd's minimum on every platform: older clients reject the
	// quadlet units lerd emits and hit build regressions (#636). Probes the
	// binary directly, so it reports even when the daemon/machine is down.
	if meetsMin, ver, verErr := podman.VersionAtLeast(4, 5); verErr == nil {
		if meetsMin {
			ok(fmt.Sprintf("podman version (%s)", ver))
		} else {
			fail("podman version", "podman "+ver+" is older than the 4.5 minimum",
				"upgrade podman to 4.5 or newer: https://podman.io/docs/installation")
			rep.fixLast(manualFix)
		}
	}

	if !platform.Current.UsesMachineVM {
		if _, lookErr := exec.LookPath("crun"); lookErr != nil {
			warn("OCI runtime", "crun not found — recommended for rootless podman (install: sudo pacman -S crun / sudo apt install crun / sudo dnf install crun)")
			rep.fixLast(manualFix)
		} else {
			ok("OCI runtime (crun)")
		}

		if out, runErr := exec.Command("systemctl", "--user", "is-system-running").Output(); runErr != nil {
			state := strings.TrimSpace(string(out))
			if state == "degraded" {
				warn("systemd user session", "degraded — some units have failed")
			} else {
				fail("systemd user session", fmt.Sprintf("state=%q", state), "log in as a real user (not su); run: systemctl --user status")
			}
		} else {
			ok("systemd user session")
		}

		// The browser stores need certutil (nss-tools); without it the CA only
		// reaches the system store, so curl and PHP trust .test but Firefox and
		// Chrome warn. Only relevant when DNS/HTTPS is managed.
		if cfg, cfgErr := config.LoadGlobal(); cfgErr == nil && cfg.DNSManaged() {
			// certutil being installed says nothing about the store it writes
			// into, so the CA itself has to be found there.
			missing := certs.BrowserStoresMissingCA()
			switch {
			case !certs.BrowserTrustAvailable():
				warn("browser HTTPS trust", browserTrustGuidance(ostreeBootedFn()))
				rep.fixLast(manualFix)
			case len(missing) > 0:
				warn("browser HTTPS trust", browserTrustStoreGuidance(missing))
				rep.fixLast(manualFix)
			default:
				ok("browser HTTPS trust")
			}
		}

		// Podman orders every rootless quadlet after its network-online wait
		// unit. Where network-online.target is never pulled in (Fedora
		// Silverblue and other atomic images) that unit can only time out, and
		// every container start, plus the boot, pays the 90s.
		if lerdSystemd.NetworkWaitStalls() {
			warn("podman network-online wait", "network-online.target never activates here, so every container start stalls 90s — fix: lerd start")
			rep.fixLast(autoFix(fixNetworkWait, "", "install the podman network-online drop-in"))
		} else {
			ok("podman network-online wait")
		}

		currentUser := os.Getenv("USER")
		if currentUser == "" {
			currentUser = os.Getenv("LOGNAME")
		}
		if currentUser != "" {
			out, runErr := exec.Command("loginctl", "show-user", currentUser).Output()
			if runErr != nil || !strings.Contains(string(out), "Linger=yes") {
				warn("linger enabled", "services won't survive logout — fix: loginctl enable-linger "+currentUser)
				rep.fixLast(autoFix(fixEnableLinger, currentUser, "enable lingering so services survive logout"))
			} else {
				ok("linger enabled")
			}
		}

		// Rootless podman build preflight: a missing subuid/subgid range or a
		// missing fuse-overlayfs surface as the same opaque tar "Operation not
		// permitted" failure during image builds (#636). Both are Linux-host
		// concerns; on macOS the uid mapping and storage live inside the podman
		// machine VM. Diagnose each so the user gets a real pointer.
		if currentUser != "" {
			uid := strconv.Itoa(os.Getuid())
			for _, path := range []string{"/etc/subuid", "/etc/subgid"} {
				b, readErr := os.ReadFile(path)
				if readErr != nil || !hasSubIDRange(string(b), currentUser, uid) {
					fail(path+" range", "no sub-id range for "+currentUser+" (rootless podman builds will fail)",
						"add one: echo "+currentUser+":100000:65536 | sudo tee -a "+path+" && podman system migrate")
					rep.fixLast(manualFix)
				} else {
					ok(path + " range")
				}
			}
		}

		if _, lookErr := exec.LookPath("fuse-overlayfs"); lookErr != nil {
			warn("fuse-overlayfs", "not found — recommended for rootless overlay storage (install: sudo apt install fuse-overlayfs / sudo dnf install fuse-overlayfs / sudo pacman -S fuse-overlayfs)")
			rep.fixLast(manualFix)
		} else {
			ok("fuse-overlayfs")
		}

		// Rootless network helpers. lerd's containers run on a custom bridge
		// network, which on rootless podman requires netavark + aardvark-dns
		// plus a rootless network tool (pasta or slirp4netns). Missing any of
		// these is the "failed to mount runtime directory for rootless netns"
		// container start failure from #635 — a fresh, minimal host can lack
		// them entirely. They need sudo to install, so flag with the command.
		//
		// netavark/aardvark-dns live in libexec, not on $PATH, so ask podman
		// for the paths it actually resolved rather than LookPath (which would
		// false-fail on a healthy host). Skip the check when podman can't report
		// them (older podman without the field).
		if netavark, aardvark, probed := podman.NetworkHelpers(); probed {
			if netavark == "" {
				fail("rootless network (netavark)", "podman cannot find netavark — containers on the lerd bridge cannot start",
					"sudo apt install netavark  (or dnf/pacman); then: lerd install")
				rep.fixLast(manualFix)
			} else {
				ok("rootless network (netavark)")
			}
			if aardvark == "" {
				fail("rootless network (aardvark-dns)", "podman cannot find aardvark-dns — container DNS will not resolve",
					"sudo apt install aardvark-dns  (or dnf/pacman); then: lerd install")
				rep.fixLast(manualFix)
			} else {
				ok("rootless network (aardvark-dns)")
			}
		}
		// pasta/slirp4netns are user-PATH tools, so LookPath is reliable here.
		if _, p := exec.LookPath("pasta"); p != nil {
			if _, s := exec.LookPath("slirp4netns"); s != nil {
				fail("rootless network (pasta/slirp4netns)", "neither pasta nor slirp4netns found — rootless containers have no network",
					"sudo apt install passt  (provides pasta), or: sudo apt install slirp4netns; then: lerd install")
				rep.fixLast(manualFix)
			} else {
				ok("rootless network (slirp4netns)")
			}
		} else {
			ok("rootless network (pasta)")
		}
	}

	quadletDir := config.QuadletDir()
	if dirErr := checkDirWritable(quadletDir); dirErr != nil {
		fail("service config dir writable", dirErr.Error(), "mkdir -p "+quadletDir)
		rep.fixLast(autoFix(fixMkdir, quadletDir, "create the service config directory"))
	} else {
		ok("service config dir writable")
	}

	dataDir := config.DataDir()
	if dirErr := checkDirWritable(dataDir); dirErr != nil {
		fail("data dir writable", dirErr.Error(), "mkdir -p "+dataDir)
		rep.fixLast(autoFix(fixMkdir, dataDir, "create the data directory"))
	} else {
		ok("data dir writable")
	}

	// ── WSL2 ─────────────────────────────────────────────────────────────────
	// Failure modes only WSL has: the podman log driver, kernels that break
	// containers, no tray host, slow 9P mounts. wsl:setup fixes the first and third.
	if platform.Current.WindowsSide {
		section = "WSL2"
		fmt.Fprintln(w, "\n[WSL2]")

		home, _ := os.UserHomeDir()
		cc := filepath.Join(home, ".config", "containers", "containers.conf")
		if b, readErr := os.ReadFile(cc); readErr == nil && wsl.HasEventsLoggerJournald(string(b)) {
			ok("podman events_logger journald")
		} else {
			warn("podman events_logger journald", "log views fail with --follow on WSL, run lerd wsl:setup")
			rep.fixLast(manualFixWith("run `lerd wsl:setup` (it needs sudo to write the podman config)"))
		}

		if dns.ConfiguredTLD() != "localhost" && dns.WSLResolverMissing() {
			warn("systemd-resolved running", "lerd routes ."+dns.ConfiguredTLD()+" inside the distro through it, so sites do not resolve from WSL shells or PHP")
			if dns.HostOwnsResolver() {
				rep.fixLast(manualFixWith("enable systemd-resolved in your configuration.nix (services.resolved.enable = true), then rebuild"))
			} else {
				rep.fixLast(manualFixWith("run `lerd install`, which installs or starts systemd-resolved"))
			}
		}

		if dns.ConfiguredTLD() != "localhost" && windowsDNSIntercepted() {
			warn("Windows DNS agent", "it receives no queries, so ."+dns.ConfiguredTLD()+" sites do not resolve in Windows; a DNS filter such as NextDNS is usually the cause")
			rep.fixLast(manualFixWith("stop the DNS filter or add your sites to the Windows hosts file, see Known WSL2 quirks at lerd.sh"))
		}

		wslConf, _ := os.ReadFile("/etc/wsl.conf")
		resolvTarget, _ := os.Readlink("/etc/resolv.conf")
		if wsl.ResolvConfAwaitsRestart(string(wslConf), resolvTarget) {
			warn("resolv.conf handed to systemd-resolved", "WSL has not restarted since lerd took it over, so .test may not resolve inside the distro")
			rep.fixLast(manualFixWith("run `wsl --shutdown` from Windows, then reopen the distro"))
		}

		uid := strconv.Itoa(os.Getuid())
		if ctl, readErr := os.ReadFile("/sys/fs/cgroup/user.slice/user-" + uid + ".slice/user@" + uid + ".service/cgroup.controllers"); readErr == nil {
			if missing := wsl.MissingControllers(string(ctl), "pids"); len(missing) > 0 {
				warn("cgroup controllers delegated", "systemd does not hand "+strings.Join(missing, ", ")+" to your user, so containers fail to start (podman#29749)")
				rep.fixLast(manualFixWith("update WSL (`wsl --update`, then `wsl --shutdown`), or set cgroup_manager = \"cgroupfs\" under [engine] in ~/.config/containers/containers.conf"))
			} else {
				ok("cgroup controllers delegated")
			}
		}

		if nv, nvErr := podman.Run("info", "--format", "{{.Host.NetworkBackendInfo.Version}}"); nvErr == nil {
			kernel, _ := exec.Command("uname", "-r").Output()
			if wsl.KernelTooOldForNetavark(strings.TrimSpace(string(kernel)), strings.TrimSpace(nv)) {
				fail("WSL kernel supports netavark", strings.TrimSpace(nv)+" needs a WSL kernel from 6.18 on (NFT_FIB_INET), so containers get no network", "run `wsl --update` and then `wsl --shutdown` from Windows")
			}
		}

		if self, selfErr := selfPath(); selfErr == nil && lerdExeMissing(self) {
			warn("lerd.exe beside lerd", "the Windows side cannot be set up or refreshed without it, run lerd update")
			rep.fixLast(manualFixWith("run `lerd update`, which fetches it from the release"))
		}

		if trayUnitOff(trayUnitState()) {
			ok("lerd-tray off (no WSL tray host)")
		} else {
			warn("lerd-tray on WSL", "no tray host on WSL2 so the unit fails, run lerd wsl:setup")
			rep.fixLast(manualFixWith("run `lerd wsl:setup`"))
		}

		if reg, regErr := config.LoadSites(); regErr == nil {
			var onMnt []string
			for _, s := range reg.Sites {
				if wsl.OnWindowsDrive(s.Path) {
					onMnt = append(onMnt, s.Name)
				}
			}
			if len(onMnt) > 0 {
				warn("project paths on the WSL fs", "slow 9P mounts for: "+strings.Join(onMnt, ", ")+", move them under $HOME")
				rep.fixLast(manualFixWith("copy each project under $HOME (`cp -a /mnt/c/... ~/`), `lerd unlink` the old one and `lerd link` the copy; open it from Windows at \\\\wsl.localhost\\" + wsl.Distro() + "\\home\\..."))
			} else {
				ok("project paths on the WSL fs")
			}
		}
	}

	// ── Configuration ────────────────────────────────────────────────────────
	section = "Configuration"
	fmt.Fprintln(w, "\n[Configuration]")

	cfgFile := config.GlobalConfigFile()
	if _, statErr := os.Stat(cfgFile); os.IsNotExist(statErr) {
		warn("config file", "not found — defaults will be used ("+cfgFile+")")
	} else {
		ok("config file exists")
	}

	cfg, cfgErr := config.LoadGlobal()
	if cfgErr != nil {
		fail("config loads", cfgErr.Error(), "check "+cfgFile+" for YAML syntax errors")
		cfg = nil
	} else {
		ok("config valid")
	}

	if cfg != nil {
		if cfg.PHP.DefaultVersion == "" {
			warn("PHP default version", "not set in config")
		} else {
			ok(fmt.Sprintf("PHP default version (%s)", cfg.PHP.DefaultVersion))
		}

		// The shims dir is prepended to PATH once, at install. Anything that
		// appends its own PHP or Node to the rc afterwards wins, and so does a
		// version manager switched inside the session (nvm use, fnm, volta).
		if !cfg.Shims.PathDisabled {
			for _, tool := range []string{"php", "composer", "node"} {
				if !shimInstalled(tool) {
					continue
				}
				shim, resolved, lookErr := resolvedShimPath(tool)
				switch status, detail := shimShadowFinding(tool, shim, resolved, lookErr); status {
				case "warn":
					warn(tool+" on PATH", detail)
					rep.fixLast(manualFixWith("put lerd's shims back in front: move its PATH line to the end of your shell rc, or run `lerd path:disable` to keep your own " + tool))
				default:
					ok(tool + " on PATH (lerd shim)")
				}
			}
		}

		if cfg.Nginx.HTTPPort <= 0 || cfg.Nginx.HTTPSPort <= 0 {
			fail("nginx ports", fmt.Sprintf("http=%d https=%d", cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort), "set valid ports in "+cfgFile)
		} else {
			ok(fmt.Sprintf("nginx ports (%d / %d)", cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort))
		}
		if wide := currentLANWideBindSummary(cfg.LAN.Exposed); wide != "" {
			warn("loopback-only binds", wide)
			rep.fixLast(manualFixWith(lanWideBindHint))
		}

		for _, origin := range cfg.UI.TrustedOrigins {
			if bad, plain := trustedOriginFinding(origin); bad != "" {
				fail("dashboard trusted origin", bad,
					"set ui.trusted_origins in "+cfgFile+" to exact addresses, e.g. https://lerd.example.com")
			} else if plain != "" {
				warn("dashboard trusted origin", plain)
			}
		}

		for _, dir := range cfg.ParkedDirectories {
			if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
				warn(fmt.Sprintf("parked dir: %s", truncate(dir, 26)), "directory does not exist — run: mkdir -p "+dir)
				rep.fixLast(autoFix(fixMkdir, dir, "create the parked directory"))
			} else {
				ok(fmt.Sprintf("parked dir: %s", truncate(dir, 26)))
			}
		}
	}

	// ── DNS ──────────────────────────────────────────────────────────────────
	section = "DNS"
	fmt.Fprintln(w, "\n[DNS]")

	dnsManaged := cfg == nil || cfg.DNS.Enabled

	tld := dns.ConfiguredTLD()
	rawTLD := ""
	if cfg != nil {
		rawTLD = cfg.DNS.TLD
	}
	tldRejected := rawTLD != "" && !dns.ValidTLD(rawTLD)

	if tldRejected {
		// Say so once here rather than in every rung below.
		fail(fmt.Sprintf("DNS TLD (.%s)", rawTLD),
			fmt.Sprintf("not a usable DNS suffix; serving .%s instead", tld),
			"set dns.tld in "+cfgFile+" to dot-separated DNS labels (letters, digits, hyphens), e.g. test or internal.example.com")
	}

	if !dnsManaged {
		ok(fmt.Sprintf("DNS managed externally (lerd-dns disabled, TLD .%s)", tld))
	} else if tld == "" {
		fail("DNS TLD configured", "empty TLD in config", "set dns.tld in "+cfgFile)
	} else {
		if !tldRejected {
			ok(fmt.Sprintf("DNS TLD (.%s)", tld))
		}
		// Layered diagnostic: walk the chain (container, config, port,
		// dig at 5300, resolver hookup, interface routing, system
		// lookup) so a one-line failure points at exactly which rung
		// broke instead of the historical "not resolving to 127.0.0.1".
		diag := dns.Diagnose(tld)
		dnsRepairable := dns.RepairPossible()
		for _, s := range diag.Steps {
			label := "  " + s.Name
			switch s.Status {
			case dns.StepOK:
				if s.Detail != "" {
					info(label, s.Detail)
				} else {
					ok(label)
				}
			case dns.StepFail:
				fail(label, s.Detail, s.Hint)
				if dnsRepairable {
					rep.fixLast(manualFixWith("run `lerd dns:repair` (it needs sudo to rewrite the resolver config)"))
				}
			case dns.StepWarn:
				warn(label, s.Detail)
			case dns.StepSkip:
				info(label, "skipped — "+s.Detail)
			}
		}
	}

	if dnsManaged {
		dnsRunning := services.Mgr.IsActive("lerd-dns")
		if !dnsRunning {
			if cr, _ := podman.ContainerRunning("lerd-dns"); cr {
				dnsRunning = true
			}
		}
		if !dnsRunning && PortInUse("5300") {
			warn("DNS port 5300", "port in use by another process, lerd-dns may fail to start (find: "+FindListenerCmd("5300")+")")
		}
	}

	// Everything above is about .test resolving on the host. aardvark-dns
	// answers container names and .test from its own records, so those keep
	// working while every other lookup goes to the forwarders the lerd network
	// was given, and a stale or unroutable forwarder there is invisible until
	// composer or npm times out mid-download (#1519). Probe the store's own
	// host so a self-hosted store is tested rather than a name lerd never fetches.
	storeHost := origin.StoreHost()
	switch {
	case storeHost == "":
		// A store base with no hostname leaves nothing to look up.
	case webserver.OnHost():
		info("internet DNS from containers", "skipped: nginx runs on the host, so there is no nginx container to resolve from")
	case !podman.ContainerRunningQuiet(podman.WebServerUnit):
		warn("internet DNS from containers", "skipped — lerd-nginx not running (start lerd first)")
	case podman.ResolvesFromNginx(storeHost):
		ok(fmt.Sprintf("internet DNS from containers (%s)", storeHost))
	default:
		fail("internet DNS from containers",
			fmt.Sprintf("%s does not resolve inside a container, so composer, npm and the framework store will fail", storeHost),
			"re-point the network at your current resolvers: lerd stop && lerd start (inspect them with: podman network inspect lerd --format '{{.NetworkDNSServers}}')")
	}

	// ── Ports ────────────────────────────────────────────────────────────────
	section = "Ports"
	fmt.Fprintln(w, "\n[Ports]")

	// Report the ports nginx is actually configured to bind, not 80/443: on a
	// host that moved them, probing the defaults reports a conflict that no
	// config change can resolve (#1544).
	httpPort, httpsPort := config.NginxPorts()
	nginxRunning := webserver.Running()
	nginxInstalled := webserver.OnHost() || services.Mgr.ContainerUnitInstalled(podman.WebServerUnit)
	redirected := portforward.Redirected()
	for _, p := range []int{httpPort, httpsPort} {
		port := strconv.Itoa(p)
		switch {
		case nginxRunning && redirected[p] && !portforward.Reaches(p):
			fail("port "+port, fmt.Sprintf("nginx listens on 127.0.0.1:%d but nothing forwards %s to it", portforward.Target(p), port),
				"lerd install, or lerd stop && lerd start if gvproxy still holds the port")
		case nginxRunning:
			ok(fmt.Sprintf("port %-4s (nginx running)", port))
		case PortInUse(port):
			fail("port "+port, "in use by another process", "find the process: "+FindListenerCmd(port))
		case nginxInstalled:
			// Free is the right answer to "is anything squatting here", and the
			// wrong thing to read as health: nothing is serving. The finding
			// belongs to the nginx check below, so say why rather than tick.
			ok(fmt.Sprintf("port %-4s (free — nginx is not running)", port))
		default:
			ok(fmt.Sprintf("port %-4s (free)", port))
		}
	}

	// Xdebug connects back to the IDE on this port, so a lerd container that
	// publishes it answers the debugger itself and the IDE never sees a session.
	// The connection succeeds, which is why nothing else reports it (#1555).
	if owner, taken := podman.PublishedPortOwner(config.XdebugClientPort); taken {
		warn(fmt.Sprintf("xdebug port %d", config.XdebugClientPort),
			fmt.Sprintf("published by %s, so breakpoints never reach your IDE (move it: lerd service port %s %d --container %d)",
				owner.Unit, owner.Service, config.XdebugClientPort+1, owner.ContainerPort))
	} else {
		ok(fmt.Sprintf("port %d (free for xdebug)", config.XdebugClientPort))
	}

	// ── Stopped service ports ────────────────────────────────────────────────
	// Surfaces the same diagnosis the UI shows on inactive service cards: if
	// a service unit is installed but stopped and its host port is already
	// bound by another process (a system-installed postgres, a stray docker
	// container, etc.), Start will fail with a generic bind error. List those
	// upfront so the user sees the conflict before clicking anything.
	section = "Stopped service ports"
	fmt.Fprintln(w, "\n[Stopped service ports]")
	{
		var stoppedUnits []string
		for _, name := range append([]string{}, knownServices()...) {
			unit := "lerd-" + name
			if !services.Mgr.ContainerUnitInstalled(unit) {
				continue
			}
			if services.Mgr.IsActive(unit) {
				continue
			}
			stoppedUnits = append(stoppedUnits, unit)
		}
		customs, _ := config.ListCustomServices()
		for _, svc := range customs {
			unit := "lerd-" + svc.Name
			if !services.Mgr.ContainerUnitInstalled(unit) {
				continue
			}
			if services.Mgr.IsActive(unit) {
				continue
			}
			stoppedUnits = append(stoppedUnits, unit)
		}

		if len(stoppedUnits) == 0 {
			ok("no stopped services to check")
		} else {
			ssOut := PortListOutput()
			conflictsFound := 0
			for _, unit := range stoppedUnits {
				for _, c := range CollectPortChecks([]string{unit}) {
					if PortInUseIn(c.Port, ssOut) {
						conflictsFound++
						warn(fmt.Sprintf("%s port %s", c.Label, c.Port),
							fmt.Sprintf("in use by another process, %s start may fail (find: %s)", c.Label, FindListenerCmd(c.Port)))
					}
				}
			}
			if conflictsFound == 0 {
				ok(fmt.Sprintf("%d stopped service(s), no port conflicts", len(stoppedUnits)))
			}
		}
	}

	// ── Containers & Images ──────────────────────────────────────────────────
	section = "Containers & Images"
	fmt.Fprintln(w, "\n[Containers & Images]")

	if platform.Current.UsesMachineVM {
		if st, err := MachineMemoryStatus(); err != nil {
			warn("Podman Machine memory", "could not check: "+err.Error())
		} else if len(st.Kills) > 0 {
			fail("Podman Machine memory", st.Summary(), st.Hint())
			if st.SuggestedMiB > 0 {
				rep.fixLast(manualFixWith("run `" + st.Hint() + "` (it restarts every container)"))
			}
		} else {
			ok("Podman Machine has not run out of memory")
		}
	}

	if detail, hint, healthy := nginxServiceFinding(nginxInstalled, nginxRunning); healthy {
		ok("lerd-nginx service running")
	} else {
		fail("lerd-nginx service", detail, hint)
		if !nginxInstalled {
			rep.fixLast(autoFix(fixInstall, "", "install the lerd services (lerd install)"))
		}
	}
	if why := webserver.HeldInContainer(); why != "" {
		info("nginx kept off the host", why)
	}

	// The native runtime has no images, and the rebuild these findings point at
	// refuses there, so the host builds are reported instead. They are also the
	// list to walk: judging the container-registered versions failed ones that
	// exist only as a quadlet and that this runtime is never asked to serve.
	native := false
	if cfg, cerr := config.LoadGlobal(); cerr == nil {
		native = cfg.PHPRuntimeMode() == config.PHPRuntimeNative
	}
	containerVersions, _ := phpPkg.ListInstalled()
	phpVersions, imageVersions := phpVersionsForDoctor(native, containerVersions, nativephp.ListInstalled())
	if len(phpVersions) == 0 {
		warn("PHP versions", "none installed — run: lerd use 8.4")
	}
	if native {
		printNativePHPFindings(phpVersions, tools.Load(context.Background()),
			func(v string) string { return tools.InstalledVersion(nativeTool(v)) }, ok, warn)
	}
	// A version no site is pinned to is never built by `lerd fetch` and never
	// started, so a missing image there is a deliberate absence, not a fault.
	imagesUsed := map[string]bool{}
	for _, v := range versionsInUse(imageVersions) {
		imagesUsed[v] = true
	}
	for _, v := range imageVersions {
		short := strings.ReplaceAll(v, ".", "")
		image := "lerd-php" + short + "-fpm:local"
		// The base tag is the recipe hash, so an upstream PHP or Alpine fix
		// republishes it without moving any local hash. Nothing else on the
		// machine notices that the image has fallen behind it.
		exists := podman.ImageExists(image)
		base := (*podman.BaseImageStatus)(nil)
		if exists {
			base = podman.CheckBaseImageFreshness(v)
		}
		switch {
		case !exists && !imagesUsed[v]:
			info(fmt.Sprintf("PHP %s image", v), "not built — no site uses it; build with: lerd php:rebuild "+v)
		case !exists:
			fail(fmt.Sprintf("PHP %s image", v), "missing", "lerd php:rebuild "+v)
			rep.fixLast(autoFix(fixPhpRebuild, v, "rebuild the PHP "+v+" image"))
		case base != nil && base.Stale:
			warn(fmt.Sprintf("PHP %s image", v), "its base image was refreshed upstream, run: lerd php:rebuild "+v)
			rep.fixLast(autoFix(fixPhpRebuild, v, "rebuild the PHP "+v+" image on the refreshed base"))
		default:
			ok(fmt.Sprintf("PHP %s image", v))
		}
	}

	if msg, bad := phpMountsFinding(podman.StaleQuadletMounts()); bad {
		fail("PHP container mounts", msg, "lerd start")
	}

	if plan, planErr := cleanup.Inspect(cleanupScope(false)); planErr == nil && plan.ReclaimBytes() > 0 {
		info("Reclaimable disk", fmt.Sprintf("at least %s (run: lerd cleanup)", humanSize(plan.ReclaimBytes())))
		rep.fixLast(autoFix(fixCleanup, "", "reclaim disk space (lerd cleanup)"))
	}

	// ── Container → Host Connectivity ────────────────────────────────────────
	// The PHP-FPM containers reach the host (Xdebug, host-side services)
	// via the host.containers.internal /etc/hosts entry. lerd writes that
	// IP based on a real reachability probe — TCP-connect each candidate
	// from inside lerd-nginx to lerd-ui's :7073. If no candidate works,
	// Xdebug times out silently with no error in the FPM logs other than
	// "Time-out connecting to debugging client" (issue #186 redux). This
	// check surfaces the failure so the user gets a real diagnosis.
	section = "Container → Host connectivity"
	fmt.Fprintln(w, "\n[Container → Host connectivity]")
	skip, skipWarns := hostProbeSkipReason(services.Mgr.IsActive(podman.WebServerUnit), config.NginxOnHost(), services.Mgr.IsActive("lerd-ui"))
	if skip != "" && skipWarns {
		warn("host reachability probe", skip)
	} else if skip != "" {
		info("host reachability probe", skip)
	} else if ip := podman.DetectHostGatewayIPProbeOnly(); ip != "" {
		ok(fmt.Sprintf("host reachable from containers (%s)", ip))
	} else {
		fail("host reachable from containers",
			"no candidate routed back to the host (Xdebug, inter-container → host calls will time out)",
			"check rootless podman / netavark / pasta routing; run: podman unshare --rootless-netns ip addr (expected: 169.254.1.2 on podman bridge or DNAT for it)")
	}

	if podman.RootlessNetnsLacksDefaultRoute() {
		fail("container network route",
			"podman's rootless network was set up before the host had a route out, so containers have no internet",
			"lerd start (it rebuilds the network)")
	}

	if reg, regErr := config.LoadSites(); regErr == nil {
		for _, site := range reg.Sites {
			if site.Ignored || site.IsCustomContainer() || site.IsFrankenPHP() || site.IsHostProxy() {
				continue
			}
			hints := config.DetectFrankenPHPHints(site.Path)
			if len(hints) == 0 {
				continue
			}
			warn(fmt.Sprintf("site %s", site.Name),
				fmt.Sprintf("%s; switch with: lerd runtime frankenphp", hints[0].Reason))
		}
	}

	// ── Version Info ─────────────────────────────────────────────────────────
	section = "Version Info"
	fmt.Fprintln(w, "\n[Version Info]")

	info("lerd", version.String())

	if len(phpVersions) > 0 {
		info("PHP installed", strings.Join(phpVersions, ", "))
	} else {
		info("PHP installed", "(none)")
	}

	if cfg != nil {
		info("PHP default", cfg.PHP.DefaultVersion)
		info("Node default", cfg.Node.DefaultVersion)
	}

	if updateInfo, _ := lerdUpdate.CachedUpdateCheck(version.Version); updateInfo != nil {
		warn("lerd update available", updateInfo.LatestVersion+" — run: lerd update, lerd whatsnew to see changes")
	} else {
		ok("lerd up to date")
	}

	// ── Summary ──────────────────────────────────────────────────────────────
	fmt.Fprintln(w, "\n══════════════════════════════════════════════")
	switch {
	case rep.Failures > 0 && rep.Warnings > 0:
		fmt.Fprintln(w, feedback.RedIf(useColor, fmt.Sprintf("%d failure(s), %d warning(s) found.", rep.Failures, rep.Warnings)))
	case rep.Failures > 0:
		fmt.Fprintln(w, feedback.RedIf(useColor, fmt.Sprintf("%d failure(s) found.", rep.Failures)))
	case rep.Warnings > 0:
		fmt.Fprintf(w, "%s  All critical checks passed.\n", feedback.AmberIf(useColor, fmt.Sprintf("%d warning(s) found.", rep.Warnings)))
	default:
		fmt.Fprintln(w, feedback.GreenIf(useColor, "All checks passed."))
	}

	return *rep, nil
}

// checkDirWritable returns an error if the directory doesn't exist or isn't writable.
func checkDirWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create: %v", err)
	}
	tmp, err := os.CreateTemp(dir, ".lerd-doctor-*")
	if err != nil {
		return fmt.Errorf("not writable: %v", err)
	}
	tmp.Close()
	os.Remove(tmp.Name())
	return nil
}

// PortInUse is implemented per-platform in doctor_linux.go / doctor_darwin.go.
//
// PortInUseIn checks whether the given TCP port appears in pre-fetched output
// from a port listing command (ss on Linux, lsof on macOS). Used by
// checkPortConflicts in startstop.go for batch checks.
func PortInUseIn(port, output string) bool {
	return strings.Contains(output, ":"+port+" ")
}

// nativeBuildFinding decides what doctor says about one version's native build.
// A pin that could not be fetched leaves an installed build alone: being
// offline is not a reason to call a working PHP stale.
func nativeBuildFinding(installed, pinned string) (status, detail string) {
	// A build installed before lerd recorded patches carries no stamp. It is on
	// disk and serving, so the only honest thing is to leave it alone.
	if installed != "" && pinned != "" && pinned != installed {
		return "warn", "a newer build is published (" + pinned + ")"
	}
	return "ok", ""
}

// phpVersionsForDoctor splits the versions to report from the ones with an
// image to inspect. Under the native runtime there are no images, but the host
// builds are still installed and still belong in Version Info, which used to
// read the same slice the image loop emptied and say none were.
func phpVersionsForDoctor(native bool, container, host []string) (reported, images []string) {
	if native {
		return host, nil
	}
	return container, container
}

// printNativePHPFindings reports each installed host build against the patch
// lerd publishes for it.
func printNativePHPFindings(versions []string, pins *tools.Manifest,
	installed func(string) string, ok func(string), warn func(string, string)) {
	for _, v := range versions {
		status, detail := nativeBuildFinding(installed(v), pins.Tools[nativeTool(v)].Version)
		if status == "warn" {
			warn("PHP "+v, detail+", run: lerd php:update "+v)
			continue
		}
		ok("PHP " + v)
	}
}

// phpMountsFinding words the doctor failure for PHP quadlets that bind-mount a
// folder that has gone: podman refuses to start such a container, so every site
// on that version answers 502 until lerd start rewrites the quadlet.
func phpMountsFinding(stale []string) (string, bool) {
	if len(stale) == 0 {
		return "", false
	}
	return "mounts folders that no longer exist, so PHP-FPM cannot start: " + strings.Join(stale, ", "), true
}

// trustedOriginFinding returns what doctor says about one ui.trusted_origins entry.
func trustedOriginFinding(entry string) (fail, warn string) {
	origin, err := config.NormalizeOrigin(entry)
	if err != nil {
		return err.Error() + "; ignored", ""
	}
	if strings.HasPrefix(origin, "http://") {
		return "", origin + " is plain http, so anyone on the network can serve a page as it and drive lerd; put the proxy on https"
	}
	return "", ""
}
