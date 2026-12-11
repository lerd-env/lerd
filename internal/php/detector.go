package php

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// DetectExtensions reads composer.json in dir and returns the list of PHP extensions
// declared in the require map (ext-* keys), with the "ext-" prefix stripped.
// Returns an empty slice on any error (non-fatal).
func DetectExtensions(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	if err != nil {
		return nil
	}
	var composer struct {
		Require map[string]string `json:"require"`
	}
	if err := json.Unmarshal(data, &composer); err != nil {
		return nil
	}
	var exts []string
	for key := range composer.Require {
		if strings.HasPrefix(key, "ext-") {
			exts = append(exts, strings.TrimPrefix(key, "ext-"))
		}
	}
	return exts
}

// IsPHPProject reports whether dir looks like a PHP project: it has a
// composer.json or any top-level .php file. Static sites (a public dir with
// no PHP) and non-PHP projects return false, so callers can hide PHP-only
// surfaces like the version dropdown, Tinker, Xdebug, dumps and FPM logs.
func IsPHPProject(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "composer.json")); err == nil {
		return true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".php") {
			return true
		}
	}
	return false
}

// SiteUsesPHP reports whether the site is a PHP project served by lerd's PHP
// runtime (the shared FPM image or FrankenPHP), as opposed to a static site or
// a custom container. It mirrors the registration decision in
// cli.RegisterProject: a framework, a composer.json / top-level .php file, or a
// public dir with an index.php entrypoint all count as PHP. Custom containers
// and static sites (a public dir of HTML only) return false.
func SiteUsesPHP(s config.Site) bool {
	if s.IsCustomContainer() || s.IsHostProxy() {
		return false
	}
	if s.Framework != "" || IsPHPProject(s.Path) {
		return true
	}
	if s.PublicDir != "" && s.PublicDir != "." {
		if _, err := os.Stat(filepath.Join(s.Path, s.PublicDir, "index.php")); err == nil {
			return true
		}
	}
	return false
}

// DetectVersion detects the PHP version for the given directory.
// It checks, in order:
//  1. .lerd.yaml php_version field (explicit lerd override)
//  2. .php-version file (explicit per-project pin)
//  3. composer.json require.php semver (project requirement)
//  4. global config default
func DetectVersion(dir string) (string, error) {
	return detectVersion(dir, "", keepable)
}

// detectVersion is DetectVersion, except that keep, when keeps accepts it for
// composer.json's constraint, beats the newest installed match.
func detectVersion(dir, keep string, keeps func(version, constraint string) bool) (string, error) {
	// 1. .lerd.yaml, with .lerd.local.yaml over it — an explicit lerd override
	//    takes top priority
	if cfg, err := config.LoadProjectConfig(dir); err == nil && cfg.PHPVersion != "" {
		return cfg.PHPVersion, nil
	}

	// 2. .php-version file — explicit per-project pin
	phpVersionFile := filepath.Join(dir, ".php-version")
	if data, err := os.ReadFile(phpVersionFile); err == nil {
		v := strings.TrimSpace(string(data))
		if v != "" {
			return v, nil
		}
	}

	// 3. Worktree inheritance — when dir is a worktree of a registered site
	//    and no explicit override was set, fall back to the parent's pinned
	//    version before composer's constraint, otherwise composer's "^8.2"
	//    would resolve to the highest installed PHP and silently override
	//    what the parent picked.
	if site, ok := config.ParentSiteForWorktreeDir(dir); ok && site.PHPVersion != "" {
		return site.PHPVersion, nil
	}

	// 4. composer.json require.php — pick the best installed version that
	//    satisfies the constraint (e.g. ^8.3 with 8.4 installed → 8.4).
	//    Falls back to the literal minimum from the constraint when no
	//    installed version matches.
	composerFile := filepath.Join(dir, "composer.json")
	if data, err := os.ReadFile(composerFile); err == nil {
		var composer struct {
			Require map[string]string `json:"require"`
		}
		if json.Unmarshal(data, &composer) == nil {
			if phpConstraint, ok := composer.Require["php"]; ok {
				if keeps(keep, phpConstraint) {
					return keep, nil
				}
				if v := bestInstalledVersion(phpConstraint); v != "" {
					return v, nil
				}
				if v := parseComposerPHP(phpConstraint); v != "" {
					return v, nil
				}
			}
		}
	}

	// 4. global config default
	cfg, err := config.LoadGlobal()
	if err != nil {
		return "8.4", nil
	}
	return cfg.PHP.DefaultVersion, nil
}

