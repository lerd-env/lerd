package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
)

// ProjectAppResponse is one app a project's root .lerd.yaml lists.
type ProjectAppResponse struct {
	Name  string `json:"name"`
	Site  string `json:"site"`
	Path  string `json:"path"`
	Entry bool   `json:"entry,omitempty"`
	// Values are the env_overrides the committed root declares for the app, sent
	// only with full access, since they reach the app's env file.
	Values map[string]string `json:"values,omitempty"`
	// Local marks an app .lerd.local.yaml changes, which the dashboard leaves be.
	Local bool `json:"local,omitempty"`
}

// ProjectResponse is a site's project as its root .lerd.yaml lists it. For a
// site in no project it carries only where one would start and what to call it.
type ProjectResponse struct {
	Project   string               `json:"project"`
	Root      string               `json:"root"`
	Dir       string               `json:"dir"`
	Suggested string               `json:"suggested,omitempty"`
	Apps      []ProjectAppResponse `json:"apps"`
	Error     string               `json:"error,omitempty"`
}

// handleSiteProject serves GET /api/sites/{domain}/project.
func handleSiteProject(w http.ResponseWriter, r *http.Request, domain string) {
	site, err := config.FindSiteByDomain(domain)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if site.Project == "" {
		writeJSON(w, ProjectResponse{Dir: cli.ProjectRootDirFor(site.Path), Apps: []ProjectAppResponse{}})
		return
	}
	dir, root := config.FindProjectRoot(site.Path, site.Project)
	if root == nil {
		writeJSON(w, ProjectResponse{Project: site.Project, Error: "the root .lerd.yaml of project " + site.Project + " is gone"})
		return
	}
	resp := ProjectResponse{Project: root.Project, Root: filepath.Join(dir, ".lerd.yaml"), Dir: dir, Apps: []ProjectAppResponse{}}
	committed, _ := config.CommittedProjectApps(dir)
	full := hasHostActionAuthority(r)
	for _, name := range root.AppNames() {
		app := ProjectAppResponse{Name: name, Site: root.AppSiteName(root.AppDir(dir, name), name), Path: root.Apps[name].Path, Entry: root.Apps[name].Entry, Local: config.LocalProjectApp(dir, name)}
		if full {
			app.Values = maps.Clone(committed[name].EnvOverrides)
		}
		resp.Apps = append(resp.Apps, app)
	}
	writeJSON(w, resp)
}

// projectEditFor builds the change a project:* action asks for.
func projectEditFor(action string, r *http.Request) (cli.ProjectEdit, error) {
	name := r.URL.Query().Get("name")
	// The name ends up in a site's name and domain, so it is matched where it enters.
	if !config.InstanceNamePattern.MatchString(name) {
		return nil, errors.New("apps." + name + ": the name is not a valid host label (use lowercase letters, digits and hyphens)")
	}
	switch action {
	case "project:app-add":
		path := strings.TrimSpace(r.URL.Query().Get("path"))
		if path == "" {
			return nil, errors.New("path parameter required")
		}
		return cli.AddProjectApp(name, path), nil
	case "project:app-remove":
		return cli.RemoveProjectApp(name), nil
	case "project:entry":
		return cli.SetProjectEntry(name), nil
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, errors.New("invalid request body")
	}
	return cli.SetProjectAppValues(name, body.Values), nil
}

// handleSiteProjectEdit serves POST /api/sites/{domain}/project:*. It writes the
// root .lerd.yaml, then streams lerd link at the root, which applies it.
func handleSiteProjectEdit(w http.ResponseWriter, r *http.Request, site *config.Site, action string) {
	edit, err := projectEditFor(action, r)
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	var dir string
	// A new entry may mean unlinking and linking the apps again, which lerd
	// project entry does at the root; the confirm was the dashboard's.
	if action == "project:entry" {
		dir, root := config.FindProjectRoot(site.Path, site.Project)
		if root == nil {
			writeJSON(w, SiteActionResponse{Error: "site " + site.Name + " is not an app of a project"})
			return
		}
		// Matched again here, where it enters the command lerd runs.
		name := r.URL.Query().Get("name")
		if !config.InstanceNamePattern.MatchString(name) {
			writeJSON(w, SiteActionResponse{Error: "apps." + name + ": the name is not a valid host label"})
			return
		}
		streamSteps(w, func(out io.Writer) (string, error) { return "", switchProjectEntryFn(dir, name, out) })
		return
	}
	// An app added to a site in no project starts one, as lerd project add does.
	if action == "project:app-add" {
		dir, err = cli.AddAppToProject(site, r.URL.Query().Get("name"), strings.TrimSpace(r.URL.Query().Get("path")), "")
	} else {
		dir, err = cli.EditProject(site, edit)
	}
	if err != nil {
		writeJSON(w, SiteActionResponse{Error: err.Error()})
		return
	}
	streamSteps(w, func(out io.Writer) (string, error) { return "", applyProjectRootFn(dir, out) })
}

// applyProjectRootFn runs lerd link at the project's root, as the dashboard
// links a folder: in a process of its own, since a link changes directory.
var applyProjectRootFn = func(dir string, out io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	argv, _, _, err := runArgv(self, RunRequest{Kind: runKindLink, Dir: dir})
	if err != nil {
		return err
	}
	return runAtProjectRoot(dir, argv, out)
}

// switchProjectEntryFn runs lerd project entry at the project's root.
var switchProjectEntryFn = func(dir, name string, out io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return runAtProjectRoot(dir, []string{self, "project", "entry", "--yes", "--", name}, out)
}

// runAtProjectRoot runs argv in dir, streaming its output, and fails with the
// last line it printed, which says why, as it does in a terminal.
func runAtProjectRoot(dir string, argv []string, out io.Writer) error {
	var tail bytes.Buffer
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = io.MultiWriter(out, &tail), io.MultiWriter(out, &tail)
	if err := cmd.Run(); err != nil {
		// The link's own last line says why, as it does in a terminal.
		lines := slices.DeleteFunc(strings.Split(tail.String(), "\n"), func(l string) bool { return strings.TrimSpace(l) == "" })
		if len(lines) > 0 {
			return errors.New(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "✗")))
		}
		return err
	}
	return nil
}
