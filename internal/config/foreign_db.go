package config

import (
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// ForeignDBHost is the database server a project's env names when it is not one
// lerd runs or has been told about. On loopback the login decides, not the port:
// a moved lerd service leaves its old port behind for the server that took it.
func ForeignDBHost(projectDir string) (string, bool) {
	if ExternalDBServiceFor(projectDir) != nil || onFileDB(projectDir) {
		return "", false
	}
	file, format := envFileOrSeed(projectDir)
	e := dbEndpointIn(projectDir, dbBindingsIn(frameworkFor(projectDir), file, format), file, format)
	e.Host = strings.Trim(strings.TrimSpace(e.Host), `"'`)
	if e.Host == "" || strings.HasPrefix(e.Host, "lerd-") {
		return "", false
	}
	if isLoopbackHost(e.Host) && hasLerdDBLogin(projectDir) {
		return "", false
	}
	if e.Port == "" {
		return e.Host, true
	}
	return net.JoinHostPort(e.Host, e.Port), true
}

// envFileOrSeed is the env file a project has, or the one `lerd env` will seed it
// from while it has none, which Symfony reads as its own in the meantime.
func envFileOrSeed(projectDir string) (file, format string) {
	file, format = EnvFileFor(projectDir)
	fw := frameworkFor(projectDir)
	if fw == nil || fw.Env.ExampleFile == "" {
		return file, format
	}
	if _, err := os.Stat(filepath.Join(projectDir, file)); os.IsNotExist(err) {
		return fw.Env.ExampleFile, format
	}
	return file, format
}

// onFileDB reports whether a project is on a file database, whose env can still
// hold the host of a server it has left.
func onFileDB(projectDir string) bool {
	file, format := envFileOrSeed(projectDir)
	vals := envfile.Values(filepath.Join(projectDir, file), format)
	if fw := frameworkFor(projectDir); fw != nil && fw.Env.SQLite != nil && DetectRulesMatch(fw.Env.SQLite.Detect, vals) {
		return true
	}
	return !serverDBDriver(vals["DB_CONNECTION"])
}

// hasLerdDBLogin reports whether a project's env logs in with what lerd writes for
// one of the databases its framework supports, or with the developer's own override.
// A definition naming no login leaves only the published port to go by.
func hasLerdDBLogin(projectDir string) bool {
	file, format := envFileOrSeed(projectDir)
	vals := envfile.Values(filepath.Join(projectDir, file), format)
	overrides := lerdLoginOverrides(projectDir, vals)
	declared := false
	blocks := lerdDBVars(projectDir)
	for _, vars := range blocks {
		matches, hasLogin := loginMatches(vars, vals, overrides)
		if matches {
			return true
		}
		declared = declared || hasLogin
	}
	if declared {
		return false
	}
	for service := range blocks {
		if _, external := ExternalDBHost(projectDir, service); !external {
			return true
		}
	}
	return false
}

// lerdLoginOverrides are the personal values that can set a login on lerd's server:
// the project's own, and its parent's, whose file never reaches a checkout. A file
// that names the server as well speaks for that one, so its login proves nothing.
func lerdLoginOverrides(projectDir string, vals map[string]string) []map[string]string {
	dirs := []string{projectDir}
	if parent, ok := ParentSiteForWorktreeDir(projectDir); ok {
		dirs = append(dirs, parent.Path)
	}
	file, format := envFileOrSeed(projectDir)
	binding := pickDBBinding(dbBindingsIn(frameworkFor(projectDir), file, format), vals)
	var out []map[string]string
	for _, dir := range dirs {
		overrides, external := envfile.ReadOverride(dir)
		_, host := overrides[binding.HostKey]
		_, url := overrides[binding.URLKey]
		if !host && !url && !anyDBService(external) {
			out = append(out, overrides)
		}
	}
	return out
}

func anyDBService(names map[string]bool) bool {
	for name := range names {
		if IsDBServiceName(name) {
			return true
		}
	}
	return false
}

// lerdDBVars is the env block lerd writes for each database a project may be on.
func lerdDBVars(projectDir string) map[string][]string {
	return lerdDBVarsOf(frameworkFor(projectDir))
}

// lerdDBVarsOf is lerdDBVars for a framework given by the caller.
func lerdDBVarsOf(fw *Framework) map[string][]string {
	out := map[string][]string{}
	if fw != nil {
		for name, def := range fw.Env.Services {
			if name != "sqlite" && IsDBServiceName(name) {
				out[name] = def.Vars
			}
		}
	}
	if len(out) == 0 {
		return map[string][]string{"mysql": DefaultPresetEnvVars("mysql"), "postgres": DefaultPresetEnvVars("postgres")}
	}
	return out
}

// loginMatches compares the user and password a vars block declares, as keys or
// inside a URL, with a project's values. hasLogin is whether it declares any.
func loginMatches(vars []string, vals map[string]string, overrides []map[string]string) (matches, hasLogin bool) {
	matches = true
	for _, kv := range vars {
		k, want, _ := strings.Cut(kv, "=")
		got := vals[k]
		upper := strings.ToUpper(k)
		known := []string{want}
		switch {
		case strings.Contains(want, "://"):
			got, known = urlLogin(got), []string{urlLogin(want)}
		case strings.Contains(upper, "USER"), strings.Contains(upper, "PASS"):
			for _, o := range overrides {
				if v, ok := o[k]; ok {
					known = append(known, v)
				}
			}
		default:
			continue
		}
		if !slices.ContainsFunc(known, func(v string) bool { return strings.Trim(v, `"'`) == strings.Trim(got, `"'`) }) {
			matches = false
		}
		hasLogin = true
	}
	return matches && hasLogin, hasLogin
}

func urlLogin(raw string) string {
	u, err := url.Parse(strings.Trim(raw, `"'`))
	if err != nil || u.User == nil {
		return ""
	}
	return u.User.String()
}

// ForeignDB is a database server a project's env names that is not lerd's.
type ForeignDB struct{ Host, Port, Engine, User, Database string }

// ForeignDBServer is ForeignDBHost with what it takes to add the server to lerd:
// the engine a framework's detect rules name, and the login's user.
func ForeignDBServer(projectDir string) (ForeignDB, bool) {
	if _, foreign := ForeignDBHost(projectDir); !foreign {
		return ForeignDB{}, false
	}
	e := DBEndpointFor(projectDir)
	db := ForeignDB{Host: strings.Trim(strings.TrimSpace(e.Host), `"'`), Port: strings.Trim(e.Port, `"'`), Database: strings.Trim(e.Database, `"'`)}
	file, format := EnvFileFor(projectDir)
	vals := envfile.Values(filepath.Join(projectDir, file), format)
	fw := frameworkFor(projectDir)
	if fw == nil {
		return db, true
	}
	for _, name := range slices.Sorted(maps.Keys(fw.Env.Services)) {
		def := fw.Env.Services[name]
		if name == "sqlite" || !IsDBServiceName(name) || len(def.Detect) == 0 || !DetectRulesMatch(def.Detect, vals) {
			continue
		}
		db.Engine = name
		if db.Port == "" {
			db.Port = effectivePort(name, DBEndpoint{})
		}
		db.User = declaredUser(def.Vars, vals)
		break
	}
	return db, true
}

// declaredUser is the user a project logs in with, under the key a vars block
// keeps it in or inside its connection URL.
func declaredUser(vars []string, vals map[string]string) string {
	for _, kv := range vars {
		k, want, _ := strings.Cut(kv, "=")
		got := strings.Trim(vals[k], `"'`)
		if strings.Contains(want, "://") {
			if u, err := url.Parse(got); err == nil && u.User != nil {
				return u.User.Username()
			}
		}
		if strings.Contains(strings.ToUpper(k), "USER") {
			return got
		}
	}
	return ""
}
