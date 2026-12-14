package ui

import (
	"context"
	"runtime"

	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/tools"
)

// nativePins loads the published pins once per status build.
var nativePins = func() *tools.Manifest { return tools.Load(context.Background()) }

// nativeBuildPublished reports whether lerd publishes a host build of a version
// for this platform, which is all the native runtime can install.
func nativeBuildPublished(m *tools.Manifest, version string) bool {
	_, err := m.URL(nativephp.ToolName(version), runtime.GOOS, runtime.GOARCH)
	return err == nil
}
