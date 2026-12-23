package podman

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestGenerateCustomContainerQuadlet(t *testing.T) {
	content, err := GenerateCustomContainerQuadlet("nestapp", "/home/user/projects/nestapp", 3000, "")
	if err != nil {
		t.Fatalf("GenerateCustomContainerQuadlet: %v", err)
	}

	checks := []struct {
		label    string
		contains string
	}{
		{"image", "Image=lerd-custom-nestapp:local"},
		{"container name", "ContainerName=lerd-custom-nestapp"},
		{"network", "Network=lerd"},
		{"project volume", "Volume=/home/user/projects/nestapp:/home/user/projects/nestapp:rw"},
		{"hosts volume", "/etc/hosts:ro,z"},
		{"lerd bin volume", config.BinDir() + ":" + config.BinDir() + ":ro,z"},
		{"security opt", "--security-opt=label=disable"},
		{"workdir", "--workdir=/home/user/projects/nestapp"},
		{"restart", "Restart=always"},
		{"description", "Description=Lerd custom container (nestapp)"},
		{"install", "WantedBy=default.target"},
	}

	for _, check := range checks {
		if !strings.Contains(content, check.contains) {
			t.Errorf("%s: quadlet missing %q\n\nFull content:\n%s", check.label, check.contains, content)
		}
	}
}

func TestGenerateCustomContainerQuadlet_DifferentSite(t *testing.T) {
	content, err := GenerateCustomContainerQuadlet("goapp", "/var/www/goapp", 8080, "")
	if err != nil {
		t.Fatalf("GenerateCustomContainerQuadlet: %v", err)
	}

	if !strings.Contains(content, "Image=lerd-custom-goapp:local") {
		t.Error("wrong image name")
	}
	if !strings.Contains(content, "ContainerName=lerd-custom-goapp") {
		t.Error("wrong container name")
	}
	if !strings.Contains(content, "Volume=/var/www/goapp:/var/www/goapp:rw") {
		t.Error("wrong project volume")
	}
	if !strings.Contains(content, "--workdir=/var/www/goapp") {
		t.Error("wrong workdir")
	}
}

// lerd points composer at the user's own home on every exec, so an image with
// PHP has to see that directory or a global auth.json is never read.
func TestWriteCustomContainerQuadlet_ComposerHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		php  bool
	}{{"php image", true}, {"image without php", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			home := filepath.Join(t.TempDir(), "composer")
			t.Setenv("COMPOSER_HOME", home)
			stubCustomImageID(t, "sha256:aaa")
			stubCustomPHPProbe(t, tc.php)

			changed, err := WriteCustomContainerQuadlet("app", "/srv/app", 80)
			if err != nil || !changed {
				t.Fatalf("first write = %v, %v, want a change", changed, err)
			}
			data, err := os.ReadFile(filepath.Join(config.QuadletDir(), "lerd-custom-app.container"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "Volume="+home+":"+home+":rw\n"); got != tc.php {
				t.Errorf("composer home mounted = %v, want %v\n%s", got, tc.php, data)
			}
			if _, err := os.Stat(home); (err == nil) != tc.php {
				t.Errorf("composer home created = %v, want %v", err == nil, tc.php)
			}
			if changed, err := WriteCustomContainerQuadlet("app", "/srv/app", 80); err != nil || changed {
				t.Errorf("second write = %v, %v, want no change", changed, err)
			}
		})
	}
}

// A second mount of a path the project already covers would shadow it, "/" would
// replace the container's own root, and the rest keep the container from starting.
func TestGenerateCustomContainerQuadlet_SkipsUnusableComposerHome(t *testing.T) {
	for _, home := range []string{"", "/", "relative", "/srv/app", "/srv/app/.composer", "/srv/a:b", "/srv/a%hb", "/srv/a$b", config.BinDir()} {
		content, err := GenerateCustomContainerQuadlet("app", "/srv/app", 80, home)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(content, "Volume="); n != 3 {
			t.Errorf("composer home %q: %d volumes, want 3\n%s", home, n, content)
		}
	}
}

// lerd hands composer the path as written, so a link into the project needs a
// mount of its own even though its target is covered.
func TestGenerateCustomContainerQuadlet_MountsLinkedComposerHome(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".composer"), 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "composer")
	if err := os.Symlink(filepath.Join(project, ".composer"), home); err != nil {
		t.Fatal(err)
	}
	content, err := GenerateCustomContainerQuadlet("app", project, 80, home)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "Volume="+home+":"+home+":rw\n") {
		t.Errorf("linked composer home not mounted\n%s", content)
	}
}

