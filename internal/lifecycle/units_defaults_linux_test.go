package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// After an upgrade that ran offline lerd has no default definitions, but a
// stop and a start still have to cover the services already installed.
func TestInstalledServiceUnits_CoversInstalledServicesWithoutDefinitions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"mysql": podman.CustomServiceQuadletMarker + "\n[Container]\n",
		"nginx": "[Container]\n",
	} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), "lerd-"+name+".container"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"lerd-mysql"}
	if got := InstalledServiceUnits(); !slices.Equal(got, want) {
		t.Errorf("start covers %v, want %v", got, want)
	}
	if got := AllInstalledServiceUnits(); !slices.Equal(got, want) {
		t.Errorf("stop covers %v, want %v", got, want)
	}
}
