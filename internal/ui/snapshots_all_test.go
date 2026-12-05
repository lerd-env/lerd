package ui

import (
	"testing"
	"time"

	"github.com/geodro/lerd/internal/dbview"
	"github.com/geodro/lerd/internal/serviceops"
)

// The settings list reads snapshots off disk, so an engine that is stopped or
// asleep still shows what it holds, newest first across every engine.
func TestListAllSnapshotsSpansEnginesNewestFirst(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	now := time.Now().UTC()
	seedUISnapshot(t, serviceops.Snapshot{Name: "old", Created: now.Add(-2 * time.Hour), Service: "mysql", Family: "mysql", Database: "shop"})
	seedUISnapshot(t, serviceops.Snapshot{Name: "new", Created: now, Service: "postgres", Family: "postgres", Database: "blog"})
	seedUISnapshot(t, serviceops.Snapshot{Name: "mid", Created: now.Add(-time.Hour), Service: "mysql", Family: "mysql", Database: "crm"})

	out := listAllSnapshots([]string{"mysql", "postgres"})
	var got []string
	for _, s := range out {
		got = append(got, s.Service+"/"+s.Database+"/"+s.Name)
	}
	want := []string{"postgres/blog/new", "mysql/crm/mid", "mysql/shop/old"}
	if len(got) != len(want) {
		t.Fatalf("snapshots = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("snapshots = %v, want %v", got, want)
		}
	}
}

func TestListAllSnapshotsIsAnEmptyListWhenThereAreNone(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	out := listAllSnapshots([]string{"mysql"})
	if out == nil || len(out) != 0 {
		t.Fatalf("want an empty, non-nil list, got %#v", out)
	}
}

func TestHideStreamingSnapshotsDropsAHiddenSitesSnapshots(t *testing.T) {
	snap := func(service, db, site string) snapshotResponse {
		return snapshotResponse{Snapshot: serviceops.Snapshot{Service: service, Database: db, Site: site}}
	}
	in := []snapshotResponse{
		snap("mysql", "secret", ""),        // owned by the hidden site through the index
		snap("mysql", "renamed", "secret"), // recorded the hidden site itself
		snap("mysql", "secret_testing", ""),
		snap("mysql", "open", ""),
		snap("postgres", "secret", ""), // same name, another engine, owned by an open site
	}
	index := map[string]map[string]dbview.Owner{
		"mysql":    {"secret": {Domain: "secret.test"}, "open": {Domain: "open.test"}},
		"postgres": {"secret": {Domain: "open.test"}},
	}
	out := hideStreamingSnapshots(in, index, map[string]bool{"secret": true}, map[string]bool{"secret.test": true})
	var got []string
	for _, s := range out {
		got = append(got, s.Service+"/"+s.Database)
	}
	if len(got) != 2 || got[0] != "mysql/open" || got[1] != "postgres/secret" {
		t.Fatalf("snapshots = %v, want mysql/open and postgres/secret", got)
	}
}
