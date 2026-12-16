package watcher

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestHandleNewEntry_DedupsConcurrentCalls pins the regression that produced
// "unzip: can't open vendor/composer/tmp-*.zip" failures: git worktree add
// fires multiple fsnotify events so three to four handleNewEntry goroutines
// would run concurrently on the same worktree, racing each other through
// onAdded → composer install. The first goroutine must claim the slot and
// the rest must return without invoking onAdded.
func TestHandleNewEntry_DedupsConcurrentCalls(t *testing.T) {
	site := t.TempDir()
	checkout := t.TempDir()
	entryDir := filepath.Join(site, ".git", "worktrees", "feat")
	if err := os.MkdirAll(entryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "HEAD"), []byte("ref: refs/heads/feat\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	var concurrent atomic.Int32
	var maxConcurrent atomic.Int32
	slowOnAdded := func(_, _ string) {
		n := concurrent.Add(1)
		for {
			cur := maxConcurrent.Load()
			if n <= cur || maxConcurrent.CompareAndSwap(cur, n) {
				break
			}
		}
		calls.Add(1)
		// Hold the slot long enough that the other goroutines reach the
		// LoadOrStore guard while this one is still running. Mirrors a
		// real composer install which takes seconds.
		time.Sleep(50 * time.Millisecond)
		concurrent.Add(-1)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			handleNewEntry(entryDir, site, "feat", slowOnAdded)
		}()
	}
	wg.Wait()

	if got := maxConcurrent.Load(); got != 1 {
		t.Errorf("max concurrent onAdded = %d, want 1 (dedup failed)", got)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("onAdded called %d times, want exactly 1 (the four events should collapse)", got)
	}

	// After the first call returns, the in-flight slot is released so a
	// subsequent event (e.g. HEAD rewrite on rename) re-fires onAdded.
	handleNewEntry(entryDir, site, "feat", slowOnAdded)
	if got := calls.Load(); got != 2 {
		t.Errorf("onAdded after slot release: total = %d, want 2", got)
	}
}

