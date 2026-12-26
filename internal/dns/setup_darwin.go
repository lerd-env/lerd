//go:build darwin

package dns

import (
	"bytes"
	"fmt"
	"github.com/geodro/lerd/internal/config"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/geodro/lerd/internal/feedback"
)

// resolverDir is the macOS per-TLD resolver directory. A var so tests can point
// the stale-file scan at a fixture.
var resolverDir = "/etc/resolver"

// resolverContent is what ConfigureResolver writes into /etc/resolver/<tld>: it
// routes .<tld> queries at the lerd-dns dnsmasq container. Teardown matches on it
// so it removes exactly the resolver files lerd created.
var resolverContent = []byte("nameserver 127.0.0.1\nport 5300\n")

// detectHostUpstreamDNS reads the nameservers macOS keeps updated from DHCP.
func detectHostUpstreamDNS() []string { return parseNameservers("/etc/resolv.conf") }

func readUpstreamDNS() []string {
	if servers := configuredUpstreamDNS(); len(servers) > 0 {
		return servers
	}
	return detectHostUpstreamDNS()
}

// macOS configures only the local TLD in /etc/resolver.
func RefreshUpstreamRouting() error { return nil }

func RestoreUpstreamRouting() error { return nil }

// defaultUpstreamFallback returns nil on macOS: pasta's 169.254.1.1 isn't
// routable from inside Podman Machine. With no fallback dnsmasq omits
// no-resolv and uses the container's /etc/resolv.conf, which podman seeds
// from the host.
func defaultUpstreamFallback() []string { return nil }

// ConfigureResolver writes /etc/resolver/<tld> so macOS routes .<tld> queries to
// the lerd-dns dnsmasq container on port 5300. macOS checks /etc/resolver/<tld>
// automatically for per-TLD DNS overrides — no daemon restart required.
func ConfigureResolver() error {
	// Nothing when the user opted out, mirroring the Linux guard: disable flips the
	// TLD to localhost and stops lerd-dns, so writing /etc/resolver here would point
	// *.localhost at a resolver that is deliberately not running. A config that fails
	// to load is surfaced, not defaulted: silently falling through to the "test"
	// default would write /etc/resolver/test and report success on a broken config.
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if cfg != nil && !cfg.DNS.Enabled {
		return nil
	}

	// ConfiguredTLD rejects anything that is not a DNS label. The TLD lands in
	// /etc/resolver/<tld> and, via the sudoers grant below, in a NOPASSWD tee
	// target, so a raw value could traverse out of /etc/resolver or inject a
	// sudoers line: it must be validated before either.
	tld := ConfiguredTLD()

	resolverFile := filepath.Join(resolverDir, tld)
	content := resolverContent

	if isFileContent(resolverFile, content) {
		return nil
	}

	saved, err := backupForeignResolver(resolverFile, filepath.Join(resolverBackupDir(), tld), content)
	if err != nil {
		return fmt.Errorf("saving the existing %s: %w", resolverFile, err)
	}
	if saved {
		feedback.Warn("%s belongs to another tool such as Laravel Herd; its .%s sites stop resolving until lerd uninstall or lerd dns:disable puts it back", resolverFile, tld)
	}

	feedback.Sudo("Configuring /etc/resolver for ." + tld + " DNS resolution")
	return sudoWriteFile(resolverFile, content, 0644)
}

// resolverBackupDir holds what other tools had in /etc/resolver. It cannot sit
// there: macOS reads every file in that directory as a domain.
func resolverBackupDir() string { return filepath.Join(config.DataDir(), "resolver-backup") }

// TeardownNeedsRoot reports whether there is a resolver file for Teardown to undo.
func TeardownNeedsRoot() bool { return len(staleResolverFiles(resolverDir)) > 0 }

// Teardown puts back the resolver files lerd replaced and removes the rest it
// wrote. Matched by content, as disable has already flipped cfg.DNS.TLD and a
// custom TLD leaves its own file.
func Teardown() error {
	stale := staleResolverFiles(resolverDir)
	unsaved, err := restoreResolvers(stale, resolverBackupDir(), func(path string, body []byte) error {
		return sudoWriteFile(path, body, 0644)
	})
	if len(unsaved) == 0 {
		return err
	}
	rmCmd := exec.Command("sudo", append([]string{"rm", "-f"}, unsaved...)...)
	rmCmd.Stdin = os.Stdin
	rmCmd.Stdout = os.Stdout
	rmCmd.Stderr = os.Stderr
	rmCmd.Run() //nolint:errcheck
	return err
}

