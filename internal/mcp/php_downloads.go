package mcp

import (
	"fmt"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/imagepull"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
)

// Seams so the gate can be tested without podman or a registry.
var (
	installedPHPFn    = phpDet.ListInstalled
	phpDownloadFn     = podman.PHPDownload
	frankenDownloadFn = func(v string) podman.PendingDownload {
		return podman.DescribeDownload(podman.FrankenPHPBaseImage(v))
	}
)

// phpRebuildGate is downloadGate for a php:rebuild of versions (all installed
// when empty): every base image it would pull, the FPM ones and those of the
// FrankenPHP sites on those versions, disclosed together.
func phpRebuildGate(args map[string]any, versions []string, what string) (map[string]any, error) {
	if boolArg(args, "confirm") || nativeRuntime() {
		return nil, nil
	}
	if len(versions) == 0 {
		var err error
		if versions, err = installedPHPFn(); err != nil {
			return nil, err
		}
	}
	pending := make([]podman.PendingDownload, 0, len(versions))
	for _, v := range versions {
		pending = append(pending, phpDownloadFn(v))
	}
	if reg, err := config.LoadSites(); err == nil {
		want := map[string]bool{}
		for _, v := range versions {
			want[config.NormalizeFrankenPHPVersion(v)] = true
		}
		// The same sites php:rebuild rebuilds a FrankenPHP image for.
		var franken []string
		for _, s := range reg.Sites {
			v := config.NormalizeFrankenPHPVersion(s.PHPVersion)
			if s.Ignored || s.Paused || !s.IsFrankenPHP() || !want[v] || slices.Contains(franken, v) {
				continue
			}
			franken = append(franken, v)
			pending = append(pending, frankenDownloadFn(v))
		}
	}
	var missing []string
	for _, d := range pending {
		if d.Image != "" && !d.Local {
			missing = append(missing, d.Image+imagepull.Note(d.Bytes))
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	return toolErr(fmt.Sprintf("%s downloads %s, not on this machine yet. Nothing has been downloaded. Tell the user what it costs, then re-run this call with confirm: true.", what, strings.Join(missing, ", "))), nil
}
