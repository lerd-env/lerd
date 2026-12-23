package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// updateProjectConfig loads .lerd.yaml, applies fn, and saves.
// No-op if .lerd.yaml does not exist.
func updateProjectConfig(dir string, fn func(*ProjectConfig)) error {
	path := filepath.Join(dir, ".lerd.yaml")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	fn(cfg)
	return SaveProjectConfig(dir, cfg)
}

// SetProjectSecured records HTTPS in .lerd.yaml. Securing creates the file when
// the project has none, since a later link reads HTTPS only from here once the
// registry entry is gone; unsecuring is the default and creates nothing.
func SetProjectSecured(dir string, secured bool) error {
	if !secured {
		return updateProjectConfig(dir, func(cfg *ProjectConfig) {
			cfg.Secured = false
		})
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	cfg.Secured = true
	return SaveProjectConfig(dir, cfg)
}

// SetProjectPHPVersion updates php_version. No-op if .lerd.yaml does not exist.
func SetProjectPHPVersion(dir string, version string) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.PHPVersion = version
	})
}

// SetProjectNodeVersion updates node_version. No-op if .lerd.yaml does not exist.
func SetProjectNodeVersion(dir string, version string) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.NodeVersion = version
	})
}

// StripeUpdate is a change to a project's Stripe listener settings. An empty
// string or nil pointer leaves the field untouched; a pointer to an empty value
// clears it.
type StripeUpdate struct {
	Path         string
	SecretEnvKey string
	ThinEvents   *[]string
	ThinPath     *string
}

// SetProjectStripe writes the Stripe listener settings to .lerd.yaml, creating
// it if needed. The result is checked as a whole first, and an update that
// changes nothing writes nothing.
func SetProjectStripe(dir string, u StripeUpdate) error {
	if u == (StripeUpdate{}) {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	var current StripeConfig
	if cfg.Stripe != nil {
		current = *cfg.Stripe
	}
	next := current
	if u.Path != "" {
		if next.Path, err = updatedStripePath(current.Path, u.Path); err != nil {
			return err
		}
	}
	if u.SecretEnvKey != "" {
		next.SecretEnvKey = u.SecretEnvKey
	}
	if u.ThinEvents != nil {
		next.ThinEvents = *u.ThinEvents
		if len(next.ThinEvents) == 0 {
			// A thin route means nothing without events to send there.
			next.ThinEvents, next.ThinPath = nil, ""
		}
	}
	if u.ThinPath != nil {
		if next.ThinPath, err = updatedStripePath(current.ThinPath, *u.ThinPath); err != nil {
			return err
		}
	}
	if err := next.validateThin(); err != nil {
		return err
	}
	if reflect.DeepEqual(next, current) {
		return nil
	}
	local, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return err
	}
	localStripe := mappingValue(local, "stripe")
	if err := refuseLocalStripeChange(localStripe, current, next); err != nil {
		return err
	}
	cfg.Stripe = &next
	// With a local section the save merges field by field and drops an empty
	// section itself; a nil one would put the committed section back whole.
	if localStripe == nil && reflect.DeepEqual(next, StripeConfig{}) {
		cfg.Stripe = nil
	}
	return SaveProjectConfig(dir, cfg)
}

// updatedStripePath validates a new route, keeping the stored spelling when the
// two differ only in the leading slash, which is not a change.
func updatedStripePath(current, path string) (string, error) {
	validated, err := ValidateStripeWebhookPath(path)
	if err == nil && current != "" && validated == ensureLeadingSlash(current) {
		return current, nil
	}
	return validated, err
}

// refuseLocalStripeChange refuses a change to a field the local override file
// sets: the file wins on the next read, so what was checked here would not be
// what the listener gets.
func refuseLocalStripeChange(local *yaml.Node, current, next StripeConfig) error {
	for _, f := range []struct {
		key     string
		changed bool
	}{
		{"path", next.Path != current.Path},
		{"secret_env_key", next.SecretEnvKey != current.SecretEnvKey},
		{"thin_events", !slices.Equal(next.ThinEvents, current.ThinEvents)},
		{"thin_path", next.ThinPath != current.ThinPath},
	} {
		if f.changed && mappingValue(local, f.key) != nil {
			return LocalOverrideRefusal("stripe." + f.key)
		}
	}
	return nil
}

