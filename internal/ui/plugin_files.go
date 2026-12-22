package ui

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/plugins"
)

// handlePluginFile serves GET or HEAD /api/plugin-files/<name>?path=<relative>,
// a file from the plugin's own data directory as a download, so the browser's
// save dialog, not the plugin, decides where on the host it lands.
func handlePluginFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/plugin-files/")
	p, err := plugins.Find(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rel := r.URL.Query().Get("path")
	if !filepath.IsLocal(rel) {
		http.Error(w, "path must be relative to the plugin's data directory: "+rel, http.StatusBadRequest)
		return
	}
	dir := plugins.DataDirFor(p.Name)
	file, ok := resolveWithin(dir, filepath.Join(dir, rel))
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "not a file: "+rel, http.StatusBadRequest)
		return
	}
	// Never rendered on the dashboard's origin, whatever the plugin wrote.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(file)}))
	http.ServeContent(w, r, "", info.ModTime(), f)
}
