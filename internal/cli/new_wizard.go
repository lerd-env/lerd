package cli

import (
	"fmt"
	"github.com/geodro/lerd/internal/siteops"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"charm.land/huh/v2"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/store"
)

// defaultScaffoldFramework is the framework `lerd new` scaffolds when nothing
// asks for another: the answer the wizard starts on, and the one a run with no
// terminal keeps using so scripts and CI behave as they always have.
const defaultScaffoldFramework = "laravel"

// scaffoldChoice is one framework the wizard can offer: the store name a
// definition resolves by, the label to show, and the majors available with the
// newest first.
type scaffoldChoice struct {
	Name     string
	Label    string
	Versions []string
	Latest   string

	// sawDefinition records that a definition for this framework was read here,
	// so creatable means something. creatable records that one of them carries a
	// create command. A framework published but not installed leaves both false:
	// nothing about it is known yet, and it is offered rather than hidden.
	sawDefinition bool
	creatable     bool
	// scaffolds answers, for each major a definition was read for, whether that
	// major can start a project. A major missing from it was never inspected.
	scaffolds map[string]bool
	// Starters are the store's other ways to begin a project of this framework.
	Starters []config.StoreStarterEntry
	// Runtimes are, per major, the runtime to install before it can be created.
	Runtimes map[string]*config.DevServerRuntime
}

// startersFor returns the starters that support a major, in the store's order.
func (c scaffoldChoice) startersFor(version string) []config.StoreStarterEntry {
	var out []config.StoreStarterEntry
	for _, s := range c.Starters {
		if s.Supports(version) {
			out = append(out, s)
		}
	}
	return out
}

// canScaffold reports whether the wizard should offer this framework. Not every
// definition can start a project: the store publishes frameworks whose install
// is not a composer create-project at all, and offering one only to refuse it
// after the questions is worse than never listing it.
func (c scaffoldChoice) canScaffold() bool {
	if c.creatable || !c.sawDefinition {
		return true
	}
	// A major whose definition is not installed says nothing either way, so the
	// framework is only dropped once every major it publishes has been read and
	// none of them can scaffold.
	for _, v := range c.Versions {
		if _, inspected := c.scaffolds[v]; !inspected {
			return true
		}
	}
	return false
}

// scaffoldCatalogue lists the frameworks `lerd new` can scaffold, sorted by label:
// the installed definitions plus anything the cached index publishes that is not
// installed yet, since its definition is fetched when picked.
func scaffoldCatalogue() []scaffoldChoice {
	byName := map[string]*scaffoldChoice{}

	add := func(name, label string) *scaffoldChoice {
		if c, ok := byName[name]; ok {
			if c.Label == "" {
				c.Label = label
			}
			return c
		}
		c := &scaffoldChoice{Name: name, Label: label}
		byName[name] = c
		return c
	}

	if idx, err := store.CachedIndex(); err == nil {
		for _, e := range idx.Frameworks {
			c := add(e.Name, e.Label)
			c.Latest = e.Latest
			for _, v := range e.Versions {
				c.Versions = appendVersion(c.Versions, v)
			}
		}
	}

	for _, info := range config.ListFrameworksDetailed() {
		c := add(info.Name, info.Label)
		c.Versions = appendVersion(c.Versions, info.Version)
		c.sawDefinition = true
		c.scaffolds = hostScaffoldSupport(info.Name)
		rt := neededRuntime(info.Framework)
		if info.ScaffoldCommand() != "" && (missingHostTool(info.Framework) == "" || rt != nil) {
			c.creatable = true
		}
		if rt != nil {
			if c.Runtimes == nil {
				c.Runtimes = map[string]*config.DevServerRuntime{}
			}
			c.Runtimes[info.Version] = rt
		}
		for _, scaffolds := range c.scaffolds {
			if scaffolds {
				c.creatable = true
			}
		}
	}
	var out []scaffoldChoice
	for _, c := range byName {
		if !c.canScaffold() {
			continue
		}
		sortFrameworkVersionsDesc(c.Versions)
		c.Versions = versionsThatScaffold(c.Versions, c.scaffolds)
		if c.Latest == "" && len(c.Versions) > 0 {
			c.Latest = c.Versions[0]
		}
		if c.Label == "" {
			c.Label = c.Name
		}
		c.Starters = config.StoreStarters(c.Name)
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b scaffoldChoice) int {
		if n := strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)); n != 0 {
			return n
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// FrameworkChoice is one framework a new project can be scaffolded from, as the
// dashboard's create step sees it.
type FrameworkChoice struct {
	Name     string          `json:"name"`
	Label    string          `json:"label"`
	Versions []string        `json:"versions,omitempty"`
	Latest   string          `json:"latest,omitempty"`
	Starters []StarterChoice `json:"starters,omitempty"`
	// Runtime names the runtime to install first, when the host lacks it.
	Runtimes map[string]*RuntimeChoice `json:"runtimes,omitempty"`
	// Default marks the framework the create step opens on.
	Default bool `json:"default,omitempty"`
}

// RuntimeChoice is a runtime the create step offers to install. Name is the
// mise tool, name@version, so it installs the version this framework declares.
type RuntimeChoice struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// StarterChoice is one starter the create step can offer, with the majors of
// its framework it supports so the page filters without reading a range.
type StarterChoice struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	Versions    []string `json:"versions"`
}

