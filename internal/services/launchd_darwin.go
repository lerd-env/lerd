//go:build darwin

package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/portforward"
)

// launchctl runs a launchctl command with a 15-second timeout so a throttled
// or unresponsive service can never hang lerd indefinitely.
var launchctl = func(args ...string) ([]byte, error) {
	if len(args) > 0 && launchctlMutates[args[0]] {
		forgetLaunchdJobs()
		// Again once it returns: a read during the command may have cached the old state.
		defer forgetLaunchdJobs()
	}
	return execLaunchctl(args...)
}

// execLaunchctl forks the real launchctl, split out so a test can fake the
// command while still going through launchctl's cache handling.
var execLaunchctl = func(args ...string) ([]byte, error) {
	if len(args) > 0 && launchctlMutates[args[0]] {
		config.GuardRealLaunchd(strings.Join(args, " "))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
}

// launchctlMutates lists the verbs that change the user's launchd domain. Reads
// like list and print are harmless, so only these are guarded under test.
var launchctlMutates = map[string]bool{
	"bootstrap": true, "bootout": true, "enable": true,
	"disable": true, "kickstart": true, "load": true, "unload": true,
}

// bootout removes a job from the launchd domain. Every bootout of the watcher
// goes through here so it is always marked as a lerd-initiated stop first:
// launchd delivers a bootout as the same SIGTERM a logout does, and the watcher
// tears the whole environment down when it reads one as a logout.
func bootout(name, domain, label string) ([]byte, error) {
	podman.MarkManagedWatcherStop(name)
	return launchctl("bootout", domain+"/"+label)
}

// uidDomain returns the launchd GUI domain for the current user, e.g. "gui/501".
func uidDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

// podmanStartSem limits concurrent `podman run` executions to avoid
// overwhelming the Podman Machine SSH connection with parallel requests.
var podmanStartSem = make(chan struct{}, 4)

func init() {
	mgr := &darwinServiceManager{}
	Mgr = mgr
	// Override service-manager hooks to use launchd instead of systemd.
	podman.DaemonReloadFn = mgr.DaemonReload
	podman.SkipQuadletUpToDateCheck = true
	// Bind the concrete type so UnitLifecycle picks up AllUnitStates, which
	// isn't part of services.ServiceManager (Linux has no need for it — the
	// systemctl batched-list path covers Linux callers).
	podman.UsePlatformUnitLifecycle(mgr)
	podman.RemoveContainerUnitFn = mgr.RemoveContainerUnit
	podman.AppleUnitFn = isAppleUnit
	podman.AppleStateFn = appleUnitState
	podman.AppleStartedAtFn = appleStartedAt
	podman.AppleServiceHostsFn = appleServiceHosts
	// Keep launchd plists in sync when WriteQuadletDiff updates a .container file.
	podman.AfterQuadletWriteFn = func(name, content string) error {
		return mgr.WriteContainerUnit(name, content)
	}
	nativephp.WriteUnitFn = func(name string, argv []string) (bool, error) {
		retireNativeJob(name)
		return WriteRunnerArgv(name, argv)
	}
	nativephp.StartUnitFn = mgr.Start
	nativephp.RestartUnitFn = mgr.Restart
	nativephp.ActiveUnitFn = mgr.IsActive
	// Stop also bootouts a pool an older lerd left as a launchd job.
	nativephp.StopUnitFn = func(name string) error {
		retireNativeJob(name)
		_ = mgr.Stop(name)
		return mgr.RemoveServiceUnit(name)
	}
}

// retireNativeJob boots out a native pool an older lerd ran as launchd job
// "lerd-native-php84", a label without the com.lerd. prefix every other job
// has, and waits for it to let go of the pool's port.
func retireNativeJob(label string) {
	target := uidDomain() + "/" + label
	if !inDomain(target) {
		return
	}
	launchctl("bootout", target) //nolint:errcheck
	waitFor(func() bool { return !inDomain(target) }, unloadTimeout, sleep)
	path := filepath.Join(launchAgentsDir(), label+".plist")
	config.GuardRealWrite(path)
	_ = os.Remove(path)
}

// plistArgs parses the ProgramArguments array from a plist file and returns
// the argument strings. Used to run container units directly from Go code
// rather than via launchctl kickstart, so we control launch concurrency.
func plistArgs(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Find the ProgramArguments array using simple string search.
	s := string(data)
	const key = "<key>ProgramArguments</key>"
	idx := strings.Index(s, key)
	if idx < 0 {
		return nil, fmt.Errorf("ProgramArguments not found in %s", path)
	}
	s = s[idx+len(key):]
	start := strings.Index(s, "<array>")
	end := strings.Index(s, "</array>")
	if start < 0 || end < 0 {
		return nil, fmt.Errorf("ProgramArguments array not found in %s", path)
	}
	block := s[start+len("<array>") : end]
	var args []string
	for {
		open := strings.Index(block, "<string>")
		close := strings.Index(block, "</string>")
		if open < 0 || close < 0 {
			break
		}
		args = append(args, xmlUnescStr(block[open+len("<string>"):close]))
		block = block[close+len("</string>"):]
	}
	return args, nil
}

type darwinServiceManager struct{}

// --- Path helpers ---

func launchAgentsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents")
}

// launchAgentsDirFn and containerSnapshotFn are the seams the whole-sweep path
// uses, so tests can point it at a fixture directory and count how many times
// container state is queried.
var (
	launchAgentsDirFn   = launchAgentsDir
	containerSnapshotFn = func() map[string]bool { return podman.Cache.Snapshot() }
	containerExistsFn   = podman.ContainerExists
	containerRunningFn  = func(name string) bool { return podman.Cache.Running(name) }
	removeContainerFn   = func(name string) {
		podman.Cmd("stop", "-t", "5", name).Run() //nolint:errcheck
		podman.Cmd("rm", "-f", name).Run()        //nolint:errcheck
	}
)

// containerRunning answers "is this unit's container up?" from a snapshot taken
// once for a whole sweep, falling back to a per-unit lookup when no snapshot was
// prefetched. In a process without the container cache running (every CLI
// invocation, and the MCP server) the per-unit path is a `podman inspect`
// subprocess, which on macOS is a round trip into the podman VM.
func containerRunning(name string, snapshot map[string]bool) bool {
	if isAppleUnit(name) {
		return appleUnitState(name) == "active"
	}
	// On Apple a unit with no Podman container file has nothing in the parked VM
	// to ask about; a container-mode worker still runs there and is asked.
	if config.AppleContainers() && !IsContainerUnitFile(name) {
		return false
	}
	if snapshot != nil {
		return snapshot[name]
	}
	return containerRunningFn(name)
}

func lerdLogsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "lerd")
}

func plistPath(name string) string {
	return filepath.Join(launchAgentsDir(), name+".plist")
}

