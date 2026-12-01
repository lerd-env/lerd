package ui

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/siteops"
)

// Under the native runtime a version is a host build, which php:rebuild refuses
// to touch; the dashboard installs one from its own PHP page.
func TestPHPSwitchWarning_nativeBuildMissingPointsAtTheInstall(t *testing.T) {
	got := phpSwitchWarning(siteops.PHPVersionResult{Version: "8.4", NotInstalled: true, Native: true})
	if !strings.Contains(got, "native build") || !strings.Contains(got, "System → PHP") || strings.Contains(got, "php:rebuild") {
		t.Errorf("warning %q should say the host build is missing and where to install it", got)
	}
	if got := phpSwitchWarning(siteops.PHPVersionResult{Version: "8.4", NotInstalled: true}); !strings.Contains(got, "php:rebuild") {
		t.Errorf("the container runtime still builds an image: %q", got)
	}
}
