package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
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

func TestRuntimeRemove_refusesARemoteCaller(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/remove?name=go", nil)
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	handleRuntimeRemove(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a LAN caller removed a runtime: %d", rec.Code)
	}
}

func TestRuntimeRemove_refusesARuntimeNoDefinitionDeclares(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/remove?name=go", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	handleRuntimeRemove(rec, req)
	if !strings.Contains(rec.Body.String(), "no framework") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestRuntimeDefault_refusesARemoteCaller(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/default?name=go&version=1.22.0", nil)
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	handleRuntimeDefault(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a LAN caller changed a runtime default: %d", rec.Code)
	}
}

func TestRuntimeDefault_answersARefusalWithItsReason(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/default?name=go&version=1.22.0", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	handleRuntimeDefault(rec, req)
	if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "no framework") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestSiteRuntimeVersion_refusesARemoteCaller(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/runtimes/site-version?name=go&domain=a.test&version=1.22.0", nil)
	req.RemoteAddr = "192.168.1.20:5000"
	rec := httptest.NewRecorder()
	handleSiteRuntimeVersion(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a LAN caller pinned a site's runtime: %d", rec.Code)
	}
}

func TestRuntimesList_listsTheDeclaredRuntimes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := os.MkdirAll(config.StoreFrameworksDir(), 0755); err != nil {
		t.Fatal(err)
	}
	def := "name: rusty\nversion: \"1\"\nlabel: Rusty\ndev_server:\n  command: lerdtest-cargo run\n  runtime: {name: lerdtest-rust, label: LerdRust, binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty@1.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handleRuntimes(rec, httptest.NewRequest(http.MethodGet, "/api/runtimes", nil))
	var got []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body = %q: %v", rec.Body.String(), err)
	}
	if len(got) != 1 || got[0]["name"] != "lerdtest-rust" || got[0]["label"] != "LerdRust" || got[0]["installed"] != false {
		t.Fatalf("runtimes = %v", got)
	}
}

func TestRuntimesCheck_onlyAnswersAPost(t *testing.T) {
	rec := httptest.NewRecorder()
	handleRuntimesCheck(rec, httptest.NewRequest(http.MethodGet, "/api/runtimes/check", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestRuntimesCheck_answersWithTheRuntimes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	rec := httptest.NewRecorder()
	handleRuntimesCheck(rec, httptest.NewRequest(http.MethodPost, "/api/runtimes/check", nil))
	var got struct {
		OK       bool             `json:"ok"`
		Runtimes []map[string]any `json:"runtimes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.OK || got.Runtimes == nil {
		t.Fatalf("body = %q", rec.Body.String())
	}
}