// writePlist and removePlist are the only ways a unit file is created or
// deleted, so the guard that keeps a forgetful test off the developer's own
// LaunchAgents dir sits on the single path all of them go through.
func writePlist(name, plist string) error {
	config.GuardRealWrite(plistPath(name))
	return os.WriteFile(plistPath(name), []byte(plist), 0644)
}

func removePlist(name string) error {
	config.GuardRealWrite(plistPath(name))
	if err := os.Remove(plistPath(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func plistLabel(name string) string {
	return "com.lerd." + name
}

// --- Plist generation ---

func xmlEscStr(s string) string {
	// Only escape characters that are truly unsafe in XML text nodes.
	// xml.EscapeText also escapes ' → &#39; and " → &#34;, but Apple's plist
	// parser passes those numeric character references through literally
	// rather than decoding them, corrupting env var values like X_FRAME_OPTIONS = ''
	// into invalid Python. Single and double quotes are valid in XML PCDATA
	// without escaping.
	var buf strings.Builder
	for _, c := range s {
		switch c {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		default:
			buf.WriteRune(c)
		}
	}
	return buf.String()
}

// xmlUnescStr reverses xmlEscStr, so args read back out of a plist reach podman
// as they were written. &amp; is decoded last, otherwise an escaped "&amp;lt;"
// would collapse into a literal "<".
func xmlUnescStr(s string) string {
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	return strings.ReplaceAll(s, "&amp;", "&")
}

// keepAlivePolicy mirrors the subset of systemd Restart= values we care
// about; bare KeepAlive=true respawns on clean exit, which is wrong for
// Restart=on-failure (was breaking the tray Quit button).
type keepAlivePolicy int

const (
	keepAliveNever keepAlivePolicy = iota
	keepAliveAlways
	keepAliveOnFailure
)

// watcherExitTimeout is how long launchd lets the logout teardown run before it
// SIGKILLs the watcher. The containers stop first, and a database declares up to
// 60s so it can finish writing, so a grace sized for them alone is already gone
// when the Podman Machine stop starts, which is the step whose loss is the whole
// point of the teardown. This covers that stop plus the 90s a machine stop gets
// elsewhere, with room to spare.
const watcherExitTimeout = 180

// supervisorExitTimeout outlasts the watcher's logout teardown, which runs as
// the supervisor's child, or launchd kills both partway through.
const supervisorExitTimeout = watcherExitTimeout + 60

// lerdAppIDs are the apps macOS shows the supervisor's Login Item under: the
// signed desktop app, and the launcher lerd builds.
var lerdAppIDs = []string{"sh.lerd.Desktop", "sh.lerd.launcher"}

func buildPlist(lbl string, args []string, runAtLoad bool, keepAlive keepAlivePolicy, stdoutPath, stderrPath string) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>`)
	sb.WriteString(xmlEscStr(lbl))
	sb.WriteString("</string>\n\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range args {
		sb.WriteString("\t\t<string>")
		sb.WriteString(xmlEscStr(a))
		sb.WriteString("</string>\n")
	}
	sb.WriteString("\t</array>\n")
	if runAtLoad {
		sb.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	}
	switch keepAlive {
	case keepAliveAlways:
		sb.WriteString("\t<key>KeepAlive</key>\n\t<true/>\n")
	case keepAliveOnFailure:
		sb.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	}
	if stdoutPath != "" {
		sb.WriteString("\t<key>StandardOutPath</key>\n\t<string>")
		sb.WriteString(xmlEscStr(stdoutPath))
		sb.WriteString("</string>\n")
	}
	if stderrPath != "" {
		sb.WriteString("\t<key>StandardErrorPath</key>\n\t<string>")
		sb.WriteString(xmlEscStr(stderrPath))
		sb.WriteString("</string>\n")
	}
	// The watcher runs the full teardown (containers, then the Podman Machine
	// VM) when launchd signals a logout, which does not fit the 5s grace
	// launchd gives these jobs before SIGKILL. Every other job stops fast, and
	// a longer timeout there would only slow down a hung unit.
	if lbl == plistLabel(podman.WatcherUnit) {
		sb.WriteString(fmt.Sprintf("\t<key>ExitTimeOut</key>\n\t<integer>%d</integer>\n", watcherExitTimeout))
	}
	if lbl == plistLabel(SupervisorUnit) {
		sb.WriteString(fmt.Sprintf("\t<key>ExitTimeOut</key>\n\t<integer>%d</integer>\n", supervisorExitTimeout))
		sb.WriteString("\t<key>AssociatedBundleIdentifiers</key>\n\t<array>\n")
		for _, id := range lerdAppIDs {
			sb.WriteString("\t\t<string>" + id + "</string>\n")
		}
		sb.WriteString("\t</array>\n")
	}
	if ownsPodmanMachine(lbl) {
		sb.WriteString("\t<key>AbandonProcessGroup</key>\n\t<true/>\n")
	}
	sb.WriteString("</dict>\n</plist>\n")
	return sb.String()
}

// machineOwningUnits are the host jobs that can bring the Podman Machine up:
// lerd-autostart and lerd-tray by running `lerd start`, lerd-ui in-process from
// the dashboard, and lerd-watcher when it remounts stale container storage.
var machineOwningUnits = []string{"lerd-autostart", "lerd-ui", "lerd-tray", podman.WatcherUnit}

// ownsPodmanMachine reports whether a job needs AbandonProcessGroup. vfkit and
// gvproxy reparent to init but keep the process group of whatever started them,
// and launchd's default is to kill what remains in a job's group once the job
// exits, taking the VM with it. Container and worker jobs never start the VM
// and want that cleanup, so the key stays scoped to the units above.
func ownsPodmanMachine(lbl string) bool {
	for _, unit := range machineOwningUnits {
		if lbl == plistLabel(unit) {
			return true
		}
	}
	return false
}

func ensurePlistDirs(name string) error {
	if err := os.MkdirAll(launchAgentsDir(), 0755); err != nil {
		return err
	}
	return os.MkdirAll(lerdLogsDir(), 0755)
}

// --- INI / Quadlet parser ---

// parseSection returns key → []values for a named INI section in content.
func parseSection(content, section string) map[string][]string {
	result := map[string][]string{}
	inSection := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inSection = line[1:len(line)-1] == section
			continue
		}
		if !inSection {
			continue
		}
		if idx := strings.IndexByte(line, '='); idx >= 0 {
			key := strings.TrimSpace(line[:idx])
			val := strings.TrimSpace(line[idx+1:])
			result[key] = append(result[key], val)
		}
	}
	return result
}

// unquoteSystemdValue strips the outer double-quotes that systemd / quadlet
// uses for values that contain spaces or special chars (e.g. Environment=
// "KEY=hello world"). The shell never processes these args, so the quotes
// must be removed before passing to exec.Command.
func unquoteSystemdValue(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
	}
	return s
}

// splitSystemdExec tokenises a quadlet Exec= value the way systemd's Quadlet
// generator does on Linux, honouring the double-quoting that shellJoin emits:
// an argument containing whitespace is wrapped in "..." with any inner quote
// escaped as \". macOS has no systemd to parse the unit, so this reverses
// shellJoin before the argv reaches `podman run`. A naive strings.Fields would
// split a quoted `sh -c "<script>"` mid-script and hand the shell a broken,
// unterminated command (the cause of FrankenPHP worker mode failing to boot).
func splitSystemdExec(s string) []string {
	var (
		args     []string
		cur      strings.Builder
		inQuote  bool
		hasToken bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote:
			if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				cur.WriteByte(s[i+1])
				i++
			} else if c == '"' {
				inQuote = false
			} else {
				cur.WriteByte(c)
			}
		case c == '"':
			inQuote = true
			hasToken = true
		case c == ' ' || c == '\t':
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args
}

// expandSpecifiers replaces Quadlet path specifiers (%h → home dir).
func expandSpecifiers(s string) string {
	home, _ := os.UserHomeDir()
	return strings.ReplaceAll(s, "%h", home)
}

// precreateBindMountDirs creates the host source directory of each bind-mount
// volume so podman run doesn't fail with statfs. A named volume (a bare name
// with no absolute source, e.g. lerd-ssh-agent:/ssh-agent) is skipped: podman
// manages it, and MkdirAll on the bare name would drop a stray relative
// directory into the process working directory.
func precreateBindMountDirs(vols []string) {
	for _, vol := range vols {
		parts := strings.SplitN(expandSpecifiers(vol), ":", 3)
		if len(parts) >= 2 && filepath.IsAbs(parts[0]) {
			os.MkdirAll(parts[0], 0755) //nolint:errcheck
		}
	}
}

// stripSELinuxVolOpts removes SELinux relabelling flags (:z, :Z) from a
// volume mount spec. On macOS with Podman Machine the source path is a
// virtiofs mount and SELinux relabelling is unsupported; passing :z causes
// the container to fail to start.
func stripSELinuxVolOpts(vol string) string {
	// volume format: src:dst[:opts]
	parts := strings.SplitN(vol, ":", 3)
	if len(parts) < 3 {
		return vol
	}
	opts := strings.Split(parts[2], ",")
	filtered := opts[:0]
	for _, o := range opts {
		if o != "z" && o != "Z" {
			filtered = append(filtered, o)
		}
	}
	if len(filtered) == 0 {
		return parts[0] + ":" + parts[1]
	}
	return parts[0] + ":" + parts[1] + ":" + strings.Join(filtered, ",")
}

// stripPrivilegedIPBind removes the host-IP prefix from a PublishPort value
// when the host port is privileged (< 1024). gvproxy on macOS rejects
// explicit IP binds for privileged ports with "bind: permission denied".
// Handles both v4 ("127.0.0.1:80:80" → "80:80") and bracketed v6
// ("[::1]:443:443" → "443:443"). Non-privileged ports keep their bind so
// LAN restriction is preserved.
func stripPrivilegedIPBind(port string) string {
	var rest string
	if strings.HasPrefix(port, "[") {
		end := strings.Index(port, "]")
		if end < 0 || end+1 >= len(port) || port[end+1] != ':' {
			return port
		}
		rest = port[end+2:]
	} else {
		parts := strings.SplitN(port, ":", 3)
		if len(parts) != 3 {
			return port
		}
		rest = parts[1] + ":" + parts[2]
	}
	hostPortStr := strings.SplitN(strings.SplitN(rest, ":", 2)[0], "/", 2)[0]
	n := 0
	for _, c := range hostPortStr {
		if c < '0' || c > '9' {
			return port
		}
		n = n*10 + int(c-'0')
	}
	if n > 0 && n < 1024 {
		return rest
	}
	return port
}

// publishArgs are the -p values for a PublishPort. A forwarded port is held on
// its high loopback port; a wide one keeps its wide publish too, unless the
// launchd forward already serves the LAN (lanCovered) and holds the port.
func publishArgs(port string, redirected map[int]bool, lanCovered bool) []string {
	rest := port
	loopback := false
	if r, ok := strings.CutPrefix(port, "127.0.0.1:"); ok {
		rest, loopback = r, true
	} else if r, ok := strings.CutPrefix(port, "0.0.0.0:"); ok {
		rest = r
	}
	hostPort, containerPart, ok := strings.Cut(rest, ":")
	n, err := strconv.Atoi(hostPort)
	if !ok || err != nil || !redirected[n] {
		return []string{stripPrivilegedIPBind(port)}
	}
	held := fmt.Sprintf("127.0.0.1:%d:%s", portforward.Target(n), containerPart)
	if loopback || lanCovered {
		return []string{held}
	}
	return []string{stripPrivilegedIPBind(port), held}
}

// stripIPv6PublishPorts leaves gvproxy, which cannot bind both stacks on one port,
// IPv4 lines only: a [::1] line is dropped for its 127.0.0.1 twin, while [::], alone
// in a unit an older lerd wrote, becomes 0.0.0.0 so the port stays published.
func stripIPv6PublishPorts(content string) string {
	lines := strings.Split(content, "\n")
	out := lines[:0]
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		val := strings.TrimPrefix(trimmed, "PublishPort=")
		if val == trimmed || !strings.HasPrefix(val, "[") {
			out = append(out, l)
			continue
		}
		if rest, ok := strings.CutPrefix(val, "[::]:"); ok {
			out = append(out, "PublishPort=0.0.0.0:"+rest)
			continue
		}
		// Loopback (or any other bracketed) IPv6 line: drop it; its IPv4 partner stays.
	}
	return strings.Join(out, "\n")
}

// stopTimeoutFlag is podman run's graceful-stop flag. Named once because the
// window reaches this file under two spellings and has to leave under one.
const stopTimeoutFlag = "--stop-timeout"

// quadletStopTimeout reads the graceful-stop window the quadlet declares, so
// macOS gives a container the same grace the Linux unit would. Falls back to
// the default for a quadlet written before the key existed.
func quadletStopTimeout(c map[string][]string) int {
	if v := c["StopTimeout"]; len(v) > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(v[0])); err == nil && n > 0 {
			return n
		}
	}
	// The generator writes the window as PodmanArgs= instead whenever it could
	// not confirm podman is 5.0 or newer, which includes every time the version
	// probe fails to run. That happens under launchd's restricted PATH, so this
	// spelling is the reachable one here rather than the exotic one.
	for _, extra := range c["PodmanArgs"] {
		for _, field := range strings.Fields(extra) {
			raw, ok := strings.CutPrefix(field, stopTimeoutFlag+"=")
			if !ok {
				continue
			}
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				return n
			}
		}
	}
	return config.DefaultStopTimeout
}

// containerToPodmanArgs builds a podman run argument list from a parsed [Container] section.
// On macOS we run detached (-d) so that launchctl bootstrap sees an immediate
// exit 0 (success); podman's own --restart=always policy handles crash recovery.
func containerToPodmanArgs(c map[string][]string) ([]string, error) {
	args := []string{podman.PodmanBin(), "run", "-d", "--restart=always"}

	if names := c["ContainerName"]; len(names) > 0 {
		// --replace removes any stale container with this name before starting.
		// --stop-timeout keeps a restart quick for images that exit promptly,
		// and honours the longer grace a service declared for itself rather
		// than killing it mid-write on the macOS path only.
		args = append(args, "--name", names[0], "--replace",
			fmt.Sprintf("%s=%d", stopTimeoutFlag, quadletStopTimeout(c)))
	}
	for _, net := range c["Network"] {
		args = append(args, "--network", net)
	}
	redirected, lanCovered := portforward.Redirected(), portforward.Installed()
	for _, port := range c["PublishPort"] {
		for _, p := range publishArgs(port, redirected, lanCovered) {
			args = append(args, "-p", p)
		}
	}
	for _, vol := range c["Volume"] {
		args = append(args, "-v", stripSELinuxVolOpts(expandSpecifiers(vol)))
	}
	for _, env := range c["Environment"] {
		args = append(args, "-e", unquoteSystemdValue(env))
	}
	if userns := c["UserNS"]; len(userns) > 0 {
		args = append(args, "--userns", userns[0])
	}
	if hns := c["HostName"]; len(hns) > 0 {
		args = append(args, "--hostname", hns[0])
	}
	if dirs := c["WorkingDir"]; len(dirs) > 0 {
		args = append(args, "--workdir", expandSpecifiers(dirs[0]))
	}
	for _, extra := range c["PodmanArgs"] {
		for _, field := range strings.Fields(expandSpecifiers(extra)) {
			// The stop window was already emitted above from whichever spelling
			// declared it. Letting the PodmanArgs copy through too would put the
			// flag on the command line twice and leave which one applies resting
			// on argument order.
			if strings.HasPrefix(field, stopTimeoutFlag+"=") {
				continue
			}
			args = append(args, field)
		}
	}

	images := c["Image"]
	if len(images) == 0 {
		return nil, fmt.Errorf("no Image= found in [Container] section")
	}
	args = append(args, images[0])

	for _, cmd := range c["Exec"] {
		args = append(args, splitSystemdExec(cmd)...)
	}

	return args, nil
}

// --- Service unit files ---

// parseServiceUnit parses a systemd-format service unit and returns the argv
// and keepAlive policy for the launchd plist.
//
// Binary resolution rules for args[0]:
//   - Absolute path that exists → use as-is.
//   - Absolute path that doesn't exist → substitute the running lerd binary
//     (handles Homebrew → ~/.local/bin migration).
//   - Bare command name (no '/') → resolve via PATH; if not found, substitute
//     the running lerd binary (should not normally happen).
func parseServiceUnit(name, content string) (args []string, keepAlive keepAlivePolicy, err error) {
	svc := parseSection(content, "Service")
	execStarts := svc["ExecStart"]
	if len(execStarts) == 0 {
		return nil, keepAliveNever, fmt.Errorf("no ExecStart= found in service unit %s", name)
	}
	args = SplitExecStart(expandSpecifiers(execStarts[0]))
	if len(args) == 0 {
		return nil, keepAliveNever, fmt.Errorf("empty ExecStart in service unit %s", name)
	}

	// Resolve args[0] to an absolute path suitable for a launchd plist.
	if filepath.IsAbs(args[0]) {
		// Absolute path: substitute if missing (e.g. old Homebrew install).
		if _, statErr := os.Stat(args[0]); statErr != nil {
			if self, selfErr := os.Executable(); selfErr == nil {
				args[0] = self
			}
		}
	} else {
		// Bare command (e.g. "podman"): resolve via PATH first, then well-known
		// Homebrew locations. Never fall back to the lerd binary — if the command
		// cannot be found, return an error so the caller can surface a clear message.
		resolved := ""
		if p, lookErr := exec.LookPath(args[0]); lookErr == nil {
			resolved = p
		} else {
			for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"} {
				candidate := filepath.Join(dir, args[0])
				if _, statErr := os.Stat(candidate); statErr == nil {
					resolved = candidate
					break
				}
			}
		}
		if resolved == "" {
			return nil, keepAliveNever, fmt.Errorf("command %q in ExecStart of %s not found; use an absolute path", args[0], name)
		}
		args[0] = resolved
	}

	// Map Restart= to a launchd policy. `Restart=on-failure` translates to
	// KeepAlive: SuccessfulExit=false so a clean exit (e.g. tray Quit) is
	// honoured; only crashes or non-zero exits trigger a respawn.
	restart := ""
	if restarts := svc["Restart"]; len(restarts) > 0 {
		restart = restarts[0]
	}
	switch restart {
	case "always":
		keepAlive = keepAliveAlways
	case "on-failure":
		keepAlive = keepAliveOnFailure
	default:
		keepAlive = keepAliveNever
	}
	return args, keepAlive, nil
}

func (m *darwinServiceManager) WriteServiceUnit(name, content string) error {
	if !launchdUnits[name] {
		_, err := writeSupervisedUnit(name, content)
		return err
	}
	if err := retireRunnerUnit(name); err != nil {
		return err
	}
	args, keepAlive, err := parseServiceUnit(name, content)
	if err != nil {
		return err
	}
	if err := ensurePlistDirs(name); err != nil {
		return err
	}
	logPath := filepath.Join(lerdLogsDir(), name+".log")
	plist := buildPlist(plistLabel(name), args, true, keepAlive, logPath, logPath)
	return writePlist(name, plist)
}

func (m *darwinServiceManager) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	if !launchdUnits[name] {
		return writeSupervisedUnit(name, content)
	}
	if err := retireRunnerUnit(name); err != nil {
		return false, err
	}
	args, keepAlive, err := parseServiceUnit(name, content)
	if err != nil {
		return false, err
	}

	logPath := filepath.Join(lerdLogsDir(), name+".log")
	newPlist := buildPlist(plistLabel(name), args, true, keepAlive, logPath, logPath)

	if existing, err := os.ReadFile(plistPath(name)); err == nil && string(existing) == newPlist {
		return false, nil
	}
	if err := ensurePlistDirs(name); err != nil {
		return false, err
	}
	return true, writePlist(name, newPlist)
}

// WriteTimerUnitIfChanged is a no-op on macOS until launchd
// StartCalendarInterval support is added. Scheduled framework workers
// (like Laravel 10's `schedule:run`) currently log a warning and skip
// on macOS rather than restart-loop as long-running daemons.
func (m *darwinServiceManager) WriteTimerUnitIfChanged(_, _ string) (bool, error) {
	return false, nil
}

// RemoveTimerUnit is a no-op on macOS — see WriteTimerUnitIfChanged.
func (m *darwinServiceManager) RemoveTimerUnit(_ string) error { return nil }

// ListTimerUnits returns no entries on macOS until launchd
// StartCalendarInterval support lands.
func (m *darwinServiceManager) ListTimerUnits(_ string) []string { return nil }

func (m *darwinServiceManager) RemoveServiceUnit(name string) error {
	if err := retireRunnerUnit(name); err != nil {
		return err
	}
	// A container-mode worker's unit was this same plist; it is a container file now.
	if err := os.Remove(containerUnitPath(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return removePlist(name)
}

func (m *darwinServiceManager) ListServiceUnits(nameGlob string) []string {
	pattern := filepath.Join(launchAgentsDir(), nameGlob+".plist")
	entries, _ := filepath.Glob(pattern)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(filepath.Base(e), ".plist"))
	}
	names = append(names, runnerUnitNames(nameGlob)...)
	return append(names, containerUnitNames(nameGlob)...)
}

// --- Container unit files ---

func (m *darwinServiceManager) WriteContainerUnit(name, content string) error {
	if err := retireRunnerUnit(name); err != nil {
		return err
	}
	// Apply the same unit-aware LAN policy as the Linux quadlet writer.
	lanExposed := false
	servicesExposed := false
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil {
		lanExposed = cfg.LAN.Exposed
		servicesExposed = cfg.LAN.ServicesExposed
	}
	content = podman.BindQuadletForLAN(name, content, lanExposed, servicesExposed)
	// gvproxy (macOS) cannot bind two specific host IPs on the same port;
	// drop IPv6 PublishPort lines so only IPv4 bindings reach podman run.
	content = stripIPv6PublishPorts(content)

	c := parseSection(content, "Container")
	build := containerToPodmanArgs
	if appleRunsUnit(name, content) {
		build = containerToAppleArgs
	}
	args, err := build(c)
	if err != nil {
		return fmt.Errorf("container unit %s: %w", name, err)
	}

	precreateBindMountDirs(c["Volume"])

	// Started by `lerd start` (via lerd-autostart), which first ensures the
	// Podman Machine is up; nothing runs it at login on its own.
	if err := writeContainerArgs(name, args); err != nil {
		return err
	}
	return retirePlist(name)
}

func (m *darwinServiceManager) ContainerUnitInstalled(name string) bool {
	if IsContainerUnitFile(name) {
		return true
	}
	_, err := os.Stat(plistPath(name))
	return err == nil
}

// RemoveContainerUnit takes the job out of the launchd domain before dropping its
// plist. Removing only the file leaves launchd holding a job whose plist is gone,
// which is how a removed service went on answering launchctl list forever. It
// goes through StopUnit rather than booting out here so the stop stays on the one
// funnel that already refuses to reach a real launchd from a test.
func (m *darwinServiceManager) RemoveContainerUnit(name string) error {
	// Uninstall reaches every unit through here, as ListContainerUnits lists them all.
	if IsRunnerUnit(name) {
		return m.RemoveServiceUnit(name)
	}
	_ = podman.StopUnit(name)
	if err := os.Remove(containerUnitPath(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return removePlist(name)
}

func (m *darwinServiceManager) ListContainerUnits(nameGlob string) []string {
	// Container units share the same plist directory; no separate extension.
	// We use the same glob pattern as service units — callers are expected to
	// pass a glob that uniquely identifies containers (e.g. "lerd-*").
	return m.ListServiceUnits(nameGlob)
}

// --- Service lifecycle ---

// DaemonReload is a no-op on macOS; launchd picks up plist changes on bootstrap.
func (m *darwinServiceManager) DaemonReload() error { return nil }

// bootstrap registers and starts the service plist in the user's GUI domain.
// If already bootstrapped, it kicks (restarts) the service instead.
func (m *darwinServiceManager) Start(name string) error {
	if IsRunnerUnit(name) {
		return runnerStart(name)
	}
	if IsContainerUnitFile(name) {
		return startContainerUnit(name)
	}
	p := plistPath(name)
	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("plist not found for %s", name)
	}
	domain := uidDomain()
	label := plistLabel(name)

	// If the service is already in the domain, bootout first so the subsequent
	// bootstrap always picks up the current plist on disk. kickstart -k would
	// restart the job but launchd would use its cached plist, missing any
	// changes written by WriteServiceUnit / WriteContainerUnit.
	alreadyInDomain := false
	if _, err := launchctl("print", domain+"/"+label); err == nil {
		alreadyInDomain = true
		markSupervisorRestart(name)
		bootout(name, domain, label) //nolint:errcheck
		// Bootstrapping a job still exiting fails, and the kickstart fallback
		// below then lands on the dying job, which launchd drops moments later.
		if !waitFor(func() bool { return !inDomain(domain + "/" + label) }, unloadTimeout, sleep) {
			return fmt.Errorf("%s is still shutting down after %v, try again once it has stopped", name, unloadTimeout)
		}
		// Brief pause so macOS Sequoia+ doesn't reject the immediately-following
		// bootstrap with a spurious "already bootstrapped" (36) or EBUSY (5) error.
		time.Sleep(200 * time.Millisecond)
	}

	// Enable AFTER bootout — on macOS Ventura+, bootout marks the service as
	// disabled in launchd's persistent database, causing the next bootstrap to
	// fail with exit 5. Re-enabling here ensures bootstrap always succeeds.
	launchctl("enable", domain+"/"+label) //nolint:errcheck

	out, err := launchctl("bootstrap", domain, p)
	if err != nil {
		s := string(out)
		// 36 = already bootstrapped; "Bootstrap failed: 5" = EBUSY / I-O error
		// (macOS Ventura+ race after a rapid bootout+bootstrap) — both mean the
		// job is already in the domain, kick it to (re)start with the current plist.
		if strings.Contains(s, "36") || strings.Contains(s, "Bootstrap failed: 5") ||
			strings.Contains(s, "already bootstrapped") ||
			strings.Contains(s, "service already loaded") {
			// Already in domain — run container directly if it's a container unit.
			content2, _ := os.ReadFile(p)
			if !strings.Contains(string(content2), "<key>RunAtLoad</key>") {
				if args, aerr := plistArgs(p); aerr == nil && len(args) > 0 {
					podmanStartSem <- struct{}{}
					rerr := runPodmanWithError(args)
					<-podmanStartSem
					if rerr != nil {
						return fmt.Errorf("podman run %s: %w", name, rerr)
					}
					return nil
				}
			}
			// kickstart -k kills the running job first, which reaches the
			// watcher as the same SIGTERM a logout does. Nothing booted it
			// out on this path (print said it wasn't in the domain), so the
			// mark has to happen here or a start tears the environment down.
			podman.MarkManagedWatcherStop(name)
			markSupervisorRestart(name)
			if kout, kerr := launchctl("kickstart", "-k", domain+"/"+label); kerr != nil {
				if strings.Contains(string(kout), "already running") {
					return nil
				}
				if kickstartInProgress(kerr) {
					return ensureStarted(name, unitRunning, func(string) error { return kerr })
				}
				return fmt.Errorf("launchctl kickstart %s: %w\n%s", name, kerr, kout)
			}
			return nil
		}
		// If bootstrap failed and we just did a bootout, retry once — launchd on
		// Sequoia can transiently reject a re-bootstrap immediately after bootout.
		if alreadyInDomain {
			time.Sleep(300 * time.Millisecond)
			launchctl("enable", domain+"/"+label) //nolint:errcheck
			if out2, err2 := launchctl("bootstrap", domain, p); err2 != nil {
				return fmt.Errorf("launchctl bootstrap %s: %w\n%s", name, err2, out2)
			}
			return nil
		}
		return fmt.Errorf("launchctl bootstrap %s: %w\n%s", name, err, out)
	}
	// Container units use RunAtLoad=false so bootstrap alone doesn't start them.
	// Service units use RunAtLoad=true so bootstrap already started them — no kick needed.
	content, _ := os.ReadFile(p)
	if strings.Contains(string(content), "<key>RunAtLoad</key>") {
		// RunAtLoad is supposed to start it, but launchd does not always
		// oblige: after an abrupt teardown the job loads and stays at "not
		// running", and returning here reported a start that never happened.
		return ensureStarted(name, unitRunning, kickstartUnit)
	}
	// Container unit: run podman directly (with concurrency limit) instead of
	// launchctl kickstart. kickstart lets launchd fire all podman run processes
	// simultaneously, which overwhelms the Podman Machine SSH connection when
	// N services start in parallel. Running directly lets us gate on podmanStartSem.
	args, err := plistArgs(p)
	if err != nil || len(args) == 0 {
		// Fallback to kickstart if plist parsing fails.
		launchctl("kickstart", domain+"/"+label) //nolint:errcheck
		return nil
	}
	podmanStartSem <- struct{}{}
	rerr := runPodmanWithError(args)
	<-podmanStartSem
	if rerr != nil {
		return fmt.Errorf("podman run %s: %w", name, rerr)
	}
	return nil
}

// runPodmanWithError invokes the podman command and surfaces stderr in the
// returned error. The launcher process detaches once `podman run -d` accepts
// the request, so a non-nil error here means podman itself rejected the run
// (image missing, port collision, machine down) — exactly the cases that
// were previously masked under //nolint:errcheck and made the heal loop
// report success on a unit that never started.
func runPodmanWithError(args []string) error {
	cmd := exec.Command(args[0], args[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if trimmed == "" {
			return err
		}
		return fmt.Errorf("%w: %s", err, trimmed)
	}
	return nil
}

// Stop removes the service from the user's GUI domain (bootout) and also stops
// any detached podman container running under the same name. The podman stop is
// needed because container units use -d (detached) + --restart=always, so the
// container keeps running independently of launchd after the plist is booted out.
func (m *darwinServiceManager) Stop(name string) error {
	if IsRunnerUnit(name) {
		return runnerStop(name)
	}
	if IsContainerUnitFile(name) {
		stopContainerUnit(name)
		return nil
	}
	// Remove the container whenever it exists, running or left in Created by a
	// stop that beat its start. Skipping absent ones avoids flooding the Podman
	// Machine SSH socket with N parallel no-op requests during lerd stop.
	if exists, _ := containerExistsFn(name); exists {
		removeContainerFn(name)
	}

	domain := uidDomain()
	label := plistLabel(name)

	out, err := bootout(name, domain, label)
	if err != nil {
		s := string(out)
		// 36 = not loaded / already gone — treat as success
		if strings.Contains(s, "36") || strings.Contains(s, "No such process") ||
			strings.Contains(s, "Could not find") || strings.Contains(s, "not bootstrapped") {
			return nil
		}
		return fmt.Errorf("launchctl bootout %s: %w\n%s", name, err, out)
	}
	return nil
}

// Restart kicks the service if loaded, otherwise bootstraps it fresh.
func (m *darwinServiceManager) Restart(name string) error {
	if IsRunnerUnit(name) {
		return runnerStart(name)
	}
	if name == SupervisorUnit {
		markSupervisorRestart(name)
		domain := uidDomain()
		return reloadSupervisorFn(domain+"/"+plistLabel(name), domain, plistPath(name))
	}
	if IsContainerUnitFile(name) {
		stopContainerUnit(name)
		return startContainerUnit(name)
	}
	// For container units, the detached podman container runs independently
	// of launchd. Stop it explicitly so the restart is clean even if
	// --replace is ever removed from the podman run args.
	if running, _ := podman.ContainerRunning(name); running {
		podman.Cmd("stop", "-t", "5", name).Run() //nolint:errcheck
		podman.Cmd("rm", "-f", name).Run()        //nolint:errcheck
	}

	domain := uidDomain()
	label := plistLabel(name)

	// Bootout so the subsequent Start (bootstrap) picks up the current
	// plist on disk. kickstart -k would use launchd's cached copy.
	if _, err := launchctl("print", domain+"/"+label); err == nil {
		markSupervisorRestart(name)
		bootout(name, domain, label) //nolint:errcheck
		time.Sleep(200 * time.Millisecond)
	}
	return m.Start(name)
}

// reloadSupervisorFn boots the supervisor out and back in from a shell in its
// own session. A caller running under the supervisor (the watcher) stops with
// it, so the bootstrap that follows the bootout can't be left to the caller.
var reloadSupervisorFn = func(target, domain, plist string) error {
	config.GuardRealLaunchd("reload " + target)
	script := `launchctl bootout "$1" 2>/dev/null; while launchctl print "$1" >/dev/null 2>&1; do sleep 0.2; done; launchctl enable "$1"; launchctl bootstrap "$2" "$3"`
	cmd := exec.Command("/bin/sh", "-c", script, "sh", target, domain, plist)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck
	return nil
}

// markSupervisorRestart tells a running lerd-supervisor being replaced, not
// stopped, to leave its workers for the next one. Only on replace: a stale
// marker would make a later lerd stop leave them running.
func markSupervisorRestart(name string) {
	if name == SupervisorUnit {
		_ = config.MarkSupervisorRestart()
	}
}

// Enable marks the service as enabled (persists across logins) and bootstraps it.
func (m *darwinServiceManager) Enable(name string) error {
	// A runner unit is armed by its file; the caller's Start runs it.
	if IsRunnerUnit(name) {
		return setRunnerUnitDisabled(name, false)
	}
	// Enabling a container has always started it.
	if IsContainerUnitFile(name) {
		return startContainerUnit(name)
	}
	domain := uidDomain()
	label := plistLabel(name)

	// enable records the intent; bootstrap actually starts it now
	launchctl("enable", domain+"/"+label) //nolint:errcheck
	return m.Start(name)
}

// Disable stops the service and marks it disabled so it won't start at login.
func (m *darwinServiceManager) Disable(name string) error {
	if IsRunnerUnit(name) {
		if err := setRunnerUnitDisabled(name, true); err != nil {
			return err
		}
		return runnerStop(name)
	}
	if IsContainerUnitFile(name) {
		stopContainerUnit(name)
		return nil
	}
	domain := uidDomain()
	label := plistLabel(name)

	_ = m.Stop(name)
	launchctl("disable", domain+"/"+label) //nolint:errcheck
	return nil
}

// IsActive returns true if the service is currently running.
// For container units we also check the container directly.
func (m *darwinServiceManager) IsActive(name string) bool {
	if IsRunnerUnit(name) {
		return runnerUnitStatus(name) == "active"
	}
	if IsContainerUnitFile(name) {
		return containerRunning(name, nil)
	}
	if containerRunning(name, nil) {
		return true
	}
	domain := uidDomain()
	label := plistLabel(name)
	out, err := launchctl("print", domain+"/"+label)
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "state = running")
}

// IsEnabled returns true if the plist exists in LaunchAgents.
// On macOS, placing a plist in ~/Library/LaunchAgents is the equivalent of "enabled".
func (m *darwinServiceManager) IsEnabled(name string) bool {
	if IsRunnerUnit(name) {
		return !IsRunnerUnitDisabled(name)
	}
	if IsContainerUnitFile(name) {
		return true
	}
	_, err := os.Stat(plistPath(name))
	return err == nil
}

// UnitStatus returns a status string similar to systemd's active state.
// Container units (podman run -d) exit immediately with code 0 once the
// container is detached, so we fall back to checking whether the container
// is actually running rather than trusting launchd's "state = waiting/exited".
func (m *darwinServiceManager) UnitStatus(name string) (string, error) {
	if IsRunnerUnit(name) {
		return runnerUnitStatus(name), nil
	}
	if IsContainerUnitFile(name) {
		return containerUnitState(name, nil), nil
	}
	if state, ok := listedStatus(name, plistPath(name), cachedLaunchdJobs(), nil); ok {
		return state, nil
	}
	return m.unitStatus(name, nil)
}

// unitStatus is UnitStatus with an optional prefetched container snapshot, so a
// whole-directory sweep resolves every unit's container state from one query
// instead of one per unit.
func (m *darwinServiceManager) unitStatus(name string, snapshot map[string]bool) (string, error) {
	domain := uidDomain()
	label := plistLabel(name)
	out, err := launchctl("print", domain+"/"+label)
	if err != nil {
		// Not loaded at all — check container directly before giving up.
		if containerRunning(name, snapshot) {
			return "active", nil
		}
		if _, statErr := os.Stat(plistPath(name)); statErr == nil {
			return "inactive", nil
		}
		return "unknown", nil
	}
	s := string(out)
	if strings.Contains(s, "state = running") {
		return "active", nil
	}
	// For exited-0 or waiting: the job may be a container launcher that
	// succeeded (-d detach). Check the actual container state.
	if containerRunning(name, snapshot) {
		return "active", nil
	}
	// Universal failure signal: an explicit non-zero last exit code is
	// "this is broken" regardless of whether the plist is a container
	// launcher (mysql, postgres, …) or a runtime-mode worker (queue,
	// schedule, horizon — `/bin/sh worker.sh` → `podman exec ... php
	// artisan ...`). Without this, runtime workers between retries would
	// fall through to the state=waiting/exit=0 branch and surface as
	// "inactive" even though the previous run aborted with exit != 0.
	if hasNonZeroExitCode(s) {
		return "failed", nil
	}
	// Container units that exited cleanly (last exit code = 0) but whose
	// detached container isn't currently running are crashed post-detach —
	// `podman run -d` returned 0, the container died after, --restart=always
	// can't bring it back (data dir / image / port issue). Treat as failed
	// so workerheal.Detect picks them up. Skip when the launcher hasn't
	// completed yet ("(never exited)"): that's the brief window between
	// Start() returning and ContainerCache picking up the new state, and
	// reporting "failed" there would be a false positive that could trigger
	// spurious heal cycles on every fresh start.
	if isContainerPlist(out) && strings.Contains(s, "last exit code = 0") {
		return "failed", nil
	}
	if strings.Contains(s, "state = waiting") || strings.Contains(s, "last exit code = 0") {
		return "inactive", nil
	}
	return "failed", nil
}

// hasNonZeroExitCode reports whether the launchctl print output has a
// "last exit code = N" line where N is neither 0 nor "(never exited)".
// Returns false when the field is absent so newly-bootstrapped units that
// haven't run yet aren't misreported as failed.
func hasNonZeroExitCode(s string) bool {
	const key = "last exit code = "
	idx := strings.Index(s, key)
	if idx < 0 {
		return false
	}
	rest := s[idx+len(key):]
	end := strings.IndexByte(rest, '\n')
	if end < 0 {
		end = len(rest)
	}
	val := strings.TrimSpace(rest[:end])
	if val == "" || val == "0" || val == "(never exited)" {
		return false
	}
	return true
}

// isContainerPlist reports whether the launchctl print output describes a
// container-unit plist (i.e. the launcher exec'd `podman run`). Runtime-mode
// workers launch via `/bin/sh worker.sh` so the launchctl-visible program
// path doesn't include `/podman`; the embedded `podman exec` call lives
// inside the script and is invisible here. Used by UnitStatus to
// differentiate container units that crashed post-detach from runtime
// workers in transient inactive states.
func isContainerPlist(out []byte) bool {
	s := string(out)
	return strings.Contains(s, "/podman") && strings.Contains(s, "run")
}

// AllUnitStates enumerates every lerd-* plist in ~/Library/LaunchAgents and
// returns a snapshot keyed by unit name → systemd-style state string. Both
// "lerd-foo" and "lerd-foo.service" forms are populated so cross-platform
// callers (workerheal, dashboard banner) can use a single suffix-based lookup.
//
// This is the launchd analogue of `systemctl --user list-units lerd-*` and
// is wired onto siteinfo.AllUnitStates from siteinfo/unitcache_darwin.go.
func (m *darwinServiceManager) AllUnitStates() map[string]string {
	pattern := filepath.Join(launchAgentsDirFn(), "lerd-*.plist")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return map[string]string{}
	}
	// One container query for the whole sweep. Resolving liveness per unit
	// instead costs a `podman inspect` each in any process without the cache
	// running, which is what made a single MCP worker health call take about a
	// second on a 25 worker install.
	snapshot := containerSnapshotFn()
	if snapshot == nil {
		snapshot = map[string]bool{}
	}
	// One `launchctl list` for the whole sweep too: a print per plist forked
	// launchctl dozens of times every few seconds while the dashboard was open.
	jobs := cachedLaunchdJobs()
	out := make(map[string]string, len(matches)*2)
	for _, path := range matches {
		name := strings.TrimSuffix(filepath.Base(path), ".plist")
		if !strings.HasPrefix(name, "lerd-") {
			continue
		}
		state, ok := listedStatus(name, path, jobs, snapshot)
		if !ok {
			state, _ = m.unitStatus(name, snapshot)
		}
		if state == "" || state == "unknown" {
			continue
		}
		out[name] = state
		out[name+".service"] = state
	}
	for _, name := range containerUnitNames("lerd-*") {
		state := containerUnitState(name, snapshot)
		out[name] = state
		out[name+".service"] = state
	}
	if names := runnerUnitNames("lerd-*"); len(names) > 0 {
		pids, _ := runnerStatus()
		for _, name := range names {
			state := runnerState(pids, name)
			out[name] = state
			out[name+".service"] = state
		}
	}
	return out
}

// launchdJob is one `launchctl list` row: whether the job has a pid, and its
// last exit status.
type launchdJob struct {
	running bool
	status  string
}

// launchdJobs caches one `launchctl list` for launchdListTTL. Status reads ask
// per unit, and the dashboard's site and service snapshots ask for every worker
// of every site, so a print each forked launchctl dozens of times a second.
var launchdJobs struct {
	sync.Mutex
	jobs map[string]launchdJob
	at   time.Time
}

const launchdListTTL = 2 * time.Second

// cachedLaunchdJobs returns the cached list, re-reading it once it is stale.
// nil means launchctl list failed, so callers fall back to print.
func cachedLaunchdJobs() map[string]launchdJob {
	launchdJobs.Lock()
	defer launchdJobs.Unlock()
	if launchdJobs.jobs == nil || time.Since(launchdJobs.at) > launchdListTTL {
		out, err := launchctl("list")
		if err != nil {
			return nil
		}
		launchdJobs.jobs = parseLaunchctlList(string(out))
		launchdJobs.at = time.Now()
	}
	return launchdJobs.jobs
}

// forgetLaunchdJobs drops the cached list so a read after a start or stop sees it.
func forgetLaunchdJobs() {
	launchdJobs.Lock()
	launchdJobs.jobs = nil
	launchdJobs.Unlock()
}

// parseLaunchctlList reads `launchctl list` output into jobs keyed by label.
func parseLaunchctlList(out string) map[string]launchdJob {
	jobs := map[string]launchdJob{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] == "PID" {
			continue
		}
		jobs[f[2]] = launchdJob{running: f[0] != "-", status: f[1]}
	}
	return jobs
}

