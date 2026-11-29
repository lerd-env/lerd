package notifyhistory

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func add(t *testing.T, s *Store, kind, tag, url string, at time.Time) Entry {
	t.Helper()
	e, ok, err := s.Add(kind, tag, url, []byte(`{"kind":"`+kind+`"}`), at)
	if err != nil || !ok {
		t.Fatalf("add %s: ok=%v err=%v", kind, ok, err)
	}
	return e
}

func list(t *testing.T, s *Store) []Entry {
	t.Helper()
	got, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestListIsNewestFirstAndSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notifications.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add(t, s, "mail", "", "", now)
	add(t, s, "op_done", "", "#services", now.Add(time.Second))
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := list(t, s)
	if len(got) != 2 || got[0].URL != "#services" || got[1].URL != "" {
		t.Fatalf("got %+v, want op_done then mail", got)
	}
	var n struct{ Kind string }
	if err := json.Unmarshal(got[1].Notification, &n); err != nil || n.Kind != "mail" {
		t.Errorf("payload not kept verbatim: %s", got[1].Notification)
	}
	if got[0].Read || got[1].Read {
		t.Error("new entries must start unread")
	}
}

func TestAddKeepsOnlyTheNewestLimit(t *testing.T) {
	s := open(t)
	now := time.Now()
	var last Entry
	for i := 0; i < Limit+5; i++ {
		last = add(t, s, "mail", "", "", now.Add(time.Duration(i)*time.Second))
	}
	got := list(t, s)
	if len(got) != Limit || got[0].ID != last.ID {
		t.Fatalf("kept %d, newest %d; want %d ending at %d", len(got), got[0].ID, Limit, last.ID)
	}
}

func TestAddDropsTheSameTagWithinTheDedupeWindow(t *testing.T) {
	s := open(t)
	now := time.Now()
	add(t, s, "mail", "m1", "", now)
	if _, ok, err := s.Add("mail", "m1", "", []byte(`{}`), now.Add(time.Second)); err != nil || ok {
		t.Fatalf("repeat inside the window was kept: ok=%v err=%v", ok, err)
	}
	add(t, s, "mail", "m1", "", now.Add(3*time.Second))
	add(t, s, "mail", "", "", now.Add(3*time.Second))
	add(t, s, "mail", "", "", now.Add(3*time.Second))
	if got := list(t, s); len(got) != 4 {
		t.Fatalf("got %d entries, want 4: untagged ones never dedupe", len(got))
	}
}

func TestMarkReadUpToLeavesLaterOnesUnread(t *testing.T) {
	s := open(t)
	now := time.Now()
	a := add(t, s, "mail", "", "", now)
	add(t, s, "mail", "", "", now)
	if err := s.MarkRead(a.ID); err != nil {
		t.Fatal(err)
	}
	got := list(t, s)
	if got[0].Read || !got[1].Read {
		t.Fatalf("got %+v, want only the first read", got)
	}
}

func TestMarkReadURLOnlyTouchesThatRoute(t *testing.T) {
	s := open(t)
	now := time.Now()
	add(t, s, "op_done", "", "#services", now)
	add(t, s, "mail", "", "#mail", now)
	if changed, err := s.MarkReadURL("#services"); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got := list(t, s)
	if got[0].Read || !got[1].Read {
		t.Fatalf("got %+v, want only #services read", got)
	}
	if changed, err := s.MarkReadURL("#services"); err != nil || changed {
		t.Fatalf("a second read reported a change: changed=%v err=%v", changed, err)
	}
	if _, err := s.MarkReadURL(""); err == nil {
		t.Error("an empty url would mark every route-less entry read; want an error")
	}
}

func TestClearUpToKeepsWhatArrivedAfter(t *testing.T) {
	s := open(t)
	now := time.Now()
	a := add(t, s, "mail", "", "", now)
	b := add(t, s, "mail", "", "", now)
	if err := s.Clear(a.ID); err != nil {
		t.Fatal(err)
	}
	got := list(t, s)
	if len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("got %+v, want only %d", got, b.ID)
	}
}

func TestIDsKeepGrowingAfterClear(t *testing.T) {
	s := open(t)
	a := add(t, s, "mail", "", "", time.Now())
	if err := s.Clear(a.ID); err != nil {
		t.Fatal(err)
	}
	if b := add(t, s, "mail", "", "", time.Now()); b.ID <= a.ID {
		t.Fatalf("id %d reused after clear (was %d): a window still holding %d would mark the new one read", b.ID, a.ID, a.ID)
	}
}

func TestOpenInMemoryWorks(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add(t, s, "mail", "", "", time.Now())
	if got := list(t, s); len(got) != 1 {
		t.Fatalf("in-memory store kept %d", len(got))
	}
}
