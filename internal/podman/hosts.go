package podman

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/lanip"
)

// Fallback for podman rootless + pasta/netavark/slirp4netns when no other
// candidate works. Written so the file is well-formed even if every probe
// fails — Xdebug still won't connect, but `lerd doctor` will surface why.
const fallbackHostGatewayIP = "169.254.1.2"

// hostProbePort is a port that lerd-ui binds on the host (TCP 0.0.0.0:7073).
// The reachability probe checks whether candidate host IPs are routable from
// inside lerd-nginx by opening a TCP connection here. Any host service the
// containers can reach would do; lerd-ui is convenient because it's the only
// host-side TCP listener lerd guarantees.
const hostProbePort = "7073"

// nginxInspectTimeout caps the per-tick `podman inspect`, mirroring the cap
// probeHostFromNginx puts on the exec probe.
var nginxInspectTimeout = 5 * time.Second

// WriteContainerHosts writes the shared /etc/hosts bind-mounted into every
// PHP-FPM container. host.containers.internal uses an IP that has been
// verified reachable from inside lerd-nginx; .test domains point at
// lerd-nginx directly on the lerd bridge network.
func WriteContainerHosts() error {
	if appleContainersFn() {
		return writeAppleHostsLocked()
	}
	hostIP := DetectHostGatewayIP()
	return WriteContainerHostsWith(hostIP, siteDomainsIP(hostIP))
}

// siteDomainsIP is where containers send .test requests: lerd-nginx on the
// bridge, or the host gateway when nginx runs on the host.
func siteDomainsIP(hostIP string) string {
	if config.NginxOnHost() {
		return hostIP
	}
	return nginxContainerIP()
}

// WriteContainerHostsWith writes both hosts files from addresses the caller
// already resolved. Callers that compared against a live address pass it back
// in, so a recreation mid-write cannot pin the two files to different IPs, and
// a caller repointing one address cannot silently move the other.
func WriteContainerHostsWith(hostIP, nginxIP string) error {
	return writeContainerHosts(hostIP, nginxIP, "")
}

// appleDefaultGateway is the host as Apple's default network sees it, used
// while no service container is running to report its own gateway.
const appleDefaultGateway = "192.168.64.1"

// writeAppleHostsLocked lists Apple's containers and writes the file under one
// lock, so parallel starts cannot write a listing older than another's. A failed
// listing leaves the file as it is rather than drop the names still in use.
func writeAppleHostsLocked() error {
	release, err := lockHostsWrite()
	if err != nil {
		return err
	}
	defer release()
	gateway, ips, err := AppleServiceHostsFn()
	if err != nil {
		return fmt.Errorf("listing Apple's containers, hosts file left as it was: %w", err)
	}
	return writeAppleContainerHosts(gateway, ips)
}

