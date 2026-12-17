package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/feedback"
	"gopkg.in/yaml.v3"
)

var validServiceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// IsValidServiceName reports whether name is one a service can be saved under.
func IsValidServiceName(name string) bool { return validServiceName.MatchString(name) }

// EnvDetect defines auto-detection rules for `lerd env`.
type EnvDetect struct {
	Key         string `yaml:"key,omitempty"`
	ValuePrefix string `yaml:"value_prefix,omitempty"`
	// Composer triggers detection when the named package is present in the
	// project's composer.json (require or require-dev). Used instead of Key
	// when the service should be auto-detected by a dependency rather than
	// an existing .env variable (e.g. selenium detected via laravel/dusk).
	Composer string `yaml:"composer,omitempty"`
}

// SiteInit defines an optional command to run inside the service container
// once per project when `lerd env` detects this service.
// Use it for any per-site setup: creating a database, a user, indexes, etc.
// The exec string may contain {{site}} and {{site_testing}} placeholders,
// which are replaced with the project site handle at runtime.
type SiteInit struct {
	// Container to exec into. Defaults to lerd-<service name>.
	Container string `yaml:"container,omitempty"`
	// Exec is passed to sh -c inside the container.
	Exec string `yaml:"exec"`
}

// Introspect declares engine-specific commands the databases UI runs inside
// the service container. lerd stays framework-agnostic by executing the
// declared command and parsing its plain output, so no Go code branches on the
// engine name.
type Introspect struct {
	// ListDatabases is the legacy single-command form, kept so store presets
	// published before entities existed keep listing. New presets declare an
	// entities entry of kind "databases" instead.
	ListDatabases string `yaml:"list_databases,omitempty" json:"list_databases,omitempty"`
	// Entities declares the kinds of things this service holds (databases,
	// buckets, keyspaces…), how to list them and what can be done to them.
	Entities []EntitySpec `yaml:"entities,omitempty" json:"entities,omitempty"`
}

// EntitySpec is one kind of entity a service exposes to the UI: the command
// that lists its members, the columns the list prints, and the commands behind
// each supported action. Everything engine-specific lives in the declared
// commands, so no Go code branches on the engine name.
type EntitySpec struct {
	Kind  string `yaml:"kind" json:"kind"`
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
	// Driver, when set, names a protocol lerd speaks itself: the list and the
	// actions are served by compiled-in code and the entity declares no
	// commands. Only "s3" exists, for object storage, whose client images are
	// public ones lerd cannot keep on a registry.
	Driver string `yaml:"driver,omitempty" json:"driver,omitempty"`
	// List is run via sh -c and must print one entity per line: the name, then
	// one tab-separated field per declared column, in declaration order.
	List    string         `yaml:"list" json:"list"`
	Columns []EntityColumn `yaml:"columns,omitempty" json:"columns,omitempty"`
	// Format names the dump format the export/import actions exchange. "sql"
	// turns on the SQL dump sanitizer and error tally on import; anything else
	// streams bytes untouched.
	Format  string                  `yaml:"format,omitempty" json:"format,omitempty"`
	Actions map[string]EntityAction `yaml:"actions,omitempty" json:"actions,omitempty"`
	// Image, when set, runs every command of this entity in an ephemeral
	// container of this image on the lerd network instead of inside the service
	// container, for services whose own image ships no client tooling (RustFS
	// holds S3 buckets but carries no S3 client; mc does).
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Env is extra KEY=VALUE pairs for the command's environment, e.g. the
	// client's connection alias with the fixed lerd credentials.
	Env []string `yaml:"env,omitempty" json:"env,omitempty"`
	// OwnerEnv names the site .env key whose value is the entity a site owns
	// (AWS_BUCKET for buckets), so the UI can link each row to its site the way
	// database cards do. Only sites whose .env references this service count.
	OwnerEnv string `yaml:"owner_env,omitempty" json:"owner_env,omitempty"`
	// DashboardLink is where one entity lives inside the service's own
	// dashboard, relative to it, with {{name}} standing for the entity. A card
	// then opens that entity rather than the dashboard's front page. Left out,
	// the card offers no such button, which is right for a service whose
	// dashboard has no address per entity.
	DashboardLink string `yaml:"dashboard_link,omitempty" json:"dashboard_link,omitempty"`
}

// EntityColumn describes one field the list command prints after the name.
// Format is a display hint: "bytes", "number" or "" for plain text.
type EntityColumn struct {
	Key    string `yaml:"key" json:"key"`
	Label  string `yaml:"label,omitempty" json:"label,omitempty"`
	Format string `yaml:"format,omitempty" json:"format,omitempty"`
}

// EntityAction is one operation on an entity, run via sh -c with every {{name}}
// replaced by the validated entity name. Export actions write their dump to
// stdout and import actions read one from stdin. In YAML a bare string is
// shorthand for an action with just an exec.
type EntityAction struct {
	Exec string `yaml:"exec" json:"exec"`
	// Destructive makes the UI confirm before running the action.
	Destructive bool `yaml:"destructive,omitempty" json:"destructive,omitempty"`
	// Filename names the file an export action downloads as, with {{name}}
	// replaced by the entity name.
	Filename string `yaml:"filename,omitempty" json:"filename,omitempty"`
	// Image and Env override the entity's client image and env for this one
	// action, for actions that need different tooling than the rest of the
	// entity (bucket archives need tar, which the mc image does not carry).
	Image string   `yaml:"image,omitempty" json:"image,omitempty"`
	Env   []string `yaml:"env,omitempty" json:"env,omitempty"`
	// ExpectedErrors lists the complaints this action always makes, matched as
	// substrings of the engine's own line, so a load that only produced those
	// reads as the success it is. For the imports whose dump necessarily talks
	// to objects the target already has; never for anything a user's data can
	// cause.
	ExpectedErrors []string `yaml:"expected_errors,omitempty" json:"expected_errors,omitempty"`
}

