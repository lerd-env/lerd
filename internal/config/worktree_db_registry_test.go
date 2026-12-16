package config

import (
	"reflect"
	"strings"
	"testing"
)

// A copy made while 64 characters still passed keeps its recorded name; a new
// one of the same length is cut so PostgreSQL does not cut it differently.
func TestWorktreeDBEntry_InstanceCopy(t *testing.T) {
	branch := strings.Repeat("x", 64-len("acme_eu_"))
	old := "acme_eu_" + branch
	kept := WorktreeDBEntry{Branch: branch, InstanceDBs: []string{old}}
	if got := kept.InstanceCopy("acme_eu"); got != old {
		t.Errorf("recorded copy = %q, want %q", got, old)
	}
	if got := (WorktreeDBEntry{Branch: branch}).InstanceCopy("acme_eu"); len(got) > 63 {
		t.Errorf("new copy %q is %d characters, want at most 63", got, len(got))
	}
}

func TestWorktreeDBRegistry_emptyByDefault(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	entries, err := LoadWorktreeDBRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("expected empty registry, got %d entries", len(entries))
	}
}

func TestWorktreeDBRegistry_addAndFind(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	e := WorktreeDBEntry{Site: "acme", Branch: "feat-a", Service: "mysql", DBName: "acme_feat_a"}
	if err := AddWorktreeDB(e); err != nil {
		t.Fatal(err)
	}
	got, found, err := FindWorktreeDB("acme", "feat-a")
	if err != nil || !found {
		t.Fatalf("FindWorktreeDB found=%v err=%v", found, err)
	}
	if !reflect.DeepEqual(got, e) {
		t.Errorf("FindWorktreeDB = %+v, want %+v", got, e)
	}
}

func TestWorktreeDBRegistry_addUpdatesExistingEntry(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	if err := AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: "feat-a", Service: "mysql", DBName: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: "feat-a", Service: "mysql", DBName: "new"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := LoadWorktreeDBRegistry()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry after update, got %d", len(entries))
	}
	if entries[0].DBName != "new" {
		t.Errorf("DBName = %q, want \"new\"", entries[0].DBName)
	}
}

func TestWorktreeDBRegistry_removeReturnsEntry(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	e := WorktreeDBEntry{Site: "acme", Branch: "feat-a", Service: "mysql", DBName: "acme_feat_a"}
	if err := AddWorktreeDB(e); err != nil {
		t.Fatal(err)
	}
	got, found, err := RemoveWorktreeDB("acme", "feat-a")
	if err != nil || !found {
		t.Fatalf("RemoveWorktreeDB found=%v err=%v", found, err)
	}
	if !reflect.DeepEqual(got, e) {
		t.Errorf("RemoveWorktreeDB returned %+v, want %+v", got, e)
	}
	_, stillFound, _ := FindWorktreeDB("acme", "feat-a")
	if stillFound {
		t.Errorf("entry still in registry after Remove")
	}
}

func TestWorktreeDBsForSite(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	_ = AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: "feat-a", DBName: "acme_a"})
	_ = AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: "feat-b", DBName: "acme_b"})
	_ = AddWorktreeDB(WorktreeDBEntry{Site: "other", Branch: "feat-a", DBName: "other_a"})

	got, err := WorktreeDBsForSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 entries for acme, got %d", len(got))
	}
}

// Instance eu-x's copy on feat and instance eu's copy on x-feat share one name,
// so forgetting the copy on one branch must leave the other branch's record.
func TestForgetWorktreeInstanceDB_onlyTheBranchsEntry(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, b := range []string{"feat", "x-feat"} {
		if err := AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: b, Service: "mysql", DBName: "acme_" + b, InstanceDBs: []string{"acme_eu_x_feat"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ForgetWorktreeInstanceDB("acme", "feat", "acme_eu_x_feat"); err != nil {
		t.Fatal(err)
	}
	for b, want := range map[string][]string{"feat": nil, "x-feat": {"acme_eu_x_feat"}} {
		e, _, _ := FindWorktreeDB("acme", b)
		if !reflect.DeepEqual(e.InstanceDBs, want) {
			t.Errorf("%s copies = %v, want %v", b, e.InstanceDBs, want)
		}
	}
}
