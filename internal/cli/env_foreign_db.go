package cli

import (
	"io"
	"maps"
	neturl "net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
)

// keepForeignDBFlag is what every `lerd env` lerd starts on its own carries. A run
// the user asked for, or one that is moving the database, goes without it.
const keepForeignDBFlag = "keep-foreign-db"

var envKeepForeignDB bool

// keptDB is the database connection a run leaves as the project has it.
type keptDB struct {
	host string
	keys []string
}

// foreignDBToKeep is the connection this run must not rewrite, nil when it may.
func foreignDBToKeep(dir string, keep bool) *keptDB {
	if !keep {
		return nil
	}
	host, foreign := config.ForeignDBHost(dir)
	if !foreign {
		return nil
	}
	return &keptDB{host: host, keys: connectionKeys(config.DBEnvBindingFor(dir))}
}

// declaredDBToKeep is foreignDBToKeep for the connection the env holds once the
// declared values are over it. A host they set decides: lerd-* is lerd's and any
// other is kept, while on loopback the login decides, read as before.
func declaredDBToKeep(dir string, keep bool, declared, env map[string]string) *keptDB {
	binding := config.DBEnvBindingFor(dir)
	keys := connectionKeys(binding)
	host := strings.TrimSpace(binding.Host(func(k string) string { return env[k] }))
	if !keep || config.ExternalDBServiceFor(dir) != nil || config.IsLoopbackHost(host) ||
		!slices.ContainsFunc(keys, func(k string) bool { _, ok := declared[k]; return ok }) {
		return foreignDBToKeep(dir, keep)
	}
	if host == "" || strings.HasPrefix(host, "lerd-") {
		return nil
	}
	return &keptDB{host: host, keys: keys}
}

// keptDBName is the database an automatic run leaves the project on. Such a run
// only follows where lerd's server is reached, so it renames no database.
func keptDBName(dir, fallback string, keep bool) string {
	if !keep {
		return fallback
	}
	if name := strings.Trim(config.DBEndpointFor(dir).Database, `"'`); name != "" {
		return name
	}
	return fallback
}

// connectionKeys are the env keys naming the server a project's database is on.
func connectionKeys(b config.DBEnvBinding) []string {
	return slices.DeleteFunc([]string{b.HostKey, b.URLKey}, func(k string) bool { return k == "" })
}

// writtenBy reports whether a service's vars would replace the kept connection.
func (k *keptDB) writtenBy(vars []string) bool {
	if k == nil {
		return false
	}
	return slices.ContainsFunc(vars, func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains(k.keys, key)
	})
}

// filledBy reports whether a service a project declares would take the place of
// the kept connection, a drop-in counting as the service it stands in for.
func (k *keptDB) filledBy(fw *config.Framework, svc config.ProjectService) bool {
	if k == nil {
		return false
	}
	role, ok := frameworkServiceRole(fw, &config.CustomService{Name: svc.Name, Preset: svc.Preset, Family: config.FamilyOfName(svc.Name)})
	return ok && k.writtenBy(fw.Env.Services[role].Vars)
}

// pinned adds the kept connection to the keys a run hands to no worktree: one
// that left the parent's server alone moves no checkout onto it either.
func (k *keptDB) pinned(fw *config.Framework, overrides map[string]string) map[string]string {
	if k == nil {
		return overrides
	}
	out := maps.Clone(overrides)
	if out == nil {
		out = map[string]string{}
	}
	for _, key := range worktreeDBConnectionKeys {
		out[key] = ""
	}
	if fw == nil {
		return out
	}
	for _, def := range fw.Env.Services {
		if !k.writtenBy(def.Vars) {
			continue
		}
		for _, kv := range def.Vars {
			key, _, _ := strings.Cut(kv, "=")
			out[key] = ""
		}
	}
	return out
}

// worktreeLerdDB moves a checkout on lerd's database to where lerd is now reached,
// its parent's connection being kept and so having nothing to hand on. Only the
// address moves: service, database, login and options stay the checkout's own.
func worktreeLerdDB(site *config.Site, fw *config.Framework, dir string, vals map[string]string) map[string]string {
	host := config.DBEndpointFor(dir).Host
	if fw == nil || host == "" {
		return nil
	}
	binding := config.DBEnvBindingFor(dir)
	for role, def := range fw.Env.Services {
		if !frameworkServiceDetected(def, vals) || !(&keptDB{keys: connectionKeys(binding)}).writtenBy(def.Vars) {
			continue
		}
		svc := config.DBServiceFor(dir, host)
		if svc == "" {
			svc = role
		}
		updates := map[string]string{}
		for _, kv := range frameworkVarsForAlternate(fw, role, &config.CustomService{Name: svc}) {
			k, v, _ := strings.Cut(kv, "=")
			if k == binding.HostKey || k == binding.URLKey || isPortKey(k) {
				updates[k] = v
			}
		}
		if usesLoopbackServices(site) {
			rewriteEnvForHostProxy(updates, loopbackServiceNames(map[string]bool{svc: true}, knownServices()))
		}
		if url, ok := updates[binding.URLKey]; ok {
			updates[binding.URLKey] = movedDBURL(writtenValue(dir, binding, vals), url)
		}
		maps.DeleteFunc(updates, func(k, v string) bool { return strings.Trim(vals[k], `"'`) == v })
		return updates
	}
	return nil
}

