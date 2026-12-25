//go:build linux

package dns

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

const nmDnsConf = `[main]
dns=dnsmasq
`

// nmDnsmasqConfFor is NetworkManager's own dnsmasq path (no systemd-resolved).
func nmDnsmasqConfFor(tld string) string {
	return "server=/" + tld + "/127.0.0.1#5300\n"
}

// resolvedDropinFor is the baseline hookup on hosts with systemd-resolved and no
// NetworkManager. It resolves .tld whenever a link is up, which is everything
// lerd promised before lerd0 existed, so it is written first and only removed
// once lerd0 demonstrably supersedes it.
func resolvedDropinFor(tld string) string {
	return "[Resolve]\nDNS=127.0.0.1:5300\nDomains=~" + tld + "\n"
}

// lerd0 is an always-up dummy interface that keeps .test resolving when every
// real link is down. systemd-resolved refuses to resolve anything (returns
// "Network is down" to NSS and resolvectl alike) once no link is routable, and
// it will not consult a global-scope loopback server in that state. A dummy link
// is always up, so carrying the ~test route on it keeps resolved willing to
// forward .test to lerd-dns on 127.0.0.1:5300 with no network connection at all.
//
// lerd owns the link through a system unit and tells NetworkManager to leave it
// alone. An NM-managed connection would show up as a togglable network in the
// desktop's network menu, where switching it off silently breaks offline .test
// with no symptom until the user next loses the network. Unmanaged also means NM
// never re-pushes DNS over the link, so the resolvectl route it carries stays put.
const lerdNMUnmanaged = "/etc/NetworkManager/conf.d/lerd-dns-link.conf"

// lerdSudoersPath is the passwordless DNS grant lerd installs. Teardown removes
// it, so both sides share this. A var, not a const, so tests can redirect the
// write off the real /etc.
var lerdSudoersPath = "/etc/sudoers.d/lerd"

// Pre-1.30 builds shipped lerd0 as an NM keyfile connection. Kept so setup can
// migrate those hosts off it and Teardown can clean it up.
const (
	lerdDummyConn    = "lerd-dns"
	lerdDummyKeyfile = "/etc/NetworkManager/system-connections/lerd-dns.nmconnection"
)

// lerdNMUnmanagedContent keeps NetworkManager's hands off lerd0: no entry in the
// desktop network menu, and no DNS re-push over the link.
const lerdNMUnmanagedContent = `[keyfile]
unmanaged-devices=interface-name:lerd0
`

// lerdFallbackDropin turns off systemd-resolved's fallback DNS servers, and is
// the price of lerd0.
//
// Offline, resolved normally answers everything with "Network is down" instantly.
// lerd0 is what stops it doing that, which is the whole point for .test, but the
// same switch also makes resolved willing to chase names it cannot reach: it then
// works through its fallback servers (quad9, Cloudflare, Google) one by one, none
// of which answer with no network, so every offline lookup of a non-.test name
// hangs for 20s or more instead of failing at once. That is not something lerd0
// can dodge; the willingness to serve .test and the willingness to try the
// internet are one and the same flag inside resolved.
//
// Written unconditionally rather than gated on a distro: Debian, Ubuntu and
// Fedora already ship FallbackDNS empty, which is exactly why they never showed
// this, so there it changes nothing. It only bites where the fallbacks are on
// (Arch and its derivatives), and there it aligns them with what the other
// distros already do. The cost is that a broken upstream DNS now fails instead of
// silently routing your queries to a public resolver.
const lerdFallbackDropin = "/etc/systemd/resolved.conf.d/lerd-fallback.conf"

const lerdFallbackDropinContent = `[Resolve]
FallbackDNS=
`

// lerdDummyAddr is lerd0's address. systemd-resolved only gives a link a DNS
// scope once it carries a routable address: with a link-local address alone the
// link reports "Current Scopes: none" and .test does not resolve offline, which
// is the whole point of the link. It is taken from RFC 5737 TEST-NET-1, reserved
// for documentation and required never to appear on a real network, so the /32
// local route it installs cannot shadow a host the user actually needs to reach.
const lerdDummyAddr = "192.0.2.1/32"

// lerdLinkUnitContentFor renders the unit that creates lerd0 and puts the .tld
// route on it. Ordering after systemd-resolved means the resolvectl calls land on
// a resolved that is ready to keep them. Commands run through /bin/sh so PATH
// resolves ip and resolvectl wherever the distro puts them.
func lerdLinkUnitContentFor(tld string) string {
	return fmt.Sprintf(`[Unit]
Description=lerd .%[1]s DNS link
After=systemd-resolved.service
Wants=systemd-resolved.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'ip link show %[2]s >/dev/null 2>&1 || ip link add %[2]s type dummy; ip addr replace %[3]s dev %[2]s; ip link set %[2]s up; resolvectl dns %[2]s 127.0.0.1:5300; resolvectl domain %[2]s ~%[1]s'
ExecStop=/bin/sh -c 'ip link del %[2]s 2>/dev/null || true'

[Install]
WantedBy=multi-user.target
`, tld, lerdDummyIface, lerdDummyAddr)
}

// nmDispatcherScript is installed at /etc/NetworkManager/dispatcher.d/99-lerd-dns.
// On systems with NetworkManager + systemd-resolved, NM manages resolved via DBus and
// overrides global resolved.conf drop-ins. Per-interface DNS set via resolvectl is
// respected. We set two routing domains: ~test routes .test queries to lerd's dnsmasq,
// and ~. keeps the interface as the default route so all other DNS (internet) still works.
// The DHCP-assigned DNS servers are preserved alongside lerd's, and the route is
// only applied while something listens on :5300 so a stopped lerd-dns never sits
// on the uplink.
// When the network changes (LAN↔WiFi, switching networks), the script also rewrites
// the lerd dnsmasq config and restarts lerd-dns so the new upstream DNS is picked up
// immediately without requiring a manual lerd restart.
func nmDispatcherScriptFor(tld string) string {
	return strings.NewReplacer(
		"@TLD@", tld,
		"@PINNED_UPSTREAM@", pinnedUpstreamMarker,
		"@HOST_LOCAL_UPSTREAM@", hostLocalUpstreamMarker,
	).Replace(nmDispatcherTemplate)
}

