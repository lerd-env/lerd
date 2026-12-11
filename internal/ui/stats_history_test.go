package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/stats"
	"github.com/geodro/lerd/internal/statshistory"
)

func withStatsHistory(t *testing.T) *statshistory.Store {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	st, err := statshistory.Open(filepath.Join(t.TempDir(), "stats-history.db"))
	if err != nil {
		t.Fatal(err)
	}
	prev := statsHistory.Swap(st)
	t.Cleanup(func() { statsHistory.Store(prev); st.Close() })
	return st
}

func getStatsHistory(t *testing.T, query string) statsHistoryResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	handleStatsHistory(rec, httptest.NewRequest(http.MethodGet, "/api/stats/history"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got statsHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, rec.Body)
	}
	return got
}

func TestStatsHistory_ServesTheRecordedRange(t *testing.T) {
	st := withStatsHistory(t)
	now := time.Now()
	for _, ago := range []time.Duration{3 * time.Hour, 30 * time.Minute} {
		if err := st.Add(stats.Snapshot{Available: true, UpdatedAt: now.Add(-ago), Containers: []stats.ContainerStat{
			{Name: "lerd-redis", Kind: stats.KindService, MemBytes: 64 << 20, CPUPercent: 1},
		}}); err != nil {
			t.Fatal(err)
		}
	}

	got := getStatsHistory(t, "?range=24h")
	if got.Range != "24h" || len(got.Points) != 2 || len(got.Series) != 1 || got.Series[0].Name != "lerd-redis" {
		t.Errorf("24h = %+v", got)
	}
	// The client ends its window at the server's time, which the points are on.
	if now := time.Now().UnixMilli(); got.Now < now-5_000 || got.Now > now {
		t.Errorf("now = %d, want the server's time, about %d", got.Now, now)
	}
	if got := getStatsHistory(t, ""); got.Range != "1h" || len(got.Points) != 1 {
		t.Errorf("the default range should be the last hour, got %+v", got)
	}
}

// Before lerd-ui has opened the store a caller still gets a well-formed answer
// to read as empty.
func TestStatsHistory_AnswersEmptyWithoutAStore(t *testing.T) {
	prev := statsHistory.Swap(nil)
	t.Cleanup(func() { statsHistory.Store(prev) })

	got := getStatsHistory(t, "?range=7d")
	if got.Points == nil || got.Series == nil || got.StepMillis != statshistory.Step(7*24*time.Hour).Milliseconds() {
		t.Errorf("empty history = %+v", got)
	}
}

// A read that found nothing to measure says nothing about what was running, and
// recording it would chart a drop to zero that never happened.
func TestSampleStatsHistory_SkipsAnUnavailableRead(t *testing.T) {
	st := withStatsHistory(t)
	prev := statsHistorySnapshot
	t.Cleanup(func() { statsHistorySnapshot = prev })
	statsHistorySnapshot = func() stats.Snapshot { return stats.Snapshot{UpdatedAt: time.Now()} }

	sampleStatsHistory(st)
	if got := getStatsHistory(t, ""); len(got.Points) != 0 {
		t.Errorf("an unavailable read was recorded: %+v", got.Points)
	}
}
