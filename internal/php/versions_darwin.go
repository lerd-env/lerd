//go:build darwin

package php

import (
	"path/filepath"
	"regexp"

	"github.com/geodro/lerd/internal/config"
)

var fpmUnitRe = regexp.MustCompile(`^lerd-php(\d)(\d+)-fpm\.(plist|json)$`)

// listInstalledFromServiceDir returns PHP versions found as container units,
// or as launchd plists an older lerd left. On macOS these replace systemd
// quadlet files, so the QuadletDir glob in ListInstalled always returns nothing.
func listInstalledFromServiceDir() []string {
	matches, _ := filepath.Glob(filepath.Join(config.ContainerUnitDir(), "lerd-php*-fpm.json"))
	if dir := config.LaunchAgentsDir(); dir != "" {
		plists, _ := filepath.Glob(filepath.Join(dir, "lerd-php*-fpm.plist"))
		matches = append(matches, plists...)
	}
	seen := map[string]bool{}
	var versions []string
	for _, m := range matches {
		sub := fpmUnitRe.FindStringSubmatch(filepath.Base(m))
		if len(sub) == 4 && !seen[sub[1]+"."+sub[2]] {
			seen[sub[1]+"."+sub[2]] = true
			versions = append(versions, sub[1]+"."+sub[2])
		}
	}
	return versions
}
