package config

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
	"gopkg.in/yaml.v3"
)

// InstanceConfig is one entry under instances: in .lerd.yaml. A key left out
// takes the project's own value, so Workers is a pointer: an explicit [] runs none.
type InstanceConfig struct {
	Domains      []string          `yaml:"domains,omitempty"`
	DB           ProjectDB         `yaml:"db,omitempty"`
	Workers      *[]string         `yaml:"workers,omitempty"`
	EnvOverrides map[string]string `yaml:"env_overrides,omitempty"`
}

// Instances maps an instance's name to its configuration.
type Instances map[string]InstanceConfig

// UnmarshalYAML decodes each entry over the one already held, so an instance in
// .lerd.local.yaml changes only the fields it names, like any other section.
func (m *Instances) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("instances: expected a mapping of names, got %s", nodeKindName(n.Kind))
	}
	if *m == nil {
		*m = Instances{}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name := n.Content[i].Value
		inst := (*m)[name]
		inst.Workers = cloneWorkers(inst.Workers)
		inst.EnvOverrides = maps.Clone(inst.EnvOverrides)
		if err := n.Content[i+1].Decode(&inst); err != nil {
			return fmt.Errorf("instances.%s: %w", name, err)
		}
		(*m)[name] = inst
	}
	return nil
}

func (m Instances) clone() Instances {
	if m == nil {
		return nil
	}
	out := make(Instances, len(m))
	for name, inst := range m {
		inst.Domains = slices.Clone(inst.Domains)
		inst.Workers = cloneWorkers(inst.Workers)
		inst.EnvOverrides = maps.Clone(inst.EnvOverrides)
		out[name] = inst
	}
	return out
}

func cloneWorkers(w *[]string) *[]string {
	if w == nil {
		return nil
	}
	c := slices.Clone(*w)
	return &c
}

// Instance is one instance of a site, resolved against the site: its domains
// carry the TLD, and a nil Workers means the project's own list.
type Instance struct {
	Name         string
	Domains      []string
	DB           ProjectDB
	Workers      []string
	EnvOverrides map[string]string
}

// PrimaryDomain is the instance's first domain.
func (i Instance) PrimaryDomain() string {
	if len(i.Domains) > 0 {
		return i.Domains[0]
	}
	return ""
}

var instanceNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,48}[a-z0-9])?$`)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateInstanceName checks that name is a DNS label in the canonical form a
// group label or a sanitized branch has, so it is safe in a domain, a unit name
// and a file name.
func ValidateInstanceName(name string) error {
	if !instanceNamePattern.MatchString(name) {
		return fmt.Errorf("instance name %q is not a valid host label (use lowercase letters, digits and hyphens)", name)
	}
	return nil
}

// validateInstances drops the instances .lerd.yaml cannot honour, naming each,
// as LoadProjectConfig does for its other keys.
func validateInstances(path string, cfg *ProjectConfig) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Instances)) {
		inst := cfg.Instances[name]
		err := ValidateInstanceName(name)
		if err == nil && inst.DB.Database != "" {
			err = ValidateDatabaseName(inst.DB.Database)
		}
		for _, d := range inst.Domains {
			if err == nil && (d == "" || strings.ContainsAny(d, domainForbidden)) {
				err = fmt.Errorf("invalid domain %q", d)
			}
		}
		for k := range inst.EnvOverrides {
			if err == nil && !envKeyPattern.MatchString(k) {
				err = fmt.Errorf("env_overrides key %q is not a variable name", k)
			}
		}
		if err != nil {
			fmt.Printf("[WARN] %s: instances.%s: %v, ignoring the instance\n", path, name, err)
			delete(cfg.Instances, name)
		}
	}
}

// InstanceRequiredError is returned by a command that boots the app as one
// instance when it was given none.
type InstanceRequiredError struct {
	Site  string
	Names []string
}

func (e *InstanceRequiredError) Error() string {
	return fmt.Sprintf("%s runs as several instances, name one with -i: %s", e.Site, strings.Join(e.Names, ", "))
}

// UnknownInstanceError names an instance the site does not declare.
type UnknownInstanceError struct {
	Site  string
	Name  string
	Names []string
}

func (e *UnknownInstanceError) Error() string {
	return fmt.Sprintf("%s has no instance %q, its instances are: %s", e.Site, e.Name, strings.Join(e.Names, ", "))
}

// Instances resolves the site's instances from its .lerd.yaml, sorted by name.
// A site without instances: returns none. A site lerd cannot run as instances
// returns an error that says why, and no instances.
func (s *Site) Instances() ([]Instance, error) {
	proj, err := LoadProjectConfig(s.Path)
	if err != nil || len(proj.Instances) == 0 {
		return nil, err
	}
	if err := s.instancesSupported(); err != nil {
		return nil, err
	}
	tld := EffectiveTLD()
	out := make([]Instance, 0, len(proj.Instances))
	for _, name := range slices.Sorted(maps.Keys(proj.Instances)) {
		cfg := proj.Instances[name]
		inst := Instance{Name: name, DB: cfg.DB, EnvOverrides: cfg.EnvOverrides}
		if cfg.Workers != nil {
			inst.Workers = *cfg.Workers
		}
		for _, d := range cfg.Domains {
			inst.Domains = append(inst.Domains, ProjectDomainKey(d, tld)+"."+tld)
		}
		if len(inst.Domains) == 0 && s.PrimaryDomain() != "" {
			inst.Domains = []string{name + "." + s.PrimaryDomain()}
		}
		out = append(out, inst)
	}
	if err := sqliteInstancesSeparate(s.Path, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Instance returns the named instance of the site.
func (s *Site) Instance(name string) (Instance, error) {
	all, err := s.Instances()
	if err != nil {
		return Instance{}, err
	}
	for _, inst := range all {
		if inst.Name == name {
			return inst, nil
		}
	}
	return Instance{}, &UnknownInstanceError{Site: s.Name, Name: name, Names: InstanceNames(all)}
}

// InstanceDomains lists every domain the site's instances serve, or none when
// lerd refused them.
func (s *Site) InstanceDomains() []string {
	all, _ := s.Instances()
	var out []string
	for _, inst := range all {
		out = append(out, inst.Domains...)
	}
	return out
}

// InstanceNames lists the names of instances, in their order.
func InstanceNames(all []Instance) []string {
	names := make([]string, len(all))
	for i, inst := range all {
		names[i] = inst.Name
	}
	return names
}

// instancesSupported refuses the runtimes that serve a site from a container or
// a process of its own, where one per instance is not built yet, and the native
// runtime, which has no tmpfs for an instance's values.
func (s *Site) instancesSupported() error {
	switch {
	case s.IsFrankenPHP():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it runs on FrankenPHP", s.Name)
	case s.IsCustomContainer(), s.IsCustomFPM():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it runs in a custom container", s.Name)
	case s.IsHostProxy():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it is served by a host process", s.Name)
	}
	return NativePHPUnsupported("instances:")
}

// sqliteInstancesSeparate refuses instances of a SQLite project unless each
// names a database file of its own, since one file would be shared silently.
func sqliteInstancesSeparate(dir string, all []Instance) error {
	fw := frameworkFor(dir)
	if fw == nil || fw.Env.SQLite == nil {
		return nil
	}
	file, format := fw.Env.Resolve(dir)
	if !serviceDetectedIn(fw.Env.SQLite.Detect, envfile.Values(filepath.Join(dir, file), format)) {
		return nil
	}
	b := DBEnvBindingFor(dir)
	key := b.NameKey
	if key == "" {
		key = b.URLKey
	}
	owner := map[string]string{}
	for _, inst := range all {
		db := strings.TrimSpace(b.Database(func(k string) string { return inst.EnvOverrides[k] }))
		if db == "" {
			return fmt.Errorf("instance %s of a SQLite project names no database file of its own; set %s under its env_overrides", inst.Name, key)
		}
		if other, ok := owner[db]; ok {
			return fmt.Errorf("instances %s and %s name the same database file %s", other, inst.Name, db)
		}
		owner[db] = inst.Name
	}
	return nil
}