// git worktree add writes a null object id into HEAD as a placeholder before
// pointing it at the branch; a worktree set up from that is named detached-0000000.
func TestHandleNewEntry_waitsPastGitsNullHEADPlaceholder(t *testing.T) {
	site := t.TempDir()
	checkout := t.TempDir()
	entryDir := filepath.Join(site, ".git", "worktrees", "feat")
	if err := os.MkdirAll(entryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headPath := filepath.Join(entryDir, "HEAD")
	if err := os.WriteFile(headPath, []byte("0000000000000000000000000000000000000000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(700*time.Millisecond, func() {
		_ = os.WriteFile(headPath, []byte("ref: refs/heads/feat\n"), 0o644)
	})

	var seen string
	handleNewEntry(entryDir, site, "feat", func(_, _ string) {
		data, _ := os.ReadFile(headPath)
		seen = string(data)
	})

	if seen != "ref: refs/heads/feat\n" {
		t.Errorf("onAdded saw HEAD %q, want the branch ref git writes after its placeholder", seen)
	}
}

func TestHandleNewEntry_acceptsARealDetachedHEAD(t *testing.T) {
	site := t.TempDir()
	checkout := t.TempDir()
	entryDir := filepath.Join(site, ".git", "worktrees", "feat")
	if err := os.MkdirAll(entryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entryDir, "HEAD"), []byte("00a0222d04e0222d04e0222d04e0222d04e02220\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	handleNewEntry(entryDir, site, "feat", func(_, _ string) {})

	if waited := time.Since(start); waited > 400*time.Millisecond {
		t.Errorf("a real detached commit waited %s, want onAdded right away", waited)
	}
}

func TestWatchWorktrees_HEADWriteTriggersChangedForExistingWorktree(t *testing.T) {
	site := t.TempDir()
	checkout := t.TempDir()

	wtDir := filepath.Join(site, ".git", "worktrees", "feat")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "HEAD"), []byte("ref: refs/heads/old-name\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changed := make(chan string, 1)
	errs := make(chan error, 1)
	go func() {
		errs <- WatchWorktrees(
			func() []string { return []string{site} },
			func(_, _ string) {},
			func(_, name string) { changed <- name },
			func(_, _ string) {},
		)
	}()

	headPath := filepath.Join(wtDir, "HEAD")
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case name := <-changed:
			if name != "feat" {
				t.Fatalf("changed name = %q, want feat", name)
			}
			return
		case err := <-errs:
			t.Fatalf("WatchWorktrees returned: %v", err)
		case <-ticker.C:
			if err := os.WriteFile(headPath, []byte("ref: refs/heads/new-name\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatal("timed out waiting for HEAD write to trigger worktree change")
		}
	}
}

func writeWorktreeEntry(t *testing.T, site, name string) {
	t.Helper()
	entry := filepath.Join(site, ".git", "worktrees", name)
	if err := os.MkdirAll(entry, 0o755); err != nil {
		t.Fatal(err)
	}
	checkout := t.TempDir()
	if err := os.WriteFile(filepath.Join(entry, "gitdir"), []byte(filepath.Join(checkout, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry, "HEAD"), []byte("ref: refs/heads/"+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Removing a site's last worktree deletes .git/worktrees/, and the watch on it
// goes with it. Git re-creates the dir for the next worktree, and every one
// after that has to be seen too, not only the one that re-created it.
func TestWatchWorktrees_keepsWatchingAfterWorktreesDirIsRecreated(t *testing.T) {
	site := t.TempDir()
	writeWorktreeEntry(t, site, "first")

	added := make(chan string, 8)
	changed := make(chan string, 8)
	go func() {
		_ = WatchWorktrees(
			func() []string { return []string{site} },
			func(_, name string) { added <- name },
			func(_, name string) { changed <- name },
			func(_, _ string) {},
		)
	}()

	// A HEAD write only reaches onChanged once the watches are in place.
	head := filepath.Join(site, ".git", "worktrees", "first", "HEAD")
	ready := time.NewTicker(50 * time.Millisecond)
	defer ready.Stop()
	for waiting := true; waiting; {
		select {
		case <-changed:
			waiting = false
		case <-ready.C:
			_ = os.WriteFile(head, []byte("ref: refs/heads/first\n"), 0o644)
		case <-time.After(5 * time.Second):
			t.Fatal("watcher never came up")
		}
	}

	if err := os.RemoveAll(filepath.Join(site, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"second", "third"} {
		writeWorktreeEntry(t, site, name)
		deadline := time.After(10 * time.Second)
		for got := ""; got != name; {
			select {
			case got = <-added:
			case <-deadline:
				t.Fatalf("worktree %q was never reported", name)
			}
		}
	}
}

// A site that becomes a git repository after the watcher started is only picked
// up on the next poll, by which time its first worktree may already exist; that
// worktree has to be reported, not silently adopted into the watch set.
func TestWatchWorktrees_reportsAWorktreeFoundWhenTheSiteBecomesARepo(t *testing.T) {
	orig := sitePollInterval
	sitePollInterval = 50 * time.Millisecond
	t.Cleanup(func() { sitePollInterval = orig })

	site := t.TempDir()
	added := make(chan string, 8)
	go func() {
		_ = WatchWorktrees(
			func() []string { return []string{site} },
			func(_, name string) { added <- name },
			func(_, _ string) {},
			func(_, _ string) {},
		)
	}()

	time.Sleep(100 * time.Millisecond)
	writeWorktreeEntry(t, site, "feat-a")
	select {
	case name := <-added:
		if name != "feat-a" {
			t.Errorf("reported %q, want feat-a", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first worktree of a freshly initialised repo was never reported")
	}
}

// Deleting a site's repository and cloning it again at the same path (issue
// #2203) takes every watch with it; the new clone's worktrees still have to be
// reported, or `lerd worktree add` waits forever for a vhost nobody writes.
func TestWatchWorktrees_reportsWorktreesOfARecloneAtTheSamePath(t *testing.T) {
	orig := sitePollInterval
	sitePollInterval = 50 * time.Millisecond
	t.Cleanup(func() { sitePollInterval = orig })

	site := t.TempDir()
	writeWorktreeEntry(t, site, "first")

	added := make(chan string, 8)
	changed := make(chan string, 8)
	go func() {
		_ = WatchWorktrees(
			func() []string { return []string{site} },
			func(_, name string) { added <- name },
			func(_, name string) { changed <- name },
			func(_, _ string) {},
		)
	}()

	head := filepath.Join(site, ".git", "worktrees", "first", "HEAD")
	ready := time.NewTicker(50 * time.Millisecond)
	defer ready.Stop()
	startup := time.After(5 * time.Second)
	for waiting := true; waiting; {
		select {
		case <-changed:
			waiting = false
		case <-ready.C:
			_ = os.WriteFile(head, []byte("ref: refs/heads/first\n"), 0o644)
		case <-startup:
			t.Fatal("watcher never came up")
		}
	}

	if err := os.RemoveAll(filepath.Join(site, ".git")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	writeWorktreeEntry(t, site, "again")
	deadline := time.After(5 * time.Second)
	for got := ""; got != "again"; {
		select {
		case got = <-added:
		case <-deadline:
			t.Fatal("the re-cloned repository's worktree was never reported")
		}
	}
}
