package ui

import (
	"net/http"
	"sort"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dbview"
	"github.com/geodro/lerd/internal/serviceops"
)

// handleSnapshots lists every database snapshot across every installed engine
// for the Settings > Snapshots page. It reads them off disk rather than through
// each engine, so a stopped or sleeping engine's snapshots are listed too.
func handleSnapshots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	snaps := listAllSnapshots(installedDBEngines())
	hidden, domains := streamingHiddenNow()
	writeJSON(w, hideStreamingSnapshots(snaps, databaseSiteIndexes(), hidden, domains))
}

// listAllSnapshots reads the per-database snapshots of the given engines, with
// their retention, newest first across all of them.
func listAllSnapshots(services []string) []snapshotResponse {
	out := []snapshotResponse{}
	for _, service := range services {
		snaps, err := serviceops.ListSnapshots(service, "", false)
		if err != nil || len(snaps) == 0 {
			continue
		}
		out = append(out, withRetention(snaps)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// hideStreamingSnapshots drops the snapshots of databases a hidden site owns,
// and those that recorded a hidden site when they were taken.
func hideStreamingSnapshots(snaps []snapshotResponse, index map[string]map[string]dbview.Owner, hidden, domains map[string]bool) []snapshotResponse {
	if len(hidden) == 0 {
		return snaps
	}
	kept := []snapshotResponse{}
	for _, s := range snaps {
		owner := index[s.Service][s.Database].Domain
		if hidden[s.Site] || config.EntityHidden(s.Database, owner, hidden, domains) {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}