// FrameworkCatalogue lists what a new project can be scaffolded from: the same
// catalogue the terminal wizard offers, so both ask from the store rather than
// from a list of their own.
func FrameworkCatalogue() []FrameworkChoice {
	catalogue := scaffoldCatalogue()
	initial := initialScaffoldFramework(catalogue)
	out := make([]FrameworkChoice, 0, len(catalogue))
	for _, c := range catalogue {
		choice := FrameworkChoice{Name: c.Name, Label: c.Label, Versions: c.Versions, Latest: c.Latest, Default: c.Name == initial}
		for v, rt := range c.Runtimes {
			if choice.Runtimes == nil {
				choice.Runtimes = map[string]*RuntimeChoice{}
			}
			choice.Runtimes[v] = &RuntimeChoice{Name: rt.Tool(), Label: rt.DisplayName()}
		}
		// An unpinned create scaffolds from the newest definition installed here,
		// which may be older than the index's latest; "" carries its runtime.
		if v := newestInstalledMajor(c.Name); choice.Runtimes[v] != nil {
			choice.Runtimes[""] = choice.Runtimes[v]
		}
		for _, s := range c.Starters {
			sc := StarterChoice{Name: s.Name, Label: s.Label, Description: s.Description}
			for _, v := range c.Versions {
				if s.Supports(v) {
					sc.Versions = append(sc.Versions, v)
				}
			}
			if len(sc.Versions) > 0 {
				choice.Starters = append(choice.Starters, sc)
			}
		}
		out = append(out, choice)
	}
	return out
}

// appendVersion adds a major to a version list, skipping blanks (a legacy
// unversioned definition) and repeats.
func appendVersion(versions []string, v string) []string {
	if v == "" {
		return versions
	}
	for _, have := range versions {
		if have == v {
			return versions
		}
	}
	return append(versions, v)
}

// versionsThatScaffold drops the majors whose definition was read here and
// carries no create command, so the wizard never asks a question it would only
// refuse to act on. A major with no definition here stays: nothing is known
// about it yet, and it is fetched when picked.
func versionsThatScaffold(versions []string, scaffolds map[string]bool) []string {
	out := make([]string, 0, len(versions))
	for _, v := range versions {
		if canScaffold, inspected := scaffolds[v]; inspected && !canScaffold {
			continue
		}
		out = append(out, v)
	}
	return out
}

// sortFrameworkVersionsDesc orders majors newest first, numerically, so 9 sits
// below 12 rather than above it the way a string comparison would put it.
func sortFrameworkVersionsDesc(versions []string) {
	sort.SliceStable(versions, func(i, j int) bool {
		a, aErr := strconv.Atoi(versions[i])
		b, bErr := strconv.Atoi(versions[j])
		if aErr != nil || bErr != nil {
			return versions[i] > versions[j]
		}
		return a > b
	})
}

// scaffoldChoiceByName returns the catalogue entry for a name, or nil.
func scaffoldChoiceByName(catalogue []scaffoldChoice, name string) *scaffoldChoice {
	for i := range catalogue {
		if catalogue[i].Name == name {
			return &catalogue[i]
		}
	}
	return nil
}

// newShouldAskFramework reports whether `lerd new` should ask which framework to
// scaffold. A run that named one has already answered, and a run with no
// terminal must never block on the question.
func newShouldAskFramework(interactive, frameworkGiven bool) bool {
	return interactive && !frameworkGiven
}

