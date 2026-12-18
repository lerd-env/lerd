package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/envfile"
	"gopkg.in/yaml.v3"
)

// InstanceConfig is one entry under instances: in .lerd.yaml. A key left out
// takes the project's own value, so Workers is a pointer: an explicit [] runs none.
// WorkerOverrides is the instance's own worker_overrides, kept in .lerd.local.yaml.
type InstanceConfig struct {
	Domains         []string          `yaml:"domains,omitempty"`
	DB              ProjectDB         `yaml:"db,omitempty"`
	Workers         *[]string         `yaml:"workers,omitempty"`
	EnvOverrides    map[string]string `yaml:"env_overrides,omitempty"`
	WorkerOverrides map[string]bool   `yaml:"worker_overrides,omitempty"`
}

// MarshalYAML writes an instance that sets nothing as its bare name, test:,
// instead of the flow style {} that nothing else in .lerd.yaml uses.
func (c InstanceConfig) MarshalYAML() (any, error) {
	if reflect.ValueOf(c).IsZero() {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}, nil
	}
	type plain InstanceConfig
	return plain(c), nil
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
		inst.WorkerOverrides = maps.Clone(inst.WorkerOverrides)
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
		inst.WorkerOverrides = maps.Clone(inst.WorkerOverrides)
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
// carry the TLD, and its Workers are its workers: list, else the project's.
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

// WorktreeDomain is the domain the instance answers on in the worktree on branch.
func (i Instance) WorktreeDomain(branch string) string {
	return branch + "." + i.PrimaryDomain()
}