// UnmarshalYAML accepts either a bare command string or a full mapping.
func (a *EntityAction) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		a.Exec = value.Value
		return nil
	}
	type plain EntityAction
	return value.Decode((*plain)(a))
}

// Entity returns the declared spec for kind, or nil when the service does not
// declare one.
func (i *Introspect) Entity(kind string) *EntitySpec {
	if i == nil {
		return nil
	}
	for idx := range i.Entities {
		if i.Entities[idx].Kind == kind {
			return &i.Entities[idx]
		}
	}
	return nil
}

// DatabasesEntity returns the databases spec, synthesizing a list-only spec
// from the legacy list_databases field so a preset published before entities
// existed keeps listing through the same surface.
func (i *Introspect) DatabasesEntity() *EntitySpec {
	if i == nil {
		return nil
	}
	if spec := i.Entity("databases"); spec != nil {
		return spec
	}
	if i.ListDatabases == "" {
		return nil
	}
	return &EntitySpec{
		Kind:    "databases",
		List:    i.ListDatabases,
		Columns: []EntityColumn{{Key: "size", Label: "Size", Format: "bytes"}},
	}
}

// FileMount is a single file rendered to disk on the host and bind-mounted
// into a custom service container. It exists so presets can ship config files
// (e.g. pgAdmin's servers.json, a pgpass) without requiring the user to manage
// any host paths themselves.
type FileMount struct {
	// Target is the absolute path inside the container where the file appears.
	Target string `yaml:"target"`
	// Content is the literal file body, written verbatim. Ignored when
	// ContentFn is set.
	Content string `yaml:"content"`
	// ContentFn dynamically generates the file body at materialise time
	// based on the resolved service (e.g. to inject family-discovered
	// hosts into pgAdmin's servers.json). Not loadable from YAML directly;
	// a preset selects one by name via Generator.
	ContentFn func(*CustomService) (string, error) `yaml:"-"`
	// Generator names a built-in content generator (see presetFileGenerators)
	// for dynamic mounts a preset can't express as static Content, such as
	// pgAdmin's family-discovered servers.json. Resolved to ContentFn when the
	// preset's files are read; an unknown name is skipped, not fatal, so a store
	// preset built for a newer lerd degrades gracefully.
	Generator string `yaml:"generator,omitempty"`
	// Mode is the octal permission bits, e.g. "0600". Defaults to "0644".
	Mode string `yaml:"mode,omitempty"`
	// Chown adds the :U flag to the volume mount so podman re-chowns the file
	// to match the container's expected UID. Required when the in-container
	// process runs as a non-root user (e.g. pgAdmin runs as uid 5050) and the
	// file mode would otherwise hide it from that user (e.g. 0600).
	Chown bool `yaml:"chown,omitempty"`
}

