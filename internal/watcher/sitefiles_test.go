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
	go func() {
		_ = WatchSiteFiles(func() []string { return []string{site} }, 5*time.Millisecond,
			func(path string) { changed <- path })
	}()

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
