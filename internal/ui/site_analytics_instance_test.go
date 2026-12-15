package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/reqstats"
)

// Each instance's timing is its own: the main reads its key alone, the picked
// instance reads its, and an instance the site lacks is refused.
func TestAnalytics_splitsByInstance(t *testing.T) {
	path := registerSite(t, "acme", "acme.test")
	writeProjectYAML(t, path, "instances:\n  eu:\n")
	now := time.Now()
	seedAnalytics(t, []reqstats.Record{
		analyticsRecord("acme", "GET /main", "/main", now.Add(-time.Second)),
		analyticsRecord(reqstats.InstanceKey("acme", "", "eu"), "GET /eu", "/eu", now.Add(-time.Second)),
	})
	read := func(qs string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/sites/acme.test/analytics?range=24h"+qs, nil)
		rec := httptest.NewRecorder()
		analyticsRoute(rec, req, "acme.test", []string{"analytics"})
		return rec.Body.String()
	}
	routes := func(body string) []string {
		var got analyticsResponse
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("decode %q: %v", body, err)
		}
		var out []string
		for _, r := range got.Recent {
			out = append(out, r.URI)
		}
		return out
	}
	if got := routes(read("")); len(got) != 1 || got[0] != "/main" {
		t.Errorf("main = %v, want only /main", got)
	}
	if got := routes(read("&instance=eu")); len(got) != 1 || got[0] != "/eu" {
		t.Errorf("eu = %v, want only /eu", got)
	}
	if body := read("&instance=zz"); !strings.Contains(body, `"error"`) {
		t.Errorf("zz = %q, want a refusal", body)
	}
}