// CustomService represents a user-defined OCI-based service.
type CustomService struct {
	Name          string            `yaml:"name"`
	Image         string            `yaml:"image"`
	Ports         []string          `yaml:"ports,omitempty"`
	Environment   map[string]string `yaml:"environment,omitempty"`
	DataDir       string            `yaml:"data_dir,omitempty"`
	Exec          string            `yaml:"exec,omitempty"`
	EnvVars       []string          `yaml:"env_vars,omitempty"`
	EnvDetect     *EnvDetect        `yaml:"env_detect,omitempty"`
	SiteInit      *SiteInit         `yaml:"site_init,omitempty"`
	Dashboard     string            `yaml:"dashboard,omitempty"`
	ConnectionURL string            `yaml:"connection_url,omitempty"`
	Description   string            `yaml:"description,omitempty"`
	DependsOn     []string          `yaml:"depends_on,omitempty"`
	// Label is the name the service is shown under (MySQL, RustFS), for one its
	// lowercase name spells wrong. Unset, a consumer capitalizes the name.
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
	// Category groups the service under a discovery heading and Icon names an
	// entry in the UI's icon set, so a new preset needs no UI edit to appear.
	// Color is the brand tint the dashboard paints the mark with, a plain hex
	// literal; anything else is dropped rather than reaching the page as CSS.
	Category string `yaml:"category,omitempty" json:"category,omitempty"`
	Icon     string `yaml:"icon,omitempty" json:"icon,omitempty"`
	Color    string `yaml:"color,omitempty" json:"color,omitempty"`
	// AdminFor lists the services this preset's UI administers. It is not
	// DependsOn: phpMyAdmin starts after a mysql satisfier but administers
	// mariadb too, and RedisInsight administers valkey while depending on redis
	// (satisfied by valkey via env_role).
	AdminFor []string `yaml:"admin_for,omitempty" json:"admin_for,omitempty"`
	// AdminRank breaks a tie between tools that administer the same service.
	// Higher wins; undeclared is 0, which leaves every existing preset where it
	// was. Without it the winner is whichever the UI happens to iterate first,
	// so a tool covering many engines would displace a specialist by name alone.
	AdminRank int `yaml:"admin_rank,omitempty" json:"admin_rank,omitempty"`
	// SuggestFor names the services whose page offers this preset, for one that
	// works alongside a service rather than administering it: a spam scoring
	// backend for the mail catcher.
	SuggestFor []string `yaml:"suggest_for,omitempty" json:"suggest_for,omitempty"`
	// Files is deprecated as a YAML user field but kept with its yaml tag so
	// LoadCustomServiceFromFile can detect legacy on-disk entries and migrate
	// them away. The authoritative source of file mounts is presetFiles in
	// preset_files.go, looked up by Preset at materialise time.
	Files []FileMount `yaml:"files,omitempty"`
	// Family groups related services so admin UIs can auto-discover every
	// member. e.g. the mysql preset declares family: mysql, and phpMyAdmin
	// uses dynamic_env to read all family members at quadlet generation time.
	Family string `yaml:"family,omitempty"`
	// EnvRole names the service this preset is a drop-in for, so a framework that
	// wires up `mysql` also wires up mariadb. Only needed when the substitution
	// crosses families (mariadb -> mysql, valkey -> redis); a preset in the same
	// family as the one the framework maps is matched on that.
	EnvRole string `yaml:"env_role,omitempty"`
	// Tuning, when set, exposes a user-editable runtime config override
	// for this service via the web UI's Config tab and the
	// `lerd service config` CLI. Custom services declare their own
	// override path here without needing a known family — the built-in
	// mysql/mariadb/redis families remain the fallback when this is nil.
	// See ServiceTuningMount / ServiceTuningTemplate / ServiceTuningCommand.
	Tuning *TuningSpec `yaml:"tuning,omitempty"`
	// Preset is the bundled preset name this service was installed from.
	// Set by InstallPresetByName. Used so the init wizard can store a
	// preset reference in .lerd.yaml instead of an inlined definition.
	Preset string `yaml:"preset,omitempty"`
	// Plugin is the plugin whose preset this service was installed from;
	// removing that plugin removes the service too.
	Plugin string `yaml:"plugin,omitempty"`
	// PresetVersion is the picked version tag for multi-version presets.
	// Empty for single-version presets.
	PresetVersion string `yaml:"preset_version,omitempty"`
	// PreviousImage is set by the update flow to the image that was running
	// before the last update, so a one-click rollback can swap back to it.
	// Toggled on each rollback so consecutive rollbacks redo the update.
	PreviousImage string `yaml:"previous_image,omitempty"`
	// LastOp is "update" or "migrate" — set by serviceops to mark whether the
	// most recent change is rollback-safe. Migrate is one-way: rolling back the
	// image without restoring the pre-migrate data dir would run the old binary
	// against the new schema, so the rollback path refuses unless this is empty
	// or "update".
	LastOp string `yaml:"last_op,omitempty"`
	// PreMigrateBackup is the absolute host path to the data dir that was
	// preserved when the most recent op was a migrate.
	PreMigrateBackup string `yaml:"pre_migrate_backup,omitempty"`
	// ShareHosts mounts the browser-testing hosts file
	// (~/.local/share/lerd/browser-hosts) into the container at /etc/hosts,
	// so the container can resolve .test domains to the nginx container's IP
	// on the Podman network. Used by browser testing services like Selenium
	// that need to reach lerd sites by domain name.
	ShareHosts bool `yaml:"share_hosts,omitempty" json:"share_hosts,omitempty"`
	// DynamicEnv declares container env vars whose value is computed at
	// quadlet generation time. Supported directives:
	//   discover_family:<families>            -> comma-joined member hostnames
	//   repeat_family:<families>=<value>      -> <value> once per member, joined
	DynamicEnv map[string]string `yaml:"dynamic_env,omitempty"`
	// ExpandEnv maps <key> to <families>=<template>, writing <key>_1.._N (one per
	// running member) and dropping the unsuffixed <key>, which stays in Environment
	// as the fallback for older binaries that ignore this field on parse.
	ExpandEnv map[string]string `yaml:"expand_env,omitempty"`
	// Userns sets the quadlet UserNS= line verbatim, e.g. "keep-id:uid=1000,gid=0"
	// for images whose process runs as a non-root UID and needs that UID
	// mapped to the host user for bind-mounted volumes.
	Userns string `yaml:"userns,omitempty"`
	// ChownData adds :U to the data_dir mount so podman re-chowns the host
	// directory to the container's expected UID at mount time. Pair with
	// Userns to keep bind-mounted data writable to non-root container users.
	ChownData bool `yaml:"chown_data,omitempty"`
	// DashboardExternal opens the dashboard URL in a new browser tab instead
	// of embedding it as an iframe. Use for admin UIs that set session
	// cookies the iframe can't carry across origins (e.g. RabbitMQ Cowboy).
	DashboardExternal bool `yaml:"dashboard_external,omitempty" json:"dashboard_external,omitempty"`
	// Init injects podman's catatonit as PID 1 (--init) so SIGTERM gets
	// forwarded to the container's main process. Required for images whose
	// main binary (e.g. mysqld in mysql:8.4) doesn't install a signal
	// handler when it runs as PID 1, which makes podman stop time out and
	// systemctl restart wedge for ~90s.
	Init bool `yaml:"init,omitempty" json:"init,omitempty"`
	// StopTimeout is how many seconds podman waits after SIGTERM before it
	// SIGKILLs the container. Zero means DefaultStopTimeout, which suits images
	// that exit promptly and keeps a hung one from stalling a stop. Engines that
	// need to finish writing before they die (a database checkpointing a large
	// buffer pool) declare a longer one; past this window the process is killed
	// mid-write and the next start pays for it in crash recovery.
	StopTimeout int `yaml:"stop_timeout,omitempty" json:"stop_timeout,omitempty"`
	// ReadyPath is asked over HTTP on the service's first published port, and
	// the service counts as ready once it answers 200. Without one a running unit
	// is enough, which is too early for an engine that listens before it serves.
	ReadyPath string `yaml:"ready_path,omitempty" json:"ready_path,omitempty"`
	// ClientShims lists the client tools this service exposes as host shims
	// (mysqldump, pg_dump, psql…) so host tools and IDEs can run them against
	// external databases. Empty for services with nothing to expose.
	ClientShims []ClientShim `yaml:"client_shims,omitempty" json:"client_shims,omitempty"`
	// External, when set, makes this a client for a server lerd does not run.
	External *ExternalDB `yaml:"external,omitempty" json:"external,omitempty"`
	// Introspect, when set, lets the databases UI enumerate the databases inside
	// this engine and read their sizes. Only database-engine presets declare it.
	Introspect *Introspect `yaml:"introspect,omitempty" json:"introspect,omitempty"`
	// Extensions lists the database extensions this engine's image can create.
	// Only engines that ship any declare them, and lerd creates one only when a
	// dump reaches for it, since some cost several megabytes per database.
	Extensions []Extension `yaml:"extensions,omitempty" json:"extensions,omitempty"`
}

