package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"

	"github.com/geodro/lerd/internal/config"
)

type siteEnvOverrides struct {
	Values map[string]string `json:"values"`
}

// handleSiteEnvOverrides serves GET /api/sites/{domain}/env-overrides: the
// env_overrides of the site's own .lerd.yaml.
func handleSiteEnvOverrides(w http.ResponseWriter, r *http.Request, domain string) {
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	resp := siteEnvOverrides{Values: map[string]string{}}
	// Values may hold secrets, so as the project's they come only with full access.
	if !hasHostActionAuthority(r) {
		writeJSON(w, resp)
		return
	}
	if cfg, _ := config.LoadProjectConfig(site.Path); cfg != nil {
		maps.Copy(resp.Values, cfg.EnvOverrides)
	}
	writeJSON(w, resp)
}

// handleSiteEnvOverridesSave serves POST /api/sites/{domain}/env-overrides. It
// replaces the site's env_overrides whole, then streams lerd env, which writes them.
func handleSiteEnvOverridesSave(w http.ResponseWriter, r *http.Request, site *config.Site) {
	if !hasHostActionAuthority(r) {
		writeJSON(w, SiteActionResponse{Error: "saving overrides needs full access"})
		return
	}
	var body siteEnvOverrides
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, SiteActionResponse{Error: "invalid body: " + err.Error()})
		return
	}
	for _, k := range slices.Sorted(maps.Keys(body.Values)) {
		if !config.ValidEnvKey(k) {
			writeJSON(w, SiteActionResponse{Error: fmt.Sprintf("%q is not a valid env key", k)})
			return
		}
	}
	cfg, err := config.LoadProjectConfig(site.Path)
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	if cfg == nil {
		cfg = &config.ProjectConfig{}
	}
	cfg.EnvOverrides = nil
	if len(body.Values) > 0 {
		cfg.EnvOverrides = body.Values
	}
	if err := config.SaveProjectConfig(site.Path, cfg); err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	streamSteps(w, func(out io.Writer) (string, error) { return "", applySiteEnvFn(site.Path, out) })
}

// applySiteEnvFn runs lerd env in the site's folder, in a process of its own as
// the project edits run lerd link.
var applySiteEnvFn = func(dir string, out io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return runAtProjectRoot(dir, []string{self, "env"}, out)
}