// listedStatus answers what unitStatus would from a `launchctl list` row. ok is
// false when only print can tell: no list, a job missing from it, or a
// container launcher that exited 0.
func listedStatus(name, plist string, jobs map[string]launchdJob, snapshot map[string]bool) (string, bool) {
	if jobs == nil {
		return "", false
	}
	job, loaded := jobs[plistLabel(name)]
	if !loaded {
		// A list showing lerd's own jobs is of their domain, so a unit missing
		// from it with no plist is not there; elsewhere (an SSH shell) print decides.
		if _, err := os.Stat(plist); err != nil && listsLerdJobs(jobs) {
			if containerRunning(name, snapshot) {
				return "active", true
			}
			return "unknown", true
		}
		return "", false
	}
	switch {
	case job.running, containerRunning(name, snapshot):
		return "active", true
	case job.status != "0":
		return "failed", true
	}
	if data, err := os.ReadFile(plist); err == nil && isContainerPlist(data) {
		return "", false
	}
	return "inactive", true
}

func listsLerdJobs(jobs map[string]launchdJob) bool {
	for label := range jobs {
		if strings.HasPrefix(label, "com.lerd.") {
			return true
		}
	}
	return false
}

// ensureStarted kicks a job that bootstrap left loaded but idle, and leaves a
// running one alone so a healthy worker is never restarted for nothing. The
// launchctl calls are injected so the decision is testable without a domain.
func ensureStarted(name string, running func(string) bool, kick func(string) error) error {
	if running(name) {
		return nil
	}
	err := kick(name)
	if kickstartInProgress(err) {
		if waitFor(func() bool { return running(name) }, startTimeout, sleep) {
			return nil
		}
		return fmt.Errorf("launchctl kickstart %s: still not running after %v", name, startTimeout)
	}
	if err != nil {
		return fmt.Errorf("launchctl kickstart %s: %w", name, err)
	}
	return nil
}