// InstanceNamePattern is the shape of an instance name, a DNS label; a caller
// taking a name from a request matches it where it enters, as a path guard.
var InstanceNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,48}[a-z0-9])?$`)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// ValidEnvKey reports whether k may name a key in env_overrides.
func ValidEnvKey(k string) bool { return envKeyPattern.MatchString(k) }

// ValidateInstanceName checks that name is a DNS label in the canonical form a
// group label or a sanitized branch has, so it is safe in a domain, a unit name
// and a file name.
func ValidateInstanceName(name string) error {
	if !InstanceNamePattern.MatchString(name) {
		return fmt.Errorf("instance name %q is not a valid host label (use lowercase letters, digits and hyphens)", name)
	}
	return nil
}

// validateInstances drops the instances .lerd.yaml cannot honour, naming each,
// as LoadProjectConfig does for its other keys.
func validateInstances(path string, cfg *ProjectConfig) {
	for _, name := range slices.Sorted(maps.Keys(cfg.Instances)) {
		if err := validateInstance(name, cfg.Instances[name]); err != nil {
			fmt.Printf("[WARN] %s: instances.%s: %v, ignoring the instance\n", path, name, err)
			delete(cfg.Instances, name)
		}
	}
}

func validateInstance(name string, inst InstanceConfig) error {
	if err := ValidateInstanceName(name); err != nil {
		return err
	}
	if inst.DB.Service != "" {
		return fmt.Errorf("db.service is not supported, an instance uses the app's database service; set db.database only")
	}
	if inst.DB.Database != "" {
		if err := ValidateDatabaseName(inst.DB.Database); err != nil {
			return err
		}
	}
	for _, d := range inst.Domains {
		if d == "" || strings.ContainsAny(d, domainForbidden) {
			return fmt.Errorf("invalid domain %q", d)
		}
	}
	for k := range inst.EnvOverrides {
		if !envKeyPattern.MatchString(k) {
			return fmt.Errorf("env_overrides key %q is not a variable name", k)
		}
	}
	return nil
}

// InstanceExistsError names an instance the site already declares.
type InstanceExistsError struct {
	Site string
	Name string
}

func (e *InstanceExistsError) Error() string {
	return fmt.Sprintf("%s already has an instance %q", e.Site, e.Name)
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

// DeclaredInstanceNames lists the instances dir's .lerd.yaml declares, sorted,
// whether or not lerd can run them, for finding what they left behind.
func DeclaredInstanceNames(dir string) []string {
	proj, err := LoadProjectConfig(dir)
	if err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(proj.Instances))
}

// WorkerInstances lists the instances that run a worker, by their workers:
// lists less any that a conflicting worker supersedes. ok is false when the
// worker runs once for the site: it is not per instance, or there are none.
func (s *Site) WorkerInstances(name string, w FrameworkWorker) (insts []Instance, ok bool) {
	if !w.IsPerInstance() {
		return nil, false
	}
	all, _ := s.Instances()
	return s.WorkerInstancesAmong(all, name, w)
}

// InstancesOfferingWorker is the instances a view shows a copy of the worker
// on, started or stopped: each whose values allow it and whose own workers do
// not supersede it, so an instance can start a copy the main does not run.
func (s *Site) InstancesOfferingWorker(name string, w FrameworkWorker) (insts []Instance, ok bool) {
	all, _ := s.Instances()
	if !w.IsPerInstance() || len(all) == 0 {
		return nil, false
	}
	for _, inst := range all {
		if !s.supersededOn(inst, name) && w.RulesHold(s.Path, s.InstanceValues(inst)) {
			insts = append(insts, inst)
		}
	}
	return insts, true
}

// WorkerInstancesAmong is WorkerInstances over the site's instances already
// resolved, all, for a caller that asks about every worker of the site.
func (s *Site) WorkerInstancesAmong(all []Instance, name string, w FrameworkWorker) (insts []Instance, ok bool) {
	if !w.IsPerInstance() || len(all) == 0 {
		return nil, false
	}
	for _, inst := range all {
		if inst.RunsWorker(name) && !s.supersededOn(inst, name) {
			insts = append(insts, inst)
		}
	}
	return insts, true
}

// WorktreeWorkerInstances is WorkerInstances for a worktree that runs the worker:
// a worktree keeps its own list, so every instance runs it there but one whose
// own workers: list leaves it out.
func (s *Site) WorktreeWorkerInstances(name string, w FrameworkWorker) (insts []Instance, ok bool) {
	if !w.IsPerInstance() {
		return nil, false
	}
	all, _ := s.Instances()
	if len(all) == 0 {
		return nil, false
	}
	proj, _ := LoadProjectConfig(s.Path)
	for _, inst := range all {
		if own := proj.Instances[inst.Name].Workers; own != nil && !slices.Contains(*own, name) {
			continue
		}
		if !s.supersededOn(inst, name) {
			insts = append(insts, inst)
		}
	}
	return insts, true
}

// supersededOn reports whether another worker the instance runs replaces name
// there: one saved on and allowed by its values whose conflicts_with names it,
// so lerd start keeps name down where starting that worker stopped it.
func (s *Site) supersededOn(inst Instance, name string) bool {
	return s.superseded(inst.Workers, s.InstanceValues(inst), name)
}

// superseded reports whether one of workers, allowed by values, declares
// conflicts_with name; nil values read the checkout's .env alone.
func (s *Site) superseded(workers []string, values map[string]string, name string) bool {
	fw, ok := GetFrameworkForDirLocal(s.Framework, s.Path)
	if !ok {
		return false
	}
	for _, other := range workers {
		def, ok := fw.Workers[other]
		if other == name || !ok || !slices.Contains(def.ConflictsWith, name) {
			continue
		}
		if def.RulesHold(s.Path, values) {
			return true
		}
	}
	return false
}

// InstancesRunningWorker is WorkerInstances narrowed to the instances where the
// worker's rules hold in their own values, as the start preflight reads them,
// so a surface shows and serves only the copies that can run.
func (s *Site) InstancesRunningWorker(name string, w FrameworkWorker) (insts []Instance, ok bool) {
	on, ok := s.WorkerInstances(name, w)
	for _, inst := range on {
		if w.RulesHold(s.Path, s.InstanceValues(inst)) {
			insts = append(insts, inst)
		}
	}
	return insts, ok
}

// ProxyTargets is where a worker's proxy is served: onSite, on the site's own
// domain, for a worker run once whose check holds in .env, and insts, each
// instance whose values let it run a worker run per instance.
func (s *Site) ProxyTargets(fw *Framework, np NamedProxy) (onSite bool, insts []Instance) {
	insts, perInstance := s.InstancesRunningWorker(np.Worker, fw.Workers[np.Worker])
	return !perInstance && fw.HasWorker(np.Worker, s.Path), insts
}

// WorkerProxyPort is the port a worker's server listens on: the one lerd pinned,
// else its port key from the instance's values or the checkout's .env, else the
// definition's default. inst is nil for the site's own worker.
func (s *Site) WorkerProxyPort(np NamedProxy, inst *Instance) int {
	if np.Proxy.PinnedPort() {
		if p := s.WorkerPorts[np.Worker]; p > 0 {
			return p
		}
	}
	port := np.Proxy.DefaultPort
	if port == 0 {
		port = 8080
	}
	key := np.Proxy.PortEnvKey
	if key == "" {
		return port
	}
	v := envfile.ReadKey(filepath.Join(s.Path, ".env"), key)
	if inst != nil {
		if own := s.InstanceValues(*inst)[key]; own != "" {
			v = own
		}
	}
	if p, err := strconv.Atoi(v); err == nil && p > 0 {
		port = p
	}
	return port
}

// InstanceDatabase names the database an instance uses on the app's database
// server: its db.database, else <site>_<instance>.
func (s *Site) InstanceDatabase(inst Instance) string {
	if inst.DB.Database != "" {
		return inst.DB.Database
	}
	return SiteSlug(s.Name) + "_" + SiteSlug(inst.Name)
}

// InstanceDBTargets are the databases the instances of the site checked out at
// dir use on its database server, none for a worktree or a file database.
func InstanceDBTargets(dir string) []DBTarget {
	site, err := FindSiteByPath(dir)
	if err != nil || site == nil || !SamePath(site.Path, dir) {
		return nil
	}
	t, onServer := DBTargetFor(dir)
	if !onServer {
		return nil
	}
	all, _ := site.Instances()
	out := make([]DBTarget, 0, len(all))
	for _, inst := range all {
		out = append(out, DBTarget{Service: t.Service, Database: site.InstanceDatabase(inst)})
	}
	return out
}

// MainRunsWorker reports whether the main checkout, which runs as no instance,
// runs the named worker: its workers: list with worker_overrides applied, less
// one a conflicting worker it runs supersedes, as on an instance.
func (s *Site) MainRunsWorker(name string) bool {
	proj, err := LoadProjectConfig(s.Path)
	if err != nil {
		return false
	}
	wanted := proj.WantedWorkers()
	return slices.Contains(wanted, name) && !s.superseded(wanted, nil, name)
}

// RunsWorker reports whether the instance runs the named worker.
func (i Instance) RunsWorker(name string) bool {
	return slices.Contains(i.Workers, name)
}

// RunSetupStep calls run once for the checkout, with no instance, and for a
// per_instance step of an app with instances once more as each instance; each
// is tried, so one failing does not skip the rest, and their failures are joined.
func (s *Site) RunSetupStep(sc FrameworkSetupCmd, run func(instance string) error) error {
	var insts []Instance
	if sc.PerInstance {
		var err error
		if insts, err = s.Instances(); err != nil {
			return err
		}
	}
	errs := []error{run("")}
	for _, inst := range insts {
		if err := run(inst.Name); err != nil {
			errs = append(errs, fmt.Errorf("instance %s: %w", inst.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Instances resolves the site's instances from its .lerd.yaml, sorted by name.
// A site without instances: returns none. A site lerd cannot run as instances
// returns an error that says why, and no instances.
func (s *Site) Instances() ([]Instance, error) {
	return s.instancesAgainst(nil)
}

// instancesAgainst is Instances with the other sites' units already built, or
// nil to build them once the cheaper checks pass.
func (s *Site) instancesAgainst(others unitOwners) ([]Instance, error) {
	proj, err := LoadProjectConfig(s.Path)
	if err != nil || len(proj.Instances) == 0 {
		return nil, err
	}
	if err := s.instancesSupported(); err != nil {
		return nil, err
	}
	out := s.resolveInstances(proj)
	if err := s.databaseFromEnv(); err != nil {
		return nil, err
	}
	if err := s.sqliteInstancesSeparate(out); err != nil {
		return nil, err
	}
	if err := serverInstancesKeepDB(s.Path, out); err != nil {
		return nil, err
	}
	if err := s.serverInstancesSeparate(out); err != nil {
		return nil, err
	}
	if err := s.instanceDatabasesFree(out); err != nil {
		return nil, err
	}
	if others == nil {
		others = s.otherSitesUnits(false)
	}
	if err := s.instanceUnitsFree(out, nil, others, false); err != nil {
		return nil, err
	}
	if err := s.instanceKeysFree(out); err != nil {
		return nil, err
	}
	return out, nil
}

// instanceUnitsFree refuses an instance whose units, -<inst> and -<inst>-<slug> in
// each worktree, another site runs. Its worktrees' units count only against a
// newcomer, since a worktree that collides is left out instead.
func (s *Site) instanceUnitsFree(all []Instance, worktrees []string, others unitOwners, newcomer bool) error {
	owner := map[string]string{}
	for name, o := range others {
		if newcomer || !o.worktree {
			owner[name] = o.site
		}
	}
	for _, inst := range all {
		names := []string{s.Name + "-" + inst.Name}
		for _, path := range worktrees {
			names = append(names, s.Name+"-"+inst.Name+"-"+WorktreeUnitSlug(filepath.Base(path)))
		}
		for _, name := range names {
			if other, ok := owner[name]; ok {
				return fmt.Errorf("instance %s of %s would share its worker units, lerd-<worker>-%s, with site %s; rename one", inst.Name, s.Name, name, other)
			}
		}
	}
	return s.worktreeUnitsFree(all, worktrees)
}

// WorktreeUnitsFree refuses a worktree to be checked out at path whose units
// for the app's instances are already another's, before git makes it.
func (s *Site) WorktreeUnitsFree(path string) error {
	if c := s.WorktreeInstanceClash(path); c.Taken() {
		return fmt.Errorf("worktree %s of %s: %s; pick another directory", filepath.Base(path), s.Name, c)
	}
	return nil
}

// WorktreeClash names a unit a worktree would run that is already another's.
// OwnUnits marks the worktree's own lerd-<worker>-<site>-<slug> as the one taken,
// so it runs no worker at all; else it runs only no instance.
type WorktreeClash struct {
	Unit, Owner string
	OwnUnits    bool
}

// Taken reports whether the worktree clashes at all.
func (c WorktreeClash) Taken() bool { return c.Owner != "" }

func (c WorktreeClash) String() string {
	return fmt.Sprintf("lerd-<worker>-%s would be %s's unit", c.Unit, c.Owner)
}

// WorktreeInstanceClash names what runs a unit the worktree at wtPath would run:
// its own, which any instance's wins, even on a site without instances, or its
// copy of an instance, which any other site's wins. Such a worktree is left out.
func (s *Site) WorktreeInstanceClash(wtPath string) WorktreeClash {
	others := s.otherSitesUnits(len(DeclaredInstanceNames(s.Path)) == 0)
	all, err := s.instancesAgainst(others)
	if err != nil {
		all = nil
	}
	owner := map[string]string{}
	for name, o := range others {
		if o.instance {
			owner[name] = "site " + o.site
		}
	}
	for _, inst := range all {
		owner[s.Name+"-"+inst.Name] = "instance " + inst.Name
	}
	slug := WorktreeUnitSlug(filepath.Base(wtPath))
	for _, p := range s.worktreeCheckouts() {
		other := WorktreeUnitSlug(filepath.Base(p))
		if other == slug {
			continue
		}
		for _, inst := range all {
			owner[s.Name+"-"+inst.Name+"-"+other] = "worktree " + filepath.Base(p) + "'s copy of instance " + inst.Name
		}
	}
	if other, ok := owner[s.Name+"-"+slug]; ok {
		return WorktreeClash{Unit: s.Name + "-" + slug, Owner: other, OwnUnits: true}
	}
	for name, o := range others {
		owner[name] = "site " + o.site
	}
	for _, inst := range all {
		name := s.Name + "-" + inst.Name + "-" + slug
		if other, ok := owner[name]; ok {
			return WorktreeClash{Unit: name, Owner: other}
		}
	}
	return WorktreeClash{}
}

// unitOwner is the site that runs a unit, whether an instance of it runs the
// unit, and whether it runs in one of its worktrees.
type unitOwner struct {
	site               string
	instance, worktree bool
}

// otherSitesUnits maps each unit name, lerd-<worker>-<name>, that another site
// runs to its owner: the site's own, its instances', and their copies in its
// worktrees. instancesOnly skips the sites without instances.
func (s *Site) otherSitesUnits(instancesOnly bool) unitOwners {
	owner := unitOwners{}
	reg, err := LoadSites()
	if err != nil {
		return owner
	}
	for _, o := range reg.Sites {
		if o.Name == s.Name {
			continue
		}
		insts := DeclaredInstanceNames(o.Path)
		if instancesOnly && len(insts) == 0 {
			continue
		}
		bases := []string{o.Name}
		for _, inst := range insts {
			bases = append(bases, o.Name+"-"+inst)
		}
		paths := o.worktreeCheckouts()
		for i, base := range bases {
			owner.add(base, unitOwner{site: o.Name, instance: i > 0})
			for _, p := range paths {
				owner.add(base+"-"+WorktreeUnitSlug(filepath.Base(p)), unitOwner{site: o.Name, instance: i > 0, worktree: true})
			}
		}
	}
	return owner
}

// unitOwners maps a unit name to what runs it.
type unitOwners map[string]unitOwner

// add records u as running name. Two owners of one name merge, so neither's
// claim is lost: an instance runs it if either says so, a worktree only if both
// do, and the site named is the instance's.
func (m unitOwners) add(name string, u unitOwner) {
	if prev, ok := m[name]; ok {
		if prev.instance || !u.instance {
			u.site = prev.site
		}
		u.instance = u.instance || prev.instance
		u.worktree = u.worktree && prev.worktree
	}
	m[name] = u
}

// worktreeCheckouts lists the paths of the site's worktrees, or none before cli
// wires WorktreeCheckouts.
func (s *Site) worktreeCheckouts() []string {
	if WorktreeCheckouts == nil {
		return nil
	}
	return WorktreeCheckouts(s)
}

// worktreeUnitsFree refuses an instance whose units, -<inst> on the checkout and
// -<inst>-<slug> in each worktree, a worktree's own units or another instance's share.
func (s *Site) worktreeUnitsFree(all []Instance, worktrees []string) error {
	owner := map[string]string{}
	var slugs []string
	for _, path := range worktrees {
		slug := WorktreeUnitSlug(filepath.Base(path))
		owner[slug] = "worktree " + filepath.Base(path)
		slugs = append(slugs, slug)
	}
	for _, inst := range all {
		suffixes := []string{inst.Name}
		for _, slug := range slugs {
			suffixes = append(suffixes, inst.Name+"-"+slug)
		}
		for _, suffix := range suffixes {
			if other, taken := owner[suffix]; taken && other != "instance "+inst.Name {
				return fmt.Errorf("instance %s of %s would share its worker units, lerd-<worker>-%s-%s, with %s; rename one", inst.Name, s.Name, s.Name, suffix, other)
			}
			owner[suffix] = "instance " + inst.Name
		}
	}
	return nil
}

// instanceKeysFree refuses an instance whose values key, <site>@<inst>, another
// registered site holds as its own name, or as the start of its worktrees' keys.
func (s *Site) instanceKeysFree(all []Instance) error {
	reg, err := LoadSites()
	if err != nil {
		return nil
	}
	for _, inst := range all {
		key := ProvidedEnvKey(s.Name, inst.Name, "")
		for _, o := range reg.Sites {
			if o.Name == key || strings.HasPrefix(o.Name, key+"@") {
				return fmt.Errorf("instance %s of %s would share its values with site %s, whose name holds '@'; rename one", inst.Name, s.Name, o.Name)
			}
		}
	}
	return nil
}

// resolveInstances gives each declared instance its domains under the TLD and
// the workers instanceWorkers resolves for it.
func (s *Site) resolveInstances(proj *ProjectConfig) []Instance {
	tld := EffectiveTLD()
	declared := proj.Instances
	out := make([]Instance, 0, len(declared))
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		cfg := declared[name]
		inst := Instance{Name: name, DB: cfg.DB, Workers: proj.instanceWorkers(cfg), EnvOverrides: cfg.EnvOverrides}
		for _, d := range cfg.Domains {
			inst.Domains = append(inst.Domains, ProjectDomainKey(d, tld)+"."+tld)
		}
		if len(inst.Domains) == 0 && s.PrimaryDomain() != "" {
			inst.Domains = []string{name + "." + s.PrimaryDomain()}
		}
		out = append(out, inst)
	}
	return out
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

// AddInstance declares a new instance in the site's committed .lerd.yaml, after
// checking it as lerd would resolve it, so nothing is written that would then
// be ignored or refused.
func (s *Site) AddInstance(name string, inst InstanceConfig) error {
	cfg, err := s.withNewInstance(name, inst)
	if err != nil {
		return err
	}
	return SaveProjectConfig(s.Path, cfg)
}

// CheckNewInstance is AddInstance's refusals without the write.
func (s *Site) CheckNewInstance(name string, inst InstanceConfig) error {
	_, err := s.withNewInstance(name, inst)
	return err
}

// withNewInstance is the project config with the instance in it, checked.
func (s *Site) withNewInstance(name string, inst InstanceConfig) (*ProjectConfig, error) {
	if err := validateInstance(name, inst); err != nil {
		return nil, err
	}
	if err := s.instancesSupported(); err != nil {
		return nil, err
	}
	if err := committedInstancesValid(s.Path); err != nil {
		return nil, err
	}
	cfg, err := LoadProjectConfig(s.Path)
	if err != nil {
		return nil, err
	}
	if _, exists := cfg.Instances[name]; exists {
		return nil, &InstanceExistsError{Site: s.Name, Name: name}
	}
	cfg.Instances = cfg.Instances.clone()
	if cfg.Instances == nil {
		cfg.Instances = Instances{}
	}
	cfg.Instances[name] = inst
	all := s.resolveInstances(cfg)
	for _, resolved := range all {
		if resolved.Name != name {
			continue
		}
		if err := s.InstanceDomainsFree(resolved); err != nil {
			return nil, err
		}
	}
	if err := s.databaseFromEnv(); err != nil {
		return nil, err
	}
	if err := s.sqliteInstancesSeparate(all); err != nil {
		return nil, err
	}
	if err := serverInstancesKeepDB(s.Path, all); err != nil {
		return nil, err
	}
	if err := s.serverInstancesSeparate(all); err != nil {
		return nil, err
	}
	if err := s.instanceDatabasesFree(all); err != nil {
		return nil, err
	}
	if err := s.instanceUnitsFree(all, s.worktreeCheckouts(), s.otherSitesUnits(false), true); err != nil {
		return nil, err
	}
	return cfg, nil
}

// InstanceDomainsFree refuses an instance whose domain a site serves, its own
// too, or another instance declares, of this site or of another.
func (s *Site) InstanceDomainsFree(inst Instance) error {
	for _, d := range inst.Domains {
		if owner, err := FindSiteByDomain(d); err == nil {
			return fmt.Errorf("domain %s is already used by site %q", d, owner.Name)
		}
	}
	reg, err := LoadSites()
	if err != nil {
		return nil
	}
	for _, o := range reg.Sites {
		others, _ := o.Instances()
		for _, other := range others {
			if o.Name == s.Name && other.Name == inst.Name {
				continue
			}
			if d, ok := sharedDomain(inst.Domains, other.Domains); ok {
				return fmt.Errorf("domain %s is already used by instance %q of site %q", d, other.Name, o.Name)
			}
		}
	}
	return nil
}

// sharedDomain is the first of a's domains that b lists too.
func sharedDomain(a, b []string) (string, bool) {
	for _, d := range a {
		if slices.Contains(b, d) {
			return d, true
		}
	}
	return "", false
}

// committedInstancesValid refuses a save while .lerd.yaml holds an instance
// LoadProjectConfig drops, since writing back what it kept would delete it.
func committedInstancesValid(dir string) error {
	root, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}
	node := mappingValue(root, "instances")
	if node == nil {
		return nil
	}
	var declared Instances
	if err := node.Decode(&declared); err != nil {
		return fmt.Errorf(".lerd.yaml: instances: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if err := validateInstance(name, declared[name]); err != nil {
			return fmt.Errorf(".lerd.yaml: instances.%s: %w, fix or remove it first", name, err)
		}
	}
	return nil
}

// RemoveInstance takes an instance out of the site's committed .lerd.yaml. One
// that .lerd.local.yaml declares is refused; its worker_overrides go with it.
func (s *Site) RemoveInstance(name string) error {
	if err := committedInstancesValid(s.Path); err != nil {
		return err
	}
	cfg, err := LoadProjectConfig(s.Path)
	if err != nil {
		return err
	}
	if _, ok := cfg.Instances[name]; !ok {
		return &UnknownInstanceError{Site: s.Name, Name: name, Names: slices.Sorted(maps.Keys(cfg.Instances))}
	}
	local, err := loadMapping(LocalOverridePath(s.Path))
	if err != nil {
		return err
	}
	entry := mappingValue(mappingValue(local, "instances"), name)
	if entry != nil && !onlyWorkerOverrides(entry) {
		return fmt.Errorf("instance %q is declared in %s too; remove it there", name, LocalOverrideFile)
	}
	// Its worker_overrides go first, so a failed write leaves the instance whole.
	if entry != nil {
		if err := setLocalOverrideNested(s.Path, nil, "instances", name); err != nil {
			return err
		}
	}
	cfg.Instances = cfg.Instances.clone()
	delete(cfg.Instances, name)
	if len(cfg.Instances) == 0 {
		cfg.Instances = nil
	}
	return SaveProjectConfig(s.Path, cfg)
}

// ForgetInstanceWorkerOverrides drops the local worker_overrides of an instance
// .lerd.yaml no longer declares, so adding it again starts from the lists.
func ForgetInstanceWorkerOverrides(dir, name string) error {
	if !slices.Contains(overrideOnlyInstances(filepath.Join(dir, ".lerd.yaml"), LocalOverridePath(dir)), name) {
		return nil
	}
	err := setLocalOverrideNested(dir, nil, "instances", name)
	invalidateProjectConfigCache(dir)
	return err
}

// onlyWorkerOverrides reports whether a local instances entry holds nothing
// but worker_overrides, which choose workers for an instance and declare none.
func onlyWorkerOverrides(entry *yaml.Node) bool {
	return entry.Kind == yaml.MappingNode && len(entry.Content) == 2 && entry.Content[0].Value == "worker_overrides"
}

// overrideOnlyInstances lists the instances the local file at localPath names
// only for their worker_overrides and the file at path does not declare, which
// LoadProjectConfig drops, so a stale choice never brings an instance back.
func overrideOnlyInstances(path, localPath string) []string {
	local, err := loadMapping(localPath)
	if err != nil {
		return nil
	}
	insts := mappingValue(local, "instances")
	if insts == nil || insts.Kind != yaml.MappingNode {
		return nil
	}
	base, _ := loadMapping(path)
	declared := mappingValue(base, "instances")
	var out []string
	for i := 0; i+1 < len(insts.Content); i += 2 {
		if name := insts.Content[i].Value; mappingValue(declared, name) == nil && onlyWorkerOverrides(insts.Content[i+1]) {
			out = append(out, name)
		}
	}
	return out
}

// OnInstanceURLChange, when set, rewrites the site's instance values after its
// scheme or domain changed, since they bake both in; cli wires it, as writing
// them may run the site's env provider.
var OnInstanceURLChange func(site *Site)

// RefreshInstanceValues hands the site to OnInstanceURLChange when cli set it.
func RefreshInstanceValues(site *Site) {
	if OnInstanceURLChange != nil {
		OnInstanceURLChange(site)
	}
}

// InstanceValues are the values one instance's processes get on top of the
// checkout's env file: the base URL and database name, the env_overrides of the
// app and of its project's root, the framework's instance_env, then its own.
func (s *Site) InstanceValues(inst Instance) map[string]string {
	return s.instanceValues(inst, "", "")
}

// WorktreeInstance is the instance as the worktree on branch serves it: under
// the worktree's label, and on a copy of its database named for the branch
// when the worktree has a database of its own.
func (s *Site) WorktreeInstance(inst Instance, branch string) Instance {
	inst.Domains = []string{inst.WorktreeDomain(branch)}
	if e, ok, _ := FindWorktreeDB(s.Name, branch); ok && e.Provider == "" && !e.Leftover {
		inst.DB.Database = WorktreeDBName(s.InstanceDatabase(inst), branch)
	}
	return inst
}

// WorktreeInstanceValues are InstanceValues for the instance as the worktree
// on branch, checked out at wtPath, serves it, with the env_overrides a
// worktree takes, {{branch}} too, and the worktree's own connection options.
func (s *Site) WorktreeInstanceValues(inst Instance, branch, wtPath string) map[string]string {
	return s.instanceValues(s.WorktreeInstance(inst, branch), branch, wtPath)
}

// warnedInstanceEnv holds the instance_env keys already reported for an
// unknown placeholder, since lerd resolves the values many times in one run.
var warnedInstanceEnv sync.Map

// instanceValues resolves an instance's values; branch and wtPath name the
// worktree's checkout, or are "" for the main checkout.
func (s *Site) instanceValues(inst Instance, branch, wtPath string) map[string]string {
	scheme := "http"
	if s.Secured {
		scheme = "https"
	}
	domain := inst.PrimaryDomain()
	tmpl := EnvTemplate(s.Path, domain, scheme)
	// {{instance_key}} names the instance in this checkout as its values file
	// does, so state it shares by name, such as a Redis prefix, is its own.
	own := strings.NewReplacer("{{instance}}", inst.Name, "{{instance_key}}", ProvidedEnvKey(s.Name, inst.Name, branch))
	expand := func(v string) string {
		return tmpl.Replace(own.Replace(v))
	}
	values := map[string]string{}
	if _, key := URLTargetFor(s.Path); key != "" {
		values[key] = SiteURL(domain, s.Secured)
	}
	if _, onServer := DBTargetFor(s.Path); onServer {
		b := DBEnvBindingFor(s.Path)
		if b.URLKey != "" || b.NameKey != "" {
			maps.Copy(values, b.NameUpdate(WorktreeEnvReader(b, s.Path, wtPath), s.InstanceDatabase(inst)))
		}
	}
	if key, v := s.defaultSQLiteValue(inst); v != "" {
		values[key] = v
	}
	// The project's map never picks the database, as in the main checkout, so
	// each instance keeps its own.
	shared := EnvOverrides(s.Path, domain, scheme, wtPath != "")
	// The root's values for an app of a project are its env_overrides too, and
	// win on a clash as they do in its env file; one that cannot resolve is left out.
	if s.Project != "" {
		inSlot := *s
		inSlot.Domains = []string{domain}
		values, _ := ProjectAppValues(inSlot)
		if shared == nil {
			shared = map[string]string{}
		}
		maps.Copy(shared, values)
	}
	DropDBConnectionKeys(frameworkFor(s.Path), DBEnvBindingFor(s.Path), shared)
	// An empty app key leaves the checkout's working one in place, as in the main checkout.
	if fw := frameworkFor(s.Path); fw != nil && fw.Env.KeyGeneration != nil && envfile.Unquoted(shared)[fw.Env.KeyGeneration.EnvKey] == "" {
		delete(shared, fw.Env.KeyGeneration.EnvKey)
	}
	for k, v := range shared {
		values[k] = strings.ReplaceAll(v, "{{instance}}", inst.Name)
	}
	if fw := frameworkFor(s.Path); fw != nil {
		for k, v := range fw.InstanceEnv {
			v = expand(v)
			if p := UnknownPlaceholder(v); p != "" {
				if _, seen := warnedInstanceEnv.LoadOrStore([2]string{k, p}, true); !seen {
					fmt.Fprintf(os.Stderr, "lerd: instance_env %s uses %s, a placeholder this lerd does not know; update lerd\n", k, p)
				}
				continue
			}
			values[k] = v
		}
	}
	for k, v := range inst.EnvOverrides {
		values[k] = expand(v)
	}
	return values
}

// ResolveInstance picks the instance a command that boots the app runs as. No
// name runs it as the main checkout, ok false, and then the site's instances
// are not even read, so a refusal stays the link's.
func (s *Site) ResolveInstance(name string) (inst Instance, ok bool, err error) {
	return s.ResolveInstanceOr(name, "")
}

// ResolveInstanceOr is ResolveInstance taking fallback, the instance the
// caller's shell runs as, when no name is given and the site has instances.
func (s *Site) ResolveInstanceOr(name, fallback string) (inst Instance, ok bool, err error) {
	if name == "" {
		if fallback == "" {
			return Instance{}, false, nil
		}
		if all, _ := s.Instances(); len(all) == 0 {
			return Instance{}, false, nil
		}
		name = fallback
	}
	all, err := s.Instances()
	if err != nil {
		return Instance{}, false, err
	}
	if len(all) == 0 {
		return Instance{}, false, fmt.Errorf("%s declares no instances, so it takes no -i", s.Name)
	}
	inst, err = s.Instance(name)
	return inst, err == nil, err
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

// DeclaredInstanceDomains lists every domain .lerd.yaml gives an instance, one
// lerd refuses to serve too, so a worktree's address holds while it is fixed.
func (s *Site) DeclaredInstanceDomains() []string {
	proj, err := LoadProjectConfig(s.Path)
	if err != nil || len(proj.Instances) == 0 {
		return nil
	}
	var out []string
	for _, inst := range s.resolveInstances(proj) {
		out = append(out, inst.Domains...)
	}
	return out
}

// DeclaredInstance is the named instance as .lerd.yaml declares it, one lerd
// refuses to serve too, so naming its address needs none of Instances' checks.
func (s *Site) DeclaredInstance(name string) (Instance, error) {
	proj, err := LoadProjectConfig(s.Path)
	if err != nil {
		return Instance{}, err
	}
	all := s.resolveInstances(proj)
	for _, inst := range all {
		if inst.Name == name {
			return inst, nil
		}
	}
	return Instance{}, &UnknownInstanceError{Site: s.Name, Name: name, Names: InstanceNames(all)}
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
// a process of its own, where one per instance is not built yet.
func (s *Site) instancesSupported() error {
	switch {
	case s.IsFrankenPHP():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it runs on FrankenPHP", s.Name)
	case s.IsCustomContainer(), s.IsCustomFPM():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it runs in a custom container", s.Name)
	case s.IsHostProxy():
		return fmt.Errorf("%s declares instances:, which need the shared PHP-FPM runtime, and it is served by a host process", s.Name)
	case strings.Contains(s.Name, "@"):
		return fmt.Errorf("%s declares instances:, and its name holds '@', which lerd keeps to name an instance's values; relink it under a name without '@'", s.Name)
	}
	return nil
}

// onSQLite reports whether the project in dir keeps its database in a file.
func onSQLite(dir string) bool {
	fw := frameworkFor(dir)
	if fw == nil || fw.Env.SQLite == nil {
		return false
	}
	file, format := fw.Env.Resolve(dir)
	return serviceDetectedIn(fw.Env.SQLite.Detect, envfile.Values(filepath.Join(dir, file), format))
}

// siblingSQLiteFile names the database file of instance name beside main's, so
// database/database.sqlite gives database/database_eu.sqlite; a URL keeps the
// rest of it. "" when main is no file, such as :memory:.
func siblingSQLiteFile(main, name string) string {
	file, query, hasQuery := strings.Cut(main, "?")
	if file == "" || strings.HasSuffix(file, "/") || strings.Contains(file, ":memory:") {
		return ""
	}
	ext := path.Ext(file)
	out := strings.TrimSuffix(file, ext) + "_" + name + ext
	if hasQuery {
		out += "?" + query
	}
	return out
}

// defaultSQLiteValue is the key and value that give inst a database file of its
// own when it names none. It is resolved, not written to .lerd.yaml, so the
// instance still works once the project moves to a database server.
func (s *Site) defaultSQLiteValue(inst Instance) (key, value string) {
	if inst.DB.Database != "" || !onSQLite(s.Path) {
		return "", ""
	}
	b := DBEnvBindingFor(s.Path)
	if key = b.NameKey; key == "" {
		key = b.URLKey
	}
	if _, own := inst.EnvOverrides[key]; own || key == "" {
		return "", ""
	}
	main := strings.TrimSpace(strings.Trim(envfile.Reader(filepath.Join(s.Path, b.File), b.Format)(key), `"'`))
	if main == "" {
		for _, kv := range frameworkFor(s.Path).Env.SQLite.Vars {
			if k, v, _ := strings.Cut(kv, "="); k == key {
				main = v
			}
		}
	}
	return key, siblingSQLiteFile(main, inst.Name)
}

