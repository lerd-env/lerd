package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/plugins"
)

// echoData writes files into the echo plugin's own data directory.
func echoData(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := plugins.DataDirFor("echo")
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPluginFile_DownloadsFromItsOwnDataDir(t *testing.T) {
	installAPIPlugin(t)
	echoData(t, map[string]string{"archives/site.tar.zst": "archive"})

	rec := httptest.NewRecorder()
	handlePluginFile(rec, localRequest(http.MethodGet, "/api/plugin-files/echo?path=archives/site.tar.zst", ""))

	if rec.Code != http.StatusOK || rec.Body.String() != "archive" {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename=site.tar.zst` {
		t.Errorf("Content-Disposition = %q", got)
	}
	// A page the plugin wrote must never render on the dashboard's origin.
	if rec.Header().Get("Content-Type") != "application/octet-stream" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", rec.Header())
	}
}

func TestPluginFile_HeadAnswersWithoutTheBody(t *testing.T) {
	installAPIPlugin(t)
	echoData(t, map[string]string{"a.bin": "12345"})

	rec := httptest.NewRecorder()
	handlePluginFile(rec, localRequest(http.MethodHead, "/api/plugin-files/echo?path=a.bin", ""))

	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") != "5" {
		t.Fatalf("status = %d, body = %q, headers = %v", rec.Code, rec.Body, rec.Header())
	}
}

func TestPluginFile_RefusesWhatIsNotAFileOfItsOwn(t *testing.T) {
	installAPIPlugin(t)
	dir := echoData(t, map[string]string{"archives/keep.txt": "x"})
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugins.Dir(), "echo", "plugin.key"), []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, url string
		want      int
	}{
		{"traversal", "/api/plugin-files/echo?path=../../plugins/echo/plugin.key", http.StatusBadRequest},
		{"absolute", "/api/plugin-files/echo?path=" + outside, http.StatusBadRequest},
		{"empty", "/api/plugin-files/echo?path=", http.StatusBadRequest},
		{"symlink out", "/api/plugin-files/echo?path=link", http.StatusNotFound},
		{"directory", "/api/plugin-files/echo?path=archives", http.StatusBadRequest},
		{"missing", "/api/plugin-files/echo?path=gone.bin", http.StatusNotFound},
		{"unknown plugin", "/api/plugin-files/ghost?path=archives/keep.txt", http.StatusNotFound},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		handlePluginFile(rec, localRequest(http.MethodGet, c.url, ""))
		if rec.Code != c.want {
			t.Errorf("%s: status = %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body)
		}
	}

	rec := httptest.NewRecorder()
	handlePluginFile(rec, localRequest(http.MethodPost, "/api/plugin-files/echo?path=archives/keep.txt", ""))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status = %d", rec.Code)
	}
}

// A named pipe with no writer used to block the open, so the request never
// answered and the page waited on it for good.
func TestPluginFile_RefusesANamedPipeWithoutHanging(t *testing.T) {
	installAPIPlugin(t)
	dir := echoData(t, map[string]string{"keep.txt": "x"})
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		handlePluginFile(rec, localRequest(http.MethodHead, "/api/plugin-files/echo?path=pipe", ""))
		done <- rec.Code
	}()
	select {
	case code := <-done:
		if code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a named pipe blocked the request")
	}
}
