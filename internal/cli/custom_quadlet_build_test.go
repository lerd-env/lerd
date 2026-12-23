package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// A quadlet written while the image is missing cannot know it carries PHP, so
// the build a start or an install does has to bring the composer home in.
func TestPendingImageWork_BuiltCustomImageGetsItsComposerHome(t *testing.T) {
	stubPodman(t)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	home := filepath.Join(tmp, "composer")
	t.Setenv("COMPOSER_HOME", home)

	// The image exists from the moment something builds it.
	bin := filepath.Join(tmp, "bin")
	script := "#!/bin/sh\nbuilt='" + filepath.Join(tmp, "built") + "'\ncase \"$1\" in\n  build) touch \"$built\" ;;\n  image) [ -e \"$built\" ] && echo sha256:aaa ;;\nesac\n"
	project := filepath.Join(tmp, "app")
	for _, dir := range []string{bin, project} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(project, "Containerfile.lerd"), []byte("FROM php:8.4-cli\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveProjectConfig(project, &config.ProjectConfig{Container: &config.ContainerConfig{Port: 8000}}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: project, ContainerPort: 8000}); err != nil {
		t.Fatal(err)
	}
	if _, err := podman.WriteCustomContainerQuadlet("app", project, 8000); err != nil {
		t.Fatal(err)
	}
	mounted := func() bool {
		data, err := os.ReadFile(filepath.Join(config.QuadletDir(), "lerd-custom-app.container"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), "Volume="+home+":"+home+":rw\n")
	}
	if mounted() {
		t.Fatal("the composer home is mounted before the image is known to carry PHP")
	}

	built := false
	for _, w := range pendingImageWork() {
		if w.job.Label == "Custom: app" {
			built = true
			if err := w.job.Run(io.Discard); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !built || !mounted() {
		t.Errorf("built = %v, composer home mounted = %v, want both", built, mounted())
	}
}
