package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeInstall_refusesARemoteCaller(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/install?name=go", nil)
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	handleRuntimeInstall(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a LAN caller installed a runtime: %d", rec.Code)
	}
}

func TestRuntimeInstall_refusesARuntimeNoDefinitionDeclares(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/install?name=go", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	handleRuntimeInstall(rec, req)
	if !strings.Contains(rec.Body.String(), "no framework") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}
