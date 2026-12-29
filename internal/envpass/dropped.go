package envpass

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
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

// EnvDir is the directory whose env file a command run in cwd loads: the nearest
// one up from script, the PHP file it runs, or from cwd with no script or no
// file above it. So `php ../artisan` answers to the project artisan is in.
func EnvDir(cwd, script string) string {
	starts := []string{cwd}
	if script != "" {
		if !filepath.IsAbs(script) {
			script = filepath.Join(cwd, script)
		}
		starts = []string{filepath.Dir(script), cwd}
	}
	home, _ := os.UserHomeDir()
	for _, start := range starts {
		for dir := filepath.Clean(start); ; dir = filepath.Dir(dir) {
			// A stray ~/.env belongs to no project under it.
			if dir != start && dir == home {
				break
			}
			if len(fileValues(dir)) > 0 {
				return dir
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return cwd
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
