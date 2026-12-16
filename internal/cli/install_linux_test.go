//go:build linux

package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// stubSystemSetup drives the three preflight conditions and captures both the
// sudo re-exec and the fallback, so the root pass can be exercised without a
// real kernel, login manager, or sudo.
func stubSystemSetup(t *testing.T, portsNeeded, lingerOff, sudoersReady bool) (*[][]string, *[]bool) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	origPorts, origLinger, origSudoers := unprivPortsNeeded, lingerNeeded, dnsSudoersReady
	origRunner, origLegacy, origRecord := sudoSelfRunner, legacySystemSetup, recordDNSSudoers
	t.Cleanup(func() {
		unprivPortsNeeded, lingerNeeded, dnsSudoersReady = origPorts, origLinger, origSudoers
		sudoSelfRunner, legacySystemSetup, recordDNSSudoers = origRunner, origLegacy, origRecord
	})
	unprivPortsNeeded = func() bool { return portsNeeded }
	lingerNeeded = func() bool { return lingerOff }
	dnsSudoersReady = func() bool { return sudoersReady }
	recordDNSSudoers = func(string) {}

	var runs [][]string
	sudoSelfRunner = func(args ...string) error {
		runs = append(runs, args)
		return nil
	}
	var legacy []bool
	legacySystemSetup = func(wantDNS bool) error {
		legacy = append(legacy, wantDNS)
		return nil
	}
	return &runs, &legacy
}

// The common case is a reinstall where every root step already applies. It must
// stay completely silent rather than asking for a password to do nothing.
func TestRunSystemSetupSkipsWhenAlreadyApplied(t *testing.T) {
	runs, legacy := stubSystemSetup(t, false, false, true)

	if err := runSystemSetup(true); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*runs) != 0 || len(*legacy) != 0 {
		t.Errorf("escalated with nothing to do: sudo %v, fallback %v", *runs, *legacy)
	}
}

// A localhost-mode install never configures a resolver, so a missing DNS grant
// is not a reason to ask for root.
func TestRunSystemSetupIgnoresSudoersWhenDNSUnmanaged(t *testing.T) {
	runs, _ := stubSystemSetup(t, false, false, false)

	if err := runSystemSetup(false); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*runs) != 0 {
		t.Errorf("escalated for a DNS grant a localhost install never uses: %v", *runs)
	}
}

func TestRunSystemSetupOneSudoCall(t *testing.T) {
	runs, legacy := stubSystemSetup(t, true, true, false)

	if err := runSystemSetup(true); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*runs) != 1 {
		t.Fatalf("sudo calls = %d, want exactly 1 (%v)", len(*runs), *runs)
	}
	got := strings.Join((*runs)[0], " ")
	if got != "bootstrap --system" {
		t.Errorf("sudo args = %q, want %q", got, "bootstrap --system")
	}
	if len(*legacy) != 0 {
		t.Errorf("fallback ran despite a successful sudo pass: %v", *legacy)
	}
}

func TestRunSystemSetupSkipsSudoersForLocalhostMode(t *testing.T) {
	runs, _ := stubSystemSetup(t, true, false, false)

	if err := runSystemSetup(false); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*runs) != 1 {
		t.Fatalf("sudo calls = %d, want 1 (%v)", len(*runs), *runs)
	}
	got := strings.Join((*runs)[0], " ")
	if got != "bootstrap --system --skip-sudoers" {
		t.Errorf("sudo args = %q, want the sudoers grant left out", got)
	}
}

// sudo hands the root pass its own HOME, so the marker it writes is invisible to
// the user. Without recording it on this side, every later install would decide
// the grant is missing and escalate again.
func TestRunSystemSetupRecordsSudoersMarker(t *testing.T) {
	stubSystemSetup(t, true, false, false)
	var recorded []string
	recordDNSSudoers = func(user string) { recorded = append(recorded, user) }

	if err := runSystemSetup(true); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(recorded) != 1 || recorded[0] != currentUserName() {
		t.Errorf("marker recorded for %v, want [%s]", recorded, currentUserName())
	}

	// A localhost-mode install writes no grant, so there is nothing to record.
	recorded = nil
	if err := runSystemSetup(false); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(recorded) != 0 {
		t.Errorf("marker recorded with no grant written: %v", recorded)
	}
}

// No sudo, or a user who cannot use it, must land on the old per-step path
// rather than failing the install outright.
func TestRunSystemSetupFallsBackWhenSudoFails(t *testing.T) {
	_, legacy := stubSystemSetup(t, true, false, false)
	sudoSelfRunner = func(...string) error { return errors.New("sudo: command not found") }

	if err := runSystemSetup(true); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*legacy) != 1 || !(*legacy)[0] {
		t.Errorf("fallback runs = %v, want one call with DNS managed", *legacy)
	}
}

func setNginxPorts(t *testing.T, http, https int) {
	t.Helper()
	cfg := &config.GlobalConfig{}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = http, https
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

// Podman publishes a port at 1024 or above without root, so only a lower one
// is a reason to lower the kernel's limit.
func TestUnprivPortsNeeded_followsNginxPorts(t *testing.T) {
	cases := []struct {
		name               string
		http, https, start int
		readable, want     bool
	}{
		{"default ports", 0, 0, 1024, true, true},
		{"both high", 18080, 18443, 1024, true, false},
		{"first unprivileged port", 1024, 1025, 1024, true, false},
		{"http privileged", 80, 18443, 1024, true, true},
		{"https privileged", 18080, 443, 1024, true, true},
		{"limit already lowered", 80, 443, 80, true, false},
		{"kernel without the limit", 80, 443, 0, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			setNginxPorts(t, c.http, c.https)
			prev := unprivilegedPortStart
			t.Cleanup(func() { unprivilegedPortStart = prev })
			unprivilegedPortStart = func() (int, bool) { return c.start, c.readable }
			if got := defaultUnprivPortsNeeded(); got != c.want {
				t.Errorf("defaultUnprivPortsNeeded() = %v, want %v", got, c.want)
			}
		})
	}
}

// The root pass runs under root's own HOME and cannot read the user's ports, so
// one needed for linger alone has to be told to leave the limit as it is.
func TestRunSystemSetupSkipsPortsWhenNginxUsesHighOnes(t *testing.T) {
	runs, _ := stubSystemSetup(t, false, true, true)
	setNginxPorts(t, 18080, 18443)

	if err := runSystemSetup(true); err != nil {
		t.Fatalf("runSystemSetup: %v", err)
	}
	if len(*runs) != 1 {
		t.Fatalf("sudo calls = %d, want 1 (%v)", len(*runs), *runs)
	}
	if got := strings.Join((*runs)[0], " "); got != "bootstrap --system --skip-ports" {
		t.Errorf("sudo args = %q, want the port limit left out", got)
	}
}
