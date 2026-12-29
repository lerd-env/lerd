package envpass

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// TestMain keeps project lookups off the developer's own site registry.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "envpass")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	os.Setenv("XDG_DATA_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestDropped(t *testing.T) {
	const env = `# DB_HOST=commented
APP_NAME=Shop
DB_CONNECTION=mysql
QUOTED="two words"
MAIL_FROM_NAME="${APP_NAME}"
APP_ENV=local # default
export EXPORTED=file
TITLE="Shop #1"
PATH=/file/bin
LERD_SITE=file
`
	tests := []struct {
		name     string
		environ  []string
		execArgs []string
		want     []string
	}{
		{"override is reported", []string{"DB_CONNECTION=sqlite"}, nil, []string{"DB_CONNECTION"}},
		{"emptied is reported", []string{"DB_CONNECTION="}, nil, []string{"DB_CONNECTION"}},
		{"sorted", []string{"DB_CONNECTION=sqlite", "APP_NAME=x"}, nil, []string{"APP_NAME", "DB_CONNECTION"}},
		{"export line", []string{"EXPORTED=shell"}, nil, []string{"EXPORTED"}},
		{"same value", []string{"DB_CONNECTION=mysql", "QUOTED=two words"}, nil, nil},
		{"same once expanded", []string{"MAIL_FROM_NAME=Shop"}, nil, nil},
		{"differs once expanded", []string{"MAIL_FROM_NAME=Other"}, nil, []string{"MAIL_FROM_NAME"}},
		{"inline comment", []string{"APP_ENV=local"}, nil, nil},
		{"differs before a comment", []string{"APP_ENV=testing"}, nil, []string{"APP_ENV"}},
		{"hash inside quotes", []string{"TITLE=Shop"}, nil, []string{"TITLE"}},
		{"not in the file", []string{"DB_HOST=db", "EDITOR=vim"}, nil, nil},
		{"forwarded by name", []string{"DB_CONNECTION=sqlite"}, []string{"exec", "--env", "DB_CONNECTION"}, nil},
		{"set by lerd", []string{"DB_CONNECTION=sqlite"}, []string{"--env", "DB_CONNECTION=pgsql"}, nil},
		{"container's own", []string{"PATH=/bin", "LERD_SITE=x"}, nil, nil},
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Dropped(dir, tt.environ, tt.execArgs); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Dropped() = %v, want %v", got, tt.want)
			}
		})
	}
	if got := Dropped(t.TempDir(), []string{"DB_CONNECTION=sqlite"}, nil); got != nil {
		t.Errorf("without an env file: Dropped() = %v, want none", got)
	}
}

func TestDroppedCircularReferenceEnds(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=${B}\nB=${A}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Dropped(dir, []string{"A=1"}, nil); !reflect.DeepEqual(got, []string{"A"}) {
		t.Errorf("Dropped() = %v, want [A]", got)
	}
}

