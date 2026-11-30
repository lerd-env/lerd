package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/plugins"
)

func TestHandleShareTools_savesAPluginToolsOptions(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(plugins.Dir(), "relay")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: relay\nshare_tools:\n  - name: tunnel\n    label: Relay\n    run: bin/share\n    options:\n      - {key: token, label: Token, type: secret}\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "share"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	post := func(body string) SiteActionResponse {
		w := httptest.NewRecorder()
		handleShareTools(w, httptest.NewRequest(http.MethodPost, "/api/share-tools", strings.NewReader(body)))
		var res SiteActionResponse
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		return res
	}
	if res := post(`{"tool":"relay:tunnel","options":{"token":"s3cret"}}`); !res.OK {
		t.Fatalf("save: %+v", res)
	}
	if res := post(`{"tool":"relay:tunnel","options":{"colour":"red"}}`); res.OK || !strings.Contains(res.Error, "colour") {
		t.Fatalf("unknown option: %+v", res)
	}

	w := httptest.NewRecorder()
	handleShareTools(w, httptest.NewRequest(http.MethodGet, "/api/share-tools", nil))
	if strings.Contains(w.Body.String(), "s3cret") || !strings.Contains(w.Body.String(), `"key":"token","label":"Token","type":"secret","set":true`) {
		t.Fatalf("GET = %s, want the token marked set and never sent", w.Body.String())
	}
}