// databaseFromEnv refuses instances of a framework that takes its database from
// a PHP file, where every instance reads the main's. A file that names none
// itself, such as one reading the environment, is the project's to handle.
func (s *Site) databaseFromEnv() error {
	fw := frameworkFor(s.Path)
	if fw == nil || len(fw.Env.Services) == 0 && fw.Env.SQLite == nil {
		return nil
	}
	file, format := fw.Env.Resolve(s.Path)
	if fw.Env.AppFile != "" {
		file, format = fw.Env.AppFile, fw.Env.appFormat()
	}
	if !strings.HasPrefix(format, "php-") {
		return nil
	}
	b := DBEnvBindingFor(s.Path)
	if _, err := os.Stat(filepath.Join(s.Path, file)); err == nil && b.Database(envfile.Reader(filepath.Join(s.Path, file), format)) == "" {
		return nil
	}
	return fmt.Errorf("%s cannot run as instances yet: the database is set in %s, which every instance reads, so they would all use the main's", s.Name, file)
}

// InstanceDatabaseUnknown reports whether lerd has no way to give an instance a
// database of its own: neither the framework nor the project's env names one.
func (s *Site) InstanceDatabaseUnknown() bool {
	if _, onServer := DBTargetFor(s.Path); onServer {
		return false
	}
	fw := frameworkFor(s.Path)
	return fw == nil || len(fw.Env.Services) == 0 && fw.Env.SQLite == nil
}

