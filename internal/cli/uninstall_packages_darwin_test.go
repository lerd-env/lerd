package cli

import (
	"slices"
	"testing"
)

// Homebrew's podman and container without a record are offered apart, as they may
// be the user's.
func TestHomebrewPodmanAndContainerWithoutARecordAreToldApart(t *testing.T) {
	toolHome(t)
	was := brewHasFn
	t.Cleanup(func() { brewHasFn = was })
	brewHasFn = func(formula string) bool { return formula == "podman" || formula == "container" }
	if ours, found := offeredPackages(); len(ours) != 0 || !slices.Equal(found, []string{"podman", "container"}) {
		t.Errorf("no record: ours %v, found %v", ours, found)
	}
	rememberPackages([]neededPackage{{name: "container"}})
	if ours, found := offeredPackages(); !slices.Equal(ours, []string{"container"}) || !slices.Equal(found, []string{"podman"}) {
		t.Errorf("container on record: ours %v, found %v", ours, found)
	}
	brewHasFn = func(string) bool { return false }
	if ours, found := offeredPackages(); len(ours)+len(found) != 0 {
		t.Errorf("without them in Homebrew: ours %v, found %v", ours, found)
	}
}
