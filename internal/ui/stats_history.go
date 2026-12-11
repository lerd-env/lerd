package ui

import (
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/stats"
	"github.com/geodro/lerd/internal/statshistory"
)

// statsHistory is lerd's resource record over time, nil until runStatsHistory
// opens it, which leaves the endpoint answering empty.
var statsHistory atomic.Pointer[statshistory.Store]

// Samples come from the cheap host read, never the podman stats stream, so lerd
// idles as lightly as it did before. A var so tests need no host to read.
var statsHistorySnapshot = stats.ReadHost

// runStatsHistory records a sample every statshistory.Interval, whether or not a
// dashboard is open, for as long as lerd-ui runs.
func runStatsHistory() {
	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		fmt.Printf("[WARN] stats history: %v\n", err)
		return
	}
	st, err := statshistory.Open(config.StatsHistoryDB())
	if err != nil {
		fmt.Printf("[WARN] stats history: %v\n", err)
		return
	}
	statsHistory.Store(st)
	for range time.Tick(statshistory.Interval) {
		sampleStatsHistory(st)
	}
}

func sampleStatsHistory(st *statshistory.Store) {
	snap := statsHistorySnapshot()
	if !snap.Available {
		return
	}
	if err := st.Add(snap); err != nil {
		fmt.Printf("[WARN] stats history: %v\n", err)
	}
}

type statsHistoryResponse struct {
	Range string `json:"range"`
	// Now is the server's time, which the points are on, for the client to end its window at.
	Now int64 `json:"now"`
	statshistory.History
}

// handleStatsHistory serves GET /api/stats/history[?range=15m|1h|24h|7d], averaged
// into at most statshistory.MaxPoints buckets, without the sites streaming mode hides.
func handleStatsHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	window, label := analyticsRange(r.URL.Query().Get("range"))
	now := time.Now()
	resp := statsHistoryResponse{Range: label, Now: now.UnixMilli(), History: statshistory.History{
		StepMillis: statshistory.Step(window).Milliseconds(),
		Series:     []statshistory.Series{},
		Points:     []statshistory.Point{},
	}}
	if st := statsHistory.Load(); st != nil {
		hidden, _ := streamingHiddenNow()
		h, err := st.Range(now.Add(-window), now, hidden)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		resp.History = h
	}
	writeJSON(w, resp)
}