// SetProjectStripeProjectName pins the Stripe CLI project a listener signs in
// with, in .lerd.local.yaml since the login is this developer's, not the
// team's. An empty name clears it, switching back to the .env secret.
func SetProjectStripeProjectName(dir, name string) error {
	if err := ValidateStripeProjectName(name); err != nil {
		return err
	}
	value := &name
	if name == "" {
		value = nil
		// A committed name would show through a removed field, so blank it.
		if committed, err := loadMapping(filepath.Join(dir, ".lerd.yaml")); err == nil &&
			mappingValue(mappingValue(committed, "stripe"), "project_name") != nil {
			value = &name
		}
	}
	err := setLocalOverrideField(dir, "stripe", "project_name", value)
	invalidateProjectConfigCache(dir)
	return err
}

// SetProjectWorkerReload opts the named worker into or out of auto-reload mode
// (restart on file changes) for the project, persisting to .lerd.yaml. Enabling
// creates .lerd.yaml when it does not exist yet, so the preference survives
// rather than silently no-op'ing. Disabling on a project with no .lerd.yaml is
// a no-op: the worker is already in standard mode, so no file is created.
func SetProjectWorkerReload(dir, name string, enabled bool) error {
	if !enabled {
		return updateProjectConfig(dir, func(cfg *ProjectConfig) {
			cfg.ReloadWorkers = removeWorkerName(cfg.ReloadWorkers, name)
		})
	}

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if cfg.ReloadsWorker(name) {
		return nil
	}
	cfg.ReloadWorkers = append(cfg.ReloadWorkers, name)
	return SaveProjectConfig(dir, cfg)
}

// removeWorkerName returns names with every occurrence of name removed, reusing
// the backing array (the caller's slice is a fresh clone from LoadProjectConfig).
func removeWorkerName(names []string, name string) []string {
	return slices.DeleteFunc(names, func(w string) bool { return w == name })
}

// SetProjectWorkerOptions persists the values for a worker's tune_command
// placeholders, replacing whatever that worker had. Empty values drop the
// worker's entry. Setting creates .lerd.yaml when it does not exist, so the
// options survive a restart the way the flags that produced them could not;
// clearing on a project with no file is a no-op, since there is nothing to
// forget.
func SetProjectWorkerOptions(dir, name string, values map[string]string) error {
	if len(values) == 0 {
		return updateProjectConfig(dir, func(cfg *ProjectConfig) {
			delete(cfg.WorkerOptions, name)
			if len(cfg.WorkerOptions) == 0 {
				cfg.WorkerOptions = nil
			}
		})
	}

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if cfg == nil {
		cfg = &ProjectConfig{}
	}
	if cfg.WorkerOptions == nil {
		cfg.WorkerOptions = make(map[string]map[string]string)
	}
	opts := make(map[string]string, len(values))
	for k, v := range values {
		opts[k] = v
	}
	cfg.WorkerOptions[name] = opts
	return SaveProjectConfig(dir, cfg)
}

// SetProjectDomains replaces the domains list. No-op if .lerd.yaml does not exist.
func SetProjectDomains(dir string, domains []string) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.Domains = domains
	})
}

// SyncProjectDomains merges fullDomains (stripping the TLD suffix) with any
// existing .lerd.yaml domains, deduplicating case-insensitively. Registered
// domains come first; pre-existing entries not in the registered list are
// appended (conflict-filtered domains preserved for self-healing).
// No-op if .lerd.yaml does not exist.
func SyncProjectDomains(dir string, fullDomains []string, tld string) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		seen := make(map[string]bool)
		var names []string
		for _, d := range fullDomains {
			key := ProjectDomainKey(d, tld)
			if !seen[key] {
				names = append(names, key)
				seen[key] = true
			}
		}
		for _, d := range cfg.Domains {
			// Entries a project wrote itself may carry the TLD, so main.test and
			// main are one domain and must not both survive the merge.
			if key := ProjectDomainKey(d, tld); !seen[key] {
				names = append(names, d)
				seen[key] = true
			}
		}
		cfg.Domains = names
	})
}

