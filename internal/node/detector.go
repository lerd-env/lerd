package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/pelletier/go-toml/v2"
)

// safeVersionPattern is the shape a version selector may have before it is
// allowed near a generated shell fragment. It covers everything a manager
// accepts (22, 20.11.0, v18.20.4, lts/iron, default, system) and excludes every
// character that means something to a shell.
var safeVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// SafeVersion returns v when it could be a version selector, and empty when it
// could not. The committed .lerd.yaml is repository content, and the version it
// pins reaches a worker unit's command line, so a value that is not version
// shaped is dropped rather than passed along.
func SafeVersion(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 64 || !safeVersionPattern.MatchString(v) {
		return ""
	}
	return v
}

// DetectVersion detects the Node.js version for the given directory.
// It checks, in order:
//  1. .lerd.yaml node_version field (explicit lerd override)
//  2. .nvmrc
//  3. .node-version
//  4. mise.toml / .mise.toml, then .tool-versions
//  5. package.json engines.node
//  6. global config default
func DetectVersion(dir string) (string, error) {
	dir = projectDirAbove(dir)
	// 1. .lerd.yaml — explicit lerd override takes top priority
	if v := pinnedVersion(dir); v != "" {
		return v, nil
	}
	v, _ := UnpinnedVersion(dir)
	return v, nil
}

// projectDirAbove returns the directory holding the outermost node_modules dir
// is under, or dir itself. A dependency's install script runs node from its own
// folder, and must get the project's Node, not one from the package's engines.
func projectDirAbove(dir string) string {
	sep := string(filepath.Separator)
	if i := strings.Index(dir+sep, sep+"node_modules"+sep); i > 0 {
		return dir[:i]
	}
	return dir
}

// pinnedVersion returns the node_version override for dir (.lerd.yaml, or
// .lerd.local.yaml over it), empty
// when there is none. Unlike .nvmrc and .node-version it is not reduced to a
// numeric major, so a full pin survives. It still has to be version shaped: it
// is repository content and ends up on a command line.
func pinnedVersion(dir string) string {
	cfg, err := config.LoadProjectConfig(dir)
	if err != nil {
		return ""
	}
	return SafeVersion(cfg.NodeVersion)
}

// UnpinnedVersion resolves the version dir gets while .lerd.yaml carries no
// node_version, and names where that answer came from. The setup wizard writes
// that pin, so the version an unanswered field accepts has to be resolved with
// the pin left out of the order.
func UnpinnedVersion(dir string) (version, source string) {
	if v, source := projectFileVersion(dir); v != "" {
		return v, source
	}
	// 4. global config default
	cfg, err := config.LoadGlobal()
	if err != nil {
		return "22", "the lerd default"
	}
	return cfg.Node.DefaultVersion, "the lerd default"
}

// ProjectVersion is the version dir itself asks for, ignoring lerd's global
// default: empty when nothing in the project pins one.
func ProjectVersion(dir string) string {
	dir = projectDirAbove(dir)
	if v := pinnedVersion(dir); v != "" {
		return v
	}
	v, _ := projectFileVersion(dir)
	return v
}

// projectFileVersion reads the version from dir's own files, in priority order.
func projectFileVersion(dir string) (version, source string) {
	// 2. .nvmrc
	nvmrc := filepath.Join(dir, ".nvmrc")
	if data, err := os.ReadFile(nvmrc); err == nil {
		v := strings.TrimSpace(string(data))
		v = strings.TrimPrefix(v, "v")
		if major := extractMajor(v); isNumericVersion(major) {
			return major, ".nvmrc"
		}
	}

	// 2. .node-version
	nodeVersion := filepath.Join(dir, ".node-version")
	if data, err := os.ReadFile(nodeVersion); err == nil {
		v := strings.TrimSpace(string(data))
		v = strings.TrimPrefix(v, "v")
		if major := extractMajor(v); isNumericVersion(major) {
			return major, ".node-version"
		}
	}

	if v, source := miseVersion(dir); v != "" {
		return v, source
	}

	// 2.5 Worktree inheritance — fall back to the parent's pinned version
	// before package.json constraints would otherwise let any installed
	// version satisfying engines.node win.
	if site, ok := config.ParentSiteForWorktreeDir(dir); ok && site.NodeVersion != "" {
		return site.NodeVersion, "the parent checkout"
	}

	// 3. package.json engines.node
	pkgJSON := filepath.Join(dir, "package.json")
	if data, err := os.ReadFile(pkgJSON); err == nil {
		var pkg struct {
			Engines struct {
				Node string `json:"node"`
			} `json:"engines"`
		}
		if json.Unmarshal(data, &pkg) == nil && pkg.Engines.Node != "" {
			if v := parseNodeConstraint(pkg.Engines.Node); v != "" {
				return v, "package.json"
			}
		}
	}
	return "", ""
}

// miseVersion reads the node major a mise or asdf project declares, so a
// project whose Node is already managed by mise gets the same version from lerd.
func miseVersion(dir string) (version, source string) {
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var cfg struct {
			Tools map[string]any `toml:"tools"`
		}
		if toml.Unmarshal(data, &cfg) != nil {
			continue
		}
		if major := numericMajor(miseToolVersion(cfg.Tools["node"])); major != "" {
			return major, name
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, ".tool-versions"))
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[0] != "nodejs" && fields[0] != "node") {
			continue
		}
		if major := numericMajor(fields[1]); major != "" {
			return major, ".tool-versions"
		}
	}
	return "", ""
}

// miseToolVersion unwraps the three shapes mise accepts for a tool: "22",
// ["22", "20"] (first is the default) and { version = "22" }.
func miseToolVersion(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		if len(t) > 0 {
			return miseToolVersion(t[0])
		}
	case map[string]any:
		return miseToolVersion(t["version"])
	}
	return ""
}

// numericMajor returns the major of a version like v22.1.0, or empty for
// aliases such as lts or latest that have no fixed major.
func numericMajor(v string) string {
	major := extractMajor(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if !isNumericVersion(major) {
		return ""
	}
	return major
}

// extractMajor returns the major version number from a semver-like string.
// e.g. "18.12.0" → "18", "22" → "22"
func extractMajor(v string) string {
	parts := strings.SplitN(v, ".", 2)
	return parts[0]
}

// isNumericVersion returns true if s is a non-empty string of digits only.
func isNumericVersion(s string) bool {
	if s == "" {
		return false
	}
	return strings.Trim(s, "0123456789") == ""
}

// parseNodeConstraint extracts the first numeric major version from a constraint.
func parseNodeConstraint(constraint string) string {
	re := regexp.MustCompile(`(\d+)`)
	m := re.FindStringSubmatch(constraint)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

// IsProject reports whether dir is a Node project: a package.json, .nvmrc or
// .node-version, none of which exist in a project in another language.
func IsProject(dir string) bool {
	for _, f := range []string{"package.json", ".nvmrc", ".node-version"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}