// writtenValue is a connection string as its env file spells it. The readers strip
// the quotes around a value, which one holding a quote of its own cannot lose.
func writtenValue(dir string, b config.DBEnvBinding, vals map[string]string) string {
	if b.Format != "" && b.Format != envfile.FormatDotenv {
		return vals[b.URLKey]
	}
	data, err := os.ReadFile(filepath.Join(dir, b.File))
	if err != nil {
		return vals[b.URLKey]
	}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == b.URLKey {
			return strings.TrimSpace(v)
		}
	}
	return vals[b.URLKey]
}

// movedDBURL is a connection string pointed at the server another one names. A PDO
// one holds no login, so it takes the other's whole and keeps the database.
func movedDBURL(own, target string) string {
	bare := strings.Trim(own, `"'`)
	scheme, rest, isURL := strings.Cut(bare, "://")
	t, err := neturl.Parse(target)
	if !isURL || err != nil {
		return config.DBURLWithName(target, config.DBNameInURL(own))
	}
	// By hand, since a rebuilt URL re-encodes a password the app reads as written.
	authority, tail := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, tail = rest[:i], rest[i:]
	}
	login := authority[:strings.LastIndex(authority, "@")+1]
	return strings.Replace(own, bare, scheme+"://"+login+t.Host+tail, 1)
}

// runLerdEnvKeepingDB is the `lerd env` behind a change lerd makes on its own.
func runLerdEnvKeepingDB(dir string) error {
	return runLerdEnvKeepingDBTo(dir, os.Stdout)
}

func runLerdEnvKeepingDBTo(dir string, out io.Writer) error {
	return runLerdEnvTo(dir, out, "--"+keepForeignDBFlag)
}

// announceEnvSweep names the sites whose env is about to be rewritten, and the
// ones whose database connection stays where it is.
func announceEnvSweep(sites []config.Site) {
	var names []string
	for _, s := range sites {
		if frameworkManagesEnv(s.Path) {
			names = append(names, s.Name)
		}
	}
	if len(names) > 0 {
		feedback.Note("rewriting .env for " + strings.Join(names, ", "))
	}
	announceKeptDBs(sites)
}

func announceKeptDBs(sites []config.Site) {
	var kept []string
	for _, s := range sites {
		if !frameworkManagesEnv(s.Path) {
			continue
		}
		if host, foreign := config.ForeignDBHost(s.Path); foreign {
			kept = append(kept, s.Name+" ("+host+")")
		}
		worktrees, _ := switchWorktreesFor(s.Path, s.PrimaryDomain())
		for _, wt := range worktrees {
			if host, foreign := config.ForeignDBHost(wt.Path); foreign {
				kept = append(kept, s.Name+"/"+wt.Branch+" ("+host+")")
			}
		}
	}
	if len(kept) > 0 {
		feedback.Note("keeping the database connection of " + strings.Join(kept, ", ") + ", it is not one of lerd's. Run `lerd env` in a site to move it to lerd")
	}
}

// keepPickedDrivers puts back a value a service was detected by when the run would
// swap it for another the same service accepts: mariadb for mysql moves no server,
// it only undoes the site's pick. A connection URL carries the address, which moves.
func keepPickedDrivers(fw *config.Framework, dir string, envMap, updates map[string]string) {
	address := connectionKeys(config.DBEnvBindingFor(dir))
	for _, def := range fw.Env.Services {
		for _, rule := range def.Detect {
			was, now := envMap[rule.Key], updates[rule.Key]
			if rule.ValuePrefix == "" || rule.Absent || now == "" || now == was || slices.Contains(address, rule.Key) {
				continue
			}
			if detectedBy(def.Detect, rule.Key, was) && detectedBy(def.Detect, rule.Key, now) {
				updates[rule.Key] = was
			}
		}
	}
}

func detectedBy(rules []config.FrameworkServiceDetect, key, value string) bool {
	return slices.ContainsFunc(rules, func(r config.FrameworkServiceDetect) bool {
		return r.Key == key && r.ValuePrefix != "" && strings.HasPrefix(value, r.ValuePrefix)
	})
}