// DetectVersionClamped detects the PHP version and clamps it to the given range.
// If phpMin/phpMax are empty, no clamping is applied.
func DetectVersionClamped(dir, phpMin, phpMax, fallback string) string {
	v, err := DetectVersion(dir)
	if err != nil {
		v = fallback
	}
	if phpMin != "" || phpMax != "" {
		v = ClampToRange(v, phpMin, phpMax)
	}
	return v
}

// DetectVersionKeeping is DetectVersionClamped for a site already being
// served on current: a newer PHP its composer.json allows doesn't move it, an
// explicit pin, a constraint that rules current out or an uninstall does.
func DetectVersionKeeping(dir, phpMin, phpMax, current string) string {
	v, err := detectVersion(dir, current, keepable)
	if err != nil {
		v = current
	}
	if phpMin != "" || phpMax != "" {
		v = ClampToRange(v, phpMin, phpMax)
	}
	return v
}

// SiteVersion is the PHP version an existing site at dir runs on: current,
// unless its files now ask for another, with no framework clamp applied.
func SiteVersion(dir, current string) string {
	return DetectVersionKeeping(dir, "", "", current)
}

// ResumeVersion is DetectVersionKeeping for a paused site coming back: its PHP may
// have been removed meanwhile, which is then installed again rather than replaced,
// and stays the answer when a pin falls outside the framework's range.
func ResumeVersion(dir, phpMin, phpMax, current string) string {
	v, err := detectVersion(dir, current, satisfiesConstraint)
	if err != nil {
		return current
	}
	clamped := ClampToRange(v, phpMin, phpMax)
	if clamped != v && current != "" && ClampToRange(current, phpMin, phpMax) == current {
		return current
	}
	return clamped
}

// keepable reports whether version satisfies constraint and is installed for
// the active runtime, so a site on it can stay there.
func keepable(version, constraint string) bool {
	if version == "" || !satisfiesConstraint(version, constraint) {
		return false
	}
	installed, err := InstalledForRuntimeFn()
	return err == nil && slices.Contains(installed, version)
}

// ClampToRange checks if version falls within [min, max] and returns the best
// installed version within range if it doesn't. Returns the original version if
// min/max are empty or the version is already in range. This is used to respect
// framework PHP version constraints during site linking.
func ClampToRange(version, min, max string) string {
	if min == "" && max == "" {
		return version
	}

	major, minor := parseMajorMinor(version)
	if major < 0 {
		return version
	}

	// Which bound the version misses decides where it lands when nothing
	// installed satisfies the range, so track them apart rather than as one
	// in-range flag.
	belowMin, aboveMax := false, false
	if min != "" {
		mMajor, mMinor := parseMajorMinor(min)
		if mMajor >= 0 && (major < mMajor || (major == mMajor && minor < mMinor)) {
			belowMin = true
		}
	}
	if max != "" {
		mMajor, mMinor := parseMajorMinor(max)
		if mMajor >= 0 && (major > mMajor || (major == mMajor && minor > mMinor)) {
			aboveMax = true
		}
	}

	if !belowMin && !aboveMax {
		return version
	}

	// Build a composer-style constraint from min/max and find best installed.
	var parts []string
	if min != "" {
		parts = append(parts, ">="+min)
	}
	if max != "" {
		parts = append(parts, "<="+max)
	}
	constraint := strings.Join(parts, " ")
	if best := bestInstalledVersion(constraint); best != "" {
		return best
	}

	// Nothing installed satisfies the range, so fall back to the bound the
	// version missed. Answering min for a version that sat above max handed the
	// caller the oldest release the framework tolerates rather than the newest
	// it supports, which is what `lerd new` then tried to scaffold under: a
	// default of 8.5 against a framework capped at 8.4 asked for 8.1.
	if aboveMax {
		return max
	}
	if min != "" {
		return min
	}
	return version
}