// staleResolverFiles returns the resolver files under dir whose content matches
// what ConfigureResolver writes, so Teardown removes exactly those and leaves a
// user's or another tool's resolver files untouched.
func staleResolverFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	want := bytes.TrimSpace(resolverContent)
	var stale []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if body, rerr := os.ReadFile(path); rerr == nil && bytes.Equal(bytes.TrimSpace(body), want) {
			stale = append(stale, path)
		}
	}
	return stale
}

// InstallSudoers writes a sudoers drop-in granting the current user passwordless
// access to write /etc/resolver/<tld>. This is required so the DNS watcher can
// automatically repair the resolver config after sleep/wake without prompting.
func InstallSudoers() error {
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	if user == "" {
		return fmt.Errorf("cannot determine current user")
	}

	content := renderDarwinSudoers(user, ConfiguredTLD())

	const sudoersPath = "/etc/sudoers.d/lerd"
	if sudoersInstalled([]byte(content)) {
		return nil
	}

	feedback.Sudo("Installing DNS sudoers rule")
	if err := sudoWriteFile(sudoersPath, []byte(content), 0440); err != nil {
		return fmt.Errorf("writing sudoers drop-in: %w", err)
	}
	recordSudoersInstalled([]byte(content))
	return nil
}

// sudoersProbeCommand / sudoProbeArgs are the passwordless-liveness probe on
// macOS. It must exercise a command renderDarwinSudoers actually grants, or the
// probe can never succeed: `mkdir -p /etc/resolver` matches the granted rule
// verbatim and is idempotent (a no-op once the directory exists). resolvectl,
// the Linux probe, is never granted here, which forced a sudoers rewrite on
// every run (issue #1101).
var (
	sudoersProbeCommand = "/bin/mkdir"
	sudoProbeArgs       = []string{"-p", "/etc/resolver"}
)

// renderDarwinSudoers returns the macOS sudoers content for user + the
// configured TLD. Every command argument is fully qualified — no
// wildcards — so the rules pass modern strict sudo parsers (sudo-rs on
// Ubuntu 26.04+, C sudo >= 1.9.16 on Fedora 41+ / Arch / openSUSE
// Tumbleweed / NixOS unstable). macOS bundled sudo is still permissive
// today but Apple is following upstream; writing the rules with no
// wildcards now avoids surprise breakage on a future Tahoe / Sequoia
// point update.
func renderDarwinSudoers(user, tld string) string {
	resolverPath := "/etc/resolver/" + tld
	return fmt.Sprintf(
		"# Lerd: passwordless DNS resolver writes for /etc/resolver/%s.\n"+
			"# Rules are fully qualified with no wildcards in command\n"+
			"# arguments so they pass strict sudo parsers (sudo-rs, C\n"+
			"# sudo >= 1.9.16). The matching code path pipes content\n"+
			"# through `sudo tee <dest>` instead of\n"+
			"# `sudo cp /var/folders/.../lerd-sudo-* <dest>` for the same reason.\n"+
			"%s ALL=(root) NOPASSWD: /bin/mkdir -p /etc/resolver\n"+
			"%s ALL=(root) NOPASSWD: /usr/bin/tee %s\n"+
			"%s ALL=(root) NOPASSWD: /bin/chmod 644 %s\n",
		tld, user, user, resolverPath, user, resolverPath,
	)
}

// ReadContainerDNS returns nil on macOS — the Podman network does not need
// container-side DNS servers because dnsmasq runs natively, not in a container.
func ReadContainerDNS() []string { return nil }

// ReadUpstreamDNS returns upstream DNS server IPs from /etc/resolv.conf.
func ReadUpstreamDNS() []string {
	return readUpstreamDNS()
}

// ResolverHint returns a user-facing hint for restarting DNS on macOS.
func ResolverHint() string {
	return "run 'lerd install' to reconfigure DNS"
}

// NoteNixOSOwnsResolver is a no-op on macOS: NixOS host-resolver ownership is
// Linux-only. The shared install and start paths call this around ConfigureResolver.
func NoteNixOSOwnsResolver() {}
