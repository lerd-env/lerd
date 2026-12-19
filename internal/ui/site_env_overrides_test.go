package ui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The Env tab's overrides modal reads and replaces the env_overrides of the
// site's own .lerd.yaml, then runs lerd env in the site to write them.
func TestSiteEnvOverrides(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".lerd.yaml")
	if err := os.WriteFile(file, []byte("php_version: \"8.4\"\nenv_overrides:\n  MAIL_FROM: dev@{{domain}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "blog", Path: dir, Domains: []string{"blog.test"}}); err != nil {
		t.Fatal(err)
	}
	var ranIn []string
	prev := applySiteEnvFn
	applySiteEnvFn = func(d string, out io.Writer) error {
		io.WriteString(out, "Env written\n") //nolint:errcheck
		ranIn = append(ranIn, d)
		return nil
	}
	t.Cleanup(func() { applySiteEnvFn = prev })

	req := httptest.NewRequest(http.MethodGet, "/api/sites/blog.test/env-overrides", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var got struct {
		Values map[string]string `json:"values"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Values["MAIL_FROM"] != "dev@{{domain}}" {
		t.Fatalf("GET = %s (%v), want the site's env_overrides", rec.Body.String(), err)
	}

	body := postJSON(t, "/api/sites/blog.test/env-overrides", `{"values":{"API_URL":"https://api.test"}}`)
	if !strings.Contains(body, "Env written") || !strings.Contains(body, `"ok":true`) {
		t.Errorf("save streamed %q, want lerd env's output and done", body)
	}
	data, _ := os.ReadFile(file)
	if !strings.Contains(string(data), "API_URL: https://api.test") || strings.Contains(string(data), "MAIL_FROM") || !strings.Contains(string(data), "php_version") {
		t.Errorf(".lerd.yaml = %s, want the overrides replaced whole and the other keys kept", data)
	}
	if len(ranIn) != 1 || ranIn[0] != dir {
		t.Errorf("lerd env ran in %v, want the site's folder once", ranIn)
	}

	before, _ := os.ReadFile(file)
	remote := httptest.NewRequest(http.MethodPost, "/api/sites/blog.test/env-overrides", strings.NewReader(`{"values":{"X":"y"}}`))
	remote.RemoteAddr = "203.0.113.9:54321"
	rec = httptest.NewRecorder()
	handleSiteAction(rec, remote)
	if after, _ := os.ReadFile(file); !strings.Contains(rec.Body.String(), "full access") || string(after) != string(before) || len(ranIn) != 1 {
		t.Errorf("a remote save answered %q, want it refused with nothing written", rec.Body.String())
	}
	if body := postJSON(t, "/api/sites/blog.test/env-overrides", `{"values":{"BAD KEY":"x"}}`); !strings.Contains(body, "BAD KEY") {
		t.Errorf("a bad key answered %q, want it named", body)
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) || len(ranIn) != 1 {
		t.Errorf("a refused save changed the file or ran lerd env")
	}
}

func postJSON(t *testing.T, url, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	return rec.Body.String()
}
