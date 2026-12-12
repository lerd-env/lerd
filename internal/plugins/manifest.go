// Package plugins discovers user-installed lerd plugins and runs them: a folder
// holding plugin.yaml and the files it names, each surface served by running
// one of those files, so a plugin can be written in anything.
package plugins

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"gopkg.in/yaml.v3"
)

// ManifestFile is the file that makes a directory a plugin.
const ManifestFile = "plugin.yaml"

// APIVersion is the manifest version this binary understands. A plugin asking
// for a newer one is refused rather than half-loaded.
const APIVersion = 1

type Manifest struct {
	APIVersion  int    `yaml:"api_version" json:"api_version"`
	Name        string `yaml:"name" json:"name"`
	Version     string `yaml:"version,omitempty" json:"version,omitempty"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Lerd is the oldest lerd release the plugin needs, as a constraint like ">=1.37".
	Lerd         string            `yaml:"lerd,omitempty" json:"lerd,omitempty"`
	Commands     []Command         `yaml:"commands,omitempty" json:"commands,omitempty"`
	SiteCommands []SiteCommand     `yaml:"site_commands,omitempty" json:"site_commands,omitempty"`
	Hooks        map[string]string `yaml:"hooks,omitempty" json:"hooks,omitempty"`
	MCP          *MCP              `yaml:"mcp,omitempty" json:"mcp,omitempty"`
	API          []Endpoint        `yaml:"api,omitempty" json:"api,omitempty"`
	UI           *UI               `yaml:"ui,omitempty" json:"ui,omitempty"`
	// Provides maps each job the plugin takes over from lerd to the executable
	// lerd runs for it.
	Provides map[string]string `yaml:"provides,omitempty" json:"provides,omitempty"`
	// ShareTools are public tunnels offered next to lerd's own in lerd share.
	ShareTools []ShareTool `yaml:"share_tools,omitempty" json:"share_tools,omitempty"`
	// Requires names the commands the plugin's scripts call beyond their own
	// interpreters, which lerd reads from each script's first line.
	Requires []string `yaml:"requires,omitempty" json:"requires,omitempty"`
	// Platforms lists where the plugin runs, linux or macos; empty means both.
	Platforms []string `yaml:"platforms,omitempty" json:"platforms,omitempty"`
	// Icon is a single-colour SVG drawn for the plugin on its card, whatever it
	// adds; a rail page's own icon stands in when it is empty.
	Icon string `yaml:"icon,omitempty" json:"icon,omitempty"`
	// Docs is a markdown file of instructions the dashboard shows once the
	// plugin is installed, apart from the README its repository shows.
	Docs string `yaml:"docs,omitempty" json:"docs,omitempty"`
	// Screenshots are images in the plugin shown on its card in the dashboard.
	Screenshots []string `yaml:"screenshots,omitempty" json:"screenshots,omitempty"`
	// Notifications says the plugin may tell the user something through lerd's
	// notifications, which it can only do once the user has allowed it.
	Notifications bool `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	// Schedules run on their own, every so often, once the user has allowed
	// the plugin to run on a schedule.
	Schedules []Schedule `yaml:"schedules,omitempty" json:"schedules,omitempty"`
	// Processes are long-lived executables lerd runs as supervised units,
	// started and stopped by the plugin through lerd.
	Processes []Process `yaml:"processes,omitempty" json:"processes,omitempty"`
}

// Schedule is an executable lerd runs every Every while the dashboard's
// service is up.
type Schedule struct {
	Name  string `yaml:"name" json:"name"`
	Every string `yaml:"every" json:"every"`
	Run   string `yaml:"run" json:"run"`
	// Timeout raises ScheduleLimit for this schedule, up to ten minutes.
	Timeout string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
}

// Command is a CLI command, invoked as `lerd <plugin>:<name>`.
type Command struct {
	Name  string `yaml:"name" json:"name"`
	Usage string `yaml:"usage,omitempty" json:"usage,omitempty"`
	Run   string `yaml:"run" json:"run"`
	// ExpectedExits are exit codes that are the command's own answer, like
	// cargo's 101 for code that does not compile, rather than a plugin fault.
	ExpectedExits []int `yaml:"expected_exits,omitempty" json:"expected_exits,omitempty"`
}

