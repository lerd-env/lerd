package watcher

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A site whose folder is deleted and cloned again at the same path must still
// have its edits noticed, without the watcher restarting.
func TestWatchSiteFilesFollowsARecreatedFolder(t *testing.T) {
	prev := siteFilesRescan
	siteFilesRescan = 20 * time.Millisecond
	t.Cleanup(func() { siteFilesRescan = prev })

	site := filepath.Join(t.TempDir(), "shop")
	if err := os.Mkdir(site, 0o755); err != nil {
		t.Fatal(err)
	}
	changed := make(chan string, 100)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = WatchSiteFiles(func() []string { return []string{site} }, 5*time.Millisecond,
			func(path string) { changed <- path }, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})

	editIsNoticed := func() bool {
		deadline := time.After(3 * time.Second)
		for {
			if err := os.WriteFile(filepath.Join(site, ".env"), []byte("A=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			select {
			case <-changed:
				return true
			case <-deadline:
				return false
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	if !editIsNoticed() {
		t.Fatal("an edit in the original folder was not noticed")
	}
	if err := os.RemoveAll(site); err != nil {
		t.Fatal(err)
	}
	// Let events from the first folder arrive before listening for the second's.
	time.Sleep(100 * time.Millisecond)
	for len(changed) > 0 {
		<-changed
	}
	if err := os.Mkdir(site, 0o755); err != nil {
		t.Fatal(err)
	}
	if !editIsNoticed() {
		t.Fatal("an edit in the recreated folder was not noticed")
	}
}

// A worker still running from the deleted folder keeps it alive, so Linux never
// reports the delete; the recreated folder must be watched all the same.
func TestWatchSiteFilesFollowsARecreatedFolderStillHeldOpen(t *testing.T) {
	prev := siteFilesRescan
	siteFilesRescan = 20 * time.Millisecond
	t.Cleanup(func() { siteFilesRescan = prev })

	site := filepath.Join(t.TempDir(), "shop")
	if err := os.Mkdir(site, 0o755); err != nil {
		t.Fatal(err)
	}
	changed := make(chan string, 100)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = WatchSiteFiles(func() []string { return []string{site} }, 5*time.Millisecond,
			func(path string) { changed <- path }, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
	// Only an edit noticed in the original folder proves it is watched.
	noticed := false
	for deadline := time.Now().Add(3 * time.Second); !noticed && time.Now().Before(deadline); {
		if err := os.WriteFile(filepath.Join(site, ".env"), []byte("A=0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
			noticed = true
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !noticed {
		t.Fatal("an edit in the original folder was not noticed")
	}

	held, err := os.Open(site)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	if err := os.RemoveAll(site); err != nil {
		t.Fatal(err)
	}
	// Let events from the first folder arrive before listening for the second's.
	time.Sleep(100 * time.Millisecond)
	for len(changed) > 0 {
		<-changed
	}
	if err := os.Mkdir(site, 0o755); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	for {
		if err := os.WriteFile(filepath.Join(site, ".env"), []byte("A=1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
			return
		case <-deadline:
			t.Fatal("an edit in the recreated folder was not noticed while the old one was held open")
		case <-time.After(50 * time.Millisecond):
		}
	}
}