// COMPOSER_HOME may be exported in the user's shell only, so the dashboard and
// the shell write the same quadlet with different homes. Both stay mounted.
func TestWriteCustomContainerQuadlet_KeepsTheShellsComposerHome(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	stubCustomImageID(t, "sha256:aaa")
	stubCustomPHPProbe(t, true)
	shell, fallback := filepath.Join(tmp, "shell"), filepath.Join(tmp, "config", "composer")
	write := func(composerHome string) (bool, string) {
		t.Helper()
		t.Setenv("COMPOSER_HOME", composerHome)
		changed, err := WriteCustomContainerQuadlet("app", "/srv/app", 80)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(config.QuadletDir(), "lerd-custom-app.container"))
		if err != nil {
			t.Fatal(err)
		}
		return changed, string(data)
	}
	mounted := func(content, dir string) bool { return strings.Contains(content, "Volume="+dir+":"+dir+":rw\n") }

	write(shell)
	if _, got := write(""); !mounted(got, shell) || !mounted(got, fallback) {
		t.Errorf("a write without COMPOSER_HOME must keep the shell's home and add its own\n%s", got)
	}
	if changed, got := write(shell); changed {
		t.Errorf("the two writers must agree, or every write restarts the container\n%s", got)
	}
	if changed, got := write(shell + "/"); changed {
		t.Errorf("podman refuses the same directory mounted twice\n%s", got)
	}
	if err := os.RemoveAll(shell); err != nil {
		t.Fatal(err)
	}
	if _, got := write(""); mounted(got, shell) {
		t.Errorf("a home that is gone keeps the container from starting\n%s", got)
	}
	if err := os.Mkdir(shell, 0755); err != nil {
		t.Fatal(err)
	}
	if _, got := write(""); !mounted(got, shell) {
		t.Errorf("a home that came back, as on a drive plugged in again, must be mounted\n%s", got)
	}

	write(shell)
	if err := RemoveCustomContainerQuadlet("app"); err != nil {
		t.Fatal(err)
	}
	if _, got := write(""); mounted(got, shell) {
		t.Errorf("an unlinked site must not hand its composer home to the next one\n%s", got)
	}
}

// auth.json is readable by its owner alone, who is root in the container, and
// composer stops on one it cannot read. An image with its own user goes without.
func TestCustomComposerHomes_SkipsAnImageWithItsOwnUser(t *testing.T) {
	for user, want := range map[string]bool{"": true, "root": true, "0:0": true, "www-data": false, "1000:1000": false} {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		home := filepath.Join(t.TempDir(), "composer")
		t.Setenv("COMPOSER_HOME", home)
		stubCustomImageID(t, "sha256:aaa")
		stubCustomPHPProbe(t, true)
		imageUserFn = func(string) (string, error) { return user + "\n", nil }
		if got := customComposerHomes("app"); slices.Contains(got, home) != want {
			t.Errorf("image user %q: composer homes = %q, want mounted = %v", user, got, want)
		}

		// The answer holds while podman does not respond.
		stubCustomImageID(t, "")
		imageUserFn = func(string) (string, error) { return "", os.ErrDeadlineExceeded }
		if got := customComposerHomes("app"); slices.Contains(got, home) != want {
			t.Errorf("image user %q without podman: composer homes = %q, want mounted = %v", user, got, want)
		}
	}
}

// The Podman Machine sees only the trees shared with it, and a mount from
// anywhere else keeps the container from starting.
func TestCustomComposerHomes_SkipsAHomeTheMachineDoesNotSee(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	home := filepath.Join(t.TempDir(), "composer")
	t.Setenv("COMPOSER_HOME", home)
	stubCustomImageID(t, "sha256:aaa")
	stubCustomPHPProbe(t, true)
	orig := HostPathShared
	t.Cleanup(func() { HostPathShared = orig })
	HostPathShared = func(string) bool { return false }

	if got := customComposerHomes("app"); len(got) != 0 {
		t.Errorf("composer homes = %q, want none", got)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("a home that is not mounted was created: %v", err)
	}
}

// A refresh while podman does not answer must not take the mount away.
func TestCustomComposerHomes_KeepsLastAnswerWithoutPodman(t *testing.T) {
	for _, php := range []bool{true, false} {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		home := filepath.Join(t.TempDir(), "composer")
		t.Setenv("COMPOSER_HOME", home)
		stubCustomImageID(t, "sha256:aaa")
		stubCustomPHPProbe(t, php)
		CustomImageHasPHP("app")

		stubCustomImageID(t, "")
		if got := customComposerHomes("app"); slices.Contains(got, home) != php {
			t.Errorf("php %v: composer homes = %q", php, got)
		}
	}
}
