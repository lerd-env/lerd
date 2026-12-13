package watcher

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/geodro/lerd/internal/config"
)

// SourceTarget is one checkout whose source tree is watched for edits. Key is
// the idle-activity key — a site name, or "site/wtBase" for a worktree — and
// Dirs are the absolute source roots to watch recursively.
type SourceTarget struct {
	Key  string
	Dirs []string
}

// maxSourceDirEntries caps how many direct entries a directory may have before
// the source watcher skips it. fsnotify's macOS (kqueue) backend opens a file
// descriptor per file in every watched directory, so a generated or vendored
// asset dump checked into a source root (e.g. a Font Awesome icon set with
// thousands of SVGs) can exhaust the per-process fd limit. Such a directory is
// not hand-edited source, so skipping it costs nothing for activity detection
// while keeping fd use bounded. Real source dirs hold tens to a few hundred
// files; this is far above that and far below an asset dump.
const maxSourceDirEntries = 2000

// maxWatchedSourceFiles is a hard ceiling on the files the source watcher will
// register across every target, a backstop under the per-directory cap so no
// combination of trees can drive the watcher into EMFILE (kern.maxfilesperproc
// is ~92k on macOS). Once reached, further trees are left to the nginx access
// feed for activity, which is the primary signal anyway.
const maxWatchedSourceFiles = 32768

// sourceRescanInterval is how often the watcher looks for source trees it isn't
// watching yet, i.e. a newly linked site or a newly created worktree.
//
// sourceResyncEvery is how many of those passes go by before one re-walks the
// trees already being watched. Walking a tree costs a readdir per directory, so
// on a machine with a few dozen checkouts it is thousands of syscalls; doing it
// on every pass was the single largest source of this daemon's idle wakeups. It
// is also nearly always redundant, because a directory created under a watched
// parent already arrives as a CREATE event and is watched from that event. The
// periodic re-walk only has to cover the gap where a directory appeared before
// its parent was being watched, which a slow cadence catches just as well.
var (
	sourceRescanInterval = 30 * time.Second
	sourceResyncEvery    = 20
)

// rootsToWalk picks the source roots a pass has to walk. An incremental pass
// takes only roots that aren't fully watched yet; a resync pass takes them all.
func rootsToWalk(targets []SourceTarget, walked map[string]bool, resync bool) []SourceTarget {
	if resync {
		return targets
	}
	var out []SourceTarget
	for _, t := range targets {
		var dirs []string
		for _, d := range t.Dirs {
			if !walked[d] {
				dirs = append(dirs, d)
			}
		}
		if len(dirs) > 0 {
			out = append(out, SourceTarget{Key: t.Key, Dirs: dirs})
		}
	}
	return out
}