// parseComposerPHP extracts a simple major.minor version from a composer PHP constraint.
// e.g. "^8.2" → "8.2", ">=8.1" → "8.1", "~8.3.0" → "8.3"
func parseComposerPHP(constraint string) string {
	re := regexp.MustCompile(`(\d+\.\d+)`)
	matches := re.FindStringSubmatch(constraint)
	if len(matches) > 1 {
		return matches[1]
	}
	return ""
}

// bestInstalledVersion returns the highest PHP version the active runtime can
// serve that satisfies the given composer constraint, or "" if none match.
func bestInstalledVersion(constraint string) string {
	installed, err := InstalledForRuntimeFn()
	if err != nil || len(installed) == 0 {
		return ""
	}
	// Iterate from highest to lowest.
	for i := len(installed) - 1; i >= 0; i-- {
		if satisfiesConstraint(installed[i], constraint) {
			return installed[i]
		}
	}
	return ""
}

// satisfiesConstraint checks if a major.minor version satisfies a composer PHP
// constraint. Supports ^, ~, >=, >, <=, <, !=, exact, .*, and || (OR).
func satisfiesConstraint(version, constraint string) bool {
	major, minor := parseMajorMinor(version)
	if major < 0 {
		return false
	}

	// Handle OR constraints: "^8.1 || ^7.4". Composer accepts a single pipe too,
	// and Laravel 8 and its contemporaries write it that way ("^7.3|^8.0"), so
	// both spellings are normalised before splitting or the whole constraint is
	// read as one unparseable term and nothing satisfies it.
	for _, alt := range strings.Split(strings.ReplaceAll(constraint, "||", "|"), "|") {
		alt = strings.TrimSpace(alt)
		if alt == "" {
			continue
		}
		if satisfiesSingle(major, minor, alt) {
			return true
		}
	}
	return false
}

func satisfiesSingle(major, minor int, constraint string) bool {
	// Handle AND constraints: ">=8.1 <8.5", ">=8.1,<8.5"
	parts := splitAND(constraint)
	// A hyphen range, "8.2 - 8.5", is inclusive at both ends. At major.minor
	// granularity "<=8.5" covers both "- 8.5" (<8.6) and "- 8.5.3".
	if len(parts) == 3 && parts[1] == "-" {
		return satisfiesSingle(major, minor, ">="+parts[0]) && satisfiesSingle(major, minor, "<="+parts[2])
	}
	if len(parts) > 1 {
		for _, p := range parts {
			if !satisfiesSingle(major, minor, p) {
				return false
			}
		}
		return true
	}

	constraint = strings.TrimSpace(constraint)
	if constraint == "" || constraint == "*" {
		return true
	}

	// Wildcard: "8.*"
	if strings.HasSuffix(constraint, ".*") {
		wMajor, _ := parseMajorMinor(strings.TrimSuffix(constraint, ".*") + ".0")
		return major == wMajor
	}

	// Operators
	switch {
	case strings.HasPrefix(constraint, "^"):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, "^"))
		if cMajor < 0 {
			return false
		}
		return major == cMajor && minor >= cMinor
	case strings.HasPrefix(constraint, "~"):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, "~"))
		if cMajor < 0 {
			return false
		}
		// ~8.3 means >=8.3, <9.0; ~8.3.0 means >=8.3.0, <8.4.0
		if strings.Count(stripOp(constraint, "~"), ".") >= 2 {
			return major == cMajor && minor == cMinor
		}
		return major == cMajor && minor >= cMinor
	case strings.HasPrefix(constraint, ">="):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, ">="))
		return major > cMajor || (major == cMajor && minor >= cMinor)
	case strings.HasPrefix(constraint, ">"):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, ">"))
		return major > cMajor || (major == cMajor && minor > cMinor)
	case strings.HasPrefix(constraint, "<="):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, "<="))
		return major < cMajor || (major == cMajor && minor <= cMinor)
	case strings.HasPrefix(constraint, "<"):
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, "<"))
		return major < cMajor || (major == cMajor && minor < cMinor)
	case strings.HasPrefix(constraint, "!="):
		// One excluded patch leaves the minor's other patches, so it rules nothing out.
		if strings.Count(stripOp(constraint, "!="), ".") >= 2 {
			return true
		}
		cMajor, cMinor := operandMajorMinor(stripOp(constraint, "!="))
		return major != cMajor || minor != cMinor
	default:
		// Exact match: "8.3" or "8.3.0"
		cMajor, cMinor := operandMajorMinor(constraint)
		return major == cMajor && minor == cMinor
	}
}

