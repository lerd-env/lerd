package podman

import (
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/presetfixtures"
)

// Service presets come from the store, so tests resolve them from a local copy.
func init() { config.SetExtraPresetsForTest(presetfixtures.Defaults()) }