// ProjectDomainKey normalises a domain to the spelling .lerd.yaml stores, which
// is lowercase and without the TLD. Both the registry's full domains and the
// project's own entries are compared through it.
func ProjectDomainKey(domain, tld string) string {
	return strings.TrimSuffix(strings.ToLower(domain), "."+tld)
}

// ReplaceProjectDomain syncs the registry domains into .lerd.yaml (preserving
// conflict-filtered extras via SyncProjectDomains) and then drops oldDomain when
// it is no longer one of the site's domains. Use this on a rename or removal so
// the replaced domain isn't left behind to re-register on a future link;
// SyncProjectDomains alone merges and would re-append it. oldDomain is the full
// domain (with TLD). No-op if .lerd.yaml does not exist.
func ReplaceProjectDomain(dir string, fullDomains []string, oldDomain, tld string) error {
	if err := SyncProjectDomains(dir, fullDomains, tld); err != nil {
		return err
	}
	if oldDomain == "" {
		return nil
	}
	stripped := ProjectDomainKey(oldDomain, tld)
	for _, d := range fullDomains {
		if ProjectDomainKey(d, tld) == stripped {
			return nil // still a current domain, keep it
		}
	}
	return RemoveProjectDomain(dir, stripped, tld)
}

// RemoveProjectDomain removes a single domain, matching whichever spelling the
// file used for it. No-op if .lerd.yaml does not exist.
func RemoveProjectDomain(dir, domain, tld string) error {
	key := ProjectDomainKey(domain, tld)
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		var kept []string
		for _, d := range cfg.Domains {
			if ProjectDomainKey(d, tld) != key {
				kept = append(kept, d)
			}
		}
		cfg.Domains = kept
	})
}

// SetProjectRuntime updates runtime and runtime_worker. No-op if .lerd.yaml
// does not exist. Passing an empty runtime clears both fields.
func SetProjectRuntime(dir, runtime string, worker bool) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.Runtime = runtime
		cfg.RuntimeWorker = worker && runtime != ""
	})
}

// SetProjectJSRuntime pins the JavaScript runtime ("bun" or "node") in
// .lerd.yaml, preserving every other field (notably node_version). Unlike
// updateProjectConfig it creates .lerd.yaml when missing so the toggle persists
// for sites that never had one. Passing "" clears the pin (back to autodetect).
func SetProjectJSRuntime(dir, runtime string) error {
	cfg := &ProjectConfig{}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err == nil {
		loaded, lerr := LoadProjectConfig(dir)
		if lerr != nil {
			return lerr
		}
		cfg = loaded
	}
	cfg.JSRuntime = runtime
	return SaveProjectConfig(dir, cfg)
}

// SetProjectFrameworkVersion updates framework_version. No-op if .lerd.yaml
// does not exist or the version hasn't changed.
func SetProjectFrameworkVersion(dir string, version string) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.FrameworkVersion = version
	})
}