// frameworkSelectOptions renders the catalogue as picker options, labelled the
// way lerd framework list names each framework.
func frameworkSelectOptions(catalogue []scaffoldChoice) []huh.Option[string] {
	opts := make([]huh.Option[string], 0, len(catalogue))
	for _, c := range catalogue {
		opts = append(opts, huh.NewOption(c.Label, c.Name))
	}
	return opts
}

// versionSelectOptions renders a framework's majors as picker options, marking
// the one the store publishes as current.
func versionSelectOptions(c scaffoldChoice) []huh.Option[string] {
	opts := make([]huh.Option[string], 0, len(c.Versions))
	for _, v := range c.Versions {
		label := v
		if v == c.Latest {
			label = v + " (latest)"
		}
		opts = append(opts, huh.NewOption(label, v))
	}
	return opts
}

// starterSelectOptions renders the starters supporting a major as picker
// options, led by none so a plain project stays the default. A major no starter
// supports returns nil, and the question is not asked.
func starterSelectOptions(c scaffoldChoice, version string) []huh.Option[string] {
	starters := c.startersFor(version)
	if len(starters) == 0 {
		return nil
	}
	opts := []huh.Option[string]{huh.NewOption("None, plain "+c.Label, "")}
	for _, s := range starters {
		label := s.Label
		if s.Description != "" {
			label += " · " + s.Description
		}
		opts = append(opts, huh.NewOption(label, s.Name))
	}
	return opts
}

// initialScaffoldFramework picks which entry the framework question starts on:
// the command's long-standing default when the catalogue offers it, otherwise
// the first thing it does offer.
func initialScaffoldFramework(catalogue []scaffoldChoice) string {
	if scaffoldChoiceByName(catalogue, defaultScaffoldFramework) != nil {
		return defaultScaffoldFramework
	}
	if len(catalogue) > 0 {
		return catalogue[0].Name
	}
	return defaultScaffoldFramework
}

// validateProjectName rejects an answer that cannot become a directory, so the
// wizard says so at the prompt rather than failing several steps later.
func validateProjectName(s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("enter a name for the project")
	}
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("the name cannot contain a NUL byte")
	}
	// A path is fine, but the folder it ends in becomes the site's name.
	return siteops.CheckProjectName(filepath.Base(strings.TrimSpace(s)))
}

// askProjectName prompts for the target when the command was called without one.
func askProjectName() (string, error) {
	name := ""
	err := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Project name").
			Description("A path works too, relative to here or absolute").
			Value(&name).
			Validate(validateProjectName),
	)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).Run()
	return strings.TrimSpace(name), err
}

// askScaffoldFramework prompts for the framework, its major when several are
// published, and a starter when that major has any. An empty version means the
// latest and an empty starter means none.
func askScaffoldFramework(catalogue []scaffoldChoice) (string, string, string, error) {
	if len(catalogue) == 0 {
		return defaultScaffoldFramework, "", "", nil
	}

	name := initialScaffoldFramework(catalogue)
	if err := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Framework").
			Options(frameworkSelectOptions(catalogue)...).
			Value(&name),
	)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).Run(); err != nil {
		return "", "", "", err
	}

	choice := scaffoldChoiceByName(catalogue, name)
	if choice == nil {
		return name, "", "", nil
	}

	version := choice.Latest
	if !slices.Contains(choice.Versions, version) && len(choice.Versions) > 0 {
		version = choice.Versions[0]
	}
	if len(choice.Versions) > 1 {
		if err := huh.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title(choice.Label + " version").
				Options(versionSelectOptions(*choice)...).
				Value(&version),
		)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).Run(); err != nil {
			return "", "", "", err
		}
	}

	starter := ""
	if opts := starterSelectOptions(*choice, version); opts != nil {
		if err := huh.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title("Starter").
				Options(opts...).
				Value(&starter),
		)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).Run(); err != nil {
			return "", "", "", err
		}
	}

	// The latest needs no pin: resolving without one follows the store as it
	// publishes new majors instead of freezing on the one listed today.
	if version == choice.Latest || len(choice.Versions) < 2 {
		version = ""
	}
	return name, version, starter, nil
}

// newestInstalledMajor is the major an unpinned create reads from disk: the
// highest one installed, or "" for an unversioned definition.
func newestInstalledMajor(name string) string {
	var versions []string
	for _, fw := range config.FrameworkMajors(name) {
		versions = append(versions, fw.Version)
	}
	if len(versions) == 0 {
		return ""
	}
	sortFrameworkVersionsDesc(versions)
	return versions[0]
}
