package envpass

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	phpDet "github.com/geodro/lerd/internal/php"
)

// Dropped returns the variables in environ that differ from dir's env file and
// that execArgs, the podman flags ahead of the container name, do not carry
// (#3206). Names the container must own (PATH, LERD_*) are left out.
func Dropped(dir string, environ, execArgs []string) []string {
	file := fileValues(dir)
	if len(file) == 0 {
		return nil
	}
	carried := carriedNames(execArgs)
	var out []string
	for _, e := range environ {
		name, value, _ := strings.Cut(e, "=")
		want, inFile := file[name]
		if !inFile || carried[name] || !nameRE.MatchString(name) || isDenied(name) {
			continue
		}
		if value != want {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// EnvDir is the project a command run in cwd answers to: the one script, the PHP
// file it runs, belongs to, else the one cwd does, else cwd itself. So
// `php ../artisan` loads the .env beside artisan whatever folder it starts in.
func EnvDir(cwd, script string) string {
	if script != "" {
		if !filepath.IsAbs(script) {
			script = filepath.Join(config.CanonicalPath(cwd), script)
		}
		if dir, ok := owner(filepath.Dir(script)); ok {
			return dir
		}
	}
	if dir, ok := owner(cwd); ok {
		return dir
	}
	return cwd
}

// owner is the project dir is in: the nearest folder up from it with an env file
// or .lerd.yaml of its own, going no higher than the registered site or worktree.
// Symlinks are resolved first: a site may be registered under another spelling.
func owner(dir string) (string, bool) {
	start := config.CanonicalPath(dir)
	root, registered := registeredRoot(start)
	home, _ := os.UserHomeDir()
	for cur := start; ; cur = filepath.Dir(cur) {
		if registered && config.SamePath(cur, root) {
			return root, true
		}
		// A stray ~/.env belongs to no project under it.
		if cur != start && config.SamePath(cur, home) {
			return "", false
		}
		if marksProject(cur) {
			return cur, true
		}
		if cur == filepath.Dir(cur) {
			return "", false
		}
	}
}

func registeredRoot(dir string) (string, bool) {
	if root := phpDet.ProjectRoot(dir); root != dir {
		return root, true
	}
	if _, _, ok := phpDet.WorktreeRootFor(dir); ok {
		return dir, true
	}
	_, err := config.FindSiteByPath(dir)
	return dir, err == nil
}

func marksProject(dir string) bool {
	rel, _ := config.EnvFileFor(dir)
	for _, name := range []string{".lerd.yaml", ".env", rel} {
		if name == "" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// fileValues reads the project's dotenv values, a declared .env.local over the
// .env under it. PHP config files are constants no shell variable overrides.
func fileValues(dir string) map[string]string {
	rel, format := config.EnvFileFor(dir)
	if format != "" && format != envfile.FormatDotenv {
		return nil
	}
	paths := []string{filepath.Join(dir, ".env")}
	if rel != "" && rel != ".env" {
		paths = append(paths, filepath.Join(dir, rel))
	}
	return envfile.LoadedValues(paths...)
}

func carriedNames(execArgs []string) map[string]bool {
	out := map[string]bool{}
	for i := 0; i+1 < len(execArgs); i++ {
		if execArgs[i] == "--env" {
			name, _, _ := strings.Cut(execArgs[i+1], "=")
			out[name] = true
			i++
		}
	}
	return out
}

// Assignment is what to put in front of a command to pass names as well as
// whatever environ already names, quoted when a glob would reach the shell.
func Assignment(environ, names []string) string {
	var list []string
	for _, p := range append(requested(environ), names...) {
		if patternRE.MatchString(p) {
			list = append(list, p)
		}
	}
	value := strings.Join(list, ",")
	if strings.ContainsAny(value, "*?") {
		value = `"` + value + `"`
	}
	return EnvVar + "=" + value
}