// Extension is a database extension an engine's image ships, with the type
// names it provides. The types are what let an import tell that a dump needs it,
// so no Go code has to know what postgis or pgvector are.
type Extension struct {
	Name  string   `yaml:"name" json:"name"`
	Types []string `yaml:"types,omitempty" json:"types,omitempty"`
	// Always creates the extension wherever lerd creates a database, for the ones
	// that are cheap or that provide no distinctive type to match a dump against.
	// The rest wait until a dump reaches for one of their types.
	Always bool `yaml:"always,omitempty" json:"always,omitempty"`
}

// ClientShim declares a service client tool that lerd exposes as a host shim.
// Name is the command written onto the host PATH; Binaries are the candidate
// binaries to resolve inside the service container, tried in order, so a mariadb
// service can back the mysqldump shim with mariadb-dump. In YAML a bare string
// is shorthand for a shim whose host name and container binary are identical.
type ClientShim struct {
	Name     string   `yaml:"name" json:"name"`
	Binaries []string `yaml:"binary,omitempty" json:"binary,omitempty"`
}

// UnmarshalYAML accepts either a bare string (name == binary) or a mapping with
// an explicit name and one or more candidate binaries.
func (c *ClientShim) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		c.Name = value.Value
		c.Binaries = []string{value.Value}
		return nil
	case yaml.MappingNode:
		var raw struct {
			Name   string   `yaml:"name"`
			Binary []string `yaml:"binary"`
		}
		if err := value.Decode(&raw); err != nil {
			return err
		}
		c.Name = raw.Name
		c.Binaries = raw.Binary
		if len(c.Binaries) == 0 {
			c.Binaries = []string{c.Name}
		}
		return nil
	default:
		return fmt.Errorf("unexpected YAML node kind %v for client shim", value.Kind)
	}
}

// ServiceFilePath returns the deterministic host path for a single FileMount
// belonging to the named service. Both the materialiser and the quadlet
// generator use this so they agree on layout without explicit plumbing.
func ServiceFilePath(svcName string, target string) string {
	safe := strings.ReplaceAll(strings.TrimPrefix(target, "/"), "/", "_")
	return filepath.Join(ServiceFilesDir(svcName), safe)
}

// builtinFamilies maps each default-preset service name to its family. Read
// once on first access from the preset YAMLs so adding/removing a default
// preset flows through automatically.
func builtinFamilies() map[string]string {
	defaultFamiliesOnce.Do(loadFamilyIndex)
	return defaultFamiliesMap
}

var (
	defaultFamiliesOnce sync.Once
	defaultFamiliesMap  map[string]string
	knownFamiliesSet    map[string]bool
)

func loadFamilyIndex() {
	defaultFamiliesMap = map[string]string{}
	knownFamiliesSet = map[string]bool{}
	for _, name := range presetNames() {
		p, err := LoadPreset(name)
		if err != nil {
			continue
		}
		if p.Family != "" {
			knownFamiliesSet[p.Family] = true
			if p.Default {
				defaultFamiliesMap[name] = p.Family
			}
		}
	}
}

// ServicesInFamily returns the container hostnames (lerd-<name>) of every
// installed service that belongs to the named family. Built-ins match against
// builtinFamilies; custom services match by their Family field, with a
// fallback that infers family from the name prefix (e.g. mysql-5-7 -> mysql)
// so services installed before the explicit field existed still discover.
// Names are returned in deterministic order so the resulting env var stays
// stable across regenerations.
func ServicesInFamily(family string) []string {
	if family == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for name, fam := range builtinFamilies() {
		if fam == family {
			host := "lerd-" + name
			if !seen[host] {
				seen[host] = true
				out = append(out, host)
			}
		}
	}
	if customs, err := ListCustomServices(); err == nil {
		for _, svc := range customs {
			if svc.Family != family && InferFamily(svc.Name) != family {
				continue
			}
			host := "lerd-" + svc.Name
			if !seen[host] {
				seen[host] = true
				out = append(out, host)
			}
		}
	}
	sort.Strings(out)
	return out
}