// InstanceSQLiteFile is the database file inst names, as PHP gets it, so
// database/{{instance}}.sqlite is a file per instance; "" on a database server.
func (s *Site) InstanceSQLiteFile(inst Instance) string {
	if !onSQLite(s.Path) {
		return ""
	}
	vals := envfile.Unquoted(s.InstanceValues(inst))
	def, _ := s.defaultSQLiteValue(inst)
	read := func(k string) string {
		if _, own := inst.EnvOverrides[k]; !own && k != def {
			return ""
		}
		return vals[k]
	}
	b := DBEnvBindingFor(s.Path)
	if b.URLKey != "" {
		return SQLiteDSNPath(read(b.URLKey))
	}
	return strings.TrimSpace(b.Database(read))
}

// sqliteInstancesSeparate refuses instances of a SQLite project unless each
// names a database file of its own, not the main's, since one file would be
// shared silently.
func (s *Site) sqliteInstancesSeparate(all []Instance) error {
	dir := s.Path
	if !onSQLite(dir) {
		return nil
	}
	b := DBEnvBindingFor(dir)
	key := b.NameKey
	if key == "" {
		key = b.URLKey
	}
	// Compared as the file it names, so ./database/eu.sqlite matches database/eu.sqlite.
	fileOf := func(db string) string {
		if filepath.IsAbs(db) {
			return filepath.Clean(db)
		}
		return filepath.Join(dir, db)
	}
	read := envfile.Reader(filepath.Join(dir, b.File), b.Format)
	main := strings.TrimSpace(b.Database(read))
	if b.URLKey != "" {
		main = SQLiteDSNPath(read(b.URLKey))
	}
	owner := map[string]string{}
	for _, inst := range all {
		db := s.InstanceSQLiteFile(inst)
		if db == "" {
			return fmt.Errorf("instance %s of a SQLite project names no database file of its own; set %s under its env_overrides", inst.Name, key)
		}
		file := fileOf(db)
		if main != "" && file == fileOf(main) {
			return fmt.Errorf("instance %s names the app's database file %s", inst.Name, db)
		}
		if other, ok := owner[file]; ok {
			return fmt.Errorf("instances %s and %s name the same database file %s", other, inst.Name, db)
		}
		owner[file] = inst.Name
	}
	return nil
}

