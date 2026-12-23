package ui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postContainerRuntime(body string) string {
	req := httptest.NewRequest(http.MethodPost, "/api/settings/container-runtime", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5555"
	rec := httptest.NewRecorder()
	handleSettingsContainerRuntime(rec, req)
	return rec.Body.String()
}

func TestSettingsContainerRuntimeAppliesTheMode(t *testing.T) {
	prev := applyContainerRuntimeFn
	t.Cleanup(func() { applyContainerRuntimeFn = prev })
	var got string
	applyContainerRuntimeFn = func(mode string) error { got = mode; return nil }
	if out := postContainerRuntime(`{"mode":"apple"}`); !strings.Contains(out, `"ok":true`) || got != "apple" {
		t.Errorf("applied %q, response %s", got, out)
	}
	applyContainerRuntimeFn = func(string) error { return errors.New("run `brew install container`") }
	if out := postContainerRuntime(`{"mode":"apple"}`); !strings.Contains(out, "brew install container") {
		t.Errorf("the refusal must reach the dashboard, got %s", out)
	}
}

func TestSettingsContainerRuntimeRefusesAnUnknownMode(t *testing.T) {
	prev := applyContainerRuntimeFn
	t.Cleanup(func() { applyContainerRuntimeFn = prev })
	applyContainerRuntimeFn = func(string) error { t.Fatal("an unknown mode must not be applied"); return nil }
	if out := postContainerRuntime(`{"mode":"docker"}`); !strings.Contains(out, "unknown container runtime") {
		t.Errorf("response %s", out)
	}
}

func TestContainerRuntimeAppliesOnAppleSiliconOnly(t *testing.T) {
	if !containerRuntimeApplies("darwin", "arm64") || containerRuntimeApplies("darwin", "amd64") || containerRuntimeApplies("linux", "arm64") {
		t.Error("Apple's runtime applies on Apple silicon macOS only")
	}
}

// Switching installs software and stops every service, so a remote user without
// full host control is refused before anything runs.
func TestSettingsContainerRuntimeRefusesRemoteUsers(t *testing.T) {
	prev := applyContainerRuntimeFn
	t.Cleanup(func() { applyContainerRuntimeFn = prev })
	applyContainerRuntimeFn = func(string) error { t.Fatal("a remote request must not switch"); return nil }
	req := httptest.NewRequest(http.MethodPost, "/api/settings/container-runtime", strings.NewReader(`{"mode":"apple"}`))
	req.RemoteAddr = "192.168.1.50:5555"
	rec := httptest.NewRecorder()
	handleSettingsContainerRuntime(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}