// nmDispatcherTemplate carries @TLD@ placeholders rather than %s verbs: the script
// is full of shell printf formats that fmt would try to consume.
const nmDispatcherTemplate = `#!/bin/sh
# Lerd DNS: route .@TLD@ queries through local dnsmasq on port 5300
IFACE="$1"
ACTION="$2"
LERD_DNS=""
ROUTE_UPLINK=false
HOST_LOCAL_UPSTREAM=false

# lerd0 is unmanaged, so NM never dispatches for it and never re-pushes DNS over
# it. Its route is set by lerd-dns-link.service and stays put; nothing to do here.
if [ "$IFACE" = "lerd0" ]; then
    exit 0
fi

if [ "$ACTION" = "up" ] || [ "$ACTION" = "dhcp4-change" ] || [ "$ACTION" = "dhcp6-change" ]; then
    # Only an uplink gets lerd's route. A VPN, overlay or container link owns its
    # DNS (tailscale0, wg0, docker0), and ~. there sends every query to its resolver.
    case "$(nmcli -g GENERAL.TYPE device show "$IFACE" 2>/dev/null)" in
        ethernet|wifi) ;;
        *) [ -n "$(ip route show default dev "$IFACE" 2>/dev/null)" ] || exit 0 ;;
    esac
    LERD_DNS=$(nmcli -g IP4.DNS device show "$IFACE" 2>/dev/null | tr '|' '\n' | grep -v '^$' | tr '\n' ' ')
    # A dead :5300 first on the uplink with ~. is where resolved fails over to
    # after one dropped query, stalling all DNS. lerd start re-applies this.
    # Only a listener 127.0.0.1 reaches counts, not one on ::1 or a LAN address.
    if ss -Hlnu 'sport = :5300' 2>/dev/null | awk '{print $4}' | grep -Eq '^(127\.0\.0\.1|0\.0\.0\.0|\*|\[::\]):5300$'; then
        ROUTE_UPLINK=true
    fi
elif [ "$ACTION" = "down" ]; then
    # Interface went down: switch lerd-dns to the remaining default interface's DNS
    # so upstream resolution keeps working (e.g. closing wired while on WiFi).
    DEFAULT_IFACE=$(ip route show default 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1);exit}}')
    [ -n "$DEFAULT_IFACE" ] && [ "$DEFAULT_IFACE" != "$IFACE" ] || exit 0
    LERD_DNS=$(nmcli -g IP4.DNS device show "$DEFAULT_IFACE" 2>/dev/null | tr '|' '\n' | grep -v '^$' | tr '\n' ' ')
else
    exit 0
fi

# Sync lerd-dns config and restart for any user running it. The dispatcher runs
# as root, so the config rewrite is piped through runuser ($as_user) and written
# by the owning user, never by root: a user who symlinks their lerd.conf at a
# root-owned path then can only write where they already could, closing the
# arbitrary-file-write escalation. systemctl --user likewise runs via runuser.
for uid_dir in /run/user/[0-9]*/; do
    [ -d "$uid_dir" ] || continue
    bus="${uid_dir}bus"
    [ -S "$bus" ] || continue
    uid=$(basename "$uid_dir")
    user=$(getent passwd "$uid" | cut -d: -f1)
    home=$(getent passwd "$uid" | cut -d: -f6)
    [ -n "$user" ] && [ -n "$home" ] || continue
    as_user="runuser -u $user -- env XDG_RUNTIME_DIR=$uid_dir DBUS_SESSION_BUS_ADDRESS=unix:path=$bus"
    $as_user systemctl --user is-active lerd-dns >/dev/null 2>&1 || continue
    config_file="$home/.local/share/lerd/dnsmasq/lerd.conf"
    config_yaml="$home/.config/lerd/config.yaml"
    [ -f "$config_file" ] || continue
    tld=$(grep 'tld:' "$config_yaml" 2>/dev/null | sed 's/.*tld:[[:space:]]*//' | sed 's/[^a-zA-Z0-9._-]//g' | head -1)
    tld=${tld:-test}
    # Go validates the pins when it generates lerd.conf.
    if $as_user grep -Fqx '@HOST_LOCAL_UPSTREAM@' "$config_file"; then
        HOST_LOCAL_UPSTREAM=true
        continue
    fi
    if $as_user grep -Fqx '@PINNED_UPSTREAM@' "$config_file"; then
        continue
    fi
    [ -n "$LERD_DNS" ] || continue
    # Carry lerd's existing address records over untouched. They are lerd policy,
    # loopback normally and the host's LAN IP under lan:expose, and only the Go
    # side knows which applies; regenerating them here clobbered lan:expose back to
    # loopback and dropped the AAAA record, which cost ~20s on every offline .test
    # lookup once the upstream went away. Read before the pipeline: tee truncates
    # config_file as soon as it opens it.
    addr_records=$(grep '^address=/' "$config_file" 2>/dev/null)
    [ -n "$addr_records" ] || addr_records=$(printf 'address=/.%s/127.0.0.1\naddress=/.%s/::1' "$tld" "$tld")
    {
        printf '# Lerd DNS configuration\nport=5300\nno-resolv\n'
        for dns_ip in $LERD_DNS; do
            # Only emit tokens shaped like an IP with an optional #port.
            case "$dns_ip" in
                ''|*[!0-9A-Fa-f:.#]*) continue ;;
            esac
            printf 'server=%s\n' "$dns_ip"
        done
        printf '%s\n' "$addr_records"
    } | $as_user tee "$config_file" >/dev/null
    $as_user systemctl --user restart lerd-dns 2>/dev/null || true
done

if "$ROUTE_UPLINK"; then
    if "$HOST_LOCAL_UPSTREAM"; then
        resolvectl dns "$IFACE" 127.0.0.1:5300 2>/dev/null || true
    else
        resolvectl dns "$IFACE" 127.0.0.1:5300 $LERD_DNS 2>/dev/null || true
    fi
    resolvectl domain "$IFACE" ~@TLD@ ~. 2>/dev/null || true
fi
`

// isSystemdResolvedActive returns true if systemd-resolved is the active DNS resolver.
var isSystemdResolvedActive = func() bool {
	cmd := exec.Command("systemctl", "is-active", "--quiet", "systemd-resolved")
	if err := cmd.Run(); err != nil {
		return false
	}
	// Also check that /etc/resolv.conf points to the stub resolver
	data, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "127.0.0.53") || strings.Contains(string(data), "systemd-resolved")
}

// isNetworkManagerActive returns true if NetworkManager is running.
var isNetworkManagerActive = func() bool {
	cmd := exec.Command("systemctl", "is-active", "--quiet", "NetworkManager")
	return cmd.Run() == nil
}

// dnsmasqBinaryPresent reports whether the dnsmasq binary is installed; see
// hostDnsmasqPresent in diagnose.go for the PATH + sbin lookup.
var dnsmasqBinaryPresent = hostDnsmasqPresent

// HasResolver reports a running resolver lerd can send .test through.
func HasResolver() bool {
	return isNetworkManagerActive() || exec.Command("systemctl", "is-active", "--quiet", "systemd-resolved").Run() == nil
}

// NeedsDnsmasq reports a machine where .test goes through NetworkManager's
// dnsmasq plugin, and the dnsmasq it runs is not installed.
func NeedsDnsmasq() bool {
	return isNetworkManagerActive() && !isSystemdResolvedActive() && !dnsmasqBinaryPresent()
}

// ResolverHint returns a user-facing hint for restarting the active DNS resolver.
func ResolverHint() string {
	if isNetworkManagerActive() {
		return "sudo systemctl restart NetworkManager"
	}
	if isSystemdResolvedActive() {
		return "sudo systemctl restart systemd-resolved"
	}
	return "restart your DNS resolver"
}

// lerdDNSInterfaces returns all network interfaces that currently have
// 127.0.0.1:5300 configured as a DNS server (set by the lerd dispatcher).
func lerdDNSInterfaces() []string {
	out, err := exec.Command("resolvectl", "status").Output()
	if err != nil {
		// Fallback to just the default interface.
		if iface := defaultInterface(); iface != "" {
			return []string{iface}
		}
		return nil
	}
	return parseLerdDNSInterfaces(string(out))
}

// resolvedInterfacesToRevert is lerdDNSInterfaces gated on resolved actually
// running, since reverting an interface is a thing only resolved understands.
func resolvedInterfacesToRevert() []string {
	if !isSystemdResolvedActive() {
		return nil
	}
	return lerdDNSInterfaces()
}