// WatchSourceFiles watches each target's source directories recursively and
// calls onActivity(key), debounced per key, when a source file under them is
// written, created, or renamed — i.e. when you save while coding. Heavy or
// generated subtrees (node_modules, vendor, hidden dirs, ...) are never
// descended, so the watch set stays small, which also keeps macOS kqueue
// descriptor use bounded. Targets are re-scanned periodically so new
// sites/worktrees and newly-created subdirectories are picked up. It runs until
// stop is closed (idle-suspend disabled), then releases all fsnotify watches.
func WatchSourceFiles(getTargets func() []SourceTarget, debounce time.Duration, onActivity func(key string), stop <-chan struct{}) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()

	var mu sync.Mutex
	dirKey := map[string]string{}      // watched directory → activity key
	timers := map[string]*time.Timer{} // pending debounce timer per key
	skipped := map[string]bool{}       // oversized dirs already logged as skipped
	watchedFiles := 0                  // running estimate of fds the watch set holds

	// addTree recursively watches root and its subdirs (skipping excludes and
	// oversized asset dumps), tagging each watched directory with key. It bounds
	// the total files watched so a pathological tree can't exhaust the process fd
	// limit (see maxSourceDirEntries / maxWatchedSourceFiles). It reports whether
	// the whole tree got watched; a root that ran into the fd budget or a failed
	// watch is left unmarked so a later pass retries it.
	addTree := func(root, key string) bool {
		complete := true
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if p != root && config.SkipSourceDir(d.Name()) {
				return filepath.SkipDir
			}
			mu.Lock()
			_, already := dirKey[p]
			wasSkipped := skipped[p]
			mu.Unlock()
			if already {
				return nil
			}
			// Already known oversized on a prior pass: skip without re-reading its
			// (potentially 150k-entry) tree, so rescans stay off it entirely.
			if wasSkipped {
				return filepath.SkipDir
			}
			entries, derr := os.ReadDir(p)
			if derr != nil {
				return nil
			}
			// A directory dense enough to be a generated/vendored asset dump is
			// not source: skip it (and its subtree) so kqueue's per-file fds don't
			// pile up. Log once per dir so 30s rescans don't spam.
			if len(entries) > maxSourceDirEntries {
				mu.Lock()
				firstTime := !skipped[p]
				skipped[p] = true
				mu.Unlock()
				if firstTime {
					logger.Warn("source watcher: skipping oversized dir (assets, not source)", "path", p, "entries", len(entries))
				}
				return filepath.SkipDir
			}
			files := 0
			for _, e := range entries {
				if !e.IsDir() {
					files++
				}
			}
			mu.Lock()
			if watchedFiles+files > maxWatchedSourceFiles {
				mu.Unlock()
				// Hard fd budget reached: stop adding trees this pass. The nginx
				// access feed still drives activity for the unwatched remainder.
				complete = false
				return filepath.SkipAll
			}
			mu.Unlock()
			if err := w.Add(p); err != nil {
				logger.Error("failed to watch source dir", "path", p, "err", err)
				complete = false
				return nil
			}
			mu.Lock()
			dirKey[p] = key
			watchedFiles += files
			mu.Unlock()
			return nil
		})
		return complete
	}

	// walked holds the source roots whose tree is fully watched. Only the loop
	// below touches it, so it needs no lock of its own.
	walked := map[string]bool{}
	scan := func(resync bool) {
		for _, t := range rootsToWalk(getTargets(), walked, resync) {
			for _, dir := range t.Dirs {
				if addTree(dir, t.Key) {
					walked[dir] = true
				}
			}
		}
	}
	scan(true)

	ticker := time.NewTicker(sourceRescanInterval)
	defer ticker.Stop()
	passes := 0

	for {
		select {
		case <-stop:
			return nil

		case <-ticker.C:
			passes++
			scan(passes%sourceResyncEvery == 0)

		case event, ok := <-w.Events:
			if !ok {
				return nil
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			// A new directory created under a watched tree must be watched too, so
			// edits inside it count from now on.
			if event.Op&fsnotify.Create != 0 {
				if st, statErr := os.Stat(event.Name); statErr == nil && st.IsDir() &&
					!config.SkipSourceDir(filepath.Base(event.Name)) {
					mu.Lock()
					parentKey := dirKey[filepath.Dir(event.Name)]
					mu.Unlock()
					if parentKey != "" {
						addTree(event.Name, parentKey)
					}
				}
			}
			// After the directory check, so a new directory named like a SQLite file is still watched.
			if config.SkipSourceFile(filepath.Base(event.Name)) {
				continue
			}
			mu.Lock()
			key := dirKey[filepath.Dir(event.Name)]
			if key != "" {
				if t, exists := timers[key]; exists {
					t.Reset(debounce)
				} else {
					k := key
					timers[k] = time.AfterFunc(debounce, func() {
						onActivity(k)
						mu.Lock()
						delete(timers, k)
						mu.Unlock()
					})
				}
			}
			mu.Unlock()

		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			logger.Error("source watcher error", "err", err)
		}
	}
}