func lockHostsWrite() (func(), error) {
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(config.DataDir(), "hosts.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// writeAppleContainerHosts maps each Apple service container's name to its IP,
// since Apple's runtime has no name service between containers. nginx runs on
// the host there, so sites resolve to the gateway too.
func writeAppleContainerHosts(gateway string, ips map[string]string) error {
	if gateway == "" {
		gateway = appleDefaultGateway
	}
	names := make([]string, 0, len(ips))
	for name := range ips {
		names = append(names, name)
	}
	sort.Strings(names)
	var extra strings.Builder
	for _, name := range names {
		fmt.Fprintf(&extra, "%s %s\n", ips[name], name)
	}
	return writeContainerHosts(gateway, gateway, extra.String())
}

// writeContainerHosts rewrites the file in place: a running container sees the
// change only while the bind-mounted inode stays the same.
func writeContainerHosts(hostIP, nginxIP, extra string) error {
	reg, err := config.LoadSites()
	if err != nil {
		return fmt.Errorf("loading sites: %w", err)
	}

	serviceDomains := config.ServiceDomains()
	content := renderContainerHosts(reg, hostIP, nginxIP, serviceDomains) + extra
	hostsPath := config.ContainerHostsFile()
	if err := os.MkdirAll(filepath.Dir(hostsPath), 0755); err != nil {
		return err
	}
	config.GuardRealWrite(hostsPath)
	if err := os.WriteFile(hostsPath, []byte(content), 0644); err != nil {
		return err
	}

	// Write the browser-testing variant: same domains but resolved to
	// lerd-nginx's IP on the Podman network so Chromium inside Selenium
	// (or similar containers) can reach sites via HTTP/HTTPS.
	return writeBrowserHosts(reg, nginxIP, serviceDomains, extra)
}

// renderContainerHosts builds the /etc/hosts contents for PHP-FPM containers.
// .test domains go to nginxIP (direct bridge), host.containers.internal to
// hostIP (host gateway for Xdebug and other host-side services).
func renderContainerHosts(reg *config.SiteRegistry, hostIP, nginxIP string, serviceDomains map[string]string) string {
	var sb strings.Builder
	sb.WriteString("127.0.0.1 localhost\n")
	sb.WriteString("::1 localhost\n")
	fmt.Fprintf(&sb, "%s host.containers.internal host.docker.internal\n", hostIP)

	writeSiteHosts(&sb, reg, nginxIP)
	writeServiceDomains(&sb, nginxIP, serviceDomains)
	return sb.String()
}

// writeSiteHosts points every host a site serves at nginx: its domains, its
// instances' domains, and the domains its worktrees serve the site and each
// instance under. A host file has no wildcards, so each name needs a line.
func writeSiteHosts(sb *strings.Builder, reg *config.SiteRegistry, nginxIP string) {
	seen := map[string]bool{}
	add := func(host string) {
		if host != "" && !seen[host] {
			seen[host] = true
			fmt.Fprintf(sb, "%s %s\n", nginxIP, host)
		}
	}
	for _, site := range reg.Sites {
		for _, domain := range site.Domains {
			add(domain)
		}
		insts, _ := site.Instances()
		for _, inst := range insts {
			for _, d := range inst.Domains {
				add(d)
			}
		}
		wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
		for _, wt := range wts {
			add(wt.Domain)
			for _, inst := range insts {
				add(inst.WorktreeDomain(wt.Branch))
			}
		}
	}
}

// writeServiceDomains adds the hostnames services are served on. An app reaches
// a service by container name, but a hostname the browser will also be given
// has to resolve to nginx from inside the app container too: a presigned URL
// carries its host in the signature, so both sides have to use the same name.
func writeServiceDomains(sb *strings.Builder, nginxIP string, serviceDomains map[string]string) {
	// Sorted so two runs of the same configuration produce the same file and the
	// diff that decides whether anything changed stays meaningful.
	names := make([]string, 0, len(serviceDomains))
	for name := range serviceDomains {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(sb, "%s %s\n", nginxIP, serviceDomains[name])
	}
}

// writeBrowserHosts writes the browser-testing hosts file, mapping all .test
// domains to nginxIP. When nginx isn't running the caller passes loopback and
// the file stays well-formed (safe no-op — Selenium simply can't reach sites
// until nginx starts).
func writeBrowserHosts(reg *config.SiteRegistry, nginxIP string, serviceDomains map[string]string, extra string) error {
	var sb strings.Builder
	sb.WriteString("127.0.0.1 localhost\n")
	sb.WriteString("::1 localhost\n")

	writeSiteHosts(&sb, reg, nginxIP)
	writeServiceDomains(&sb, nginxIP, serviceDomains)
	sb.WriteString(extra)

	browserPath := config.BrowserHostsFile()
	config.GuardRealWrite(browserPath)
	if err := os.MkdirAll(filepath.Dir(browserPath), 0755); err != nil {
		return err
	}
	return os.WriteFile(browserPath, []byte(sb.String()), 0644)
}

// DetectHostGatewayIP returns an IP that is reachable from inside lerd-nginx
// and resolves to the host. Tries each candidate by opening a TCP connection
// to lerd-ui on port 7073 — only an IP that actually routes back to the host
// will succeed. The first working candidate wins. If none work, returns the
// legacy fallback so /etc/hosts is still well-formed; `lerd doctor` reports
// the failure so the user gets a real diagnosis instead of silent timeouts.
//
// This replaces the previous "trust netavark" approach (PR #189), which
// trusted whatever `getent hosts host.containers.internal` returned without
// checking that the IP actually routed. On rootless Linux setups where
// netavark resolves to 169.254.1.2 but never wires up the bridge alias or
// DNAT for it, that IP is a dead end and Xdebug times out.
func DetectHostGatewayIP() string {
	if ip := probeReachableHostIP(); ip != "" {
		return ip
	}
	// Probe failed (lerd-ui not yet up, lerd-nginx not yet up, or no
	// candidate is routable). Fall back to whatever getent returns so the
	// file is well-formed. The next WriteContainerHosts call (after services
	// finish starting) gets a fresh probe and updates /etc/hosts in place.
	if ip := parseHostGatewayFromExec(WebServerUnit); ip != "" {
		return ip
	}
	if ip := parseHostGatewayFromProbe(); ip != "" {
		return ip
	}
	return fallbackHostGatewayIP
}

// DetectHostGatewayIPProbeOnly is like DetectHostGatewayIP but returns ""
// when no candidate is actually reachable, instead of falling back to
// getent / the legacy constant. Used by `lerd doctor` to surface probe
// failures as a real diagnosis rather than the silent timeout Xdebug
// users otherwise see.
func DetectHostGatewayIPProbeOnly() string {
	return probeReachableHostIP()
}

// probeReachableHostIP returns the first candidate IP that lerd-nginx can
// open a TCP connection to on hostProbePort, or "" if no candidate works
// (or the probe can't run because lerd-nginx isn't up).
func probeReachableHostIP() string {
	if !ContainerRunningQuiet(WebServerUnit) {
		return ""
	}
	for _, ip := range hostCandidates(parseHostGatewayFromExec(WebServerUnit), lanip.DummyV4(), lanip.Primary()) {
		if probeHostFromNginx(ip, hostProbePort) {
			return ip
		}
	}
	return ""
}

// hostCandidates returns the deduplicated IPs to probe as the host gateway, in
// order: netavark's host.containers.internal (canonical, gvproxy on macOS), lerd0
// (independent of the network and not routed on it), the LAN IP, then 10.0.2.2.
func hostCandidates(getentIP, dummyIP, lanIP string) []string {
	candidates := make([]string, 0, 4)
	seen := map[string]bool{}
	add := func(ip string) {
		if ip == "" || seen[ip] {
			return
		}
		seen[ip] = true
		candidates = append(candidates, ip)
	}
	add(getentIP)
	add(dummyIP)
	add(lanIP)
	add("10.0.2.2")
	return candidates
}

// HostReachable returns true when the given IP is reachable from lerd-nginx
// on the host probe port. Exported for the background watcher so it can
// cheaply verify whether the current /etc/hosts entry is still valid before
// running a full reprobe. Returns false when lerd-nginx isn't running.
func HostReachable(ip string) bool {
	if !ContainerRunningQuiet(WebServerUnit) {
		return false
	}
	return probeHostFromNginx(ip, hostProbePort)
}

// ReadHostGatewayFromFile reads the current host.containers.internal IP
// from the bind-mounted /etc/hosts file that PHP-FPM containers see.
// Returns "" if the file is missing or the entry isn't present. Used by
// the watcher to compare on-disk state against a fresh probe without
// rewriting the file when nothing has changed.
func ReadHostGatewayFromFile() string {
	data, err := os.ReadFile(config.ContainerHostsFile())
	if err != nil {
		return ""
	}
	var found string
	eachHostsEntry(data, func(ip string, names []string) bool {
		for _, name := range names {
			if name == "host.containers.internal" {
				found = ip
				return true
			}
		}
		return false
	})
	return found
}

// ReadNginxIPFromFile returns the IP that the shared hosts file currently maps
// site domains to, or "" when the file is missing or no site is linked. Used by
// the watcher to spot a stale lerd-nginx address without rewriting every tick.
func ReadNginxIPFromFile() string {
	return readNginxIPFrom(config.ContainerHostsFile())
}

// ReadBrowserNginxIPFromFile is ReadNginxIPFromFile for the browser-testing
// hosts file. The watcher checks both, so a write that updated one file and
// failed on the other is retried rather than mistaken for a fresh pair.
func ReadBrowserNginxIPFromFile() string {
	return readNginxIPFrom(config.BrowserHostsFile())
}

func readNginxIPFrom(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return parseNginxIP(data)
}

// parseNginxIP returns the address of the first site entry, skipping the
// loopback and host-gateway lines that renderContainerHosts writes above it.
func parseNginxIP(data []byte) string {
	var found string
	eachHostsEntry(data, func(ip string, names []string) bool {
		for _, name := range names {
			if !isInfraHostname(name) {
				found = ip
				return true
			}
		}
		return false
	})
	return found
}

// eachHostsEntry walks the "ip name..." lines of a hosts file, skipping blank
// and malformed ones, and stops as soon as fn returns true.
func eachHostsEntry(data []byte, fn func(ip string, names []string) bool) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fn(fields[0], fields[1:]) {
			return
		}
	}
}

