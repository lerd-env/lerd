package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// unbuiltPHPContainerSite links a custom container site whose image podman gets
// only once something builds it. mounted reports whether its quadlet has the
// composer home, read returns the quadlet.
func unbuiltPHPContainerSite(t *testing.T) (read func() string, mounted func() bool) {
	t.Helper()
	stubPodman(t)
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	home := filepath.Join(tmp, "composer")
	t.Setenv("COMPOSER_HOME", home)

	// The image exists from the moment something builds it.
	bin := filepath.Join(tmp, "bin")
	script := "#!/bin/sh\nbuilt='" + filepath.Join(tmp, "built") + "'\ncase \"$*\" in *Config.User*) exit 0 ;; esac\ncase \"$1\" in\n  build) touch \"$built\" ;;\n  image) [ -e \"$built\" ] && echo sha256:aaa ;;\nesac\n"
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
	read = func() string {
		data, err := os.ReadFile(filepath.Join(config.QuadletDir(), "lerd-custom-app.container"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return read, func() bool { return strings.Contains(read(), "Volume="+home+":"+home+":rw\n") }
}

// A quadlet written while the image is missing cannot know it carries PHP, so
// the build a start or an install does has to bring the composer home in.
func TestPrepareImages_BuiltCustomImageGetsItsComposerHome(t *testing.T) {
	_, mounted := unbuiltPHPContainerSite(t)
	if mounted() {
		t.Fatal("the composer home is mounted before the image is known to carry PHP")
	}

	noImage, changed := prepareImages()
	if len(noImage) != 0 || !slices.Contains(changed, "lerd-custom-app") || !mounted() {
		t.Errorf("no image = %v, changed = %v, composer home mounted = %v", noImage, changed, mounted())
	}

	// Podman refuses a missing bind source, so a start takes a deleted home back.
	if err := os.RemoveAll(os.Getenv("COMPOSER_HOME")); err != nil {
		t.Fatal(err)
	}
	prepareImages()
	if _, err := os.Stat(os.Getenv("COMPOSER_HOME")); err != nil || !mounted() {
		t.Errorf("composer home after a start = %v, mounted = %v", err, mounted())
	}
}

// Pausing takes the container off the boot target, and a rebuild must not put it
// back. What the new image needs mounted arrives with the unpause instead.
func TestRebuildSite_leavesAPausedContainerOffUntilUnpause(t *testing.T) {
	read, mounted := unbuiltPHPContainerSite(t)
	savedReload := pauseNginxReload
	t.Cleanup(func() { pauseNginxReload = savedReload })
	pauseNginxReload = func(string) {}
	site, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	setSiteContainerAutostart(site, false)
	site.Paused = true
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := RebuildSite("app"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(), "[Install]") {
		t.Errorf("the rebuild armed a paused site's autostart\n%s", read())
	}
	if err := UnpauseSite("app"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), "[Install]") || !mounted() {
		t.Errorf("unpause must restore the autostart and mount the composer home\n%s", read())
	}
}

// Unlinking a parked site keeps its entry, so a rebuild and a restart still find it.
func TestUnlinkedContainerStaysGone(t *testing.T) {
	unbuiltPHPContainerSite(t)
	if err := podman.RemoveCustomContainerQuadlet("app"); err != nil {
		t.Fatal(err)
	}
	if err := config.IgnoreSite("app"); err != nil {
		t.Fatal(err)
	}
	if err := RebuildSite("app"); err != nil {
		t.Fatal(err)
	}
	if podman.QuadletInstalled("lerd-custom-app") {
		t.Error("the rebuild wrote the quadlet of an unlinked site")
	}
	if err := RestartSite("app"); err != nil {
		t.Fatal(err)
	}
	if podman.QuadletInstalled("lerd-custom-app") {
		t.Error("the restart wrote the quadlet of an unlinked site")
	}
}

// A build takes long enough for the user to pause the site meanwhile.
func TestRebuildSite_leavesASitePausedDuringTheBuildAlone(t *testing.T) {
	read, _ := unbuiltPHPContainerSite(t)
	site, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	pauses := &pauseOnReload{t: t, site: *site}
	saved := podman.AfterUnitChange
	t.Cleanup(func() { podman.AfterUnitChange = saved })
	podman.AfterUnitChange = pauses.run
	if err := os.MkdirAll(filepath.Join(config.DataDir(), "container-build-failures"), 0755); err != nil {
		t.Fatal(err)
	}
	// Clearing an earlier failure is what reports the finished build.
	if err := os.WriteFile(filepath.Join(config.DataDir(), "container-build-failures", "app"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := RebuildSite("app"); err != nil {
		t.Fatal(err)
	}
	if !pauses.done || strings.Contains(read(), "[Install]") {
		t.Errorf("paused during the build = %v, quadlet\n%s", pauses.done, read())
	}
}

type pauseOnReload struct {
	t    *testing.T
	site config.Site
	done bool
}

func (p *pauseOnReload) run(string) {
	setSiteContainerAutostart(&p.site, false)
	p.site.Paused, p.done = true, true
	if err := config.AddSite(p.site); err != nil {
		p.t.Error(err)
	}
}

// Writing the unit on macOS creates every folder it mounts, which would keep a
// site registered whose project the user deleted.
func TestRefreshCustomQuadlet_leavesADeletedProjectAlone(t *testing.T) {
	read, _ := unbuiltPHPContainerSite(t)
	before := read()
	site, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := podman.BuildCustomImage("app", site.Path, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(site.Path); err != nil {
		t.Fatal(err)
	}
	if refreshUnpausedQuadlet("app", true) || read() != before {
		t.Errorf("the quadlet of a deleted project was written\n%s", read())
	}
}

// A start does not wait on an unpause that pulls images; that writes the quadlet.
func TestPrepareImages_skipsASiteBeingUnpaused(t *testing.T) {
	unbuiltPHPContainerSite(t)
	unlock, ok := lockSitePause("app", true)
	if !ok {
		t.Fatal("could not take the pause lock")
	}
	if _, changed := prepareImages(); len(changed) != 0 {
		t.Errorf("changed = %v while the site is being unpaused, want none", changed)
	}
	unlock()
	if _, changed := prepareImages(); !slices.Contains(changed, "lerd-custom-app") {
		t.Errorf("changed = %v once it is done, want lerd-custom-app", changed)
	}
}