// InferFamily returns the family for a custom service whose name follows the
// versioned-alternate template <family>-<digit...>, or the bare family name
// when the service is the canonical preset (e.g. "mongo"). Returns empty when
// neither pattern matches a known family.
func InferFamily(name string) string {
	defaultFamiliesOnce.Do(loadFamilyIndex)
	if knownFamiliesSet[name] {
		return name
	}
	for i := 1; i < len(name)-1; i++ {
		if name[i] != '-' {
			continue
		}
		if name[i+1] < '0' || name[i+1] > '9' {
			continue
		}
		prefix := name[:i]
		if knownFamiliesSet[prefix] {
			return prefix
		}
	}
	return ""
}

// FamilyOf returns the family for a resolved CustomService, preferring the
// explicit Family field over name-pattern inference. Use this anywhere
// behavior branches on family (env wiring, DB creation, migration) so
// services with non-digit suffixes like postgres-pgvector are recognised.
func FamilyOf(svc *CustomService) string {
	if svc == nil {
		return ""
	}
	if svc.Family != "" {
		return svc.Family
	}
	return InferFamily(svc.Name)
}

// FamilyOfName resolves a family by service name. Loads the installed custom
// service definition (if any) to honour its Family field, falling back to
// InferFamily for built-ins, uninstalled names, or anything without a saved
// definition. Use this from call sites that only have the bare service name.
func FamilyOfName(name string) string {
	if svc, err := LoadCustomService(name); err == nil && svc != nil {
		return FamilyOf(svc)
	}
	return InferFamily(name)
}

// EnvRoleOf returns the service this one is a drop-in for, or "" when it stands
// on its own. It falls back to the preset the service was installed from, so a
// service installed before the field existed still resolves its role.
func EnvRoleOf(svc *CustomService) string {
	if svc == nil {
		return ""
	}
	if svc.EnvRole != "" {
		return svc.EnvRole
	}
	if svc.Preset != "" {
		if p, err := LoadPreset(svc.Preset); err == nil {
			return p.EnvRole
		}
	}
	return ""
}

// ResolveDynamicEnv applies any dynamic_env directives on svc, writing the
// computed values into svc.Environment. Called immediately before quadlet
// generation so the resolved values land in the rendered .container file.
func ResolveDynamicEnv(svc *CustomService) error {
	if len(svc.DynamicEnv) == 0 && len(svc.ExpandEnv) == 0 {
		return nil
	}
	if svc.Environment == nil {
		svc.Environment = make(map[string]string, len(svc.DynamicEnv)+len(svc.ExpandEnv))
	}
	for k, directive := range svc.DynamicEnv {
		parts := strings.SplitN(directive, ":", 2)
		if len(parts) != 2 {
			return fmt.Errorf("service %s: invalid dynamic_env directive %q for %s", svc.Name, directive, k)
		}
		switch parts[0] {
		case "discover_family":
			hosts := uniqueFamilyHosts(parts[1])
			svc.Environment[k] = strings.Join(hosts, ",")
		case "discover_first":
			// discover_first:<families>={host} template → the first running
			// member expanded into the template, key dropped when there is
			// none. Unlike discover_family the value is a single endpoint, so
			// an empty list has to leave no variable behind at all: mailpit
			// reads MP_ENABLE_SPAMASSASSIN as "off" only when it is unset.
			eq := strings.Index(parts[1], "=")
			if eq < 0 {
				return fmt.Errorf("service %s: discover_first needs <families>=<template>, got %q", svc.Name, parts[1])
			}
			hosts := uniqueFamilyHosts(parts[1][:eq])
			if len(hosts) == 0 {
				delete(svc.Environment, k)
				continue
			}
			value := strings.ReplaceAll(parts[1][eq+1:], "{host}", hosts[0])
			svc.Environment[k] = strings.ReplaceAll(value, "{name}", strings.TrimPrefix(hosts[0], "lerd-"))
		case "repeat_family":
			// repeat_family:<families>=<value> → N copies of <value>, comma-joined,
			// where N = number of unique hosts across the listed families. Used to
			// build PMA_USERS/PMA_PASSWORDS arrays parallel to PMA_HOSTS.
			eq := strings.Index(parts[1], "=")
			if eq < 0 {
				return fmt.Errorf("service %s: repeat_family needs <families>=<value>, got %q", svc.Name, parts[1])
			}
			hosts := uniqueFamilyHosts(parts[1][:eq])
			value := parts[1][eq+1:]
			repeats := make([]string, len(hosts))
			for i := range repeats {
				repeats[i] = value
			}
			svc.Environment[k] = strings.Join(repeats, ",")
		default:
			// A directive this binary predates: warn and skip so the quadlet
			// still generates with the preset's static environment. Erroring
			// here would kill the service on every start after the store
			// publishes a preset using a newer directive.
			feedback.Warn("service %s: unknown dynamic_env directive %q, skipping %s (update lerd if %s needs it)", svc.Name, parts[0], k, k)
		}
	}
	// expand_env: one env var per running member, the declared key suffixed
	// _1.._N, for tools that read numbered var sets (RedisInsight's
	// RI_REDIS_HOST_1, _2, ...). {host} and {name} expand per member.
	for k, spec := range svc.ExpandEnv {
		eq := strings.Index(spec, "=")
		if eq < 0 {
			return fmt.Errorf("service %s: expand_env %s needs <families>=<template>, got %q", svc.Name, k, spec)
		}
		// The unsuffixed key is the preset's static fallback for binaries that
		// predate expand_env; the numbered set replaces it here.
		delete(svc.Environment, k)
		tmpl := spec[eq+1:]
		for i, host := range uniqueFamilyHosts(spec[:eq]) {
			value := strings.ReplaceAll(tmpl, "{host}", host)
			value = strings.ReplaceAll(value, "{name}", strings.TrimPrefix(host, "lerd-"))
			svc.Environment[fmt.Sprintf("%s_%d", k, i+1)] = value
		}
	}
	return nil
}