// SiteCommand runs against one site, from its Commands menu and the palette.
type SiteCommand struct {
	Name        string `yaml:"name" json:"name"`
	Label       string `yaml:"label" json:"label"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Confirm     bool   `yaml:"confirm,omitempty" json:"confirm,omitempty"`
	Run         string `yaml:"run" json:"run"`
	// Timeout raises SiteCommandLimit for this command, up to an hour.
	Timeout string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	// ExpectedExits works as it does on Command.
	ExpectedExits []int `yaml:"expected_exits,omitempty" json:"expected_exits,omitempty"`
}

// Expects reports whether code is one of the command's own answers, so that
// exit is not recorded as the plugin failing.
func (c Command) Expects(code int) bool     { return slices.Contains(c.ExpectedExits, code) }
func (c SiteCommand) Expects(code int) bool { return slices.Contains(c.ExpectedExits, code) }

type MCP struct {
	Skill string    `yaml:"skill,omitempty" json:"skill,omitempty"`
	Tools []MCPTool `yaml:"tools,omitempty" json:"tools,omitempty"`
}

type MCPTool struct {
	Name        string         `yaml:"name" json:"name"`
	Description string         `yaml:"description" json:"description"`
	InputSchema map[string]any `yaml:"input_schema,omitempty" json:"input_schema,omitempty"`
	Run         string         `yaml:"run" json:"run"`
	// Timeout raises MCPLimit for this tool, up to ten minutes.
	Timeout string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
}

// Endpoint is served at /api/plugins/<plugin>/<path>.
type Endpoint struct {
	Path    string   `yaml:"path" json:"path"`
	Methods []string `yaml:"methods,omitempty" json:"methods,omitempty"`
	Run     string   `yaml:"run" json:"run"`
	// LoopbackOnly closes the endpoint to remote dashboards unless the user
	// turned on remote full access, like lerd's own host-action routes.
	LoopbackOnly bool `yaml:"loopback_only,omitempty" json:"loopback_only,omitempty"`
	// Timeout raises APILimit for this endpoint, up to ten minutes.
	Timeout string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	// PTY serves the endpoint as a terminal: a websocket wired to the run
	// file's pseudo terminal, open until either side closes it.
	PTY bool `yaml:"pty,omitempty" json:"pty,omitempty"`
}

// HostOnly reports whether the endpoint stays off remote dashboards and site
// page scripts. A terminal always does, since it runs anything as the user.
func (e Endpoint) HostOnly() bool { return e.LoopbackOnly || e.PTY }

type UI struct {
	Page    *UIPage `yaml:"page,omitempty" json:"page,omitempty"`
	SiteTab *UIPage `yaml:"site_tab,omitempty" json:"site_tab,omitempty"`
	// OverviewCard is drawn on the Overview of the sites the user switched the
	// plugin's card on for.
	OverviewCard *UIPage `yaml:"overview_card,omitempty" json:"overview_card,omitempty"`
	// PageScript is injected into the pages of the sites the user switched the
	// plugin on for, and runs in those sites' own origin.
	PageScript string `yaml:"page_script,omitempty" json:"page_script,omitempty"`
}

type UIPage struct {
	Title string `yaml:"title" json:"title"`
	Icon  string `yaml:"icon,omitempty" json:"icon,omitempty"`
	Entry string `yaml:"entry" json:"entry"`
	// When limits a site tab to the checkouts it applies to, as conditions such
	// as database and framework:laravel@>=11 joined by and, or and not.
	When string `yaml:"when,omitempty" json:"when,omitempty"`
}

// Plugin is a validated manifest and the directory it was read from.
type Plugin struct {
	Manifest
	Dir string `json:"dir"`
}

var (
	nameRe     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	apiPathRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9/_-]*$`)
	apiMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
)

// ReadPlugin reads and validates the plugin in dir. Unknown keys are ignored so
// a manifest written for a newer lerd still loads, but an unknown value in a
// known key (an event, a method) is refused by name.
func ReadPlugin(dir string) (*Plugin, error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	p := &Plugin{Manifest: m, Dir: dir}
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("plugin %s: %w", filepath.Base(dir), err)
	}
	return p, nil
}