// isInfraHostname reports whether a hostname is one of the fixed entries lerd
// writes ahead of the site domains.
func isInfraHostname(name string) bool {
	switch name {
	case "localhost", "host.containers.internal", "host.docker.internal":
		return true
	}
	return false
}

// probeHostFromNginx returns true if lerd-nginx can open a TCP connection to
// ip:port within 2 seconds. Uses busybox nc (-z = scan only, -w = timeout).
func probeHostFromNginx(ip, port string) bool {
	return runCapped(execCommand(PodmanBin(), "exec", WebServerUnit, "nc", "-z", "-w", "2", ip, port), 3*time.Second)
}

// HostPortFromContainers reports whether a container reaches port on this machine,
// at the address sites use for it. known is false when there was nothing to ask
// with, so a stopped lerd-nginx is not read as a server out of reach.
func HostPortFromContainers(port int) (reached, known bool) {
	ip := ReadHostGatewayFromFile()
	if ip == "" || !ContainerRunningQuiet(WebServerUnit) {
		return false, false
	}
	cmd := execCommand(PodmanBin(), "exec", WebServerUnit, "nc", "-z", "-w", "2", ip, strconv.Itoa(port))
	if err := cmd.Start(); err != nil {
		return false, false
	}
	stop := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	_ = cmd.Wait()
	// nc answers 0 or 1; anything else is podman failing to run it.
	code := cmd.ProcessState.ExitCode()
	return code == 0, code == 0 || code == 1
}