// RewriteDependencyHosts retargets a preset's pinned dependency host to the
// service that actually satisfies it: for each depends_on entry, an environment
// value referencing lerd-<dep> is rewritten to lerd-<satisfier> when a drop-in
// (Valkey for redis, a versioned mongo) backs the dependency instead of the
// literal name. Driven purely by depends_on so the published store YAML carries
// no directive an older binary would reject.
func RewriteDependencyHosts(svc *CustomService) {
	if svc == nil || ResolveDepHost == nil || len(svc.Environment) == 0 {
		return
	}
	for _, dep := range svc.DependsOn {
		canonical := "lerd-" + dep
		actual := ResolveDepHost(dep)
		if actual == "" || actual == canonical {
			continue
		}
		for k, v := range svc.Environment {
			if rewritten := replaceHost(v, canonical, actual); rewritten != v {
				svc.Environment[k] = rewritten
			}
		}
	}
}

// replaceHost swaps every whole occurrence of old for new in v. The canonical
// name is a prefix of every versioned install of the same engine, so a bare
// substring replace would turn a value pinned to lerd-mysql-8-4 into a host that
// does not exist; a match only counts when what follows it cannot be more of the
// same name.
func replaceHost(v, old, new string) string {
	var b strings.Builder
	for i := 0; i < len(v); {
		if !strings.HasPrefix(v[i:], old) || continuesHostName(v, i+len(old)) {
			b.WriteByte(v[i])
			i++
			continue
		}
		b.WriteString(new)
		i += len(old)
	}
	return b.String()
}

// continuesHostName reports whether the byte at i extends a lerd container
// name. Service names match validServiceName, so only those characters can, and
// a dot is a domain separator (lerd-redis.dns.podman still names lerd-redis).
func continuesHostName(v string, i int) bool {
	if i >= len(v) {
		return false
	}
	c := v[i]
	return c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
}

// uniqueFamilyHosts returns de-duplicated container hostnames across a
// comma-separated list of family names, in the order the families are named.
// The first host is the server an admin UI opens on, so a spec that names
// mysql before mariadb keeps mysql leading however the member names sort;
// ServicesInFamily already orders within a family, which is all the stability
// the generated env var needs. When ServiceRunning is set (production), only
// members whose unit is active are included so admin UIs do not list offline
// hosts.
func uniqueFamilyHosts(families string) []string {
	seen := map[string]bool{}
	var all []string
	for _, fam := range strings.Split(families, ",") {
		for _, host := range ServicesInFamily(strings.TrimSpace(fam)) {
			if !seen[host] {
				seen[host] = true
				all = append(all, host)
			}
		}
	}
	if ServiceRunning != nil {
		var running []string
		for _, host := range all {
			name := strings.TrimPrefix(host, "lerd-")
			if ServiceRunning(name) {
				running = append(running, host)
			}
		}
		all = running
	}
	return all
}

// ServiceRunning, when set, reports whether a service is up. discover_family
// uses it to omit stopped members. Nil keeps the installed-member list (tests).
var ServiceRunning func(name string) bool

// ResolveDepHost, when set, returns the container hostname (lerd-<name>) of an
// installed satisfier for the named depends_on entry. serviceops wires it so
// RewriteDependencyHosts can prefer a running drop-in without config importing
// serviceops.
var ResolveDepHost func(dep string) string

// MaterializeServiceFiles writes each FileMount for svc to its host path,
// creating the parent directory and applying the requested mode. The file
// list is looked up from the hardcoded presetFiles map using svc.Preset, so
// the Go binary is always the source of truth — updating lerd and restarting
// the service is enough to roll out new file contents.
func MaterializeServiceFiles(svc *CustomService) error {
	_, err := MaterializeServiceFilesChanged(svc)
	return err
}

// ServiceFilesNewestMtime returns the most recent modification time across svc's
// materialised preset files, and whether any exist on disk. Because a re-materialise
// only rewrites a file whose content actually changed, this mod time advances only
// on a real config change, so comparing it against a container's start time tells
// whether the running container is on stale config.
func ServiceFilesNewestMtime(svc *CustomService) (time.Time, bool) {
	var newest time.Time
	found := false
	for _, f := range PresetFiles(svc.Preset) {
		if f.Target == "" {
			continue
		}
		info, err := os.Stat(ServiceFilePath(svc.Name, f.Target))
		if err != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
			found = true
		}
	}
	return newest, found
}