// unitRunning reports whether launchd has the job running rather than merely
// loaded.
func unitRunning(name string) bool {
	out, err := launchctl("print", uidDomain()+"/"+plistLabel(name))
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "state = running")
}

func kickstartUnit(name string) error {
	out, err := launchctl("kickstart", uidDomain()+"/"+plistLabel(name))
	if kickstartInProgress(err) {
		return err
	}
	if err != nil && !strings.Contains(string(out), "already running") {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// kickstartInProgress reports exit 37 (EALREADY): launchd is already starting
// the job. launchctl prints nothing for it, so only the exit code tells.
func kickstartInProgress(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 37
}

const (
	unloadTimeout = 30 * time.Second
	startTimeout  = 10 * time.Second
	pollInterval  = 100 * time.Millisecond
)

// sleep is a seam so tests can run the launchd waits without real time passing.
var sleep = time.Sleep

// waitFor polls cond until it holds or timeout passes, reporting whether it held.
// The wall clock bounds it too, since each launchctl check can take seconds.
func waitFor(cond func() bool, timeout time.Duration, tick func(time.Duration)) bool {
	start := time.Now()
	for waited := time.Duration(0); waited < timeout && time.Since(start) < timeout; waited += pollInterval {
		if cond() {
			return true
		}
		tick(pollInterval)
	}
	return cond()
}

func inDomain(target string) bool {
	_, err := launchctl("print", target)
	return err == nil
}

// UnitWrittenAt is when a service unit's file was last written, zero for none.
func UnitWrittenAt(name string) time.Time {
	for _, path := range []string{runnerUnitPath(name), containerUnitPath(name), plistPath(name)} {
		if info, err := os.Stat(path); err == nil {
			return info.ModTime()
		}
	}
	return time.Time{}
}