func (p *Plugin) validate() error {
	if p.APIVersion == 0 {
		return fmt.Errorf("api_version is required")
	}
	if p.APIVersion > APIVersion {
		return fmt.Errorf("api_version %d needs a newer lerd (this one supports %d)", p.APIVersion, APIVersion)
	}
	if !Compatible(p.Lerd) {
		return fmt.Errorf("needs lerd %s (this is %s)", p.Lerd, runningVersion)
	}
	if err := p.checkPlatforms(); err != nil {
		return err
	}
	if !nameRe.MatchString(p.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits and dashes", p.Name)
	}
	if p.Name != filepath.Base(p.Dir) {
		return fmt.Errorf("name %q must match its directory %q", p.Name, filepath.Base(p.Dir))
	}

	seen := map[string]bool{}
	for _, c := range p.Commands {
		if err := p.checkNamed("command", c.Name, c.Run, seen); err != nil {
			return err
		}
		if err := checkExits(c.ExpectedExits); err != nil {
			return fmt.Errorf("command %q: %w", c.Name, err)
		}
	}
	seen = map[string]bool{}
	for _, c := range p.SiteCommands {
		if err := p.checkNamed("site command", c.Name, c.Run, seen); err != nil {
			return err
		}
		if err := checkLimit(c.Timeout, maxSiteCommandLimit); err != nil {
			return fmt.Errorf("site command %q: %w", c.Name, err)
		}
		if err := checkExits(c.ExpectedExits); err != nil {
			return fmt.Errorf("site command %q: %w", c.Name, err)
		}
	}
	for event, run := range p.Hooks {
		if !IsEvent(event) {
			return fmt.Errorf("hook for unknown event %q", event)
		}
		if err := p.checkExecutable(run); err != nil {
			return err
		}
	}
	if p.MCP != nil {
		if err := p.validateMCP(); err != nil {
			return err
		}
	}
	if err := p.validateAPI(); err != nil {
		return err
	}
	if err := p.validateSchedules(); err != nil {
		return err
	}
	if err := p.validateProcesses(); err != nil {
		return err
	}
	for job, run := range p.Provides {
		if !jobs[job] {
			return fmt.Errorf("provides unknown job %q", job)
		}
		if job == JobMailNotification && !p.Notifications {
			return fmt.Errorf("provides %s needs notifications: true", job)
		}
		if err := p.checkExecutable(run); err != nil {
			return err
		}
	}
	if err := p.validateShareTools(); err != nil {
		return err
	}
	if err := p.validateDocs(); err != nil {
		return err
	}
	if err := p.checkRequirements(); err != nil {
		return err
	}
	if err := config.CheckPluginDefinitions(p.Dir); err != nil {
		return err
	}
	if p.UI != nil {
		if err := p.UI.validateWhen(); err != nil {
			return err
		}
		for _, page := range []*UIPage{p.UI.Page, p.UI.SiteTab, p.UI.OverviewCard} {
			if err := p.validatePage(page); err != nil {
				return err
			}
		}
		if p.UI.PageScript != "" {
			if err := p.checkUIFile(p.UI.PageScript); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Plugin) checkNamed(kind, name, run string, seen map[string]bool) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%s name %q must be lowercase letters, digits and dashes", kind, name)
	}
	if seen[name] {
		return fmt.Errorf("%s %q is declared twice", kind, name)
	}
	seen[name] = true
	return p.checkExecutable(run)
}

// checkExits refuses an expected exit no process can end with. Zero is refused
// too, since it is never a failure to begin with.
func checkExits(codes []int) error {
	for _, code := range codes {
		if code < 1 || code > 255 {
			return fmt.Errorf("expected exit %d must be between 1 and 255", code)
		}
	}
	return nil
}