// parseLerdDNSInterfaces extracts interface names from resolvectl status output
// that have 127.0.0.1:5300 configured as a DNS server.
func parseLerdDNSInterfaces(output string) []string {
	var ifaces []string
	var currentIface string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Link ") {
			if start := strings.Index(line, "("); start >= 0 {
				if end := strings.Index(line, ")"); end > start {
					currentIface = line[start+1 : end]
				}
			}
		}
		if currentIface != "" && strings.Contains(line, "127.0.0.1:5300") {
			ifaces = append(ifaces, currentIface)
			currentIface = ""
		}
	}
	return ifaces
}

// defaultInterface returns the name of the default network interface (e.g. "enp1s0").
func defaultInterface() string {
	out, err := exec.Command("ip", "route", "show", "default").Output()
	if err != nil {
		return ""
	}
	return parseDefaultIface(string(out))
}

// parseDefaultIface extracts the interface name from `ip route show default` output.
func parseDefaultIface(output string) string {
	// "default via 192.168.1.1 dev enp1s0 ..."
	parts := strings.Fields(output)
	for i, p := range parts {
		if p == "dev" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// resolvPaths is the ordered list of resolv.conf files to try for upstream DNS detection.
// Overridable in tests.
var resolvPaths = []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"}

// nmcliDNSFunc is the function used to get DHCP DNS via nmcli. Overridable in tests.
var nmcliDNSFunc = func() []string {
	out, err := exec.Command("nmcli", "-g", "IP4.DNS", "device", "show").Output()
	if err != nil {
		return nil
	}
	return parseNmcliLines(string(out))
}

// defaultUpstreamFallback is nil: lerd-dns runs on the host, where pasta's
// 169.254.1.1 does not exist, so with no usable nameserver it forwards nothing.
func defaultUpstreamFallback() []string { return nil }

// ReadContainerDNS returns DNS servers for aardvark-dns on the lerd network,
// preferring pasta's info.json (typically 169.254.1.1) and falling back to
// host upstreams then pastaDefaultForwarder so the list is never empty.
func ReadContainerDNS() []string {
	path := fmt.Sprintf("/run/user/%d/containers/networks/rootless-netns/info.json", os.Getuid())
	data, err := os.ReadFile(path)
	if err != nil {
		return upstreamOrPasta()
	}
	var info struct {
		DnsForwardIps []string `json:"DnsForwardIps"`
	}
	if err := json.Unmarshal(data, &info); err != nil || len(info.DnsForwardIps) == 0 {
		return upstreamOrPasta()
	}
	var out []string
	for _, ip := range info.DnsForwardIps {
		if clean := sanitizeDNSIP(ip); clean != "" {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return upstreamOrPasta()
	}
	return out
}

// upstreamOrPasta returns host upstreams when readable, else pasta's default
// forwarder, so the lerd network never ends up with an empty DNS list.
func upstreamOrPasta() []string {
	if servers := readUpstreamDNS(); len(servers) > 0 {
		return servers
	}
	return []string{pastaDefaultForwarder}
}

// ReadUpstreamDNS returns upstream DNS server IPs from the running system.
// Sources tried in order:
//  1. /run/systemd/resolve/resolv.conf — real upstreams on systemd-resolved systems
//  2. /etc/resolv.conf — fallback
//  3. nmcli — DHCP-provided DNS from NetworkManager
//
// Returns nil if nothing is found; callers should omit no-resolv in that case.
func ReadUpstreamDNS() []string {
	return readUpstreamDNS()
}

// readUpstreamDNS is the internal implementation.
func readUpstreamDNS() []string {
	if servers := slices.DeleteFunc(configuredUpstreamDNS(), isLoopbackUpstream); len(servers) > 0 {
		return servers
	}
	for _, path := range resolvPaths {
		if servers := parseNameservers(path); len(servers) > 0 {
			return servers
		}
	}
	return nmcliDNSFunc()
}

// detectHostUpstreamDNS discovers addresses for lerd-dns. It runs on the host, so unlike
// the container network it can reach a local resolver on loopback; only
// systemd-resolved's stubs are dropped, since resolved routes queries back here.
func detectHostUpstreamDNS() []string {
	for _, path := range resolvPaths {
		if servers := parseHostNameservers(path); len(servers) > 0 {
			return servers
		}
	}
	return nmcliDNSFunc()
}

func parseHostNameservers(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var servers []string
	for _, line := range strings.Split(string(data), "\n") {
		ip, ok := strings.CutPrefix(strings.TrimSpace(line), "nameserver ")
		if !ok {
			continue
		}
		ip = strings.TrimSpace(ip)
		if ip == "127.0.0.53" || ip == "127.0.0.54" {
			continue
		}
		if parsed := net.ParseIP(ip); parsed != nil && parsed.IsLoopback() {
			servers = append(servers, ip)
		} else if clean := sanitizeDNSIP(ip); clean != "" {
			servers = append(servers, clean)
		}
	}
	return servers
}

// parseNmcliLines parses the output of `nmcli -g IP4.DNS device show`.
func parseNmcliLines(output string) []string {
	var servers []string
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		// nmcli may separate multiple values with |
		for _, ip := range strings.Split(line, "|") {
			clean := sanitizeDNSIP(ip)
			if clean == "" {
				continue
			}
			if !seen[clean] {
				seen[clean] = true
				servers = append(servers, clean)
			}
		}
	}
	return servers
}

var noteNixOSOwnsResolverOnce sync.Once

// NoteNixOSOwnsResolver prints once per process that NixOS owns the resolver
// and that configuration.nix must route ~test to lerd-dns. Call from interactive
// install and start only — never from ConfigureResolver, which the watcher
// invokes whenever .test fails.
func NoteNixOSOwnsResolver() {
	if !HostOwnsResolver() {
		return
	}
	noteNixOSOwnsResolverOnce.Do(func() {
		feedback.Note("NixOS owns the resolver; lerd is not writing host DNS. configuration.nix must route ~test to 127.0.0.1:5300 (lerd-nixos README / getting-started/nixos block #5).")
	})
}

// ConfigureResolver configures the system DNS resolver to forward .test to the
// lerd-dns dnsmasq container on port 5300. Call this after lerd-dns is running so
// that any immediate resolvectl changes don't break DNS before dnsmasq is up.
func ConfigureResolver() error {
	// Nothing at all when the user opted out. dns:disable flips the TLD to
	// localhost, so carrying on here would prompt for a password and point a
	// ~localhost route at a lerd-dns that is deliberately not running.
	if cfg, err := config.LoadGlobal(); err == nil && cfg != nil && !cfg.DNS.Enabled {
		return nil
	}
	// NixOS routes only ~test to lerd-dns from configuration.nix. The
	// installer, lerd start, and the watcher would otherwise write
	// lerd-fallback.conf (empty FallbackDNS) and lerd0, which on NixOS
	// takes down every name, not just .test.
	if HostOwnsResolver() {
		return nil
	}
	if err := EnsureWSLResolver(); err != nil {
		return fmt.Errorf("WSL resolver: %w", err)
	}
	if isSystemdResolvedActive() {
		if isNetworkManagerActive() {
			return setupNMWithResolved()
		}
		return setupSystemdResolved()
	}
	return setupNetworkManager()
}

// dummyLinkHealthy reports whether lerd0 exists and still carries the .test route.
// resolved keeps per-link config across its own restarts (it stashes it under
// /run/systemd/resolve/netif) but not across a reboot, and nothing stops a user
// deleting the link by hand, so this is checked on every start rather than assumed.
var dummyLinkHealthy = func(tld string) bool {
	present, routed := defaultDummyLinkRouting(tld)
	return present && routed
}

// dummyLinkUnitEnabled reports whether the link unit is wired to start at boot.
// Separate from dummyLinkHealthy: the link being up right now says nothing about
// whether it will come back after a reboot. No sudo needed to ask.
var dummyLinkUnitEnabled = func() bool {
	return exec.Command("systemctl", "is-enabled", "--quiet", lerdLinkUnitName).Run() == nil
}

// dummyLinkGrantsLive reports whether the drop-in grants what setupDummyLink
// needs, passwordless, without prompting for anything.
//
// It runs a granted command rather than asking `sudo -l` whether the user may run
// one. `sudo -n -l <cmd>` answers "may george run this at all", which is yes for
// any user in the sudo/wheel group even with no lerd grants whatsoever, so it can
// never fail on a normal desktop. Running `mkdir -p` on a directory that already
// exists is granted, idempotent, and answers the question that matters: does this
// go through without a password.
var dummyLinkGrantsLive = func() bool {
	return exec.Command("sudo", "-n", "mkdir", "-p", "/etc/systemd/system").Run() == nil
}

// dummyLinkNMRuleNeeded reports whether the NetworkManager unmanaged rule has to
// be written. Without NetworkManager running there is nothing to keep off the
// link, and writing it would create an /etc/NetworkManager tree on a host that
// has no NetworkManager installed.
func dummyLinkNMRuleNeeded(withNM bool) bool {
	return withNM && !isFileContent(lerdNMUnmanaged, []byte(lerdNMUnmanagedContent))
}

// setupDummyLink provisions lerd0: a dummy link carrying the ~test route so
// .test still resolves when every real interface is down. Both resolved paths
// need it: resolved refuses a loopback DNS server once no link is routable
// whether that server is per-link or global, so the NetworkManager-less case
// (Arch without NM, omarchy) fails offline exactly like the NM one.
//
// withNM keeps NetworkManager out of the link's way. It is false when NM isn't
// running, where writing the rule would mean creating an /etc/NetworkManager
// tree on a host that has no NetworkManager at all.
func setupDummyLink(withNM bool, tld string) error {
	if !dummyLinkGrantsLive() {
		// Same reasoning as the ensureDummyLinkRunning failure below: a host that
		// once set lerd0 up still carries the fallback drop-in, and lerd0 down with
		// fallbacks off is the exact state the guard exists to prevent. An upgrade
		// that adds a grant lands here until `lerd install` runs, so hand the
		// fallbacks back rather than leaving offline lookups hanging every run.
		restoreResolvedFallbacks()
		return fmt.Errorf("sudoers drop-in is out of date, run `lerd install` to refresh it")
	}
	// Migrate hosts that got lerd0 as an NM keyfile connection from a pre-release
	// build. Deleting the connection drops the link; the unit below recreates it.
	if _, err := os.Stat(lerdDummyKeyfile); err == nil {
		exec.Command("sudo", "nmcli", "connection", "delete", lerdDummyConn).Run() //nolint:errcheck
		exec.Command("sudo", "rm", "-f", lerdDummyKeyfile).Run()                   //nolint:errcheck
	}

	unitContent := lerdLinkUnitContentFor(tld)
	unitChanged := !isFileContent(lerdLinkUnit, []byte(unitContent))
	nmChanged := dummyLinkNMRuleNeeded(withNM)
	fallbackChanged := !isFileContent(lerdFallbackDropin, []byte(lerdFallbackDropinContent))
	if unitChanged || nmChanged || fallbackChanged {
		feedback.Sudo("Configuring an always-up link so ." + tld + " resolves offline")
	}
	if nmChanged {
		if err := sudoWriteFile(lerdNMUnmanaged, []byte(lerdNMUnmanagedContent), 0644); err != nil {
			return fmt.Errorf("writing NetworkManager unmanaged rule: %w", err)
		}
		exec.Command("sudo", "systemctl", "reload", "NetworkManager").Run() //nolint:errcheck
	}
	if unitChanged {
		if err := sudoWriteFile(lerdLinkUnit, []byte(unitContent), 0644); err != nil {
			return fmt.Errorf("writing lerd-dns-link unit: %w", err)
		}
		exec.Command("sudo", "systemctl", "daemon-reload").Run() //nolint:errcheck
	}

	// Outside the changed-check above: on every start after the first the files are
	// identical, and that is exactly when the link may be missing (fresh boot, or
	// someone removed it). Gating on a config change would leave lerd0 down with no
	// way back short of a reboot.
	if err := ensureDummyLinkRunning(tld); err != nil {
		// A host that had the link and lost it (dummy module gone after a kernel
		// update, unit removed by hand) still carries the drop-in from the run that
		// worked. Fallbacks off with no lerd0 is the state the guard below exists to
		// prevent, so hand them back on the way out rather than only on the first run.
		restoreResolvedFallbacks()
		return err
	}

	// Only now, with lerd0 confirmed carrying the route, turn off resolved's
	// fallbacks. Disabling them is the price of lerd0 (offline it would otherwise
	// chase unreachable public resolvers), so a host that could not build the link
	// must not pay it: leaving FallbackDNS empty with no lerd0 is strictly worse
	// than origin/main, which never touched it.
	if fallbackChanged {
		if err := sudoWriteFile(lerdFallbackDropin, []byte(lerdFallbackDropinContent), 0644); err != nil {
			return fmt.Errorf("writing resolved fallback drop-in: %w", err)
		}
		exec.Command("sudo", "systemctl", "restart", "systemd-resolved").Run() //nolint:errcheck
		// That restart flushed lerd0's per-link route; put it back.
		return ensureDummyLinkRunning(tld)
	}
	return nil
}

// restoreResolvedFallbacks gives the system its fallback DNS servers back. They
// are only ever turned off to pay for lerd0, so whenever the link is gone the
// drop-in has to go with it. Stat-guarded: unguarded it would prompt for a
// password on every host that never had the drop-in written.
func restoreResolvedFallbacks() {
	if _, err := os.Stat(lerdFallbackDropin); err != nil {
		return
	}
	rmCmd := exec.Command("sudo", "rm", "-f", lerdFallbackDropin)
	rmCmd.Stdin = os.Stdin
	rmCmd.Stdout = os.Stdout
	rmCmd.Stderr = os.Stderr
	rmCmd.Run()                                                            //nolint:errcheck
	exec.Command("sudo", "systemctl", "restart", "systemd-resolved").Run() //nolint:errcheck
}

// ensureDummyLinkRunning enables the link unit for the next boot and starts it if
// lerd0 isn't currently carrying the route. It reports whether lerd0 ended up
// actually carrying it: callers rely on the link before removing the older
// hookups it replaces, so a silent failure here would strand a host with neither.
//
// Enablement is checked separately from health rather than folded into one
// `enable --now`: enabled is what brings lerd0 back after a reboot, so a link
// that merely happens to be up right now must not stop us enabling the unit, or
// it survives until the next boot and then silently disappears.
func ensureDummyLinkRunning(tld string) error {
	if !dummyLinkUnitEnabled() {
		exec.Command("sudo", "systemctl", "enable", "--now", lerdLinkUnitName).Run() //nolint:errcheck
	}
	if !dummyLinkHealthy(tld) {
		exec.Command("sudo", "systemctl", "restart", lerdLinkUnitName).Run() //nolint:errcheck
	}
	if !dummyLinkHealthy(tld) {
		return fmt.Errorf("%s is not carrying the ~%s route (check: systemctl status %s)",
			lerdDummyIface, tld, lerdLinkUnitName)
	}
	// Checked, not assumed: a link that is up right now but whose unit never
	// enabled is gone at the next boot, which is the one property this function
	// exists to guarantee and the one a health check cannot see.
	if !dummyLinkUnitEnabled() {
		return fmt.Errorf("%s is not enabled, so %s will not come back after a reboot (check: systemctl status %s)",
			lerdLinkUnitName, lerdDummyIface, lerdLinkUnitName)
	}
	return nil
}

// setupNMWithResolved handles Ubuntu-style: NM manages systemd-resolved via DBUS.
// NM overrides per-interface DNS, so an NM dispatcher script applies the interface
// route via resolvectl on each "up" event and immediately to the current default
// interface. That per-link route dies with the interface, so an always-up unmanaged
// dummy link (lerd0) carries the ~tld route to keep .tld resolving offline.
func setupNMWithResolved() error {
	tld := ConfiguredTLD()
	dispatcherScript := "/etc/NetworkManager/dispatcher.d/99-lerd-dns"

	script := nmDispatcherScriptFor(tld)
	if !isFileContent(dispatcherScript, []byte(script)) {
		feedback.Sudo("Configuring NetworkManager dispatcher for ." + tld + " DNS resolution")

		if err := sudoWriteFile(dispatcherScript, []byte(script), 0755); err != nil {
			return fmt.Errorf("writing NM dispatcher script: %w", err)
		}
	}

	// Remove a stale resolved drop-in from an install that predates the dispatcher.
	// It doesn't work under NM, which overrides global DNS, and leaving it behind
	// makes `lerd dns:diagnose` report the wrong resolver hookup.
	dropin := "/etc/systemd/resolved.conf.d/lerd.conf"
	if _, err := os.Stat(dropin); err == nil {
		rmCmd := exec.Command("sudo", "rm", "-f", dropin)
		rmCmd.Stdin = os.Stdin
		rmCmd.Stdout = os.Stdout
		rmCmd.Stderr = os.Stderr
		rmCmd.Run() //nolint:errcheck
	}

	// Best effort: a host that cannot build the link (no dummy module, as on the
	// stock WSL2 kernel) still needs the per-interface route applied below, which
	// is what makes .tld resolve at all. Losing offline resolution is a
	// degradation; losing .tld entirely would be a regression.
	if err := setupDummyLink(true, tld); err != nil {
		feedback.Line("WARN: offline ." + tld + " resolution unavailable: " + err.Error())
	}

	// Apply immediately to the current default interface. A host-local pin
	// routes the uplink exclusively through lerd-dns while it is running.
	iface := defaultInterface()
	if iface == "" {
		return nil
	}

	// Revert the interface to clear any stale DNS server failure state from boot.
	// At boot, the NM dispatcher sets 127.0.0.1:5300 before lerd-dns starts; resolved
	// marks it failed and promotes the fallback to "current". Calling resolvectl with
	// the same list later does not reset the current server. Reverting first forces a
	// clean slate so our subsequent dns call starts with 127.0.0.1:5300 as current.
	revertCmd := exec.Command("sudo", "resolvectl", "revert", iface)
	revertCmd.Stdin = os.Stdin
	revertCmd.Stdout = os.Stdout
	revertCmd.Stderr = os.Stderr
	revertCmd.Run() //nolint:errcheck

	if err := applyResolvedUplink(iface, tld, nil); err != nil {
		return err
	}

	// Keep dnsmasq config in sync with the upstream DNS servers now active on
	// the interface. resolvectl has just updated systemd-resolved, so
	// readUpstreamDNS() will return the current (post-change) upstreams.
	// Restart lerd-dns only when the config actually changes to avoid
	// unnecessary downtime on normal starts where nothing has changed.
	existing, _ := os.ReadFile(filepath.Join(config.DnsmasqDir(), "lerd.conf"))
	if err := WriteDnsmasqConfig(config.DnsmasqDir()); err == nil {
		updated, _ := os.ReadFile(filepath.Join(config.DnsmasqDir(), "lerd.conf"))
		if string(existing) != string(updated) {
			exec.Command("systemctl", "--user", "restart", "lerd-dns").Run() //nolint:errcheck
		}
	}

	return nil
}

// RefreshUpstreamRouting reapplies the NetworkManager uplink after a dashboard
// change to the host-local upstream policy.
func RefreshUpstreamRouting() error {
	if HostOwnsResolver() || !isSystemdResolvedActive() || !isNetworkManagerActive() {
		return nil
	}
	iface := defaultInterface()
	if iface == "" {
		return nil
	}
	if err := WaitReady(5 * time.Second); err != nil {
		return err
	}
	return applyResolvedUplink(iface, ConfiguredTLD(), []string{"-n"})
}

// RestoreUpstreamRouting returns links exclusively routed through a pinned
// lerd-dns to NetworkManager's current DNS settings before lerd-dns stops.
func RestoreUpstreamRouting() error {
	if HostOwnsResolver() || !isSystemdResolvedActive() || !isNetworkManagerActive() {
		return nil
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return fmt.Errorf("reading DNS policy before stopping lerd-dns: %w", err)
	}
	if cfg == nil || !cfg.DNSManaged() || !HasHostLocalUpstream(cfg.DNS.Upstream) {
		return nil
	}
	out, err := exec.Command("resolvectl", "dns").Output()
	if err != nil {
		return fmt.Errorf("reading active DNS links: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		prefix, servers, ok := strings.Cut(line, "): ")
		if !ok || !strings.HasPrefix(prefix, "Link ") || strings.TrimSpace(servers) != "127.0.0.1:5300" {
			continue
		}
		_, iface, ok := strings.Cut(prefix, " (")
		if !ok || iface == lerdDummyIface {
			continue
		}
		if err := restoreResolvedUplink(iface); err != nil {
			return err
		}
	}
	return nil
}

func restoreResolvedUplink(iface string) error {
	var settings [][]string
	for _, fields := range []string{"IP4.DOMAIN,IP6.DOMAIN", "IP4.DNS,IP6.DNS"} {
		out, err := exec.Command("nmcli", "-e", "no", "-g", fields, "device", "show", iface).Output()
		if err != nil {
			return fmt.Errorf("reading NetworkManager %s on %s: %w", fields, iface, err)
		}
		values := strings.Fields(strings.ReplaceAll(string(out), "|", " "))
		if len(values) == 0 {
			values = []string{""}
		}
		settings = append(settings, values)
	}

	// Remove lerd's routing domains first so a failure leaves the exclusive
	// server visible to the next quit attempt.
	for i, setting := range []string{"domain", "dns"} {
		args := append([]string{"-n", "resolvectl", setting, iface}, settings[i]...)
		if out, err := exec.Command("sudo", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("restoring %s on %s: %w: %s", setting, iface, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func applyResolvedUplink(iface, tld string, sudoArgs []string) error {
	dnsArgs := append(sudoArgs, "resolvectl", "dns", iface, "127.0.0.1:5300")
	if !HasHostLocalUpstream(configuredUpstreamDNS()) {
		dnsArgs = append(dnsArgs, readUpstreamDNS()...)
	}
	if err := exec.Command("sudo", dnsArgs...).Run(); err != nil {
		return fmt.Errorf("applying DNS to %s: %w", iface, err)
	}
	if err := exec.Command("sudo", append(sudoArgs, "resolvectl", "domain", iface, "~"+tld, "~.")...).Run(); err != nil {
		return fmt.Errorf("applying domain routing to %s: %w", iface, err)
	}
	return nil
}

// setupSystemdResolved points .test at lerd-dns when systemd-resolved runs
// without NetworkManager (Arch, omarchy).
//
// lerd0 is the whole mechanism here. lerd used to declare the resolver globally
// instead, in /etc/systemd/resolved.conf.d/lerd.conf, but that drop-in was both
// insufficient and harmful. Insufficient because resolved refuses a global
// loopback server once no link is routable, exactly as it refuses a per-link one,
// so .test died offline anyway. Harmful because a global DNS server is a
// catch-all: every ordinary name went to lerd-dns too, and offline dnsmasq
// forwarded it to an upstream that wasn't there, so each lookup hung ~20s instead
// of failing at once. lerd0 carries the same route scoped to ~test only, which
// fixes both, so the drop-in is removed rather than written.
func setupSystemdResolved() error {
	tld := ConfiguredTLD()
	dropin := "/etc/systemd/resolved.conf.d/lerd.conf"

	linkUp := dummyLinkHealthy(tld)

	// Bring up lerd0 (best effort on both branches): a host that cannot build the
	// link keeps the baseline below and loses only offline resolution. On the
	// steady-state path the files already match, so this writes nothing.
	if !linkUp {
		// Write the baseline first so .tld resolves whenever a link is up, which is
		// what lerd promised before lerd0 existed. A fresh host has nothing else to
		// fall back to, and a host that can never build the link keeps this.
		if err := writeResolvedDropin(dropin, tld); err != nil {
			return err
		}
	}
	if err := setupDummyLink(false, tld); err != nil {
		feedback.Line("WARN: offline ." + tld + " resolution unavailable: " + err.Error())
		// The link is the only thing that could not be set up; the baseline (or a
		// pre-existing healthy link) still resolves .tld while a link is up.
		return nil
	}

	// lerd0 carries the route, which makes the global drop-in not merely redundant
	// but harmful: resolved will still send ordinary names to it, so offline every
	// non-.tld lookup goes to lerd-dns and out to an upstream that is not there,
	// hanging ~20s. Remove it whenever it is present, not only on the transition, so
	// a removal that failed once on an earlier run is retried rather than stranded.
	return removeSupersededResolvedDropin(dropin, tld)
}

// writeResolvedDropin writes the baseline global drop-in and restarts resolved,
// only when the on-disk content differs.
func writeResolvedDropin(dropin, tld string) error {
	want := resolvedDropinFor(tld)
	if isFileContent(dropin, []byte(want)) {
		// Content matches; repair drifted perms (resolved skips a non-0644 drop-in)
		// then done, matching origin/main which healed perms on a content match.
		if info, err := os.Stat(dropin); err == nil && info.Mode().Perm() == 0644 {
			return nil
		}
	}
	feedback.Sudo("Configuring systemd-resolved for ." + tld + " DNS resolution")
	if err := sudoWriteFile(dropin, []byte(want), 0644); err != nil {
		return fmt.Errorf("writing resolved drop-in: %w", err)
	}
	if err := exec.Command("sudo", "systemctl", "restart", "systemd-resolved").Run(); err != nil {
		return fmt.Errorf("restarting systemd-resolved: %w", err)
	}
	return nil
}

// removeSupersededResolvedDropin removes the global drop-in once lerd0 carries the
// route, then puts the route back (the resolved restart flushes per-link config).
// A no-op when the drop-in is already gone, so it is safe to call on every start.
// If the reapply fails it restores the baseline rather than leaving the host with
// no hookup at all, so a plain `lerd start` with no watcher is never left bare.
func removeSupersededResolvedDropin(dropin, tld string) error {
	if _, err := os.Stat(dropin); err != nil {
		return nil
	}
	feedback.Sudo("Removing the superseded systemd-resolved drop-in")
	if err := exec.Command("sudo", "rm", "-f", dropin).Run(); err != nil {
		return fmt.Errorf("removing superseded resolved drop-in: %w", err)
	}
	if err := exec.Command("sudo", "systemctl", "restart", "systemd-resolved").Run(); err != nil {
		return fmt.Errorf("restarting systemd-resolved after removing the drop-in: %w", err)
	}
	if err := ensureDummyLinkRunning(tld); err != nil {
		if rerr := writeResolvedDropin(dropin, tld); rerr != nil {
			return fmt.Errorf("reapplying .%s route failed (%v) and restoring the drop-in failed: %w", tld, err, rerr)
		}
		return fmt.Errorf("reapplying the .%s route after restarting resolved (baseline restored): %w", tld, err)
	}
	return nil
}

// setupNetworkManager configures NetworkManager's embedded dnsmasq.
func setupNetworkManager() error {
	nmConfFile := "/etc/NetworkManager/conf.d/lerd.conf"
	nmDnsmasqFile := "/etc/NetworkManager/dnsmasq.d/lerd.conf"

	// dns=dnsmasq only picks the plugin; it doesn't install it. Without the
	// binary NetworkManager would restart into a config it can't actually run.
	if !dnsmasqBinaryPresent() {
		return fmt.Errorf("dnsmasq binary not found on PATH (install: %s), then rerun `lerd dns:repair`", dnsmasqInstallHint())
	}

	dnsmasqConf := nmDnsmasqConfFor(ConfiguredTLD())
	if isFileContent(nmConfFile, []byte(nmDnsConf)) && isFileContent(nmDnsmasqFile, []byte(dnsmasqConf)) {
		return nil
	}

	feedback.Sudo("Configuring NetworkManager for .test DNS resolution")

	if err := sudoWriteFile(nmConfFile, []byte(nmDnsConf), 0644); err != nil {
		return fmt.Errorf("writing NetworkManager conf: %w", err)
	}

	if err := sudoWriteFile(nmDnsmasqFile, []byte(dnsmasqConf), 0644); err != nil {
		return fmt.Errorf("writing NetworkManager dnsmasq conf: %w", err)
	}

	cmd := exec.Command("sudo", "systemctl", "restart", "NetworkManager")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("restarting NetworkManager: %w", err)
	}
	return nil
}

// TeardownNeedsRoot is always true on Linux, where Teardown reloads systemd.
func TeardownNeedsRoot() bool { return true }

// Teardown removes all lerd DNS configuration from the system and restores normal resolution.
func Teardown() error {
	// NM dispatcher script
	dispatcherScript := "/etc/NetworkManager/dispatcher.d/99-lerd-dns"
	if _, err := os.Stat(dispatcherScript); err == nil {
		rmCmd := exec.Command("sudo", "rm", "-f", dispatcherScript)
		rmCmd.Stdin = os.Stdin
		rmCmd.Stdout = os.Stdout
		rmCmd.Stderr = os.Stderr
		rmCmd.Run() //nolint:errcheck
	}

	// The global resolved drop-in. lerd stopped writing it once lerd0 took over the
	// .test route, so this only finds it on installs that predate the link.
	dropin := "/etc/systemd/resolved.conf.d/lerd.conf"
	if _, err := os.Stat(dropin); err == nil {
		rmCmd := exec.Command("sudo", "rm", "-f", dropin)
		rmCmd.Stdin = os.Stdin
		rmCmd.Stdout = os.Stdout
		rmCmd.Stderr = os.Stderr
		rmCmd.Run() //nolint:errcheck
	}

	// The always-up dummy link. Disabling the unit runs its ExecStop, which deletes
	// lerd0; the explicit link delete covers a host where the unit file is already
	// gone but the link is still up.
	if _, err := os.Stat(lerdLinkUnit); err == nil {
		disableCmd := exec.Command("sudo", "systemctl", "disable", "--now", lerdLinkUnitName)
		disableCmd.Stdin = os.Stdin
		disableCmd.Stdout = os.Stdout
		disableCmd.Stderr = os.Stderr
		disableCmd.Run() //nolint:errcheck
	}
	// Guarded: unguarded this prompts for a password to delete an interface that
	// was never there, on every host that used a different resolver path.
	if exec.Command("ip", "link", "show", lerdDummyIface).Run() == nil {
		exec.Command("sudo", "ip", "link", "del", lerdDummyIface).Run() //nolint:errcheck
	}

	// The NM keyfile connection from a pre-release build, if this host ever ran one.
	if _, err := os.Stat(lerdDummyKeyfile); err == nil {
		delCmd := exec.Command("sudo", "nmcli", "connection", "delete", lerdDummyConn)
		delCmd.Stdin = os.Stdin
		delCmd.Stdout = os.Stdout
		delCmd.Stderr = os.Stderr
		delCmd.Run() //nolint:errcheck
		rmCmd := exec.Command("sudo", "rm", "-f", lerdDummyKeyfile)
		rmCmd.Stdin = os.Stdin
		rmCmd.Stdout = os.Stdout
		rmCmd.Stderr = os.Stderr
		rmCmd.Run() //nolint:errcheck
	}

	// Give the system its fallback DNS servers back: they were only turned off to
	// stop lerd0 making offline lookups hang, and with lerd0 gone that reason goes
	// with it.
	restoreResolvedFallbacks()

	// NetworkManager conf and dnsmasq conf
	for _, f := range []string{
		"/etc/NetworkManager/conf.d/lerd.conf",
		"/etc/NetworkManager/dnsmasq.d/lerd.conf",
		lerdNMUnmanaged,
		lerdLinkUnit,
	} {
		if _, err := os.Stat(f); err == nil {
			rmCmd := exec.Command("sudo", "rm", "-f", f)
			rmCmd.Stdin = os.Stdin
			rmCmd.Stdout = os.Stdout
			rmCmd.Stderr = os.Stderr
			rmCmd.Run() //nolint:errcheck
		}
	}
	exec.Command("sudo", "systemctl", "daemon-reload").Run() //nolint:errcheck

	// Revert ALL interfaces that have lerd DNS (127.0.0.1:5300) configured.
	// The dispatcher script applies DNS to every interface on "up", not just
	// the default one, so reverting only the default leaves virtual bridges
	// (virbr0, vnet*) pointing at the dead dnsmasq port.
	//
	// Only where resolved is the resolver. resolvectl ships with systemd
	// whether or not resolved runs, so on a NetworkManager plus dnsmasq host
	// these calls reach for a service that is not there and fail with "Could
	// not activate remote peer org.freedesktop.resolve1", which reads as a
	// broken uninstall while nothing is actually wrong: NetworkManager owns
	// resolv.conf there and the restart below is what restores DNS.
	for _, iface := range resolvedInterfacesToRevert() {
		revertCmd := exec.Command("sudo", "resolvectl", "revert", iface)
		revertCmd.Stdin = os.Stdin
		revertCmd.Stdout = os.Stdout
		revertCmd.Stderr = os.Stderr
		revertCmd.Run() //nolint:errcheck
	}

	// Restart the resolver to apply the removal and re-establish upstream DNS.
	if isNetworkManagerActive() {
		feedback.Line("Restarting NetworkManager (may take a moment)…")
		cmd := exec.Command("sudo", "systemctl", "restart", "NetworkManager")
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Run() //nolint:errcheck

		// NM restart doesn't always re-push DHCP DNS to resolved after a
		// resolvectl revert. Explicitly apply the DHCP-assigned servers so
		// internet DNS works immediately after uninstall. Nothing to push
		// where resolved is not the resolver: NM has already written
		// resolv.conf itself by the time the restart returns.
		if iface := defaultInterface(); iface != "" && isSystemdResolvedActive() {
			upstreams := nmcliDNSFunc()
			if len(upstreams) > 0 {
				args := append([]string{"sudo", "resolvectl", "dns", iface}, upstreams...)
				pushCmd := exec.Command(args[0], args[1:]...)
				pushCmd.Stdin = os.Stdin
				pushCmd.Stdout = os.Stdout
				pushCmd.Stderr = os.Stderr
				pushCmd.Run() //nolint:errcheck
			}
		}
	} else if isSystemdResolvedActive() {
		exec.Command("sudo", "systemctl", "restart", "systemd-resolved").Run() //nolint:errcheck
	}

	// The passwordless grant goes last, once nothing above still depends on it.
	// Left behind, it is a standing NOPASSWD root grant (a root-run dispatcher
	// script, resolvectl, NetworkManager restart) for a tool that is being
	// removed, which is exactly what the teardown exists to undo.
	removeSudoersGrant()
	return nil
}

// runSudoersRemoval is the seam tests override.
var runSudoersRemoval = defaultRunSudoersRemoval

// tryPasswordlessSudoersRemoval removes path only if sudo allows it without a
// password, which the drop-in's own rule does; with no drop-in it fails quietly.
var tryPasswordlessSudoersRemoval = func(path string) bool {
	return exec.Command("sudo", "-n", "/usr/bin/rm", "-f", path).Run() == nil
}

func defaultRunSudoersRemoval(path string) {
	rmCmd := exec.Command("sudo", "rm", "-f", path)
	rmCmd.Stdin = os.Stdin
	rmCmd.Stdout = os.Stdout
	rmCmd.Stderr = os.Stderr
	rmCmd.Run() //nolint:errcheck
}

// removeSudoersGrant deletes the passwordless drop-in, reporting whether it
// tried. It keys on the user-owned marker rather than stat'ing the drop-in:
// /etc/sudoers.d is 0750 root-only on Fedora and Arch, so the stat fails with
// EACCES there and the removal never ran. The marker is the same record
// InstallSudoers already keeps for exactly this reason, and its absence means
// lerd never installed a drop-in, so there is nothing to remove and no grant
// that would make the sudo passwordless. The exception is a drop-in written by
// `lerd bootstrap --system`, which runs as root and leaves no marker; it grants
// its own removal, so a non-interactive sudo takes it without ever prompting.
func removeSudoersGrant() bool {
	if _, err := os.Stat(sudoersMarkerPath()); err != nil {
		return tryPasswordlessSudoersRemoval(lerdSudoersPath)
	}
	runSudoersRemoval(lerdSudoersPath)
	ForgetSudoersMarker()
	return true
}

// InstallSudoers writes a sudoers drop-in granting the current user passwordless
// access to resolvectl commands. This is required for the autostart service which
// runs non-interactively and cannot prompt for a sudo password.
// WriteSudoersForUser writes the DNS sudoers drop-in directly, without the
// interactive `sudo tee` that InstallSudoers uses. The caller must already be
// root. `lerd bootstrap --system` calls this so a package maintainer script can
// grant the passwordless DNS rules up front, letting a later unattended install
// configure the resolver without a prompt. Idempotent.
func WriteSudoersForUser(user string) error {
	if HostOwnsResolver() {
		return nil
	}
	if err := validSudoersUser(user); err != nil {
		return err
	}
	content := renderLinuxSudoers(user)
	if err := checkSudoersSyntax(content); err != nil {
		return err
	}
	// Compare against the real file, not the user-owned marker: this runs as
	// root, where the marker resolves to root's HOME and says nothing about the
	// target user. A stale one there claimed the grant was in place and skipped
	// the write, leaving an install with no drop-in at all. Root can read
	// /etc/sudoers.d, so the file itself is the authority here.
	if existing, err := os.ReadFile(lerdSudoersPath); err == nil && string(existing) == content {
		return nil
	}
	if err := os.WriteFile(lerdSudoersPath, []byte(content), 0440); err != nil {
		return fmt.Errorf("writing sudoers drop-in: %w", err)
	}
	return nil
}

// sudoersUserPattern is the shape a name must have to be spliced into a
// sudoers rule. Deliberately tighter than what useradd will accept: this string
// becomes the first field of every line in a file sudo parses, and a space in
// it is enough to make the whole drop-in invalid.
var sudoersUserPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,31}\$?$`)

func validSudoersUser(user string) error {
	switch {
	case user == "":
		return fmt.Errorf("cannot determine target user")
	case !sudoersUserPattern.MatchString(user):
		return fmt.Errorf("refusing to write a sudoers rule for %q: not a valid user name", user)
	}
	return nil
}

// visudoCheck runs the syntax check; a var so tests can drive both answers on a
// host that may not ship visudo.
var visudoCheck = func(path string) ([]byte, error) {
	return exec.Command("visudo", "-c", "-f", path).CombinedOutput()
}

// checkSudoersSyntax refuses to install a drop-in sudo cannot parse. A drop-in
// that fails to parse is not a grant that merely does not work: depending on
// the sudo build it can take the rest of the configuration down with it, so it
// is checked before it lands rather than after. A host with no visudo is not a
// reason to skip the write; the rule shape is already constrained above.
func checkSudoersSyntax(content string) error {
	f, err := os.CreateTemp("", "lerd-sudoers-*")
	if err != nil {
		return nil
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return nil
	}
	f.Close()
	if err := os.Chmod(f.Name(), 0440); err != nil {
		return nil
	}
	out, err := visudoCheck(f.Name())
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	return fmt.Errorf("refusing to install an invalid sudoers drop-in: %s", strings.TrimSpace(string(out)))
}

// RecordSudoersForUser stores the user-owned marker for a drop-in that a root
// pass has just written. The root process cannot leave it: sudo hands it root's
// own HOME, so the marker would land there and the user's side would keep
// re-running the grant on every install.
func RecordSudoersForUser(user string) {
	if user == "" {
		return
	}
	recordSudoersInstalled([]byte(renderLinuxSudoers(user)))
}

// SudoersCurrent reports whether the drop-in lerd would write for this user is
// already recorded as installed, so an install can skip the root pass entirely
// when there is nothing left for it to do.
func SudoersCurrent() bool {
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	if user == "" {
		return false
	}
	return sudoersInstalled([]byte(renderLinuxSudoers(user)))
}

func InstallSudoers() error {
	if HostOwnsResolver() {
		return nil
	}
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	if user == "" {
		return fmt.Errorf("cannot determine current user")
	}

	content := renderLinuxSudoers(user)

	if sudoersInstalled([]byte(content)) {
		return nil
	}

	feedback.Sudo("Installing DNS sudoers rule")
	if err := sudoWriteFile(lerdSudoersPath, []byte(content), 0440); err != nil {
		return fmt.Errorf("writing sudoers drop-in: %w", err)
	}
	recordSudoersInstalled([]byte(content))
	return nil
}

// sudoersProbeCommand / sudoProbeArgs are the passwordless-liveness probe on
// Linux: resolvectl is granted by renderLinuxSudoers and `--version` touches
// nothing.
var (
	sudoersProbeCommand = "/usr/bin/resolvectl"
	sudoProbeArgs       = []string{"--version"}
)

// renderLinuxSudoers returns the sudoers drop-in content for the given user.
// Every rule uses a fully qualified command argument so modern strict
// parsers (sudo-rs on Ubuntu 26.04+, C sudo >= 1.9.16 on Fedora 41+ /
// Arch / CachyOS / openSUSE Tumbleweed / NixOS unstable) accept the file.
// The resolvectl line drops the per-verb "*" suffixes that older lerd
// builds shipped — sudoers cannot match a verb plus open-ended args
// without a wildcard, and "any resolvectl invocation" is the same
// effective grant since the watcher already calls every verb.
func renderLinuxSudoers(user string) string {
	return fmt.Sprintf(
		"# Lerd: passwordless DNS resolver / NM dispatcher operations.\n"+
			"# Rules are fully qualified with no wildcards in command\n"+
			"# arguments so they pass strict sudo parsers (sudo-rs on Ubuntu\n"+
			"# 26.04+; C sudo >= 1.9.16 on Fedora 41+, Arch, openSUSE\n"+
			"# Tumbleweed, NixOS unstable). The matching code path pipes\n"+
			"# content through `sudo tee <dest>` instead of\n"+
			"# `sudo cp /tmp/lerd-sudo-* <dest>` for the same reason.\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/resolvectl\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/mkdir -p /etc/NetworkManager/dispatcher.d\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/NetworkManager/dispatcher.d/99-lerd-dns\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 755 /etc/NetworkManager/dispatcher.d/99-lerd-dns\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/NetworkManager/conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/NetworkManager/conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/mkdir -p /etc/NetworkManager/dnsmasq.d\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/NetworkManager/dnsmasq.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/NetworkManager/dnsmasq.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl restart NetworkManager\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/mkdir -p /etc/systemd/resolved.conf.d\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/systemd/resolved.conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/systemd/resolved.conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/systemd/resolved.conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl restart systemd-resolved\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/systemd/resolved.conf.d/lerd-fallback.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/systemd/resolved.conf.d/lerd-fallback.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/mkdir -p /etc/systemd/system\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/systemd/system/lerd-dns-link.service\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/systemd/system/lerd-dns-link.service\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/mkdir -p /etc/NetworkManager/conf.d\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee /etc/NetworkManager/conf.d/lerd-dns-link.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/chmod 644 /etc/NetworkManager/conf.d/lerd-dns-link.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl daemon-reload\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl enable --now lerd-dns-link.service\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl restart lerd-dns-link.service\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl reload NetworkManager\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/nmcli connection delete lerd-dns\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/NetworkManager/system-connections/lerd-dns.nmconnection\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/systemctl disable --now lerd-dns-link.service\n"+
			// Every location ip ships in. sudo compares the literal resolved path and
			// does not follow symlinks, so on Ubuntu, where it resolves /usr/sbin/ip,
			// the /usr/bin rule never matched and the delete prompted for a password.
			"%s ALL=(root) NOPASSWD: /usr/bin/ip link del lerd0\n"+
			"%s ALL=(root) NOPASSWD: /usr/sbin/ip link del lerd0\n"+
			"%s ALL=(root) NOPASSWD: /sbin/ip link del lerd0\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/systemd/resolved.conf.d/lerd-fallback.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/systemd/system/lerd-dns-link.service\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/NetworkManager/conf.d/lerd-dns-link.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/NetworkManager/conf.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/NetworkManager/dnsmasq.d/lerd.conf\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f /etc/NetworkManager/dispatcher.d/99-lerd-dns\n"+
			// The drop-in permits its own removal, so teardown can revoke the
			// grant without a password prompt an unattended uninstall cannot answer.
			"%s ALL=(root) NOPASSWD: /usr/bin/rm -f "+lerdSudoersPath+"\n",
		user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user, user,
	)
}
