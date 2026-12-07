package cli

import "testing"

// The bug this check exists for: nginx stopped, no container, every site
// answering nothing, and the doctor reporting "All critical checks passed"
// because it only ever asked whether the unit was installed.
func TestNginxServiceFinding_installedButStoppedIsAFailure(t *testing.T) {
	detail, hint, healthy := nginxServiceFinding(true, false)
	if healthy {
		t.Fatal("a stopped nginx reported healthy")
	}
	if detail == "" || hint != "run: lerd start" {
		t.Errorf("detail = %q, hint = %q, want the stopped case to point at lerd start", detail, hint)
	}
}

func TestNginxServiceFinding_notInstalledPointsAtInstall(t *testing.T) {
	_, hint, healthy := nginxServiceFinding(false, false)
	if healthy {
		t.Fatal("a missing nginx unit reported healthy")
	}
	if hint != "run: lerd install" {
		t.Errorf("hint = %q, want it to point at lerd install", hint)
	}
}

func TestNginxServiceFinding_runningIsHealthy(t *testing.T) {
	if _, _, healthy := nginxServiceFinding(true, true); !healthy {
		t.Error("a running nginx reported unhealthy")
	}
}

// The probe dials out of the lerd-nginx container, which does not exist once
// nginx runs on the host, so running it there always reported a failure.
func TestHostProbeSkipReason_nginxOnHostSkipsTheProbe(t *testing.T) {
	reason, warning := hostProbeSkipReason(true, true, true)
	if reason == "" {
		t.Error("the probe ran with nginx on the host, where it has no container to dial from")
	}
	if warning {
		t.Error("nginx on the host is a normal setup, not a warning")
	}
}

func TestHostProbeSkipReason_containerNginxRunsTheProbe(t *testing.T) {
	if reason, _ := hostProbeSkipReason(true, false, true); reason != "" {
		t.Errorf("reason = %q, want the probe to run from the nginx container", reason)
	}
}

func TestHostProbeSkipReason_stoppedNginxOrUISkips(t *testing.T) {
	if reason, warning := hostProbeSkipReason(false, false, true); reason == "" || !warning {
		t.Error("the probe ran with nginx stopped")
	}
	if reason, warning := hostProbeSkipReason(true, false, false); reason == "" || !warning {
		t.Error("the probe ran with lerd-ui stopped")
	}
}
