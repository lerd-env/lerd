package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func postIdleSuspend(t *testing.T, body string) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	handleSettingsIdleSuspend(rec, httptest.NewRequest(http.MethodPost, "/api/settings/idle-suspend", strings.NewReader(body)))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (%d %s)", err, rec.Code, rec.Body.String())
	}
	return out
}

func stubReloadFPMPools(t *testing.T) *int {
	t.Helper()
	calls := 0
	old := reloadFPMPools
	reloadFPMPools = func() error { calls++; return nil }
	t.Cleanup(func() { reloadFPMPools = old })
	return &calls
}

// Ondemand PHP-FPM children follow the idle timeout, so the dashboard's
// timeout field reloads the pools as `lerd idle timeout` does.
func TestIdleTimeoutFromTheDashboardReloadsThePHPFPMPools(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	calls := stubReloadFPMPools(t)

	if out := postIdleSuspend(t, `{"timeout_minutes":10}`); out["ok"] != true {
		t.Fatalf("POST refused: %v", out)
	}
	if *calls != 1 {
		t.Errorf("reloadFPMPools called %d times, want 1", *calls)
	}
}

func TestIdleToggleAloneLeavesThePHPFPMPoolsAlone(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	calls := stubReloadFPMPools(t)

	postIdleSuspend(t, `{"services":true}`)
	if *calls != 0 {
		t.Errorf("reloadFPMPools called %d times for a change that is not the timeout", *calls)
	}
}

func TestPHPOnDemandIsReportedBySettings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	rec := httptest.NewRecorder()
	handleSettings(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if !strings.Contains(rec.Body.String(), `"php_fpm_ondemand":false`) {
		t.Errorf("php_fpm_ondemand missing from GET /api/settings: %s", rec.Body.String())
	}
}

// Switching restarts every PHP-FPM container and its workers, so a remote
// session without full access is refused, as the page's local-control gate is.
func TestPHPOnDemandRefusesARemoteSessionWithoutHostAuthority(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	req := httptest.NewRequest(http.MethodPost, "/api/settings/php-ondemand", strings.NewReader(`{"enabled":true}`))
	req.RemoteAddr = "192.168.1.50:51000"
	rec := httptest.NewRecorder()
	handleSettingsPHPOnDemand(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if cfg, _ := config.LoadGlobal(); cfg.PHP.FPMOnDemand {
		t.Error("setting saved for a remote session without host authority")
	}
}