// operandMajorMinor parses a constraint's version, where composer reads a bare
// major such as the "8" in "^8" as 8.0.
func operandMajorMinor(s string) (int, int) {
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return parseMajorMinor(s)
}

// splitAND splits a constraint on space or comma boundaries, treating each
// part as an AND condition. E.g. ">=8.1 <8.5" → [">=8.1", "<8.5"].
func splitAND(s string) []string {
	// Replace commas with spaces, then split on whitespace.
	s = strings.ReplaceAll(s, ",", " ")
	var parts []string
	for _, p := range strings.Fields(s) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func stripOp(s, op string) string {
	return strings.TrimSpace(strings.TrimPrefix(s, op))
}

// CompareMajorMinor compares two "major.minor" version strings numerically and
// returns -1, 0, or 1. An unparseable version sorts below any numeric one.
func CompareMajorMinor(a, b string) int {
	aMaj, aMin := parseMajorMinor(a)
	bMaj, bMin := parseMajorMinor(b)
	if aMaj != bMaj {
		if aMaj < bMaj {
			return -1
		}
		return 1
	}
	if aMin < bMin {
		return -1
	}
	if aMin > bMin {
		return 1
	}
	return 0
}

func parseMajorMinor(s string) (int, int) {
	s = strings.TrimSpace(s)
	// Strip trailing .patch if present (e.g. "8.3.0" → "8.3")
	parts := strings.SplitN(s, ".", 3)
	if len(parts) < 2 {
		return -1, -1
	}
	var major, minor int
	if _, err := fmt.Sscanf(parts[0]+"."+parts[1], "%d.%d", &major, &minor); err != nil {
		return -1, -1
	}
	return major, minor
}

// ComposerPHPConstraint returns the project's declared PHP requirement from
// composer.json, or empty when there is none to read. It is what a project
// actually says it supports, which is the right authority whenever lerd has no
// exact framework definition to go on.
func ComposerPHPConstraint(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	if err != nil {
		return ""
	}
	var composer struct {
		Require map[string]string `json:"require"`
	}
	if json.Unmarshal(data, &composer) != nil {
		return ""
	}
	return strings.TrimSpace(composer.Require["php"])
}

// Satisfies reports whether version meets a composer-style constraint. An empty
// constraint constrains nothing, so everything satisfies it.
func Satisfies(version, constraint string) bool {
	return constraint == "" || satisfiesConstraint(version, constraint)
}

// SatisfiesAll reports whether version meets every constraint given. Empty
// constraints are skipped, so a project with no composer requirement is judged
// on the framework definition alone.
func SatisfiesAll(version string, constraints ...string) bool {
	for _, c := range constraints {
		if !Satisfies(version, c) {
			return false
		}
	}
	return true
}

// BestInstalledFor returns the newest version the active runtime can serve
// that satisfies every constraint, or "" when none does.
func BestInstalledFor(constraints ...string) string {
	installed, err := InstalledForRuntimeFn()
	if err != nil {
		return ""
	}
	for i := len(installed) - 1; i >= 0; i-- {
		if SatisfiesAll(installed[i], constraints...) {
			return installed[i]
		}
	}
	return ""
}

// ConstraintsOverlap reports whether any PHP version could satisfy every
// constraint at once. It sweeps the whole plausible range of releases rather
// than what is installed here, so the answer is about the constraints
// themselves and does not change with the machine.
func ConstraintsOverlap(constraints ...string) bool {
	for major := 5; major <= 9; major++ {
		for minor := 0; minor <= 9; minor++ {
			if SatisfiesAll(fmt.Sprintf("%d.%d", major, minor), constraints...) {
				return true
			}
		}
	}
	return false
}