// dnsProbeTimeout caps the container-side name lookup. A forwarder that is
// unreachable from inside the netns times out rather than answering, which is
// the failure this probe exists to catch, so it must not wait on it.
var dnsProbeTimeout = 4 * time.Second

// ResolvesFromNginx reports whether lerd-nginx can resolve name through the
// forwarders the lerd network hands aardvark-dns. Container names and .test
// domains keep working when those forwarders are stale, so nothing else
// notices until composer or npm times out mid-download (#1519). Returns false
// when the exec cannot run, so callers must check lerd-nginx is up first to
// tell a broken resolver from an absent one.
func ResolvesFromNginx(name string) bool {
	if name == "" {
		return false
	}
	return runCapped(execCommand(PodmanBin(), "exec", WebServerUnit, "getent", "hosts", name), dnsProbeTimeout)
}

// runCapped runs cmd discarding its output and reports whether it exited 0
// within d, killing it otherwise so a hung podman exec cannot block the caller.
func runCapped(cmd *exec.Cmd, d time.Duration) bool {
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(d):
		_ = cmd.Process.Kill()
		return false
	}
}

// ContainerRunningQuiet wraps ContainerRunning, swallowing the error and
// returning false when podman exec is unavailable.
func ContainerRunningQuiet(name string) bool {
	running, err := ContainerRunning(name)
	return err == nil && running
}

func parseHostGatewayFromExec(container string) string {
	out, err := execCommand(PodmanBin(), "exec", container,
		"getent", "hosts", "host.containers.internal").Output()
	if err != nil {
		return ""
	}
	return firstField(string(out))
}

func parseHostGatewayFromProbe() string {
	out, err := execCommand(PodmanBin(), "run", "--rm", "--network", "lerd",
		"docker.io/library/alpine", "getent", "hosts", "host.containers.internal").Output()
	if err != nil {
		return ""
	}
	return firstField(string(out))
}

func firstField(s string) string {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			return fields[0]
		}
	}
	return ""
}

// nginxContainerIP returns the IP address of lerd-nginx on the lerd Podman
// network. Falls back to 127.0.0.1 if the container isn't running, so the
// hosts file is still well-formed.
func nginxContainerIP() string {
	if ip := LookupNginxContainerIP(); ip != "" {
		return ip
	}
	return "127.0.0.1"
}

// LookupNginxContainerIP is like nginxContainerIP but returns "" when
// lerd-nginx is absent or stopped, so the watcher can tell "no IP yet" apart
// from a real address and skip the rewrite instead of writing loopback.
func LookupNginxContainerIP() string {
	cmd := execCommand(PodmanBin(), "inspect", WebServerUnit,
		"--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
	out, err := outputWithTimeout(cmd, nginxInspectTimeout)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// outputWithTimeout runs cmd and returns its stdout, killing it if it outruns
// timeout. The watcher calls this every tick from a background goroutine, where
// a wedged podman socket would otherwise stall the loop for good.
func outputWithTimeout(cmd *exec.Cmd, timeout time.Duration) ([]byte, error) {
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return stdout.Bytes(), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return nil, fmt.Errorf("%s timed out after %s", cmd.Path, timeout)
	}
}
