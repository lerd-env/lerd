package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Console commands, both the user's (lerd artisan …) and the ones lerd env runs
// itself, must carry LERD_SITE, or the prepend cannot pick the site's provided
// env and artisan runs without its secrets.
func TestConsoleCmdArgs_CarriesLerdSite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	site := config.Site{Name: "app", Path: t.TempDir()}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site}}); err != nil {
		t.Fatalf("SaveSites: %v", err)
	}
	for name, args := range map[string][]string{
		"lerd console":        consoleCmdArgs(site.Path, "lerd-php85-fpm", "artisan", false, []string{"about"}, nil),
		"lerd env's own runs": consoleExecArgs(site.Path, "8.5", "artisan", "key:generate"),
	} {
		if !hasEnvArg(args, "LERD_SITE=app") {
			t.Errorf("%s exec is missing --env LERD_SITE=app: %v", name, args)
		}
	}
}

func hasEnvArg(args []string, want string) bool {
	for i, a := range args {
		if a == want && i > 0 && args[i-1] == "--env" {
			return true
		}
	}
	return false
}

func TestValidProvidedEnvSite(t *testing.T) {
	for name, want := range map[string]bool{
		"app": true, "my-app.v2_x": true, "": false, "..": false, "a/b": false,
		"a b": false, "a;rm -rf /": false, "a'b": false, "a$(x)": false,
	} {
		if got := validProvidedEnvSite(name); got != want {
			t.Errorf("validProvidedEnvSite(%q) = %v, want %v", name, got, want)
		}
	}
}

// The macOS VM scripts write through sudo into the VM's tmpfs, owner-only,
// atomically, with the values on stdin and never in the command line.
func TestProvidedEnvVMScripts(t *testing.T) {
	args := providedEnvSSHArgs("lerd", providedEnvWriteScript("app"))
	if strings.Join(args[:3], " ") != "machine ssh lerd" || len(args) != 4 {
		t.Fatalf("ssh args = %v", args)
	}
	write := args[3]
	for _, want := range []string{"sudo sh -c '", "umask 077", "mkdir -p /run/lerd/env", "cat > /run/lerd/env/.provided-app", "mv /run/lerd/env/.provided-app /run/lerd/env/app.env"} {
		if !strings.Contains(write, want) {
			t.Errorf("write script %q is missing %q", write, want)
		}
	}
	if got := providedEnvRemoveScript("app"); got != "sudo rm -f /run/lerd/env/app.env" {
		t.Errorf("remove script = %q", got)
	}
	if got := providedEnvListScript(); got != "sudo ls /run/lerd/env 2>/dev/null || true" {
		t.Errorf("list script = %q", got)
	}
	if got := providedEnvMkdirScript(); got != "sudo sh -c 'umask 077; mkdir -p /run/lerd/env'" {
		t.Errorf("mkdir script = %q", got)
	}
}

// A .lerd.yaml that does not parse must stop the refresh with its error, not
// read as "no provider" and silently drop the site's secrets.
func TestRefreshProvidedEnv_BrokenProjectConfigFailsLoudly(t *testing.T) {
	site := config.Site{Name: "app", Path: t.TempDir()}
	broken := "env_provider: printf 'A=1\n\tB=2\n'\n"
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	err := refreshProvidedEnv(site, false)
	if err == nil || !strings.Contains(err.Error(), ".lerd.yaml") {
		t.Errorf("err = %v, want a .lerd.yaml parse error", err)
	}
}

// On Bazzite $HOME is /home/<user>, a symlink to /var/home/<user>, and the PHP
// containers mount both spellings separately, so a CLI run from the $HOME
// spelling never resolves to the stored path. The header names both.
func TestProvidedEnvHeader_namesTheHomeSpellingWhenHomeIsASymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "var", "home")
	site := filepath.Join(real, "Projects", "app")
	if err := os.MkdirAll(site, 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	got := string(providedEnvHeader(siteEnvRoots(config.Site{Name: "app", Path: config.CanonicalPath(site), Domains: []string{"app.test"}})...))
	for _, want := range []string{
		"#lerd-root=" + config.CanonicalPath(site) + "\n",
		"#lerd-root=" + filepath.Join(home, "Projects", "app") + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("header %q is missing %q", got, want)
		}
	}
}

// With $HOME already the resolved /var/home/<user>, the containers still mount
// /home/<user> when it leads there, so the header must name that spelling too.
func TestProvidedEnvHeader_namesEveryHomeSpellingTheContainersMount(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "var", "home", "me")
	site := filepath.Join(real, "Projects", "app")
	if err := os.MkdirAll(site, 0755); err != nil {
		t.Fatal(err)
	}
	homeRoot := filepath.Join(root, "home")
	if err := os.MkdirAll(homeRoot, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(homeRoot, "me")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", real)
	prev := homeSpellingsFn
	homeSpellingsFn = func(home string) []string { return config.HomeSpellingsUnder(home, homeRoot) }
	t.Cleanup(func() { homeSpellingsFn = prev })

	got := string(providedEnvHeader(siteEnvRoots(config.Site{Name: "app", Path: config.CanonicalPath(site), Domains: []string{"app.test"}})...))
	want := "#lerd-root=" + filepath.Join(homeRoot, "me", "Projects", "app") + "\n"
	if !strings.Contains(got, want) {
		t.Errorf("header %q is missing %q", got, want)
	}
}

// wp-cli's phar lives outside every project, so the header names lerd's tool
// directory, after the roots, for the prepend to tell it from any other script.
func TestProvidedEnvHeader_namesLerdsToolDirAfterTheRoots(t *testing.T) {
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", data)
	site := config.CanonicalPath(t.TempDir())

	got := string(providedEnvHeader(siteEnvRoots(config.Site{Name: "app", Path: site, Domains: []string{"app.test"}})...))
	want := "#lerd-tools=" + filepath.Join(data, "lerd", "phars") + "\n"
	if !strings.HasPrefix(got, "#lerd-root="+site+"\n") || !strings.HasSuffix(got, want) {
		t.Errorf("header = %q, want the root first and %q last", got, want)
	}
}

// The VM sweep removes only the site's instance files that keep does not name,
// run here through a real shell against a stand-in directory.
func TestProvidedEnvDropInstancesScript(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"app.env", "app@eu.env", "app@gone.env", "other@eu.env"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := providedEnvDropInstancesScript("app", []string{"app@eu"})
	inner := strings.TrimSuffix(strings.TrimPrefix(script, "sudo sh -c '"), "'")
	inner = strings.Replace(inner, "/run/lerd/env", dir, 1)
	if out, err := exec.Command("/bin/sh", "-c", inner).CombinedOutput(); err != nil {
		t.Fatalf("script: %v: %s", err, out)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := "app.env app@eu.env other@eu.env"; strings.Join(left, " ") != want {
		t.Errorf("left %v, want %s", left, want)
	}
	if !hasStaleInstanceEnv([]string{"app.env", "app@gone.env"}, "app", []string{"app@eu"}) || hasStaleInstanceEnv([]string{"app.env", "app@eu.env", "apple@x.env"}, "app", []string{"app@eu"}) {
		t.Error("hasStaleInstanceEnv misjudged the listing")
	}
}
