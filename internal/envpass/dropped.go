package envpass

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
)

// refRE matches the ${NAME} references dotenv expands inside a value.
var refRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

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
		raw, inFile := file[name]
		if !inFile || carried[name] || !nameRE.MatchString(name) || isDenied(name) {
			continue
		}
		if !sameValue(value, raw, file) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// fileValues reads the project's dotenv values, a declared .env.local over the
// .env under it. PHP config files are constants no shell variable overrides.
func fileValues(dir string) map[string]string {
	rel, format := config.EnvFileFor(dir)
	if format != "" && format != envfile.FormatDotenv {
		return nil
	}
	out := map[string]string{}
	for _, f := range []string{".env", rel} {
		for k, v := range envfile.ReadValues(filepath.Join(dir, f)) {
			out[strings.TrimSpace(strings.TrimPrefix(k, "export "))] = v
		}
	}
	return out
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

// sameValue compares a shell value with a raw file one the way dotenv would
// load it, so a shell that sourced the same file is not reported.
func sameValue(shell, raw string, file map[string]string) bool {
	expanded := expand(raw, file)
	if shell == raw || shell == expanded {
		return true
	}
	// The reader keeps an inline comment, which dotenv drops.
	bare, _, commented := strings.Cut(expanded, " #")
	return commented && shell == strings.Trim(strings.TrimSpace(bare), `"'`)
}

// expand resolves references against the file, a few levels deep so that two
// values naming each other still end.
func expand(v string, file map[string]string) string {
	for i := 0; i < 5 && refRE.MatchString(v); i++ {
		v = refRE.ReplaceAllStringFunc(v, func(ref string) string {
			return file[ref[2:len(ref)-1]]
		})
	}
	return v
}
