package watcher

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// watchedSiteFiles lists the file names in a site root that trigger queue:restart.
var watchedSiteFiles = map[string]bool{
	".env":             true,
	".lerd.yaml":       true,
	".lerd.local.yaml": true,
	"composer.json":    true,
	"composer.lock":    true,
	".php-version":     true,
	".node-version":    true,
	".nvmrc":           true,
	"mise.toml":        true,
	".mise.toml":       true,
	".tool-versions":   true,
}

// siteFilesRescan is how often WatchSiteFiles looks for new site directories.
var siteFilesRescan = 30 * time.Second

// WatchSiteFiles watches key config files in each site getSites returns and
// calls onChanged at most once per debounce period per site, until stop is
// closed (a nil stop never closes).
func WatchSiteFiles(getSites func() []string, debounce time.Duration, onChanged func(sitePath string), stop <-chan struct{}) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()

	// watched tracks directories already added to fsnotify, with the folder each
	// path pointed at then.
	watched := map[string]os.FileInfo{}

	var mu sync.Mutex
	// timers holds a pending debounce timer per site path.
	timers := map[string]*time.Timer{}
	// fileToSite maps absolute file path → site path.
	fileToSite := map[string]string{}

	addSite := func(sitePath string) {
		info, err := os.Stat(sitePath)
		if err != nil {
			return
		}
		if prev, ok := watched[sitePath]; ok {
			// A worker still running in a deleted folder keeps it alive, so Linux
			// never reports the delete; a different folder at the path is the sign.
			if os.SameFile(prev, info) {
				return
			}
			_ = w.Remove(sitePath)
			delete(watched, sitePath)
		}
		if err := w.Add(sitePath); err != nil {
			logger.Error("failed to watch site directory", "path", sitePath, "err", err)
			return
		}
		watched[sitePath] = info
		logger.Debug("watching site directory", "path", sitePath)
		for name := range watchedSiteFiles {
			fileToSite[filepath.Join(sitePath, name)] = sitePath
		}
	}

	for _, s := range getSites() {
		addSite(s)
	}

	ticker := time.NewTicker(siteFilesRescan)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			mu.Lock()
			for _, t := range timers {
				t.Stop()
			}
			mu.Unlock()
			return nil

		case <-ticker.C:
			for _, s := range getSites() {
				addSite(s)
			}

		case event, ok := <-w.Events:
			if !ok {
				return nil
			}
			// A deleted or moved folder takes its watch with it; forget it so the
			// next rescan watches the one put back at that path.
			if _, ok := watched[event.Name]; ok && event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				_ = w.Remove(event.Name)
				delete(watched, event.Name)
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			sitePath, ok := fileToSite[event.Name]
			if !ok {
				continue
			}
			mu.Lock()
			if t, exists := timers[sitePath]; exists {
				t.Reset(debounce)
			} else {
				sp := sitePath
				timers[sp] = time.AfterFunc(debounce, func() {
					onChanged(sp)
					mu.Lock()
					delete(timers, sp)
					mu.Unlock()
				})
			}
			mu.Unlock()

		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			logger.Error("fsnotify error", "err", err)
		}
	}
}