func TestDroppedFromSubdirectory(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "app", "Models")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".env", "DB_CONNECTION=mysql\n")
	if err := config.AddSite(config.Site{Name: "shop", Path: root, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	environ := []string{"DB_CONNECTION=sqlite"}
	if got := Dropped(EnvDir(sub, ""), environ, Args(sub, environ)); !reflect.DeepEqual(got, []string{"DB_CONNECTION"}) {
		t.Errorf("Dropped() = %v, want [DB_CONNECTION]", got)
	}

	write(".lerd.yaml", "env_passthrough:\n  - DB_*\n")
	if got := Dropped(EnvDir(sub, ""), environ, Args(sub, environ)); got != nil {
		t.Errorf("declared in the project: Dropped() = %v, want none", got)
	}
}

func TestAssignmentKeepsWhatIsAlreadyNamed(t *testing.T) {
	names := []string{"DB_CONNECTION"}
	for given, want := range map[string]string{
		"":                 "LERD_PASSTHROUGH_ENV=DB_CONNECTION",
		"APP_KEY":          "LERD_PASSTHROUGH_ENV=APP_KEY,DB_CONNECTION",
		"APP_KEY STRIPE_*": `LERD_PASSTHROUGH_ENV="APP_KEY,STRIPE_*,DB_CONNECTION"`,
		"$(reboot)":        "LERD_PASSTHROUGH_ENV=DB_CONNECTION",
	} {
		if got := Assignment([]string{EnvVar + "=" + given}, names); got != want {
			t.Errorf("Assignment(%q) = %s, want %s", given, got, want)
		}
	}
}

func TestEnvDir(t *testing.T) {
	home := realTempDir(t)
	t.Setenv("HOME", home)
	site, bare := filepath.Join(home, "site"), filepath.Join(home, "bare")
	nested := filepath.Join(site, "packages", "app")
	for _, d := range []string{filepath.Join(site, "app"), filepath.Join(site, "vendor", "bin"), filepath.Join(nested, "vendor", "bin"), bare} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{home, site, nested} {
		if err := os.WriteFile(filepath.Join(d, ".env"), []byte("DB_CONNECTION=mysql\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct{ name, cwd, script, want string }{
		{"project root", site, "artisan", site},
		{"subfolder", filepath.Join(site, "app"), "", site},
		{"subfolder, script above", filepath.Join(site, "app"), "../artisan", site},
		{"nested project's own", nested, "artisan", nested},
		{"nested project, outer script", nested, "../../artisan", site},
		{"nested project's vendor binary", nested, "vendor/bin/pest", nested},
		{"from another folder", bare, filepath.Join(site, "artisan"), site},
		{"tool outside any project", site, "/usr/local/bin/composer", site},
		{"stray home file is no project's", bare, "", bare},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EnvDir(tt.cwd, tt.script); got != tt.want {
				t.Errorf("EnvDir(%q, %q) = %q, want %q", tt.cwd, tt.script, got, tt.want)
			}
		})
	}
}

// A child project, whatever it lacks, never takes the parent's .env or the
// names the parent forwards.
func TestChildProjectKeepsOutOfItsParent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent := realTempDir(t)
	files := map[string]string{
		".env":              "DB_HOST=mysql\n",
		".lerd.yaml":        "env_passthrough:\n  - DB_*\n",
		"empty/.env":        "",
		"config/.lerd.yaml": "php_version: \"8.4\"\n",
		"registered/a.php":  "<?php\n",
		"plain/a.php":       "<?php\n",
	}
	for name, body := range files {
		p := filepath.Join(parent, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, dir := range map[string]string{"parent": parent, "registered": filepath.Join(parent, "registered")} {
		if err := config.AddSite(config.Site{Name: name, Path: dir, Domains: []string{name + ".test"}}); err != nil {
			t.Fatal(err)
		}
	}
	environ := []string{"DB_HOST=elsewhere"}
	for _, child := range []string{"empty", "config", "registered"} {
		dir := filepath.Join(parent, child)
		for from, env := range map[string]string{"inside": EnvDir(dir, "a.php"), "another folder": EnvDir(t.TempDir(), filepath.Join(dir, "a.php"))} {
			if env != dir {
				t.Errorf("%s from %s: EnvDir() = %q, want the child itself", child, from, env)
			}
		}
		if got := Args(dir, environ); len(got) != 0 {
			t.Errorf("%s: the parent's names are forwarded: %v", child, got)
		}
		if got := Dropped(EnvDir(dir, ""), environ, nil); got != nil {
			t.Errorf("%s: compared against the parent's .env: %v", child, got)
		}
	}
	// A plain subfolder is still the parent's.
	if got := Args(filepath.Join(parent, "plain"), environ); !reflect.DeepEqual(got, []string{"--env", "DB_HOST"}) {
		t.Errorf("plain subfolder: Args() = %v, want the parent's DB_HOST", got)
	}
}

// realTempDir is a temp folder with no symlink in its path, which macOS has.
func realTempDir(t *testing.T) string {
	t.Helper()
	return config.CanonicalPath(t.TempDir())
}

// On ostree systems /home is a link to /var/home, so a site and the folder a
// command starts in can be spelled differently.
func TestChildProjectBehindASymlink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	base := realTempDir(t)
	parent, child := filepath.Join(base, "real", "parent"), filepath.Join(base, "real", "parent", "child")
	if err := os.MkdirAll(filepath.Join(child, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".env": "DB_HOST=mysql\n", ".lerd.yaml": "env_passthrough:\n  - DB_*\n"} {
		if err := os.WriteFile(filepath.Join(parent, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"link": "real", "shortcut": filepath.Join("real", "parent", "child", "app")} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(base, "link", "parent", "child")
	environ := []string{"DB_HOST=elsewhere"}
	for _, registered := range []string{child, linked} {
		if err := config.AddSite(config.Site{Name: "child", Path: registered, Domains: []string{"child.test"}}); err != nil {
			t.Fatal(err)
		}
		for _, from := range []string{child, linked, filepath.Join(child, "app"), filepath.Join(linked, "app"), filepath.Join(base, "shortcut")} {
			if got := EnvDir(from, ""); !config.SamePath(got, child) {
				t.Errorf("registered as %s: EnvDir(%q) = %q, want the child", registered, from, got)
			}
			if got := Args(from, environ); len(got) != 0 {
				t.Errorf("registered as %s: %q gets the parent's names: %v", registered, from, got)
			}
		}
	}
}
