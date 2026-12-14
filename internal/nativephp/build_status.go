package nativephp

import (
	"runtime"

	"github.com/geodro/lerd/internal/tools"
)

// BuildStatus reports a version's host build patch and whether a newer one is
// published. A build with no recorded patch predates lerd stamping them, so it
// is not flagged, or every version would show an update after an upgrade.
func BuildStatus(installed, pinned, publishedAt, installedPublished string) (patch string, update bool) {
	if installed == "" || pinned == "" {
		return installed, false
	}
	return installed, tools.BuildIsStale(pinned, installed, publishedAt, installedPublished)
}

// BuildStatusFor reads a version's host build state from disk and the pins.
func BuildStatusFor(m *tools.Manifest, version string) (string, bool) {
	name := ToolName(version)
	return BuildStatus(
		tools.InstalledVersion(name),
		m.Tools[name].Version,
		m.PublishedAt(name, runtime.GOOS, runtime.GOARCH),
		tools.InstalledPublished(name),
	)
}