// MaterializeServiceFilesChanged is MaterializeServiceFiles with drift detection:
// it rewrites a preset file only when its content differs from what is already on
// disk, and reports whether anything changed. The passive reconcile uses this to
// roll a shipped preset config bump (e.g. a higher max_allowed_packet) onto an
// already-installed service on update and to know when a restart is warranted,
// without churning a service whose config is already current.
func MaterializeServiceFilesChanged(svc *CustomService) (bool, error) {
	files := PresetFiles(svc.Preset)
	if len(files) == 0 {
		return false, nil
	}
	dir := ServiceFilesDir(svc.Name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false, fmt.Errorf("creating files dir for %s: %w", svc.Name, err)
	}
	changed := false
	for _, f := range files {
		if f.Target == "" {
			return changed, fmt.Errorf("service %s: file mount missing target", svc.Name)
		}
		mode := os.FileMode(0644)
		if f.Mode != "" {
			parsed, err := strconv.ParseUint(f.Mode, 8, 32)
			if err != nil {
				return changed, fmt.Errorf("service %s: invalid mode %q for %s: %w", svc.Name, f.Mode, f.Target, err)
			}
			mode = os.FileMode(parsed)
		}
		path := ServiceFilePath(svc.Name, f.Target)
		content := f.Content
		if f.ContentFn != nil {
			out, err := f.ContentFn(svc)
			if err != nil {
				return changed, fmt.Errorf("generating %s for service %s: %w", path, svc.Name, err)
			}
			content = out
		}
		// A file whose content already matches needs no rewrite; comparing by
		// content (not ownership) leaves a podman :U-chowned file in place and, most
		// importantly, avoids a needless service restart when nothing changed. The
		// mode is still enforced so a re-materialise stays idempotent on permissions,
		// but a mode-only fixup is not a content change and triggers no restart.
		existing, readErr := os.ReadFile(path)
		if readErr == nil && string(existing) == content {
			if info, statErr := os.Stat(path); statErr == nil && info.Mode().Perm() != mode.Perm() {
				if err := os.Chmod(path, mode); err != nil {
					return changed, fmt.Errorf("chmod %s: %w", path, err)
				}
			}
			syncContentSidecar(path, content, f.Chown)
			continue
		}
		// A restrictive chown:true mount is unreadable to us once podman's :U has
		// re-owned it, so the compare above cannot run and every pass would rewrite
		// the file, move its mtime and earn another restart. Compare against the
		// hash instead. The cost is that bytes tampered with in place are no longer
		// repaired while the file stays unreadable.
		if readErr != nil && !os.IsNotExist(readErr) && contentMatchesSidecar(path, content) {
			continue
		}
		// Unlink first: with chown:true podman's :U flag re-owns the file to a
		// userns-mapped uid, so a plain rewrite would EACCES. Removing the dir
		// entry succeeds because the parent dir is owned by us.
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return changed, fmt.Errorf("removing stale %s for service %s: %w", path, svc.Name, err)
		}
		guardRealWrite(path)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			return changed, fmt.Errorf("writing %s for service %s: %w", path, svc.Name, err)
		}
		// WriteFile honours umask; chmod explicitly so 0600 sticks.
		if err := os.Chmod(path, mode); err != nil {
			return changed, fmt.Errorf("chmod %s: %w", path, err)
		}
		changed = true
		syncContentSidecar(path, content, f.Chown)
	}
	return changed, nil
}

// contentSidecarPath is the hash file recording what was last materialised into
// path. It is never mounted, so podman's :U never re-owns it and it stays
// readable when the file it describes does not.
func contentSidecarPath(path string) string { return path + ".sha256" }

// syncContentSidecar records the hash for the mounts that can become unreadable,
// so only those carry the extra file. A failed write costs one more rewrite on
// the next pass, which is not worth failing a materialise over.
func syncContentSidecar(path, content string, chown bool) {
	if !chown || contentMatchesSidecar(path, content) {
		return
	}
	sum := sha256.Sum256([]byte(content))
	_ = os.WriteFile(contentSidecarPath(path), []byte(hex.EncodeToString(sum[:])), 0644)
}

func contentMatchesSidecar(path, content string) bool {
	stored, err := os.ReadFile(contentSidecarPath(path))
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(content))
	return string(stored) == hex.EncodeToString(sum[:])
}

// customServicePath returns the on-disk definition path for a service name, or
// an error when the name is not one SaveCustomService could have written. A
// name indexes straight into a file path, and callers derive it from things
// like a project's .env DB host, so a name that could never have been saved
// must not be able to read, probe or delete a path either.
func customServicePath(name string) (string, error) {
	if !validServiceName.MatchString(name) {
		return "", fmt.Errorf("invalid service name %q: must match [a-z0-9][a-z0-9-]*", name)
	}
	return filepath.Join(CustomServicesDir(), name+".yaml"), nil
}

// LoadCustomService loads a custom service by name from the services directory.
func LoadCustomService(name string) (*CustomService, error) {
	path, err := customServicePath(name)
	if err != nil {
		return nil, err
	}
	return LoadCustomServiceFromFile(path)
}

// LoadCustomServiceFromFile parses a CustomService from any YAML file path.
//
// files: is an internal mechanism for bundled presets only and is not a
// user feature. Any files: entries in the on-disk YAML are stripped on load
// (and the file re-saved without them) so the hardcoded Go definitions in
// presetFiles are the single source of truth.
func LoadCustomServiceFromFile(path string) (*CustomService, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var svc CustomService
	if err := yaml.Unmarshal(data, &svc); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if svc.Name == "" {
		return nil, fmt.Errorf("%s: missing required field \"name\"", path)
	}
	if svc.Image == "" && svc.External == nil {
		return nil, fmt.Errorf("%s: missing required field \"image\"", path)
	}
	// Migrate: legacy YAMLs may have a files: block. Strip it and re-save so
	// the on-disk file matches the new schema. Safe to ignore save errors —
	// the in-memory value is what matters for this load.
	if len(svc.Files) > 0 {
		svc.Files = nil
		if migrated, err := yaml.Marshal(&svc); err == nil {
			guardRealWrite(path)
			_ = os.WriteFile(path, migrated, 0644)
		}
	}
	return &svc, nil
}