// serverInstancesKeepDB refuses an instance of a project on a database server
// whose env_overrides set a connection key, since lerd creates only the
// database db.database names and the instance would boot on another.
func serverInstancesKeepDB(dir string, all []Instance) error {
	if _, onServer := DBTargetFor(dir); !onServer {
		return nil
	}
	keys := DBConnectionKeys(frameworkFor(dir), DBEnvBindingFor(dir))
	for _, inst := range all {
		for _, k := range slices.Sorted(maps.Keys(inst.EnvOverrides)) {
			if slices.Contains(keys, k) {
				return fmt.Errorf("instance %s sets %s under env_overrides; name its database with db.database instead", inst.Name, k)
			}
		}
	}
	return nil
}

// serverInstancesSeparate refuses instances on a database server that name the
// same database, or the app's own, as sqliteInstancesSeparate does for files,
// since removing one would drop the other's database.
func (s *Site) serverInstancesSeparate(all []Instance) error {
	t, onServer := DBTargetFor(s.Path)
	if !onServer {
		return nil
	}
	owner := map[string]string{}
	for _, inst := range all {
		db := s.InstanceDatabase(inst)
		if db == t.Database {
			return fmt.Errorf("instance %s names the app's database %s", inst.Name, db)
		}
		if other, ok := owner[db]; ok {
			return fmt.Errorf("instances %s and %s name the same database %s", other, inst.Name, db)
		}
		owner[db] = inst.Name
	}
	return nil
}

