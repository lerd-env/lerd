package cli

import (
	"slices"
	"testing"
)

// Podman and container from Homebrew before lerd kept a record are offered too.
func TestHomebrewPodmanAndContainerAreOfferedWithoutARecord(t *testing.T) {
	toolHome(t)
	was := brewHasFn
	t.Cleanup(func() { brewHasFn = was })
	brewHasFn = func(formula string) bool { return formula == "podman" || formula == "container" }
	if got := offeredPackages(); !slices.Equal(got, []string{"podman", "container"}) {
		t.Errorf("no record: %v, want podman and container", got)
	}
	rememberPackages([]neededPackage{{name: "container"}, {name: "podman"}})
	if got := offeredPackages(); !slices.Equal(got, []string{"container", "podman"}) {
		t.Errorf("with a record: %v, want each once", got)
	}
	brewHasFn = func(string) bool { return false }
	forgetPackages([]string{"podman", "container"})
	if got := offeredPackages(); len(got) != 0 {
		t.Errorf("without them in Homebrew: %v, want nothing", got)
	}
}