// ContainsUnitInjectionChars reports whether s contains a newline, carriage
// return, or NUL: characters that would let a value break out of its line in a
// generated systemd unit or podman quadlet and inject an extra directive.
func ContainsUnitInjectionChars(s string) bool {
	return strings.ContainsAny(s, "\n\r\x00")
}

// ValidateCustomService refuses newline/NUL in any field that reaches the
// generated quadlet, so a cloned repo's inline service can't inject systemd
// directives. Run on save and again at the quadlet boundary (post dynamic_env).
func ValidateCustomService(svc *CustomService) error {
	if !validServiceName.MatchString(svc.Name) {
		return fmt.Errorf("invalid service name %q: must match [a-z0-9][a-z0-9-]*", svc.Name)
	}
	scalars := map[string]string{
		"image": svc.Image, "exec": svc.Exec, "userns": svc.Userns,
		"data_dir": svc.DataDir, "description": svc.Description,
		"dashboard": svc.Dashboard, "connection_url": svc.ConnectionURL,
	}
	if svc.SiteInit != nil {
		scalars["site_init.exec"] = svc.SiteInit.Exec
	}
	for label, v := range scalars {
		if ContainsUnitInjectionChars(v) {
			return fmt.Errorf("invalid %s for service %q: must not contain newline or NUL", label, svc.Name)
		}
	}
	if err := validateReadyPath(svc); err != nil {
		return err
	}
	for _, p := range svc.Ports {
		if ContainsUnitInjectionChars(p) {
			return fmt.Errorf("invalid port %q for service %q: must not contain newline or NUL", p, svc.Name)
		}
	}
	for _, f := range svc.Files {
		if ContainsUnitInjectionChars(f.Target) || ContainsUnitInjectionChars(f.Mode) {
			return fmt.Errorf("invalid file mount for service %q: must not contain newline or NUL", svc.Name)
		}
	}
	for k, v := range svc.Environment {
		if ContainsUnitInjectionChars(k) || ContainsUnitInjectionChars(v) {
			return fmt.Errorf("invalid environment entry %q for service %q: must not contain newline or NUL", k, svc.Name)
		}
	}
	return nil
}

// validateReadyPath refuses a ready_path that could be read as another host, or
// one with no published port to ask it on.
func validateReadyPath(svc *CustomService) error {
	p := svc.ReadyPath
	if p == "" {
		return nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || ContainsUnitInjectionChars(p) {
		return fmt.Errorf("invalid ready_path %q for service %q: must be a path such as /health", p, svc.Name)
	}
	if len(svc.Ports) == 0 {
		return fmt.Errorf("invalid ready_path %q for service %q: it publishes no port to ask", p, svc.Name)
	}
	return nil
}

// SaveCustomService validates and writes a custom service config to disk.
func SaveCustomService(svc *CustomService) error {
	if err := ValidateCustomService(svc); err != nil {
		return err
	}
	dir := CustomServicesDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := yaml.Marshal(svc)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, svc.Name+".yaml")
	guardRealWrite(path)
	return os.WriteFile(path, data, 0644)
}

// RemoveCustomService deletes a custom service config file.
func RemoveCustomService(name string) error {
	path, err := customServicePath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// CustomServiceExists reports whether a custom service's definition YAML exists.
// The YAML is the authoritative install-state signal for a custom service, so
// ServiceInstalled and the services list resolve from it and can't drift (#678).
func CustomServiceExists(name string) bool {
	path, err := customServicePath(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// ListCustomServices returns all custom services defined in the services directory.
func ListCustomServices() ([]*CustomService, error) {
	dir := CustomServicesDir()
	entries, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	var services []*CustomService
	for _, path := range entries {
		name := filepath.Base(path)
		name = name[:len(name)-5] // strip .yaml
		svc, err := LoadCustomService(name)
		if err != nil {
			continue // skip malformed files
		}
		services = append(services, svc)
	}
	return services, nil
}

// DefaultStopTimeout is the graceful-stop window a service gets when its
// definition declares none. It is deliberately short: an image with a slow
// shutdown sequence (selenium/supervisord, chromium) would otherwise hold up
// every stop, and most images exit as soon as they are asked to.
const DefaultStopTimeout = 5

// StopTimeoutSecs is the graceful-stop window podman must give this service.
func (s *CustomService) StopTimeoutSecs() int {
	if s.StopTimeout > 0 {
		return s.StopTimeout
	}
	return DefaultStopTimeout
}

// UnitStopTimeoutSecs is the window the service manager must give the whole
// stop, which has to outlast the container's own. podman only starts counting
// StopTimeoutSecs once the stop reaches it, and still has to reap and remove
// the container afterwards, so a manager timeout equal to it kills the unit
// mid-shutdown and undoes the grace the service asked for. Distributions vary
// here: Arch-family systems ship DefaultTimeoutStopSec=10s, which is already
// tight for the default window and far too short for a database's.
func (s *CustomService) UnitStopTimeoutSecs() int {
	return s.StopTimeoutSecs() + 15
}