// WorktreeCheckouts, when set, lists the paths of the site's worktree checkouts;
// cli wires it, since reading them takes the git package.
var WorktreeCheckouts func(site *Site) []string

// WorktreeOf, when set, resolves a worktree checkout to its site and branch
// label; cli wires it, since reading the branch takes the git package.
var WorktreeOf func(dir string) (*Site, string, bool)

// InstanceDatabaseFor names the database of the instance a db command in cwd,
// a checkout or worktree, runs as, name else fallback as ResolveInstanceOr
// takes them, or none for a checkout without instances on a database server.
func InstanceDatabaseFor(cwd, name, fallback string) (string, error) {
	site, err := FindSiteByPath(cwd)
	branch := ""
	if err != nil || site == nil || !SamePath(site.Path, cwd) {
		site = nil
		if WorktreeOf != nil {
			if s, b, ok := WorktreeOf(cwd); ok {
				site, branch = s, b
			}
		}
	}
	if site == nil {
		if name != "" {
			return "", fmt.Errorf("an instance was named, and %s is no app's checkout", cwd)
		}
		return "", nil
	}
	if _, onServer := DBTargetFor(cwd); !onServer {
		if name != "" {
			return "", fmt.Errorf("%s keeps no database on a server, so it takes no -i", site.Name)
		}
		return "", nil
	}
	inst, ok, err := site.ResolveInstanceOr(name, fallback)
	if !ok {
		return "", err
	}
	if branch != "" {
		inst = site.WorktreeInstance(inst, branch)
	}
	return site.InstanceDatabase(inst), nil
}