// SyncProjectFrameworkVersion repins framework_version to the version composer
// actually reports. Call it from the commands that own .lerd.yaml: resolving a
// framework must not write to the project, or every vhost render and dashboard
// poll would rewrite a file the user has committed.
func SyncProjectFrameworkVersion(name, dir string) error {
	detected := DetectMajorVersion(dir, name)
	if detected == "" {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil || cfg == nil || cfg.FrameworkVersion == "" || cfg.FrameworkVersion == detected {
		return nil
	}
	return SetProjectFrameworkVersion(dir, detected)
}

// AddProjectServices appends the services not already listed to .lerd.yaml,
// creating the file when it is missing. Read-modify-write, so it cannot clobber
// the fields another writer persisted earlier in the same command.
func AddProjectServices(dir string, svcs []ProjectService) error {
	if len(svcs) == 0 {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if cfg == nil {
		cfg = &ProjectConfig{}
	}
	have := make(map[string]bool, len(cfg.Services))
	for _, s := range cfg.Services {
		have[s.Name] = true
	}
	added := false
	for _, s := range svcs {
		if have[s.Name] {
			continue
		}
		cfg.Services = append(cfg.Services, s)
		have[s.Name] = true
		added = true
	}
	if !added {
		return nil
	}
	return SaveProjectConfig(dir, cfg)
}

// RemoveProjectService drops a service from .lerd.yaml. It fails when the
// service is not listed there, including when the file is missing.
func RemoveProjectService(dir, name string) error {
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if cfg == nil {
		return fmt.Errorf("%s is not listed in .lerd.yaml", name)
	}
	i := slices.IndexFunc(cfg.Services, func(s ProjectService) bool { return s.Name == name })
	if i < 0 {
		return fmt.Errorf("%s is not listed in .lerd.yaml", name)
	}
	cfg.Services = slices.Delete(cfg.Services, i, i+1)
	return SaveProjectConfig(dir, cfg)
}

// SetProjectFrameworkDef replaces the embedded framework definition.
// No-op if .lerd.yaml does not exist.
func SetProjectFrameworkDef(dir string, def *Framework) error {
	return updateProjectConfig(dir, func(cfg *ProjectConfig) {
		cfg.FrameworkDef = def
	})
}

// SetProjectCustomWorker adds or replaces a custom worker entry.
func SetProjectCustomWorker(dir string, name string, w FrameworkWorker) error {
	// Creates .lerd.yaml when missing: the file is the worker's only home.
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if cfg.CustomWorkers == nil {
		cfg.CustomWorkers = make(map[string]FrameworkWorker)
	}
	cfg.CustomWorkers[name] = w
	return SaveProjectConfig(dir, cfg)
}

// RemoveProjectCustomWorker deletes a custom worker by name.
// No-op if .lerd.yaml does not exist. Returns an error if the worker is not found.
func RemoveProjectCustomWorker(dir string, name string) error {
	path := filepath.Join(dir, ".lerd.yaml")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	if _, exists := cfg.CustomWorkers[name]; !exists {
		return &WorkerNotFoundError{Name: name}
	}
	delete(cfg.CustomWorkers, name)
	if len(cfg.CustomWorkers) == 0 {
		cfg.CustomWorkers = nil
	}
	// Forget it is wanted too, or lerd start brings back a name with no definition.
	cfg.Workers = slices.DeleteFunc(cfg.Workers, func(w string) bool { return w == name })
	if err := SaveProjectConfig(dir, cfg); err != nil {
		return err
	}
	err = setLocalOverrideFieldNode(dir, "worker_overrides", name, nil)
	invalidateProjectConfigCache(dir)
	return err
}

// WorkerNotFoundError is returned when a custom worker name is not in .lerd.yaml.
type WorkerNotFoundError struct {
	Name string
}

func (e *WorkerNotFoundError) Error() string {
	return "custom worker " + e.Name + " not found in .lerd.yaml"
}

// SetProjectCommand adds or replaces a command in .lerd.yaml's commands: block,
// matched by Name. Creates the file if it doesn't exist (commands can land on
// fresh projects, unlike custom workers which presume a registered site).
func SetProjectCommand(dir string, cmd FrameworkCommand) error {
	if cmd.Name == "" {
		return &CommandValidationError{Reason: "name is required"}
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	replaced := false
	for i := range cfg.Commands {
		if cfg.Commands[i].Name == cmd.Name {
			cfg.Commands[i] = cmd
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.Commands = append(cfg.Commands, cmd)
	}
	return SaveProjectConfig(dir, cfg)
}

// RemoveProjectCommand deletes a project-level command entry by Name.
// Returns CommandNotFoundError if .lerd.yaml has no entry with that name.
func RemoveProjectCommand(dir string, name string) error {
	path := filepath.Join(dir, ".lerd.yaml")
	if _, err := os.Stat(path); err != nil {
		return &CommandNotFoundError{Name: name}
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	for i := range cfg.Commands {
		if cfg.Commands[i].Name == name {
			cfg.Commands = append(cfg.Commands[:i], cfg.Commands[i+1:]...)
			if len(cfg.Commands) == 0 {
				cfg.Commands = nil
			}
			return SaveProjectConfig(dir, cfg)
		}
	}
	return &CommandNotFoundError{Name: name}
}

// CommandNotFoundError is returned when a project command name is not in .lerd.yaml.
type CommandNotFoundError struct{ Name string }

func (e *CommandNotFoundError) Error() string {
	return "command " + e.Name + " not found in .lerd.yaml"
}

// CommandValidationError flags structural problems before we touch the yaml.
type CommandValidationError struct{ Reason string }

func (e *CommandValidationError) Error() string { return "invalid command: " + e.Reason }

// ReplaceProjectDBService removes any existing DB service entry from the
// project's .lerd.yaml and adds the given choice. A "DB service" is sqlite or
// any service in the mysql / mariadb / postgres / mongo families, so alternates
// like postgres-pgvector or mariadb-10-11 replace the previous DB pick
// cleanly. Creates .lerd.yaml entries even if the file doesn't exist yet.
func ReplaceProjectDBService(dir string, choice string) error {
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	filtered := cfg.Services[:0]
	for _, svc := range cfg.Services {
		if !IsDBServiceName(svc.Name) {
			filtered = append(filtered, svc)
		}
	}
	cfg.Services = append(filtered, ProjectService{Name: choice})
	// Keep an explicit db.service block in sync: resolveDB reads it before the
	// services list and .env, so a stale value would point later `lerd db`
	// commands at the old service. Only touch a block the user already had, and
	// clear it for sqlite (which has no container service to target) so
	// resolution falls through to the .env sqlite connection.
	if cfg.DB.Service != "" {
		if choice == "sqlite" {
			cfg.DB.Service = ""
		} else {
			cfg.DB.Service = choice
		}
	}
	return SaveProjectConfig(dir, cfg)
}

// ReplaceProjectRoleService swaps whatever .lerd.yaml lists for role, the service
// of that name or a drop-in for it, for choice, the way ReplaceProjectDBService
// does for the database.
func ReplaceProjectRoleService(dir, choice, role string) error {
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	filtered := cfg.Services[:0]
	for _, svc := range cfg.Services {
		if svc.Name != choice && !serviceFillsRole(svc, role) {
			filtered = append(filtered, svc)
		}
	}
	cfg.Services = append(filtered, ProjectService{Name: choice})
	return SaveProjectConfig(dir, cfg)
}

// serviceFillsRole reports whether a .lerd.yaml entry is role or stands in for it.
func serviceFillsRole(entry ProjectService, role string) bool {
	if entry.Name == role || FamilyOfName(entry.Name) == role {
		return true
	}
	if svc, err := LoadCustomService(entry.Name); err == nil {
		return EnvRoleOf(svc) == role
	}
	preset := entry.Preset
	if preset == "" {
		preset = entry.Name
	}
	p, err := LoadPreset(preset)
	return err == nil && p.FillsRole(role)
}

// IsDBServiceName reports whether name refers to a database service: sqlite,
// or any service whose family is mysql, mariadb, postgres, or mongo. Used by
// the DB-picker logic in `lerd env` and `db_set` to decide what counts as
// "the database for this project".
func IsDBServiceName(name string) bool {
	if name == "sqlite" {
		return true
	}
	switch FamilyOfName(name) {
	case "mysql", "mariadb", "postgres", "mongo":
		return true
	}
	return false
}