func (p *Plugin) validateMCP() error {
	if p.MCP.Skill != "" {
		if _, err := p.resolve(p.MCP.Skill); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, tool := range p.MCP.Tools {
		if err := p.checkNamed("mcp tool", tool.Name, tool.Run, seen); err != nil {
			return err
		}
		if err := checkLimit(tool.Timeout, maxEntryLimit); err != nil {
			return fmt.Errorf("mcp tool %q: %w", tool.Name, err)
		}
	}
	return nil
}

func (p *Plugin) validateAPI() error {
	seen := map[string]bool{}
	for _, e := range p.API {
		if !apiPathRe.MatchString(e.Path) || strings.Contains(e.Path, "..") {
			return fmt.Errorf("api path %q must be lowercase letters, digits, '-', '_' and '/'", e.Path)
		}
		if seen[e.Path] {
			return fmt.Errorf("api path %q is declared twice", e.Path)
		}
		seen[e.Path] = true
		for _, m := range e.Methods {
			if !apiMethods[m] {
				return fmt.Errorf("api path %q has unknown method %q", e.Path, m)
			}
		}
		if err := p.checkExecutable(e.Run); err != nil {
			return err
		}
		if err := checkLimit(e.Timeout, maxEntryLimit); err != nil {
			return fmt.Errorf("api path %q: %w", e.Path, err)
		}
		if e.PTY && e.Timeout != "" {
			return fmt.Errorf("api path %q: a terminal runs until it is closed, so it takes no timeout", e.Path)
		}
		if e.PTY && slices.ContainsFunc(e.Methods, func(m string) bool { return m != "GET" }) {
			return fmt.Errorf("api path %q: a terminal is opened with GET only", e.Path)
		}
	}
	return nil
}

func (p *Plugin) validateSchedules() error {
	seen := map[string]bool{}
	for _, s := range p.Schedules {
		if err := p.checkNamed("schedule", s.Name, s.Run, seen); err != nil {
			return err
		}
		if s.Every == "" {
			return fmt.Errorf("schedule %q needs every, like 15m or 1h", s.Name)
		}
		every, err := time.ParseDuration(s.Every)
		if err != nil {
			return fmt.Errorf("schedule %q: every %q is not a duration like 15m or 1h", s.Name, s.Every)
		}
		if every < minScheduleEvery {
			return fmt.Errorf("schedule %q: every %s is shorter than %s", s.Name, s.Every, minScheduleEvery)
		}
		if err := checkLimit(s.Timeout, maxEntryLimit); err != nil {
			return fmt.Errorf("schedule %q: %w", s.Name, err)
		}
	}
	return nil
}

func (p *Plugin) validatePage(page *UIPage) error {
	if page == nil {
		return nil
	}
	if page.Title == "" {
		return fmt.Errorf("ui page %q needs a title", page.Entry)
	}
	files := []string{page.Entry}
	if page.Icon != "" {
		files = append(files, page.Icon)
	}
	for _, rel := range files {
		if err := p.checkUIFile(rel); err != nil {
			return err
		}
	}
	return nil
}

func (u *UI) validateWhen() error {
	for _, page := range []*UIPage{u.Page, u.OverviewCard} {
		if page != nil && page.When != "" {
			return fmt.Errorf("ui page %q sets when, which only a site tab takes", page.Entry)
		}
	}
	if u.SiteTab == nil {
		return nil
	}
	if _, err := ParseWhen(u.SiteTab.When); err != nil {
		return fmt.Errorf("site_tab when %q: %w", u.SiteTab.When, err)
	}
	return nil
}

// Cond is the site tab's parsed when; nil always applies. Load validated it.
func (page *UIPage) Cond() *Cond {
	if page == nil {
		return nil
	}
	c, _ := ParseWhen(page.When)
	return c
}

// checkUIFile requires a file the dashboard serves to exist under ui/, the only
// folder served over HTTP, so the rest of the plugin stays private.
func (p *Plugin) checkUIFile(rel string) error {
	if !strings.HasPrefix(rel, UIDir+"/") {
		return fmt.Errorf("ui file %q must live under %s/", rel, UIDir)
	}
	_, err := p.resolve(rel)
	return err
}

// Surfaces names the parts of lerd the plugin adds to, in a fixed order.
func (p *Plugin) Surfaces() []string {
	var out []string
	add := func(name string, has bool) {
		if has {
			out = append(out, name)
		}
	}
	add("commands", len(p.Commands) > 0)
	add("site_commands", len(p.SiteCommands) > 0)
	add("hooks", len(p.Hooks) > 0)
	add("mcp", p.MCP != nil && (len(p.MCP.Tools) > 0 || p.MCP.Skill != ""))
	add("api", len(p.API) > 0)
	add("page", p.UI != nil && p.UI.Page != nil)
	add("site_tab", p.UI != nil && p.UI.SiteTab != nil)
	add("overview_card", p.UI != nil && p.UI.OverviewCard != nil)
	add("page_script", p.UI != nil && p.UI.PageScript != "")
	add("provides", len(p.Provides) > 0)
	add("share_tools", len(p.ShareTools) > 0)
	add("services", p.ships(config.PluginServices))
	add("frameworks", p.ships(config.PluginFrameworks))
	add("notifications", p.Notifications)
	add("schedules", len(p.Schedules) > 0)
	add("processes", len(p.Processes) > 0)
	return out
}

// PagePath is where a site's pages load plugin page scripts and reach their
// plugins' endpoints, under the site's own origin.
const PagePath = "/_lerd/plugins/"

// UIDir is the one plugin directory the dashboard serves.
const UIDir = "ui"

// resolve turns a manifest path into an absolute one inside the plugin dir,
// refusing anything that would point outside it or does not exist.
func (p *Plugin) resolve(rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be relative to the plugin directory", rel)
	}
	abs := filepath.Join(p.Dir, rel)
	if !strings.HasPrefix(abs, filepath.Clean(p.Dir)+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q points outside the plugin directory", rel)
	}
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("path %q: %w", rel, err)
	}
	return abs, nil
}

func (p *Plugin) checkExecutable(rel string) error {
	abs, err := p.resolve(rel)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%q must be an executable file", rel)
	}
	return nil
}
