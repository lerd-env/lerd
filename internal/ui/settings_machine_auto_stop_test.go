package ui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// withMachineAutoStopSeam stands in for the setter, which may stop the VM.
func withMachineAutoStopSeam(t *testing.T, set func(bool) error) {
	t.Helper()
	prev := setMachineAutoStopFn
	setMachineAutoStopFn = set
	t.Cleanup(func() { setMachineAutoStopFn = prev })
}

func postMachineAutoStop(enabled bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]bool{"enabled": enabled})
	req := httptest.NewRequest(http.MethodPost, "/api/settings/machine-auto-stop", strings.NewReader(string(body)))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSettingsMachineAutoStop(rec, req)
	return rec
}

func TestMachineAutoStopPassesTheChoiceOn(t *testing.T) {
	var got []bool
	withMachineAutoStopSeam(t, func(on bool) error { got = append(got, on); return nil })

	rec := postMachineAutoStop(true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("POST returned %d: %s", rec.Code, rec.Body.String())
	}
	if len(got) != 1 || !got[0] {
		t.Errorf("setter got %v, want [true]", got)
	}
}

// The refusal names why, so the dashboard can say it rather than a bare failure.
func TestMachineAutoStopReportsTheRefusal(t *testing.T) {
	withMachineAutoStopSeam(t, func(bool) error { return errors.New("only macOS runs a VM") })

	rec := postMachineAutoStop(true)
	if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "only macOS") {
		t.Errorf("body = %s, want ok false with the reason", rec.Body.String())
	}
}

// Turning it on can stop the VM, so a remote session without full access may
// not flip it.
func TestMachineAutoStopRefusesRemoteWithoutFullAccess(t *testing.T) {
	setupConfigDirFullAccess(t, "alice", "s3cret", false)
	called := false
	withMachineAutoStopSeam(t, func(bool) error { called = true; return nil })

	req := remoteRequest(http.MethodPost, "/api/settings/machine-auto-stop")
	req.Body = io.NopCloser(strings.NewReader(`{"enabled":true}`))
	rec := httptest.NewRecorder()
	withRemoteControlGate(http.HandlerFunc(handleSettingsMachineAutoStop)).ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden || called {
		t.Errorf("status = %d, called = %v, want 403 and no change", rec.Code, called)
	}
}

func TestSettingsReportsMachineAutoStop(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	isolateLaunchAgents(t)

	rec := httptest.NewRecorder()
	handleSettings(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"machine_auto_stop", "machine_auto_stop_applies"} {
		if _, ok := resp[key]; !ok {
			t.Errorf("%s missing from GET /api/settings", key)
		}
	}
	// A fresh config is the container runtime, where the toggle never shows.
	if resp["machine_auto_stop_applies"] != false {
		t.Errorf("machine_auto_stop_applies = %v, want false off native", resp["machine_auto_stop_applies"])
	}
}

// The dashboard closes the container service store and the switch to container
// PHP on this flag, carried by the status it already follows.
func TestStatusReportsAMachineStoppedByChoice(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubPodmanOnPath(t)
	prev := machineStoppedByChoiceFn
	t.Cleanup(func() { machineStoppedByChoiceFn = prev })

	machineStoppedByChoiceFn = func() bool { return false }
	if buildStatus().MachineStoppedByChoice {
		t.Fatal("reported stopped by choice while the VM is needed")
	}
	machineStoppedByChoiceFn = func() bool { return true }
	if !buildStatus().MachineStoppedByChoice {
		t.Error("status does not report the VM stopped by choice")
	}
}
