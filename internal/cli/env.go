package cli

import (
	"bufio"
	"cmp"
	crand "crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"charm.land/huh/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/servicewake"
	"github.com/geodro/lerd/internal/sitedoctor"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/sitetpl"
	"github.com/spf13/cobra"
)

// hostProxyLoopback is the address a host-proxy app uses to reach lerd services.
// Host-proxy apps run on the host, off the podman bridge, so they reach services
// through the loopback ports those services publish rather than container DNS.
const hostProxyLoopback = "127.0.0.1"

// usesLoopbackServices reports whether a site's PHP runs on the host rather than
// in a container, which decides how it reaches lerd services: loopback and the
// published host ports instead of container DNS names.
func usesLoopbackServices(site *config.Site) bool {
	return site.IsHostProxy() || site.IsNative()
}

// usesLoopbackServicesIn is usesLoopbackServices against a runtime mode given to
// it rather than read from the config, so the callers that already know the mode
// (or have to work without a config on disk) share the same rule.
func usesLoopbackServicesIn(site *config.Site, mode string) bool {
	return site.IsHostProxy() || site.ServedNatively(mode)
}

// rewriteEnvForHostProxy adapts lerd's computed service connection values for a
// host-proxy app. Bare "lerd-*" hostnames become 127.0.0.1, and *_PORT values
// map from the container port to the service's published host port (e.g. mariadb
// 3306 -> 3411). Containerised sites keep the container DNS names untouched.
func rewriteEnvForHostProxy(updates map[string]string, serviceNames []string) {
	// Sort so a container port shared by two services (e.g. mysql and mariadb
	// both on 3306) resolves to a stable host port rather than whichever map
	// iteration happened to land last.
	names := append([]string(nil), serviceNames...)
	sort.Strings(names)
	containerToHost := map[string]string{}
	for _, name := range names {
		for _, mapping := range servicePortMappings(name) {
			if host, container, ok := splitHostContainerPort(mapping); ok {
				if _, seen := containerToHost[container]; !seen {
					containerToHost[container] = host
				}
			}
		}
	}
	// Which container port each service listens on, so a host-only value can
	// keep a port that has no sibling key to live in.
	serviceContainerPort := map[string]string{}
	serviceHostPorts := map[string]map[string]string{}
	for _, name := range names {
		for _, mapping := range servicePortMappings(name) {
			if host, container, ok := splitHostContainerPort(mapping); ok {
				if _, seen := serviceContainerPort[name]; !seen {
					serviceContainerPort[name] = container
				}
				if serviceHostPorts[name] == nil {
					serviceHostPorts[name] = map[string]string{}
				}
				if _, seen := serviceHostPorts[name][container]; !seen {
					serviceHostPorts[name][container] = host
				}
			}
		}
	}
	applyHostProxyEnvWithPorts(updates, containerToHost, serviceContainerPort, serviceHostPorts)
}

// LoopbackServiceEnv rewrites one service's suggested env the way a site
// served from the host gets it: 127.0.0.1 and the published port.
func LoopbackServiceEnv(env map[string]string, service string) {
	rewriteEnvForHostProxy(env, []string{service})
}

// loopbackServiceNames lists the services whose container port must be mapped
// to the published host port. Every known service is included, not just the
// ones a .lerd.yaml declares: a project without that file still has a DSN
// naming lerd-mysql:3306, and leaving it out of the map rewrites the host to
// loopback while keeping the container's port, which on a machine running its
// own MySQL on 3306 connects successfully to the wrong database. Mapping a
// service the project does not use costs nothing, since only tokens actually
// present in the values are rewritten.
func loopbackServiceNames(declared map[string]bool, known []string) []string {
	seen := make(map[string]bool, len(declared)+len(known))
	names := make([]string, 0, len(declared)+len(known))
	add := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for n := range declared {
		add(n)
	}
	for _, n := range known {
		add(n)
	}
	return names
}

// applyServiceDomainEnv repoints URL-shaped values at the domain a service is
// served on. A service with a domain is one whose URLs leave the machine's own
// processes and reach a browser, and the container name lerd otherwise writes
// resolves nowhere out there. Only values carrying a scheme are touched, so a
// bare connection host (REDIS_HOST=lerd-redis) is left where it belongs.
func applyServiceDomainEnv(updates map[string]string, domains map[string]string, ports, served map[string]int) {
	if len(domains) == 0 {
		return
	}
	// Sorted so a value naming two services rewrites the same way every run.
	names := make([]string, 0, len(domains))
	for name := range domains {
		names = append(names, name)
	}
	sort.Strings(names)

	for key, value := range updates {
		if !strings.Contains(value, "://") {
			continue
		}
		rewritten := value
		for _, name := range names {
			target := "https://" + domains[name]
			rewritten = rewriteContainerURL(rewritten, name, target, served[name])
			if port := ports[name]; port > 0 {
				host := fmt.Sprintf(":%d", port)
				rewritten = strings.ReplaceAll(rewritten, "http://localhost"+host, target)
				rewritten = strings.ReplaceAll(rewritten, "http://127.0.0.1"+host, target)
			}
		}
		// The container port survives the host swap ("https://rustfs.test:9000"),
		// while the domain is served on nginx's.
		for _, name := range names {
			rewritten = config.SetServiceURLPort(rewritten, domains[name])
		}
		if rewritten != value {
			updates[key] = rewritten
		}
	}
}

// rewriteContainerURL points http://lerd-<name> at the domain, but only where the
// URL names the port the domain serves, or no port. A service with a second port
// keeps it on the container name; served of 0 means lerd cannot tell, so any.
func rewriteContainerURL(value, name, target string, served int) string {
	re := regexp.MustCompile(`http://lerd-` + regexp.QuoteMeta(name) + `(:(\d+))?([/?#"'\s]|$)`)
	return re.ReplaceAllStringFunc(value, func(m string) string {
		sub := re.FindStringSubmatch(m)
		if sub[2] != "" && served > 0 && sub[2] != strconv.Itoa(served) {
			return m
		}
		return target + sub[1] + sub[3]
	})
}

// followPublishedPort points a localhost URL a preset declares at the port the
// service is published on, which a clash can move off the declared one. Only
// loopback hosts follow: a container URL carries the container's own port.
func followPublishedPort(value string, ports []string, sc config.ServiceConfig) string {
	u, err := neturl.Parse(value)
	if err != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		return value
	}
	return serviceops.WithDashboardPort(value, ports, sc)
}

// servedDomainPorts pairs each service that has a domain with the container port
// the domain proxies to.
func servedDomainPorts(domains map[string]string) map[string]int {
	served := map[string]int{}
	for name := range domains {
		served[name] = serviceops.ServiceDomainPort(name)
	}
	return served
}

// serviceDomainPorts pairs each service that has a domain with the host port it
// publishes, so a value written against localhost is recognised too.
func serviceDomainPorts(domains map[string]string) map[string]int {
	ports := map[string]int{}
	for name := range domains {
		sc := config.ServiceConfigFor(name)
		if sc.PublishedPort > 0 {
			ports[name] = sc.PublishedPort
			continue
		}
		ports[name] = sc.Port
	}
	return ports
}

// hostProxyConnKey reports whether an env key names a service connection target
// (a host, port, URL, DSN, or endpoint). The host-proxy rewrite only touches
// these so an unrelated value that happens to contain a "lerd-" token (e.g.
// APP_NAME=lerd-demo) is never mangled into 127.0.0.1.
func hostProxyConnKey(k string) bool {
	for _, suf := range []string{"_HOST", "_PORT", "_URL", "_DSN", "_ENDPOINT", "_SERVER"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	// Frameworks that keep configuration in a PHP array address it with dotted
	// paths instead (TYPO3 writes DB.Connections.Default.host). Match the last
	// segment so those are covered without loosening the guard for everything
	// else: a key like DB.Connections.Default.charset still has to be left be.
	if idx := strings.LastIndex(k, "."); idx >= 0 {
		switch strings.ToLower(k[idx+1:]) {
		case "host", "port", "url", "dsn", "endpoint", "server":
			return true
		}
	}
	return false
}

// lerdContainerHostRe matches a lerd container hostname with an optional
// trailing :port, both as a bare value (DB_HOST=lerd-redis) and embedded in a
// connection string (MONGO_DSN=mongodb://root:pw@lerd-mongo:27017/db).
var lerdContainerHostRe = regexp.MustCompile(`lerd-[a-z0-9-]+(?::\d+)?`)

// replaceLerdHosts rewrites each lerd container hostname in v. A token that is
// only part of a longer name is left alone, so a domain like
// feature-lerd-fix.acme.test keeps its branch label.
func replaceLerdHosts(v string, repl func(string) string) string {
	var b strings.Builder
	last := 0
	for _, loc := range lerdContainerHostRe.FindAllStringIndex(v, -1) {
		if !hostEdge(v, loc[0]-1) || !hostEdge(v, loc[1]) {
			continue
		}
		b.WriteString(v[last:loc[0]])
		b.WriteString(repl(v[loc[0]:loc[1]]))
		last = loc[1]
	}
	if last == 0 {
		return v
	}
	b.WriteString(v[last:])
	return b.String()
}

// hostEdge reports whether v[i] ends a hostname, which a dot, dash, underscore
// or alphanumeric never does.
func hostEdge(v string, i int) bool {
	if i < 0 || i >= len(v) {
		return true
	}
	c := v[i]
	return !(c == '.' || c == '-' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
}

// applyHostProxyEnv is the pure rewrite step: every "lerd-<name>[:port]" token
// (bare or inside a URL) becomes loopback with the service's published host
// port, and a discrete *_PORT value with no host alongside is remapped too.
// Split from rewriteEnvForHostProxy so the logic is testable without services.
func applyHostProxyEnv(updates, containerToHost map[string]string) {
	applyHostProxyEnvWithPorts(updates, containerToHost, nil, nil)
}

// applyHostProxyEnvWithPorts is applyHostProxyEnv plus the container port each
// service listens on, which is what lets a bare host token keep a port that
// would otherwise be lost. Frameworks differ here: Laravel splits DB_HOST and
// DB_PORT, while WordPress writes the port into DB_HOST and has no DB_PORT
// constant at all, so a bare rewrite there silently retargets the app at
// whatever owns the container's port on the host.
func applyHostProxyEnvWithPorts(updates, containerToHost, serviceContainerPort map[string]string, serviceHostPorts map[string]map[string]string) {
	// Two services of one family share a container port (mysql and mysql-9-7
	// both on 3306), so a port is looked up on the service a value names first
	// and on the shared map only when nothing names one.
	hostPort := func(svc, container string) (string, bool) {
		if host, ok := serviceHostPorts[svc][container]; ok {
			return host, true
		}
		host, ok := containerToHost[container]
		return host, ok
	}
	// Sibling hosts are read before anything is rewritten, since a *_HOST
	// rewritten first no longer says which service its *_PORT belongs to.
	original := maps.Clone(updates)
	for k, v := range updates {
		if !hostProxyConnKey(k) {
			continue
		}
		nv := replaceLerdHosts(v, func(m string) string {
			name, port, found := strings.Cut(m, ":")
			if !found {
				return hostProxyLoopback + bareHostPortSuffix(k, name, updates, serviceContainerPort, hostPort)
			}
			if mapped, ok := hostPort(strings.TrimPrefix(name, "lerd-"), port); ok {
				port = mapped
			}
			return hostProxyLoopback + ":" + port
		})
		if nv != v {
			updates[k] = nv
			continue
		}
		// No host token to anchor on: a standalone port key (DB_PORT=3306, or
		// TYPO3's DB.Connections.Default.port) still needs remapping, unless the
		// host beside it is someone else's server, whose port is its own.
		if isPortKey(k) {
			svc, foreign := siblingHostService(k, original)
			if mapped, ok := hostPort(svc, v); ok && !foreign {
				updates[k] = mapped
			}
		}
	}
}

// siblingHostService names the lerd service the host key beside a port key
// points at (DB_HOST for DB_PORT, the dotted host beside a dotted port). foreign
// is true when that host is set to anything other than a lerd container.
func siblingHostService(portKey string, env map[string]string) (name string, foreign bool) {
	hostKey := ""
	if base, ok := strings.CutSuffix(portKey, "_PORT"); ok {
		hostKey = base + "_HOST"
	} else if idx := strings.LastIndex(portKey, "."); idx >= 0 {
		hostKey = portKey[:idx+1] + "host"
	}
	host := strings.Trim(strings.TrimSpace(env[hostKey]), `"'`)
	if host == "" {
		return "", false
	}
	m := lerdContainerHostRe.FindString(host)
	if m == "" || m != host {
		return "", true
	}
	name, _, _ = strings.Cut(m, ":")
	return strings.TrimPrefix(name, "lerd-"), false
}

// isPortKey reports whether a key holds a bare port number, in either the
// SCREAMING_SNAKE or the dotted php-array spelling.
func isPortKey(k string) bool {
	if strings.HasSuffix(k, "_PORT") {
		return true
	}
	idx := strings.LastIndex(k, ".")
	return idx >= 0 && strings.EqualFold(k[idx+1:], "port")
}

// bareHostPortSuffix returns ":<port>" when a host-only value has to carry the
// published port itself, and "" when it must not. It carries the port only if
// the service is published somewhere other than its container port and no
// sibling *_PORT key is there to hold it.
func bareHostPortSuffix(key, token string, updates, serviceContainerPort map[string]string, hostPort func(svc, container string) (string, bool)) string {
	svc := strings.TrimPrefix(token, "lerd-")
	container, ok := serviceContainerPort[svc]
	if !ok {
		return ""
	}
	host, ok := hostPort(svc, container)
	if !ok || host == container {
		return ""
	}
	if sibling, found := strings.CutSuffix(key, "_HOST"); found {
		if _, has := updates[sibling+"_PORT"]; has {
			return ""
		}
	}
	if idx := strings.LastIndex(key, "."); idx >= 0 && strings.EqualFold(key[idx+1:], "host") {
		if _, has := updates[key[:idx+1]+"port"]; has {
			return ""
		}
	}
	return ":" + host
}

// servicePortMappings returns the "host:container" port mappings a service
// publishes. The installed/custom service is consulted first so a pinned or
// non-canonical version reports its real published port; the default preset is
// the fallback for services not separately registered.
func servicePortMappings(name string) []string {
	return serviceops.HostPortMappings(name)
}

// splitHostContainerPort parses a podman port mapping ("3411:3306", or
// "127.0.0.1:3411:3306" with an optional "/tcp" suffix) into host and container.
func splitHostContainerPort(mapping string) (host, container string, ok bool) {
	parts := strings.Split(mapping, ":")
	if len(parts) < 2 {
		return "", "", false
	}
	host = parts[len(parts)-2]
	container = strings.SplitN(parts[len(parts)-1], "/", 2)[0]
	if host == "" || container == "" {
		return "", "", false
	}
	return host, container, true
}

// projectDBName returns a safe database name for the project at path.
// It uses the registered site name, falling back to the directory name,
// converting hyphens to underscores.
func projectDBName(path string) string { return sitetpl.DBName(path) }

// frameworkMapsService reports whether the framework definition declares its own
// env wiring for the named service, in which case a service preset's generic
// env_vars must not be written on top of it.
func frameworkMapsService(fw *config.Framework, name string) bool {
	if fw == nil {
		return false
	}
	_, ok := fw.Env.Services[name]
	return ok
}

// frameworkServiceRole resolves the framework env.services entry svc is served by,
// most specific first: itself, its preset (opensearch-2-19 -> opensearch), the
// service it declares itself a drop-in for (mariadb -> mysql), then its family.
// Empty when the framework wires up nothing this service can fill.
func frameworkServiceRole(fw *config.Framework, svc *config.CustomService) (string, bool) {
	if fw == nil || svc == nil {
		return "", false
	}
	family := config.FamilyOf(svc)
	for _, name := range []string{svc.Name, svc.Preset, config.EnvRoleOf(svc), family, builtinEnvRole(family)} {
		if name != "" && frameworkMapsService(fw, name) {
			return name, true
		}
	}
	return "", false
}

// builtinEnvRole is the cross-family drop-in relationship lerd knows without being
// told, so an install whose service store predates the preset's own env_role still
// wires an alternate onto the framework's keys rather than writing the wrong ones.
// A same-family alternate needs no entry here: the family is already tried first.
func builtinEnvRole(family string) string {
	switch family {
	case "mariadb":
		return "mysql"
	case "valkey":
		return "redis"
	}
	return ""
}

// replacedFrameworkRoles is the set of env.services entries a picked drop-in stands
// in for. The framework loop must skip those: left to itself it would write the
// replaced service's container into the env file and boot it alongside the one the
// project actually uses.
func replacedFrameworkRoles(fw *config.Framework, picked []*config.CustomService) map[string]bool {
	roles := make(map[string]bool)
	for _, svc := range picked {
		if role, ok := frameworkServiceRole(fw, svc); ok && role != svc.Name {
			roles[role] = true
		}
	}
	return roles
}

// customServiceDetected reports whether a service's own env_detect rule matches the
// project's env file or composer.json.
func customServiceDetected(svc *config.CustomService, cwd string, envMap map[string]string) bool {
	if svc == nil {
		return false
	}
	if hostNamesService(svc, envMap) {
		return true
	}
	if svc.EnvDetect == nil {
		return false
	}
	if svc.EnvDetect.Key != "" {
		if val, exists := envMap[svc.EnvDetect.Key]; exists {
			if svc.EnvDetect.ValuePrefix == "" || strings.HasPrefix(val, svc.EnvDetect.ValuePrefix) {
				return true
			}
		}
	}
	return svc.EnvDetect.Composer != "" && config.ComposerHasPackage(cwd, svc.EnvDetect.Composer)
}

// hostNamesService reports whether the env points at the service the way its
// own env_vars do: by container name, or, from PHP on the host, on 127.0.0.1 at
// the port it publishes. A preset declares no env_detect, so this is all it has.
func hostNamesService(svc *config.CustomService, envMap map[string]string) bool {
	for _, kv := range svc.EnvVars {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasSuffix(k, "_HOST") || v != "lerd-"+svc.Name {
			continue
		}
		got := strings.Trim(envMap[k], `"'`)
		loopback := got == "127.0.0.1" || got == "localhost"
		if got == v || (loopback && onPublishedPort(svc, envMap)) {
			return true
		}
	}
	return false
}

// onPublishedPort reports whether the env's port keys hold the host port the
// service publishes for the container port its env_vars name.
func onPublishedPort(svc *config.CustomService, envMap map[string]string) bool {
	published := map[string]string{}
	for _, m := range servicePortMappings(svc.Name) {
		if hostPort, container, ok := splitHostContainerPort(m); ok {
			published[container] = hostPort
		}
	}
	for _, kv := range svc.EnvVars {
		k, container, _ := strings.Cut(kv, "=")
		if isPortKey(k) && published[container] != "" && strings.Trim(envMap[k], `"'`) == published[container] {
			return true
		}
	}
	return false
}

// frameworkKnownKeys is every env key a framework's definition names, in a service's
// vars or in a detect rule. The definition is the framework's whole vocabulary, so a
// key it never names is a key the app never reads.
func frameworkKnownKeys(fw *config.Framework) map[string]bool {
	known := make(map[string]bool)
	if fw == nil {
		return known
	}
	for _, def := range fw.Env.Services {
		for _, kv := range def.Vars {
			k, _, _ := strings.Cut(kv, "=")
			known[k] = true
		}
		for _, rule := range def.Detect {
			if rule.Key != "" {
				known[rule.Key] = true
			}
		}
	}
	return known
}

// presetVarsBeyond returns the preset's vars the framework's mapping leaves unset but
// its definition still knows about elsewhere, so wiring a drop-in through that mapping
// cannot drop a key the app reads. Valkey is the case that matters: Laravel's redis
// block names the host but not the cache, session and queue drivers valkey switches
// on, and Laravel's detect rules name all three. A key the definition never names is
// one the framework cannot read, which is what keeps a preset's Laravel-shaped keys
// out of a Symfony or Drupal env file.
func presetVarsBeyond(presetVars, frameworkVars []string, known map[string]bool) []string {
	declared := make(map[string]bool, len(frameworkVars))
	for _, kv := range frameworkVars {
		k, _, _ := strings.Cut(kv, "=")
		declared[k] = true
	}
	var out []string
	for _, kv := range presetVars {
		if k, _, _ := strings.Cut(kv, "="); !declared[k] && known[k] {
			out = append(out, kv)
		}
	}
	return out
}

// frameworkVarsForAlternate returns the framework's vars for the mapped service,
// re-pointed at the alternate actually picked. A drop-in is protocol-compatible with
// the service it replaces (same port, same credentials, same driver name), so the
// container it runs in is the only thing that moves: lerd-mysql becomes
// lerd-mariadb-11-8, and the rest of the framework's wiring stands.
func frameworkVarsForAlternate(fw *config.Framework, role string, svc *config.CustomService) []string {
	def := fw.Env.Services[role]
	from, to := "lerd-"+role, "lerd-"+svc.Name
	out := make([]string, 0, len(def.Vars))
	for _, kv := range def.Vars {
		k, v, _ := strings.Cut(kv, "=")
		out = append(out, k+"="+strings.ReplaceAll(v, from, to))
	}
	return out
}

// wiredVarsFor returns the env vars to write for a picked service. A drop-in is wired
// through the framework's own mapping, re-pointed at its container, plus any preset
// key that mapping leaves unset but the framework still knows. The preset's own keys
// stand alone only where the framework maps nothing. dottedEnv marks a php-array env
// file, whose keys are dotted paths a preset's flat env_vars cannot address.
//
// An externally managed service is wired through the same mapping. The keys lerd
// writes are the ones .env.lerd_override overrides, so they have to be the keys the
// app reads, and a dotted env takes none of them: the override file is dotenv, so it
// cannot address a dotted path either, and that connection is left to the user.
func wiredVarsFor(fw *config.Framework, svc *config.CustomService, role string, known map[string]bool, mapped, external, dottedEnv bool) []string {
	switch {
	case dottedEnv && external:
		return nil
	case mapped:
		vars := frameworkVarsForAlternate(fw, role, svc)
		if dottedEnv {
			return vars
		}
		return append(vars, presetVarsBeyond(svc.EnvVars, vars, known)...)
	case dottedEnv:
		return nil
	}
	return svc.EnvVars
}

// emptyEnvFile returns the seed contents for a freshly created env file. A PHP
// format needs a parseable skeleton so the app can require() it before lerd has
// written any keys into it.
func emptyEnvFile(envFormat string) []byte {
	switch envFormat {
	case "php-array":
		return []byte("<?php\nreturn [];\n")
	case "php-const", "php-vars":
		return []byte("<?php\n")
	default:
		return []byte("")
	}
}

// frameworkManagesEnv reports whether the project's framework declares an env
// section. For a framework with no env section (a static or host-proxy app) the
// unconditional `lerd env` in link and setup is an expected no-op, not a failure.
func frameworkManagesEnv(cwd string) bool {
	name, ok := config.DetectFrameworkForDir(cwd)
	if !ok {
		// Nothing declares one either: there is no env mapping to write, and
		// running anyway only prints "no framework detected" on every sweep.
		if proj, err := config.LoadProjectConfig(cwd); err == nil && proj != nil && proj.Framework == "" {
			return false
		}
		return true // unknown framework: let runEnv decide as before
	}
	fw, ok := config.GetFrameworkForDir(name, cwd)
	if !ok {
		return true
	}
	return fw.HasEnvConfig()
}

// runEnvIfManaged runs fn only when the framework manages an env file, warning
// on a real failure. Frameworks with no env section are skipped silently.
func runEnvIfManaged(cwd string, fn func() error) {
	if !frameworkManagesEnv(cwd) {
		return
	}
	if err := fn(); err != nil {
		feedback.Warn("lerd env: %v", err)
	}
}

// envAssumeYes is `lerd env --yes`: approve the project's env_provider without
// a prompt, for terminals lerd cannot ask on.
var envAssumeYes bool

// NewEnvCmd returns the env command.
func NewEnvCmd() *cobra.Command {
	var verbose bool
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Configure .env for this project with lerd service connection settings",
		Long: `Sets up .env for the current project:
  - Creates .env from .env.example if it does not exist
  - Detects which services the project uses and sets lerd connection values
  - Starts any referenced services that are not already running
  - Generates APP_KEY if missing
  - Sets APP_URL to the registered .test domain`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// --verbose (and any non-interactive output, e.g. the MCP server or a
			// pipe) prints the full per-step detail. An interactive terminal gets
			// the single live "configuring .env" line instead, even under NO_COLOR
			// where it degrades to a plain condensed line rather than verbose.
			if verbose || !feedback.Interactive() {
				return runEnv(cmd, args)
			}
			feedback.Begin()
			return runEnvLive(cmd, args)
		},
	}
	cmd.Flags().BoolVar(&verbose, "verbose", false, "Print detailed per-service output (used by the MCP server)")
	cmd.Flags().BoolVar(&envKeepForeignDB, keepForeignDBFlag, false, "Leave a database connection that is not lerd's as it is")
	_ = cmd.Flags().MarkHidden(keepForeignDBFlag)
	cmd.Flags().BoolVarP(&envAssumeYes, "yes", "y", false, "Approve the project's env_provider host command without prompting, and remember it")
	return cmd
}

// envLive, when set, redirects runEnv's per-service reporting to a single live
// progress line instead of the detailed multi-line output.
var envLive *feedback.Live

// runEnvLive runs runEnv under a live "configuring .env" line that accumulates
// each service as it is applied. It saves and restores the previous live line
// so it is reentrant: `lerd env` in an unlinked dir links first, and that link
// runs its own setup env step (another runEnvLive) — nilling the global here
// instead of restoring it would crash the outer line's Done/Fail on return.
func runEnvLive(cmd *cobra.Command, args []string) error {
	prev := envLive
	live := feedback.StartLive("configuring .env")
	envLive = live
	err := runEnv(cmd, args)
	if err != nil {
		live.Fail(err)
	} else {
		live.Done()
	}
	envLive = prev
	return err
}

// envInfo prints a detailed runEnv line, suppressed while the live line is active.
func envInfo(format string, a ...any) {
	if envLive == nil {
		fmt.Printf(format, a...)
	}
}

// envInterrupt runs fn, pausing the live line first (when active) so fn's raw
// stdout — a service-start notice, a child process's output — prints cleanly
// above the spinner instead of fighting its in-place redraw. With no live line
// it just runs fn, so callers reached outside runEnvLive are unaffected.
func envInterrupt(fn func()) {
	if envLive != nil {
		envLive.Interrupt(fn)
		return
	}
	fn()
}

// envApplyLine reports a service as its connection values are applied: it feeds
// the live line when active, otherwise prints the detailed "applying" line.
func envApplyLine(svc string, detectedFromEnv bool) {
	if envLive != nil {
		envLive.Add(svc)
		return
	}
	if detectedFromEnv {
		fmt.Printf("  Detected %-12s — applying lerd connection values\n", svc)
	} else {
		fmt.Printf("  From .lerd.yaml %-4s — applying lerd connection values\n", svc)
	}
}

// startableFrameworkService reports whether a service a framework declares is
// one lerd can actually run. SQLite is a file the project owns: there is no
// preset and no container, so trying to start it ends in "custom service
// \"sqlite\" not found", which reads as a broken project when nothing is wrong.
func startableFrameworkService(svc string) bool {
	return svc != "sqlite"
}

// userPickedDBFromYAML returns true when the user has named any database
// service in .lerd.yaml: sqlite, the built-in mysql/postgres, or a custom DB
// family alternate (mysql-5-6, mariadb-11, postgres-14, mongo-6, …). This
// signal is what lets us replace whatever the existing .env says about
// DB_CONNECTION with the user's actual pick.
// projectUsesSQLite reports whether the project's data lives in a file rather
// than in a service. SQLite is deliberately not written into .lerd.yaml (it has
// no preset, no container, nothing to install), so the pick has to be read from
// the project's own configuration: the framework declares a sqlite wiring, its
// detect rules match the env file, and no database service was chosen instead.
// The .lerd.yaml entry is still honoured for projects linked before that.
func projectUsesSQLite(lerdYAMLServices map[string]bool, envMap map[string]string, fw *config.Framework, externalDB bool) bool {
	if lerdYAMLServices["sqlite"] {
		return true
	}
	if fw == nil || externalDB || userPickedDBFromYAML(lerdYAMLServices) {
		return false
	}
	if fw.Env.SQLite == nil {
		return false
	}
	return frameworkServiceDetected(*fw.Env.SQLite, envMap)
}

// defaultServiceFor returns the definition's default_service when the project
// names no database: none detected in its config, none picked, not on SQLite and
// not on an external server. A value the definition does not wire is refused by
// name rather than guessed at.
func defaultServiceFor(fw *config.Framework, envMap map[string]string, picked, external map[string]bool) (string, error) {
	def := fw.Env.DefaultService
	if def == "" {
		return "", nil
	}
	if _, ok := fw.Env.Services[def]; !ok {
		return "", fmt.Errorf("%s declares default_service %q, which its env.services does not define; this lerd cannot wire it", fw.Label, def)
	}
	if userPickedDBFromYAML(picked) || externalDBPicked(external) {
		return "", nil
	}
	if fw.Env.SQLite != nil && frameworkServiceDetected(*fw.Env.SQLite, envMap) {
		return "", nil
	}
	for svc, sd := range fw.Env.Services {
		if (svc == "mysql" || svc == "postgres" || config.IsDBServiceName(svc)) && len(sd.Detect) > 0 && frameworkServiceDetected(sd, envMap) {
			return "", nil
		}
	}
	return def, nil
}

func userPickedDBFromYAML(lerdYAMLServices map[string]bool) bool {
	if lerdYAMLServices["sqlite"] || lerdYAMLServices["mysql"] || lerdYAMLServices["postgres"] {
		return true
	}
	for name := range lerdYAMLServices {
		switch config.FamilyOfName(name) {
		case "mysql", "mariadb", "postgres", "mongo":
			return true
		}
	}
	return false
}

// shouldApplyService decides whether to apply env vars for svc. A built-in
// DB service that wasn't explicitly picked is skipped when the user picked a
// different DB, so a fresh-Laravel DB_CONNECTION=sqlite never re-imprints
// itself when the wizard selected mysql. The built-in redis is likewise
// skipped when the project picked valkey. Otherwise apply when the env file
// references the service or .lerd.yaml lists it.
func shouldApplyService(svc string, detectedFromEnv, pickedFromYAML, userPickedDB, valkeyPicked bool) bool {
	if userPickedDB && (svc == "mysql" || svc == "postgres") && !pickedFromYAML {
		return false
	}
	// Valkey writes the same REDIS_* keys, so a redis-shaped .env re-detects
	// the built-in redis on every later run; skip it so valkey projects don't
	// also boot a redundant redis container.
	if svc == "redis" && valkeyPicked && !pickedFromYAML {
		return false
	}
	return detectedFromEnv || pickedFromYAML
}

// serviceDetectors maps service names to a function that detects if the env references that service.
var serviceDetectors = map[string]func(map[string]string) bool{
	"mysql": func(env map[string]string) bool {
		v := strings.ToLower(env["DB_CONNECTION"])
		return v == "mysql" || v == "mariadb"
	},
	"postgres": func(env map[string]string) bool {
		return strings.ToLower(env["DB_CONNECTION"]) == "pgsql"
	},
	"redis": func(env map[string]string) bool {
		_, hasHost := env["REDIS_HOST"]
		return hasHost ||
			env["CACHE_STORE"] == "redis" ||
			env["SESSION_DRIVER"] == "redis" ||
			env["QUEUE_CONNECTION"] == "redis"
	},
	"meilisearch": func(env map[string]string) bool {
		return strings.ToLower(env["SCOUT_DRIVER"]) == "meilisearch"
	},
	"rustfs": func(env map[string]string) bool {
		_, hasEndpoint := env["AWS_ENDPOINT"]
		return strings.ToLower(env["FILESYSTEM_DISK"]) == "s3" || hasEndpoint
	},
	"mailpit": func(env map[string]string) bool {
		_, hasHost := env["MAIL_HOST"]
		return hasHost
	},
}

// envProvisionFailure turns the per-site state an env run could not create into
// the error the run ends with. The .env has already been written by then, which
// is what makes the silent version dangerous: the file names a database or a
// bucket that does not exist, and the app is the first thing to find out.
func envProvisionFailure(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf(".env was written but service state is missing, rerun `lerd env` once the service is reachable: %w", errors.Join(errs...))
}

func runEnv(_ *cobra.Command, _ []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// State lerd was asked to create for this site and could not. Collected
	// rather than warned about in passing, so the run exits non-zero.
	var provisionErrs []error

	// Determine framework-specific env file path and format
	site, branch, err := ensureSiteAndBranchForCwd()
	if err != nil {
		return err
	}
	// The provider reads the env file as this run leaves it: at step 5a, or on
	// the way out of a run that stops sooner, such as a site with no framework.
	refreshProvider := sync.OnceFunc(func() {
		if err := refreshProvidedEnv(*site, envAssumeYes); err != nil {
			feedback.Warn("%v", err)
		}
	})
	defer refreshProvider()

	fw, err := envFramework(site, cwd)
	if err != nil {
		return err
	}

	// The file lerd writes is the one the framework declares as its own, created
	// below when it isn't there yet. A fallback a definition publishes so an
	// already-configured project can be read is never written: Drupal's
	// settings.php holds a $databases array its installer writes, and appending
	// constants to it wires nothing while leaving the .env its install command
	// sources uncreated.
	envRelPath, envFormat := fw.Env.ResolveWrite(cwd)
	envPath := filepath.Join(cwd, envRelPath)

	exampleRelPath := envExampleFile(fw)
	examplePath := filepath.Join(cwd, exampleRelPath)

	// Read before anything is written or started. An automatic run moves no
	// database, and a worktree takes its parent's.
	var leftDB *config.ForeignDB
	if _, err := os.Stat(envPath); err == nil && branch == "" && !envKeepForeignDB {
		leftDB = answeringForeignDB(cwd)
	}

	// 1. Create env file from example if it doesn't exist
	if _, err := os.Stat(envPath); os.IsNotExist(err) {
		if _, err := os.Stat(examplePath); err == nil {
			envInfo("Creating %s from %s...\n", envRelPath, exampleRelPath)
			if err := copyEnvFile(examplePath, envPath); err != nil {
				return fmt.Errorf("copying %s: %w", exampleRelPath, err)
			}
		} else if len(fw.Env.Services) > 0 {
			// No env or example file, but framework defines services — create an
			// empty env file so service detection can populate it. A PHP format
			// needs a parseable skeleton, not a zero-byte file.
			if dir := filepath.Dir(envPath); dir != "." {
				_ = os.MkdirAll(dir, 0755)
			}
			envInfo("Creating empty %s (no example file found)...\n", envRelPath)
			if err := os.WriteFile(envPath, emptyEnvFile(envFormat), 0644); err != nil {
				return fmt.Errorf("creating %s: %w", envRelPath, err)
			}
		} else {
			return fmt.Errorf("no %s or %s found in %s", envRelPath, exampleRelPath, cwd)
		}
	} else {
		envInfo("Updating existing %s...\n", envRelPath)
		// Back up the original .env the first time lerd modifies it (so the user
		// can inspect what changed and restore with `lerd env:restore`), but only
		// if lerd hasn't already written to it — detected by presence of the word
		// "lerd" in the file (e.g. DB_HOST=lerd-mysql).
		backupRelPath := envBackupPath(envRelPath)
		backupPath := filepath.Join(cwd, backupRelPath)
		if !envFileHasLerd(envPath) {
			if _, err := os.Stat(backupPath); os.IsNotExist(err) {
				if err := copyEnvFile(envPath, backupPath); err != nil {
					feedback.Warn("could not back up %s: %v", envRelPath, err)
				} else {
					envInfo("  Backed up original %s → %s\n", envRelPath, backupRelPath)
					_ = gitpkg.ExcludeFile(cwd, backupRelPath)
				}
			}
		}
	}

	// 2. Parse the env file into a key→value map (for detection)
	var envMap map[string]string
	switch envFormat {
	case "php-const":
		envMap, err = envfile.ReadPhpConst(envPath)
	case "php-array":
		envMap, err = envfile.ReadPhpArray(envPath)
	case "php-vars":
		envMap, err = envfile.ReadPhpVars(envPath)
	default:
		envMap, err = parseEnvMap(envPath)
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", envRelPath, err)
	}

	kept := foreignDBToKeep(cwd, envKeepForeignDB)
	if kept != nil {
		envInfo("  Keeping the database connection to %s, it is not one of lerd's\n", kept.host)
	}

	// 3. Detect services and build the set of key→value updates to apply
	updates := map[string]string{}
	dbName, domain := projectDBName(cwd), site.PrimaryDomain()
	bucket := s3BucketName(dbName)
	scheme := "http"
	if site.Secured {
		scheme = "https"
	}
	var projectOverrides map[string]string
	if branch != "" {
		dbName, domain = worktreeEnvTarget(site, branch)
		bucket = s3BucketName(dbName)
	} else {
		dbName = keptDBName(cwd, dbName, envKeepForeignDB)
		if envFormat == envfile.FormatDotenv {
			projectOverrides = config.EnvOverrides(cwd, domain, scheme, false)
		}
		if skipped := config.DropDBConnectionKeys(fw, config.DBEnvBindingFor(cwd), projectOverrides); len(skipped) > 0 {
			feedback.Warn("env_overrides sets %s, skipped in the main checkout: its database is chosen by services, lerd db:use or %s", strings.Join(skipped, ", "), envOverrideFile)
		}
		// An empty key would be generated over, losing whatever the working one encrypted.
		if kg := fw.Env.KeyGeneration; kg != nil && envfile.Unquoted(projectOverrides)[kg.EnvKey] == "" && envfile.Unquoted(envMap)[kg.EnvKey] != "" {
			delete(projectOverrides, kg.EnvKey)
		}
	}
	tplCtx := siteTemplateCtx{
		site:   dbName,
		bucket: bucket,
		domain: domain,
		scheme: scheme,
	}

	// Framework default env vars: seeded only when the key is absent, so a value
	// the user set directly survives re-runs (link/secure/domain/db:move). The
	// detected-service values and .env.lerd_override still win and can force one.
	for _, kv := range fw.Env.Vars {
		k, v, _ := strings.Cut(kv, "=")
		if _, present := envMap[k]; present {
			continue
		}
		val := applySiteHandle(v, tplCtx)
		updates[k] = val
		envInfo("  Setting %s=%s\n", k, val)
	}

	// Load .lerd.yaml service hints so we can apply env vars for services
	// listed there even when they are not yet referenced in the env file.
	lerdYAMLServices := map[string]bool{}
	if proj, projErr := config.LoadProjectConfig(cwd); projErr == nil {
		for _, svc := range proj.Services {
			lerdYAMLServices[svc.Name] = true
		}
	}

	// Personal, gitignored per-project overrides (.env.lerd_override). envOverrides
	// are layered on last so they win over every computed value; extServices names
	// services lerd writes connection vars for but must not start or provision.
	envOverrides, extServices := readEnvOverride(cwd)
	if branch != "" && len(envOverrides) == 0 && len(extServices) == 0 {
		envOverrides, extServices = worktreeExternalDB(site, branch, cwd)
	}
	if _, statErr := os.Stat(filepath.Join(cwd, envOverrideFile)); statErr == nil {
		_ = gitpkg.ExcludeFile(cwd, envOverrideFile)
	}
	// A key the personal file sets is its own, so the map's value for it is never
	// written or read. Services are detected on the env as the map leaves it.
	for k := range envOverrides {
		delete(projectOverrides, k)
	}
	detectEnv := envfile.Unquoted(envWithUpdates(envMap, projectOverrides))

	// Laravel ships .env / .env.example with DB_CONNECTION=sqlite. If the user
	// hasn't yet picked a DB service for this project, offer to swap sqlite for
	// a lerd-managed mysql/postgres. Skipped for frameworks with explicit env
	// service rules (e.g. wordpress, symfony) — they don't use DB_CONNECTION.
	// Non-interactive callers (MCP, scripts) fall through to sqlite by default
	// so they don't hit a 500 from the missing .sqlite file; the user can
	// still switch later with `lerd db set mysql` or the db_set MCP tool.
	if len(fw.Env.Services) == 0 &&
		!userPickedDBFromYAML(lerdYAMLServices) && !externalDBPicked(extServices) &&
		strings.EqualFold(strings.TrimSpace(envMap["DB_CONNECTION"]), "sqlite") {

		dbChoice := "sqlite"
		if isInteractive() {
			options, _ := buildDatabaseOptions(fw)
			dbForm := huh.NewForm(huh.NewGroup(
				huh.NewSelect[string]().
					Title("Database").
					Description(envRelPath + " uses SQLite. Use a lerd-managed database service instead?").
					Options(options...).
					Value(&dbChoice),
			)).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin))
			var formErr error
			envInterrupt(func() { formErr = dbForm.Run() })
			if formErr != nil {
				return fmt.Errorf("database prompt: %w", formErr)
			}
		} else {
			envInfo("  Defaulting to SQLite (non-interactive). Run `lerd db set <service>` or call db_set to switch.\n")
		}

		// A picked service is persisted so future runs don't re-ask. SQLite is
		// not one: it has no preset, no container and nothing to install, and
		// recording it produces a services entry every surface then has to
		// explain away. The project's own config already says it is on SQLite,
		// which is what lerd reads to answer that question anyway.
		if dbChoice != "sqlite" {
			proj, _ := config.LoadProjectConfig(cwd)
			if proj == nil {
				proj = &config.ProjectConfig{}
			}
			proj.Services = append(proj.Services, config.ProjectService{Name: dbChoice})
			if err := config.SaveProjectConfig(cwd, proj); err != nil {
				feedback.Warn("could not save .lerd.yaml: %v", err)
			}
		}
		lerdYAMLServices[dbChoice] = true
	}

	defaultSvc, err := defaultServiceFor(fw, envMap, lerdYAMLServices, extServices)
	if err != nil {
		return err
	}
	if defaultSvc != "" {
		// Wired for this run only, like a pick; the project's own config records
		// it from here on, so nothing is written to .lerd.yaml.
		lerdYAMLServices[defaultSvc] = true
	}
	userPickedDB := userPickedDBFromYAML(lerdYAMLServices) || externalDBPicked(extServices)
	valkeyPicked := lerdYAMLServices["valkey"]

	knownEnvKeys := frameworkKnownKeys(fw)

	// The custom services in play for this project: listed in .lerd.yaml (or
	// externally managed), or matched by their own env_detect. Resolved before the
	// framework loop, which has to know which of its roles a drop-in has taken over.
	// The services whose connection this run writes, recorded on the site once
	// the env is written. Externally managed ones are left out: the site is on
	// someone else's server, not lerd's container.
	wired := map[string]bool{}

	if name := missingExternalService(cwd); name != "" {
		return fmt.Errorf("this project uses %s, which is not set up on this machine, so its env was left alone. Add it with `lerd service external %s`, or pick another database with `lerd db:use`", name, name)
	}

	// .lerd.yaml may not be on a worktree's branch, and the choice is the site's.
	if branch != "" {
		if svc := config.ExternalDBServiceFor(site.Path); svc != nil && config.ExternalDBEnvMatches(cwd, svc) {
			lerdYAMLServices[svc.Name] = true
		}
		for _, name := range parentExternalRoleServices(site.Path, cwd) {
			lerdYAMLServices[name] = true
		}
	}

	customs, _ := config.ListCustomServices()
	var pickedCustoms []*config.CustomService
	customFromYAML := make(map[string]bool, len(customs))
	for _, svc := range customs {
		fromYAML := lerdYAMLServices[svc.Name] || extServices[svc.Name]
		if !fromYAML && (site.DeclinesService(svc.Name) || !customServiceDetected(svc, cwd, detectEnv)) {
			continue
		}
		// A database picked in .lerd.yaml wins over the one the env still names.
		if !fromYAML && userPickedDB && config.IsDBServiceName(svc.Name) {
			continue
		}
		customFromYAML[svc.Name] = fromYAML
		pickedCustoms = append(pickedCustoms, svc)
	}

	if len(fw.Env.Services) > 0 {
		replaced := replacedFrameworkRoles(fw, pickedCustoms)
		// Framework defines its own service detection and vars — use those.
		// A service applies when its env_detect rule matches the existing env
		// file OR it is listed in .lerd.yaml. The .lerd.yaml hint is what
		// lets `lerd init` swap a fresh Laravel project from sqlite to mysql:
		// the env file still says DB_CONNECTION=sqlite, so detection misses,
		// but the user picked mysql in the wizard.
		for svc, def := range fw.Env.Services {
			// A service taken off the site keeps its keys at the example values,
			// which still match detection; only .lerd.yaml brings it back.
			detectedFromEnv := frameworkServiceDetected(def, detectEnv) && !site.DeclinesService(svc)
			pickedFromYAML := lerdYAMLServices[svc] || extServices[svc]

			if kept.writtenBy(def.Vars) {
				continue
			}

			// A drop-in has taken this role over. The custom-service loop below wires
			// the framework's own keys to the container the project actually uses, so
			// writing them here first would only boot the service it replaced.
			if replaced[svc] && !pickedFromYAML {
				continue
			}
			if !shouldApplyService(svc, detectedFromEnv, pickedFromYAML, userPickedDB, valkeyPicked) {
				continue
			}

			// The sqlite step below owns the file database entirely, vars and
			// all, so reporting and applying it here too would say it twice and
			// then try to start a container that does not exist.
			if !startableFrameworkService(svc) {
				continue
			}
			if svc == defaultSvc && envLive == nil {
				fmt.Printf("  No database configured, using the default %s — applying lerd connection values\n", svc)
			} else {
				envApplyLine(svc, detectedFromEnv)
			}
			for _, kv := range def.Vars {
				k, v, _ := strings.Cut(kv, "=")
				updates[k] = applySiteHandle(v, tplCtx)
			}
			if externalManaged(svc, extServices) {
				continue
			}
			wired[svc] = true
			provisionErrs = append(provisionErrs, provisionWiredService(cwd, svc, dbName, envMap, updates)...)
		}
	} else {
		// Default Laravel-style detection.
		// If the user has an explicit DB choice in .lerd.yaml (sqlite, a
		// built-in mysql/postgres, or any custom DB family alternate like
		// mysql-5-6 / mariadb-11 / mongo-6), it overrides whatever the
		// existing .env happens to say about DB_CONNECTION — otherwise
		// switching DB types via the wizard would silently keep the old
		// credentials.
		for _, svc := range knownServices() {
			detector, ok := serviceDetectors[svc]
			detectedFromEnv := ok && detector(detectEnv) && !site.DeclinesService(svc)
			pickedFromYAML := lerdYAMLServices[svc] || extServices[svc]

			if !shouldApplyService(svc, detectedFromEnv, pickedFromYAML, userPickedDB, valkeyPicked) {
				continue
			}

			envs := serviceEnvVars(svc)
			if len(envs) == 0 || kept.writtenBy(envs) {
				continue
			}

			envApplyLine(svc, detectedFromEnv)
			ports, sc := config.PresetPorts(svc), config.ServiceConfigFor(svc)
			for _, kv := range envs {
				k, v, _ := strings.Cut(kv, "=")
				updates[k] = followPublishedPort(v, ports, sc)
			}

			isDB := svc == "mysql" || svc == "postgres"
			if isDB {
				updates["DB_DATABASE"] = dbName
			}
			if externalManaged(svc, extServices) {
				continue
			}
			wired[svc] = true
			provisionErrs = append(provisionErrs, provisionWiredService(cwd, svc, dbName, envMap, updates)...)
		}
	}

	// 3a-bis. SQLite is not a containerized service but is a valid choice from
	// the init wizard / runtime DB prompt. Apply the framework's sqlite env vars;
	// the database file itself is created after step 4e, once every value that
	// can name it, the personal override included, has had its say.
	sqliteWired := kept == nil && projectUsesSQLite(lerdYAMLServices, envMap, fw, externalDBPicked(extServices))
	if sqliteWired {
		envApplyLine("sqlite", !lerdYAMLServices["sqlite"])
		for _, kv := range sqliteVarsFor(fw) {
			k, v, _ := strings.Cut(kv, "=")
			updates[k] = applySiteHandle(v, tplCtx)
		}
	}

	// 3b. Custom services. Three triggers:
	//   - the service is listed in .lerd.yaml (user explicitly picked it)
	//   - env_detect matches an existing key in the project's .env
	//   - both
	// DB family alternates (mysql-5-6, mariadb-11, postgres-14) need
	// DB_DATABASE rewritten to the project name and the database created
	// inside the container, mirroring what built-in mysql/postgres do above.
	for _, svc := range pickedCustoms {
		pickedFromYAML := customFromYAML[svc.Name]
		// The framework's own mapping for this service wins: the framework loop
		// above already wrote its keys, so the preset's must not land beside them.
		role, mapped := frameworkServiceRole(fw, svc)
		if kept.writtenBy(svc.EnvVars) || (mapped && kept.writtenBy(fw.Env.Services[role].Vars)) {
			continue
		}
		if mapped && role == svc.Name {
			if !extServices[svc.Name] {
				if err := ensureServiceRunning(svc.Name); err != nil {
					feedback.Warn("could not start %s: %v", svc.Name, err)
				}
			}
			continue
		}

		family := config.FamilyOf(svc)
		isDB := family == "mysql" || family == "mariadb" || family == "postgres"
		// The dotted-path formats cannot take a preset's env_vars, which are flat
		// and Laravel-shaped: there is nowhere in a nested config for a bare
		// DB_HOST to go. A php-const file's keys are flat, so they land there as
		// they always have.
		dottedEnv := envFormat == "php-array" || envFormat == "php-vars"

		// A service with nothing to wire (an admin dashboard) is only ever started.
		if len(svc.EnvVars) == 0 {
			if !extServices[svc.Name] {
				if err := ensureServiceRunning(svc.Name); err != nil {
					feedback.Warn("could not start %s: %v", svc.Name, err)
				}
			}
			continue
		}

		// A preset publishes its connection under Laravel's key names, which is only
		// what the app reads on a Laravel-shaped framework. Everywhere else the keys
		// the app reads are the ones the framework declares, so a drop-in is wired up
		// through that mapping, re-pointed at its own container.
		external := extServices[svc.Name]
		vars := wiredVarsFor(fw, svc, role, knownEnvKeys, mapped, external, dottedEnv)
		siteDB, nameKey := dbName, ""
		if svc.External != nil {
			if isDB {
				siteDB, nameKey = externalSiteDB(site, svc.Name, cwd, dbName), config.DBEnvBindingFor(cwd).NameKey
			}
			wiredVars, err := externalDBVars(svc, site, vars, siteDB)
			if err != nil {
				provisionErrs = append(provisionErrs, err)
				continue
			}
			vars = wiredVars
			if dropped := dropServerKeys(envOverrides, vars, nameKey); len(dropped) > 0 {
				envInfo("  %s sets %s, ignoring them in %s\n", svc.Name, strings.Join(dropped, ", "), envOverrideFile)
			}
		}
		switch {
		case dottedEnv && external:
			envInfo("  %s is externally managed — set its connection in %s yourself\n",
				svc.Name, envRelPath)
		case dottedEnv && !mapped:
			envInfo("  %s has no %s wiring — set it in %s yourself\n",
				frameworkLabelOf(fw), svc.Name, envRelPath)
		}

		// Run again once the service is up, since starting it can move it off a
		// busy port. Only values that change are written, so a pinned key stays.
		followPorts := func() {
			sc := config.ServiceConfigFor(svc.Name)
			for _, kv := range vars {
				k, v, _ := strings.Cut(kv, "=")
				raw := applySiteHandle(v, tplCtx)
				if moved := followPublishedPort(raw, svc.Ports, sc); moved != raw {
					updates[k] = moved
				}
			}
		}
		if len(vars) > 0 {
			envApplyLine(svc.Name, !pickedFromYAML)
			for _, kv := range vars {
				k, v, _ := strings.Cut(kv, "=")
				updates[k] = applySiteHandle(v, tplCtx)
			}
			followPorts()
			// DB_DATABASE is one of the preset's own Laravel-shaped keys. A framework's
			// mapping names the database itself, via {{site}}, so it only needs pinning
			// where the preset's keys are what got written.
			if isDB && !dottedEnv && !mapped {
				updates["DB_DATABASE"] = siteDB
			}
			if binding := config.DBEnvBindingFor(cwd); isDB && svc.External != nil && binding.NameKey != "" && !strings.Contains(strings.Join(vars, "\n"), "://") {
				updates[binding.NameKey] = siteDB
			}
		}
		if externalManaged(svc.Name, extServices) {
			continue
		}
		wired[svc.Name] = true
		if err := ensureServiceRunning(svc.Name); err != nil {
			if isDB {
				provisionErrs = append(provisionErrs, fmt.Errorf("%s did not start, so its databases were not created: %w", svc.Name, err))
			} else {
				feedback.Warn("could not start %s: %v", svc.Name, err)
			}
			continue
		}
		followPorts()
		if isDB {
			names := config.DatabasesToCreate(cwd, dbName, envWithUpdates(envMap, updates))
			// A server the user runs gets the site's database and no more.
			if svc.External != nil {
				names = []string{siteDB}
			}
			for _, name := range names {
				created, err := createDatabase(svc.Name, name)
				if err != nil {
					provisionErrs = append(provisionErrs, fmt.Errorf("database %q: %w", name, err))
				} else if created {
					envInfo("  Created database %q\n", name)
				} else {
					envInfo("  Database %q already exists\n", name)
				}
			}
		}
		if svc.SiteInit != nil && svc.SiteInit.Exec != "" {
			envInterrupt(func() { runSiteInit(svc, tplCtx) })
		}
	}

	// 3c. Patch DuskTestCase.php for lerd's Selenium container if applicable.
	if _, hasDriver := updates["DUSK_DRIVER_URL"]; hasDriver {
		patchDuskTestCase(cwd)
	}

	// 3c-bis. Pest browser testing drives Playwright in-container, which the
	// Selenium preset does not provide. Surface the one-time setup command when
	// the plugin is present but chromium isn't baked into the FPM image yet.
	if config.ComposerHasPackage(cwd, "pestphp/pest-plugin-browser") {
		if v, derr := phpDet.DetectVersion(cwd); derr == nil && pestBrowserSupportedVersion(v) == nil {
			if gcfg, cerr := config.LoadGlobal(); cerr == nil && len(missingPestBrowserPkgs(gcfg)) > 0 {
				envInfo("  Detected pest-plugin-browser — run `lerd pest:browser install` to enable in-container browser testing\n")
			}
		}
	}

	// 3d. Generate REVERB_ env vars if a worker with proxy config is detected and
	// BROADCAST_CONNECTION=reverb is set.
	// The values the env file holds once the map and then the personal file land.
	declared := envfile.Unquoted(envWithUpdates(projectOverrides, envOverrides))
	if fw.HasWorker("reverb", cwd) && strings.ToLower(overrideOr(declared, envMap, "BROADCAST_CONNECTION")) == "reverb" {
		envApplyLine("reverb", true)
		for k, v := range reverbEnvUpdates(envWithUpdates(envMap, declared), domain, site.Secured, cwd) {
			updates[k] = v
		}
	}

	// 4. Set the URL key. Precedence (matching other lerd settings):
	//    1. .lerd.yaml `app_url` — committed, shared across machines
	//    2. sites.yaml `app_url` — per-machine override
	//    3. <scheme>://<primary-domain> default generator
	// `url_key: none` opts out: Magento keeps its base URL in the database, not
	// in env.php, so writing an APP_URL there would just be litter.
	urlKey := fw.Env.URLKey
	if urlKey == "" {
		urlKey = "APP_URL"
	}
	url := resolveAppURL(cwd, site)
	declaredURL := false
	if branch != "" {
		url = config.SiteURL(domain, site.Secured)
		// Mirrors the watcher's EnsureWorktreeEnv: the map reaches dotenv files
		// only, and a key it declares wins even when empty.
		if envFormat == envfile.FormatDotenv {
			if v, ok := config.EnvOverrides(site.Path, domain, scheme, true)[urlKey]; ok {
				url, declaredURL = v, true
			}
		}
	}
	if (url != "" || declaredURL) && !strings.EqualFold(urlKey, "none") {
		updates[urlKey] = url
		envInfo("  Setting %s=%s\n", urlKey, url)
	}

	// 4d. Apps whose PHP runs on the host reach services over loopback and the
	// published host ports instead of container DNS names.
	// A drop-in this run wired is there too, listed in .lerd.yaml or not.
	if usesLoopbackServices(site) {
		declared := maps.Clone(lerdYAMLServices)
		maps.Copy(declared, wired)
		rewriteEnvForHostProxy(updates, loopbackServiceNames(declared, knownServices()))
	}

	// 4d-bis. A service served on its own domain is reachable at that name from
	// the app container and the browser alike, which is the only shape that
	// works for a URL whose host is inside its signature.
	if domains := config.ServiceDomains(); len(domains) > 0 {
		applyServiceDomainEnv(updates, domains, serviceDomainPorts(domains), servedDomainPorts(domains))
	}

	if envKeepForeignDB {
		keepPickedDrivers(fw, cwd, envMap, updates)
	}

	// 4e. The project's env_overrides win over lerd's computed values, as they
	// do in a worktree, which resolves its own from them on its watcher pass.
	if len(projectOverrides) > 0 {
		envInfo("  Applying %d value(s) from env_overrides in .lerd.yaml\n", len(projectOverrides))
		maps.Copy(updates, projectOverrides)
	}
	// An app of a project takes the values its project declares for it next.
	if branch == "" {
		appValues, err := config.ProjectAppValues(*site)
		if err != nil {
			feedback.Warn("project values: %v", err)
		}
		if len(appValues) > 0 {
			envInfo("  Applying %d value(s) from project %s\n", len(appValues), site.Project)
			maps.Copy(updates, appValues)
		}
	}

	// 4f. Apply personal .env.lerd_override values last so they win over lerd's
	// defaults and every computed value (DB_DATABASE, APP_URL, reverb, …).
	if len(envOverrides) > 0 {
		envInfo("  Applying %d override(s) from %s\n", len(envOverrides), envOverrideFile)
		for k, v := range envOverrides {
			updates[k] = v
		}
	}

	// The SQLite file is created here, not at 3a-bis, so it is the one the
	// final values name: an override pointing the database somewhere else, or a
	// DSN like Symfony's naming var/data.db, must not leave an empty stray file
	// at a default path while the file the application opens is still missing.
	// Where it lands follows the doctor's own resolution rules.
	if sqliteWired {
		if rel, ok := sitedoctor.SQLiteFileFromValues(updates, fw); ok {
			if made, _ := createSQLiteFile(cwd, fw, rel); made != "" {
				envInfo("  Created %s\n", made)
			}
		}
	}

	// 5. Rewrite the env file preserving order, comments, and blank lines.
	//    Whether the connection actually moved is worked out before writing, by
	//    comparing what is about to be written against what the file already
	//    said: a run that changes nothing must not clear a cache for nothing.
	changedConnection := false
	for k, v := range updates {
		if old, had := envMap[k]; had && old != v && dbConnectionKey(fw, k) {
			changedConnection = true
			break
		}
	}
	if len(updates) > 0 {
		writeErr := envfile.ApplyUpdatesIn(envPath, envFormat, updates)
		if writeErr != nil {
			return fmt.Errorf("writing %s: %w", envRelPath, writeErr)
		}
	}
	// A worktree resolves to its parent site, whose record this run must not
	// overwrite with the worktree's own wiring.
	if config.SamePath(cwd, site.Path) {
		if err := config.SetSiteWiredServices(site.Name, slices.Sorted(maps.Keys(wired))); err != nil {
			feedback.Warn("could not record the services wired into %s: %v", site.Name, err)
		}
	}

	// 5a. The instances' databases and the provider follow the env file as
	//     written, before anything below boots the app, so both see this run's values.
	if config.ExternalDBServiceFor(cwd) == nil {
		provisionErrs = append(provisionErrs, createInstanceDatabases(cwd)...)
	}
	refreshProvider()

	// 5b. A framework caches the container definitions it builds from this
	//     configuration, so one built against the old database outlives the
	//     rewrite and answers every request with an error about something it can
	//     no longer find. Clearing is best effort: a project whose dependencies
	//     are not installed has nothing to clear, and a failure here is worth a
	//     warning rather than failing the whole run.
	if changedConnection && fw.CacheCommand != "" && fw.Console != "" {
		if _, statErr := os.Stat(filepath.Join(cwd, "vendor")); statErr == nil {
			envInfo("  Clearing the framework cache after the connection change...\n")
			var cacheErr error
			// Through the console binary the definition names, the same way the
			// application key is generated, so a framework that does not spell
			// it "artisan" works too.
			envInterrupt(func() { cacheErr = consoleIn(cwd, fw.Console, fw.CacheCommand) })
			if cacheErr != nil {
				feedback.Warn("%s failed: %v", fw.CacheCommand, cacheErr)
			}
		}
	}

	// 6. Generate application key if the framework defines key generation and the key is missing.
	if kg := fw.Env.KeyGeneration; kg != nil && overrideOr(declared, envMap, kg.EnvKey) == "" {
		if kg.Command != "" {
			if _, statErr := os.Stat(filepath.Join(cwd, "vendor")); statErr == nil {
				envInfo("  Generating %s...\n", kg.EnvKey)
				// Use the framework's console binary (e.g. "spark" for
				// CodeIgniter), not a hardcoded "artisan", so key generation
				// works for non-Laravel frameworks.
				var keyErr error
				envInterrupt(func() { keyErr = consoleIn(cwd, fw.Console, kg.Command) })
				if keyErr != nil {
					feedback.Warn("%s failed: %v", kg.Command, keyErr)
				}
			} else if kg.FallbackPrefix != "" {
				envInfo("  Generating %s (vendor not installed yet)...\n", kg.EnvKey)
				writeGeneratedKey(envPath, envFormat, kg)
			}
		} else if kg.FallbackPrefix != "" {
			envInfo("  Generating %s...\n", kg.EnvKey)
			writeGeneratedKey(envPath, envFormat, kg)
		}
	}

	// 7. Worktrees keep their own env, copied once at creation, and are not
	// sites a sweep can reach, so whatever this run moved in the parent has to
	// be carried into them from here.
	if branch == "" {
		alignWorktreeEnvs(site, fw, envPath, envRelPath, envFormat, envMap, declared, kept, envKeepForeignDB)
	}

	// The connection a JetBrains project points at is rebuilt from the same
	// resolution, so a database or an engine that changed here reaches the IDE
	// rather than leaving it on coordinates that no longer answer.
	if syncIDEDataSource(site.Path).wrote() {
		envInfo("  IDE database connection updated in .idea\n")
	}

	noteLeftDatabase(cwd, leftDB)

	if err := envProvisionFailure(provisionErrs); err != nil {
		return err
	}

	envInfo("Done.\n")
	return nil
}

// missingExternalService names a service .lerd.yaml lists that this machine does
// not have, when the env points away from lerd: most likely an external server a
// teammate added, whose connection lerd must not replace with its own defaults.
func missingExternalService(cwd string) string {
	proj, err := config.LoadProjectConfig(cwd)
	if err != nil {
		return ""
	}
	if _, external := config.ExternalDBHost(cwd, "mysql"); !external {
		return ""
	}
	for _, svc := range proj.Services {
		if svc.Custom != nil || svc.Preset != "" || svc.Name == "sqlite" || config.CustomServiceExists(svc.Name) || config.IsDefaultPreset(svc.Name) {
			continue
		}
		if _, err := config.LoadPreset(svc.Name); err != nil {
			return svc.Name
		}
	}
	return ""
}

// parentExternalRoleServices names the parent's external redis, search or mail
// servers a worktree follows, for each role its own .lerd.yaml leaves unpicked.
func parentExternalRoleServices(parentDir, worktreeDir string) []string {
	proj, err := config.LoadProjectConfig(parentDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range proj.Services {
		svc, err := config.LoadCustomService(entry.Name)
		if err != nil || svc.External == nil || config.ExternalDBFamily(svc.Family) != "" {
			continue
		}
		if picked := config.ExternalServiceFilling(worktreeDir, cmp.Or(config.EnvRoleOf(svc), config.FamilyOf(svc))); picked != nil {
			names = append(names, picked.Name)
		}
	}
	return names
}

// externalDBVars points a picked service's env vars at the server it stands for;
// {{site}} names the database only on a database server.
// A site whose PHP runs on the machine reaches that server over loopback.
func externalDBVars(svc *config.CustomService, site *config.Site, vars []string, siteDB string) ([]string, error) {
	password, err := os.ReadFile(config.ExternalDBPasswordFile(svc.Name))
	if err != nil {
		return nil, fmt.Errorf("reading the password of %s: %w", svc.Name, err)
	}
	host := svc.External.Host
	if host == "host.containers.internal" && usesLoopbackServices(site) {
		host = "127.0.0.1"
	}
	named := make([]string, 0, len(vars))
	for _, kv := range vars {
		if config.ExternalDBFamily(svc.Family) != "" {
			kv = strings.ReplaceAll(kv, "{{site}}", siteDB)
		}
		named = append(named, kv)
	}
	return config.ExternalDBVars(named, *svc.External, host, string(password)), nil
}

// externalSiteDB is the database a site uses on a server it was pointed at: the
// one db:use was given, or its env already names, so its data is found. A default
// name counts only once the site is on that server.
func externalSiteDB(site *config.Site, service, cwd, dbName string) string {
	if dbUseDatabase != "" {
		return dbUseDatabase
	}
	current := config.DBEndpointFor(cwd).Database
	switch {
	case config.ValidateDatabaseName(current) != nil:
		return dbName
	case slices.Contains(site.WiredServices, service) && !config.OnFileDB(cwd):
		return current
	case current == "lerd" || current == "laravel" || current == "app" || strings.Contains(current, ".sqlite"):
		return dbName
	}
	return current
}

// worktreeDBConnectionKeys are the shared database SERVER coordinates a worktree
// inherits from its parent. DB_DATABASE is deliberately excluded: it is owned by
// the isolated-DB logic (or the parent value for a non-isolated worktree).
var worktreeDBConnectionKeys = []string{"DB_CONNECTION", "DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD"}

// worktreeExternalDB is what a worktree still on the server its parent marks
// external keeps from the parent's override when lerd env runs inside it, since
// the gitignored file never reaches a checkout. Only that server comes across.
func worktreeExternalDB(site *config.Site, branch, worktreePath string) (map[string]string, map[string]bool) {
	parent, parentExternal := readEnvOverride(site.Path)
	external := map[string]bool{}
	for name := range parentExternal {
		if externalDBPicked(map[string]bool{name: true}) {
			external[name] = true
		}
	}
	binding := config.DBEnvBindingFor(site.Path)
	current := envfile.Values(filepath.Join(worktreePath, binding.File), binding.Format)
	if len(external) == 0 {
		return nil, nil
	}
	urlKey, mine := config.DBURLFor(worktreePath)
	isolatedDB := ""
	if e, ok := config.WorktreeDBInUse(site.Name, branch); ok {
		isolatedDB = e.DBName
	}
	if url, ok := carriedDBURL(urlKey, parent, mine, isolatedDB); ok {
		return map[string]string{urlKey: url}, external
	}
	if current[binding.HostKey] != parent[binding.HostKey] {
		return nil, nil
	}
	overrides := map[string]string{}
	for _, k := range worktreeDBConnectionKeys {
		if v, ok := parent[k]; ok {
			overrides[k] = v
		}
	}
	if _, isolated := config.WorktreeDBInUse(site.Name, branch); !isolated {
		if v, ok := parent[binding.NameKey]; ok {
			overrides[binding.NameKey] = v
		}
	}
	return overrides, external
}

// carriedDBURL is the parent's connection for a worktree still on that server or
// holding no URL yet, naming the worktree's own database: taking the parent's
// would send a branch's migrations there. One moved by hand stays where it is.
func carriedDBURL(key string, parent map[string]string, mine, isolatedDB string) (string, bool) {
	url, ok := parent[key]
	if key == "" || !ok {
		return "", false
	}
	if mine != "" && !config.SameDBURLHost(mine, url) {
		return "", false
	}
	name := isolatedDB
	if name == "" {
		name = config.DBNameInURL(mine)
	}
	if name != "" {
		url = config.DBURLWithName(url, name)
	}
	return url, true
}

// worktreeEnvTarget is the database and domain a worktree's env names. A
// worktree is not a registered site, so deriving them from its folder, as for
// a site, would rename its database after the checkout: it keeps its isolated
// database when it has one and the parent's otherwise, on its branch domain.
func worktreeEnvTarget(site *config.Site, branch string) (dbName, domain string) {
	dbName = projectDBName(site.Path)
	if e, ok := config.WorktreeDBInUse(site.Name, branch); ok {
		dbName = e.DBName
	}
	return dbName, siteops.WorktreeDomainOr(site, branch)
}

// carriedToWorktrees is the parent's env values, less the keys its overrides
// set: .env.lerd_override is personal to the checkout it sits in, and each
// worktree resolves env_overrides for its own domain.
func carriedToWorktrees(vals, overrides map[string]string) map[string]string {
	carried := maps.Clone(vals)
	for k := range overrides {
		delete(carried, k)
	}
	return carried
}

// alignWorktreeEnvs is the worktree arm of `lerd env`. The DB connection
// coordinates are mirrored outright. Any other value this run changed in the
// parent follows only where the worktree still holds the parent's old value:
// a service host moved by a runtime switch does, while a worktree's own
// database, bucket or URL never equalled the parent's and is left alone.
// Running lerd env in the worktree instead would rename its database after
// the checkout folder, since a worktree is not a registered site.
//
// Scoped to dotenv, the format both the keys and the writer here assume. A
// worktree without an env file yet is skipped; it is seeded on its next sync.
func alignWorktreeEnvs(site *config.Site, fw *config.Framework, mainEnvPath, envRelPath, envFormat string, before, overrides map[string]string, kept *keptDB, keepForeign bool) {
	// A format this binary cannot write is refused by the writer below rather
	// than guessed at, the way every other write of an env file is.
	if site == nil || !envfile.KnownFormat(envFormat) {
		return
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil || len(worktrees) == 0 {
		return
	}
	// The parent's .env already holds what its override pinned, so both sides
	// drop those keys before anything is handed on.
	parentBefore, parentAfter := before, envfile.Values(mainEnvPath, envFormat)
	overrides = kept.pinned(fw, overrides)
	for _, wt := range worktrees {
		wtEnv := filepath.Join(wt.Path, envRelPath)
		if _, statErr := os.Stat(wtEnv); statErr != nil {
			continue
		}
		wtVals := envfile.Values(wtEnv, envFormat)
		// Each checkout answers for its own database, whatever the parent is on.
		wtKept := foreignDBToKeep(wt.Path, keepForeign)
		pins := wtKept.pinned(fw, overrides)
		before, after := carriedToWorktrees(parentBefore, pins), carriedToWorktrees(parentAfter, pins)
		updates := map[string]string{}
		for _, k := range worktreeDBConnectionKeys {
			if v := after[k]; v != "" && wtVals[k] != v {
				updates[k] = v
			}
		}
		if kept != nil && wtKept == nil {
			maps.Copy(updates, worktreeLerdDB(site, fw, wt.Path, wtVals))
		}
		maps.Copy(updates, envfile.CarriedValues(wtVals, before, after))
		// A worktree that predates the runtime switch holds the container names
		// its parent has since moved off, so it matches neither the parent's old
		// value nor its new one and the carry above walks past it.
		maps.Copy(updates, staleServiceCarry(fw, wtVals, after))
		// A steady state stays silent and leaves the file's mtime alone.
		if len(updates) == 0 {
			continue
		}
		if err := envfile.ApplyUpdatesIn(wtEnv, envFormat, updates); err != nil {
			feedback.Warn("aligning worktree %s .env: %v", wt.Branch, err)
			continue
		}
		envInfo("  Aligned worktree %s env\n", wt.Branch)
	}
}

// frameworkServiceDetected returns true if any detect rule in def matches the env map.
func frameworkServiceDetected(def config.FrameworkServiceDef, envMap map[string]string) bool {
	// Unlike the database-target lookup, a service declaring no rules here is
	// not written: there is nothing saying the project uses it.
	if len(def.Detect) == 0 {
		return false
	}
	return config.DetectRulesMatch(def.Detect, envMap)
}

// CreateDatabase is the exported variant of createDatabase. Used by callers
// outside the cli package (e.g. the worktree DB-isolation flow).
func CreateDatabase(svc, name string) (bool, error) { return serviceops.CreateDatabase(svc, name) }

// CloneDatabase delegates to serviceops.CloneDatabase for cli-package callers.
func CloneDatabase(svc, src, dst string) error { return serviceops.CloneDatabase(svc, src, dst) }

// DropDatabase delegates to serviceops.DropDatabase for cli-package callers.
func DropDatabase(svc, name string) (bool, error) { return serviceops.DropDatabase(svc, name) }

// createSQLiteFile makes the empty SQLite file rel names in the checkout at dir,
// unless the app already has one there, and returns its path from dir.
func createSQLiteFile(dir string, fw *config.Framework, rel string) (made string, err error) {
	target, create := sitedoctor.SQLiteCreationTarget(dir, fw, filepath.FromSlash(rel))
	if !create {
		return "", nil
	}
	if made, err := makeEmptyFile(target); err != nil || !made {
		return "", err
	}
	return filepath.Rel(dir, target)
}

// makeEmptyFile creates file and its directory, and reports whether it did. One
// the watcher or the app made meanwhile may hold data by now, so it is kept.
func makeEmptyFile(file string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, f.Close()
}

// envWithUpdates is env as it reads once updates are written.
func envWithUpdates(env, updates map[string]string) map[string]string {
	out := make(map[string]string, len(env)+len(updates))
	maps.Copy(out, env)
	maps.Copy(out, updates)
	return out
}

// createInstanceDatabases creates the databases the instances of the site
// checked out at cwd use on its database server, beside the site's own. A
// server that did not start was reported when the site's own was created.
func createInstanceDatabases(cwd string) []error {
	var errs []error
	if site, err := config.FindSiteByPath(cwd); err == nil {
		errs = createInstanceSQLiteFiles(site, cwd)
	}
	for _, t := range config.InstanceDBTargets(cwd) {
		if ensureServiceRunning(t.Service) != nil {
			continue
		}
		created, err := createDatabase(t.Service, t.Database)
		if err != nil {
			errs = append(errs, fmt.Errorf("database %q: %w", t.Database, err))
		} else if created {
			envInfo("  Created database %q\n", t.Database)
		} else {
			envInfo("  Database %q already exists\n", t.Database)
		}
	}
	return errs
}

// createInstanceSQLiteFiles makes the file of each of the site's instances on
// SQLite in the checkout at dir, so one whose setup runs no migration still
// opens a database.
func createInstanceSQLiteFiles(site *config.Site, dir string) []error {
	fw, _ := config.GetFrameworkForDir(site.Framework, site.Path)
	var errs []error
	for _, file := range instanceSQLiteFilesIn(site, dir) {
		if _, err := createSQLiteFile(dir, fw, file); err != nil {
			errs = append(errs, fmt.Errorf("database file %s: %w", file, err))
		}
	}
	return errs
}

// provisionWiredService starts a service the site's env now points at and
// creates what the site needs inside it: its databases, or its bucket.
func provisionWiredService(cwd, svc, dbName string, envMap, updates map[string]string) []error {
	if svc == "mysql" || svc == "postgres" {
		if err := ensureServiceRunning(svc); err != nil {
			return []error{fmt.Errorf("%s did not start, so its databases were not created: %w", svc, err)}
		}
		var errs []error
		for _, name := range config.DatabasesToCreate(cwd, dbName, envWithUpdates(envMap, updates)) {
			created, err := createDatabase(svc, name)
			if err != nil {
				errs = append(errs, fmt.Errorf("database %q: %w", name, err))
			} else if created {
				envInfo("  Created database %q\n", name)
			} else {
				envInfo("  Database %q already exists\n", name)
			}
		}
		return errs
	}
	if svc == "rustfs" {
		// Always sanitise through s3BucketName: rustfs/S3 reject underscores,
		// uppercase, etc., so an invalid value left in .env heals on this run.
		bucketName := s3BucketName(envMap["AWS_BUCKET"])
		if bucketName == "lerd" {
			bucketName = s3BucketName(dbName)
		}
		updates["AWS_BUCKET"] = bucketName
		updates["AWS_URL"] = "http://localhost:9000/" + bucketName
		if err := ensureServiceRunning(svc); err != nil {
			feedback.Warn("could not start %s: %v", svc, err)
		}
		// Attempt the bucket even when the start probe timed out: the container
		// network may already be up, or rustfs was running before lerd env.
		created, err := createS3Bucket(bucketName)
		if err != nil {
			return []error{fmt.Errorf("bucket %q: %w", bucketName, err)}
		}
		if created {
			envInfo("  Created bucket %q\n", bucketName)
		} else {
			envInfo("  Bucket %q already exists\n", bucketName)
		}
		return nil
	}
	if err := ensureServiceRunning(svc); err != nil {
		feedback.Warn("could not start %s: %v", svc, err)
	}
	return nil
}

// createDatabase delegates to serviceops.CreateDatabase. A var so the env flow
// can be driven in tests without a live podman.
var createDatabase = serviceops.CreateDatabase

// s3BucketName delegates to serviceops.S3BucketName.
func s3BucketName(name string) string { return serviceops.S3BucketName(name) }

// createS3Bucket delegates to serviceops.EnsureS3Bucket. A var for the same reason.
var createS3Bucket = serviceops.EnsureS3Bucket

// ensureServiceRunning starts the service if it is not already active, then
// waits until it is ready to accept connections before returning. A var so the
// link and env flows can be driven in tests without a live podman.
var ensureServiceRunning = func(name string) error {
	if svc, err := config.LoadCustomService(name); err == nil && svc.External != nil {
		return nil
	}
	// stderr: a passthrough child (php/console, e.g. a framework MCP server)
	// owns stdout, and a progress line there corrupts its protocol stream.
	starting := func() { envInterrupt(func() { fmt.Fprintf(os.Stderr, "  Starting %s...\n", name) }) }
	// The watcher's one manager starts and probes each service once, however
	// many lerd processes ask; without it, this process does it itself.
	if handled, err := askWatcherToEnsure(name, starting); handled {
		return err
	}
	unit := "lerd-" + name
	status, _ := podman.UnitStatus(unit)
	if status != "active" {
		starting()
	}
	if awaitIdleWake(name) {
		return nil
	}
	return localEnsureService(name)
}

// How ensureServiceRunning asks the watcher, and brings a service up itself
// when no watcher answers; vars so tests stand in for both.
var (
	askWatcherToEnsure = servicewake.Ask
	localEnsureService = serviceops.EnsureServiceRunning
)

// resolveAppURL returns the URL lerd should write to APP_URL for the project,
// applying the standard lerd precedence chain:
//
//  1. .lerd.yaml `app_url` (committed, shared across machines)
//  2. sites.yaml `app_url` (per-machine override)
//  3. `<scheme>://<primary-domain>` default generator
//
// The .lerd.yaml `app_url` is suppressed when its host is one of the project's
// declared domains that got filtered out at registration time (i.e. another
// site already owns it on this machine). External hosts and unrelated values
// pass through unchanged — only the conflict-filtered case is rejected.
//
// Returns an empty string only when the site is unregistered and no override
// is set anywhere — callers should treat that as "leave APP_URL alone".
func resolveAppURL(cwd string, site *config.Site) string {
	proj, _ := config.LoadProjectConfig(cwd)
	if proj != nil && strings.TrimSpace(proj.AppURL) != "" {
		val := strings.TrimSpace(proj.AppURL)
		if !appURLPointsToFilteredDomain(val, proj, site) {
			return val
		}
	}
	if site != nil && strings.TrimSpace(site.AppURL) != "" {
		return strings.TrimSpace(site.AppURL)
	}
	return siteURL(cwd)
}

// appURLPointsToFilteredDomain reports whether the given URL's host matches
// a domain that the project declared in .lerd.yaml but that did NOT survive
// the conflict filter at registration time. When true, the caller should
// fall through to the next precedence level instead of writing a value that
// points at a domain owned by another site.
func appURLPointsToFilteredDomain(rawURL string, proj *config.ProjectConfig, site *config.Site) bool {
	if proj == nil || site == nil || len(proj.Domains) == 0 {
		return false
	}
	parsed, err := neturl.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := parsed.Hostname()

	cfg, cfgErr := config.LoadGlobal()
	if cfgErr != nil {
		return false
	}
	suffix := "." + cfg.DNS.TLD

	// Was this host in the .lerd.yaml-declared list?
	declared := false
	for _, d := range proj.Domains {
		if strings.ToLower(d)+suffix == host {
			declared = true
			break
		}
	}
	if !declared {
		return false
	}
	// Declared but did it survive into the registered site?
	for _, d := range site.Domains {
		if d == host {
			return false
		}
	}
	return true
}

// siteURL returns the APP_URL for the project registered at path, or "".
func siteURL(path string) string {
	reg, err := config.LoadSites()
	if err != nil {
		return ""
	}
	for _, s := range reg.Sites {
		if config.SamePath(s.Path, path) {
			return config.SiteURL(s.PrimaryDomain(), s.Secured)
		}
	}
	return ""
}

// parseEnvMap parses a .env file into a key→value map, stripping surrounding quotes.
func parseEnvMap(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	m := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		m[k] = v
	}
	return m, scanner.Err()
}

// generateRandomKey generates a random 32-byte key with the given prefix.
// Example: generateRandomKey("base64:") returns "base64:<base64-encoded-32-bytes>".
func generateRandomKey(prefix string) string {
	key := make([]byte, 32)
	crand.Read(key) //nolint:errcheck
	return prefix + base64.StdEncoding.EncodeToString(key)
}

// dbConnectionKey reports whether an env key belongs to one of the database
// services the framework declares, so a changed APP_URL or mail setting does not
// count as the site moving database.
func dbConnectionKey(fw *config.Framework, key string) bool {
	for name, def := range fw.Env.Services {
		if !config.IsDBServiceName(name) {
			continue
		}
		for _, kv := range def.Vars {
			if k, _, found := strings.Cut(kv, "="); found && strings.TrimSpace(k) == key {
				return true
			}
		}
	}
	return false
}

// consoleExecArgs builds the podman exec args to run a framework console
// command (php <console> <args...>) inside the PHP-FPM container for the given
// PHP version. An empty console defaults to "artisan" for Laravel.
func consoleExecArgs(dir, version, console string, args ...string) []string {
	if console == "" {
		console = "artisan"
	}

	container := fpmContainerForDir(dir, version)

	cmdArgs := append([]string{"exec", "-i", "-w", dir}, debugSiteEnvArgs(dir)...)
	cmdArgs = append(cmdArgs, container, "php", console)
	return append(cmdArgs, args...)
}

func consoleIn(dir, console string, args ...string) error {
	version, err := phpDet.VersionForDir(dir)
	if err != nil {
		cfg, _ := config.LoadGlobal()
		version = cfg.PHP.DefaultVersion
	}
	if console == "" {
		console = "artisan"
	}
	if took, err := execOnHostIfNative(dir, append([]string{"php", console}, args...)); took {
		return err
	}

	cmd := podman.Cmd(consoleExecArgs(dir, version, console, args...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// siteTemplateCtx holds the values available to {{…}} placeholders in
// framework env var templates.
type siteTemplateCtx struct {
	site   string // database / handle name (underscored)
	bucket string // S3-safe bucket name (lowercase, hyphens)
	domain string // primary domain (e.g. myapp.test)
	scheme string // "http" or "https"
}

// applySiteHandle replaces {{site}}, {{site_testing}}, {{bucket}}, {{domain}},
// {{scheme}}, and service version placeholders (e.g. {{mysql_version}}) in s.
func applySiteHandle(s string, ctx siteTemplateCtx) string {
	return sitetpl.Apply(s, sitetpl.Ctx{
		Site:   ctx.site,
		Bucket: ctx.bucket,
		Domain: ctx.domain,
		Scheme: ctx.scheme,
	})
}

// runSiteInit executes the site_init.exec command inside the service container.
func runSiteInit(svc *config.CustomService, ctx siteTemplateCtx) {
	container := svc.SiteInit.Container
	if container == "" {
		container = "lerd-" + svc.Name
	}
	script := applySiteHandle(svc.SiteInit.Exec, ctx)
	cmd := podman.Cmd("exec", container, "sh", "-c", script)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		feedback.Warn("site_init for %s failed: %v", svc.Name, err)
	}
}

// NewEnvRestoreCmd returns the env:restore command.
func NewEnvRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "env:restore",
		Short: "Restore the env file from the pre-lerd backup",
		Long: `Puts the values from the backup 'lerd env' created the first time it was run on
this project back into the env file, keeping keys added since. The backup sits
next to the file itself (.env.before_lerd for a plain dotenv project).

Useful when switching back from lerd to Laravel Sail or another environment.`,
		RunE: runEnvRestore,
	}
}

// envBackupPath names the pre-lerd copy of an env file, next to the file it was
// taken from. A project whose env is the root .env keeps the long-standing
// .env.before_lerd; one whose configuration lives elsewhere (CakePHP's
// config/app_local.php, WordPress's wp-config.php) keeps its backup beside it
// rather than as PHP source under a dotenv name at the project root.
func envBackupPath(envRelPath string) string {
	return envRelPath + ".before_lerd"
}

// restoreEnvBackup puts the pre-lerd values back into the env file they were
// saved from, keeping keys added since.
func restoreEnvBackup(cwd, envRelPath, format string) error {
	backupRelPath := envBackupPath(envRelPath)
	backupPath := filepath.Join(cwd, backupRelPath)
	if _, err := os.Stat(backupPath); os.IsNotExist(err) {
		return fmt.Errorf("%s not found — run 'lerd env' first to create a backup", backupRelPath)
	}
	envPath := filepath.Join(cwd, envRelPath)
	restore := func() error { return envfile.RestoreValues(envPath, backupPath, format) }
	if _, err := os.Stat(envPath); os.IsNotExist(err) {
		restore = func() error { return copyEnvFile(backupPath, envPath) }
	}
	if err := restore(); err != nil {
		return fmt.Errorf("restoring %s: %w", envRelPath, err)
	}
	return nil
}

// frameworkEnvFile is the env file the project's framework declares, not a root
// .env: restoring there would leave the configuration lerd edited untouched.
func frameworkEnvFile(dir string) (rel, format string) {
	if fwName, ok := config.DetectFrameworkForDir(dir); ok {
		if fw, found := config.GetFrameworkForDir(fwName, dir); found {
			if rel, format := fw.Env.ResolveWrite(dir); rel != "" {
				return rel, format
			}
		}
	}
	return ".env", envfile.FormatDotenv
}

func runEnvRestore(_ *cobra.Command, _ []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	envRelPath, format := frameworkEnvFile(cwd)
	if err := restoreEnvBackup(cwd, envRelPath, format); err != nil {
		return err
	}
	fmt.Printf("Restored %s from %s\n", envRelPath, envBackupPath(envRelPath))
	fmt.Println("Run 'lerd env' again to re-apply lerd connection settings.")
	return nil
}

// envFileHasLerd reports whether path already contains lerd-written values.
// lerd always writes hostnames like "lerd-mysql", "lerd-redis", etc., so a
// simple substring search is sufficient.
func envFileHasLerd(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(data)), "lerd")
}

// copyEnvFile copies src to dst with 0644 permissions.
func copyEnvFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

// reverbEnvUpdates returns REVERB_ and VITE_REVERB_ env key→value pairs.
// Random secrets (APP_ID, APP_KEY, APP_SECRET) are only generated when missing.
//
// REVERB_HOST/PORT/SCHEME are always set to localhost:REVERB_SERVER_PORT over HTTP.
// The queue worker runs inside the PHP-FPM container (via podman exec) alongside
// Reverb, so it must connect to Reverb directly rather than routing through the
// nginx reverse proxy on the host (which is not reachable from inside the container).
//
// VITE_REVERB_HOST/PORT/SCHEME are set to the site's domain and external port so
// the browser can reach Reverb through the nginx WebSocket proxy.
//
// REVERB_SERVER_PORT is auto-assigned when missing to avoid port collisions between sites.
func reverbEnvUpdates(envMap map[string]string, domain string, secured bool, sitePath string) map[string]string {
	updates := map[string]string{}
	missing := func(key string) bool {
		return strings.TrimSpace(envMap[key]) == ""
	}

	if missing("REVERB_APP_ID") {
		updates["REVERB_APP_ID"] = randNumeric(6)
	}
	if missing("REVERB_APP_KEY") {
		updates["REVERB_APP_KEY"] = randAlphanumeric(20)
	}
	if missing("REVERB_APP_SECRET") {
		updates["REVERB_APP_SECRET"] = randAlphanumeric(20)
	}

	// REVERB_SERVER_PORT is the port Reverb listens on inside the PHP-FPM container.
	// Auto-assign a unique port per site to prevent collisions when multiple apps run Reverb.
	if missing("REVERB_SERVER_PORT") {
		updates["REVERB_SERVER_PORT"] = strconv.Itoa(assignWorkerProxyPort(sitePath, "REVERB_SERVER_PORT", 8080))
	}
	serverPort := envMap["REVERB_SERVER_PORT"]
	if v, ok := updates["REVERB_SERVER_PORT"]; ok {
		serverPort = v
	}
	if serverPort == "" {
		serverPort = "8080"
	}

	// REVERB_HOST/PORT/SCHEME — server-side broadcasting (queue worker → Reverb).
	// Always point to localhost:REVERB_SERVER_PORT so the queue worker, which runs
	// inside the same PHP-FPM container as Reverb, connects directly without going
	// through nginx.
	updates["REVERB_HOST"] = "localhost"
	updates["REVERB_PORT"] = serverPort
	updates["REVERB_SCHEME"] = "http"

	// VITE_ vars — browser-side (Echo → nginx → Reverb).
	// Use the site's domain and external port so the browser can connect via nginx.
	externalPort := strconv.Itoa(config.PublicPort(secured))
	externalScheme := "http"
	if secured {
		externalScheme = "https"
	}
	appKey := envMap["REVERB_APP_KEY"]
	if v, ok := updates["REVERB_APP_KEY"]; ok {
		appKey = v
	}
	updates["VITE_REVERB_APP_KEY"] = appKey
	updates["VITE_REVERB_HOST"] = domain
	updates["VITE_REVERB_PORT"] = externalPort
	updates["VITE_REVERB_SCHEME"] = externalScheme

	return updates
}

const alphanumChars = "abcdefghijklmnopqrstuvwxyz0123456789"

func randAlphanumeric(n int) string {
	b := make([]byte, n)
	_, _ = crand.Read(b)
	for i, c := range b {
		b[i] = alphanumChars[int(c)%len(alphanumChars)]
	}
	return string(b)
}

func randNumeric(n int) string {
	const digits = "0123456789"
	b := make([]byte, n)
	_, _ = crand.Read(b)
	for i, c := range b {
		b[i] = digits[int(c)%len(digits)]
	}
	return string(b)
}

// patchDuskTestCase modifies tests/DuskTestCase.php so it works with lerd's
// Selenium container out of the box:
//   - Skips starting a local ChromeDriver when DUSK_DRIVER_URL is set
//   - Adds --ignore-certificate-errors so Chromium accepts mkcert certificates
func patchDuskTestCase(dir string) {
	path := filepath.Join(dir, "tests", "DuskTestCase.php")
	data, err := os.ReadFile(path)
	if err != nil {
		return // no DuskTestCase — nothing to patch
	}
	src := string(data)
	changed := false

	// 1. Skip local ChromeDriver when DUSK_DRIVER_URL is set.
	// The default Dusk scaffold has:
	//   if (! static::runningInSail()) {
	//       static::startChromeDriver(...)
	// We add a check for DUSK_DRIVER_URL so the local driver isn't started
	// when a remote Selenium container is configured.
	old := "if (! static::runningInSail()) {"
	replacement := "if (! static::runningInSail() && ! env('DUSK_DRIVER_URL')) {"
	if strings.Contains(src, old) && !strings.Contains(src, replacement) {
		src = strings.Replace(src, old, replacement, 1)
		changed = true
	}

	// 2. Add --ignore-certificate-errors so Chromium trusts mkcert certs.
	if !strings.Contains(src, "--ignore-certificate-errors") {
		// Insert after --disable-smooth-scrolling or --disable-search-engine-choice-screen
		for _, anchor := range []string{
			"'--disable-smooth-scrolling',",
			"'--disable-search-engine-choice-screen',",
		} {
			if idx := strings.Index(src, anchor); idx != -1 {
				insertAt := idx + len(anchor)
				// Detect indentation from the anchor line.
				lineStart := strings.LastIndex(src[:idx], "\n") + 1
				indent := ""
				for _, ch := range src[lineStart:idx] {
					if ch == ' ' || ch == '\t' {
						indent += string(ch)
					} else {
						break
					}
				}
				insert := "\n" + indent + "'--ignore-certificate-errors',"
				src = src[:insertAt] + insert + src[insertAt:]
				changed = true
				break
			}
		}
	}

	if changed {
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			feedback.Warn("could not patch DuskTestCase.php: %v", err)
			return
		}
		fmt.Println("  Patched tests/DuskTestCase.php for lerd Selenium")
	}
}

// writeGeneratedKey writes a locally generated application key through the
// framework's own env format. The key is written to the file the definition
// names, which for a PHP-configured framework is a settings file: the dotenv
// writer would append a bare key=value line after the closing tag and take the
// site down with a parse error.
func writeGeneratedKey(envPath, envFormat string, kg *config.EnvKeyGeneration) {
	key := generateRandomKey(kg.FallbackPrefix)
	if err := envfile.ApplyUpdatesIn(envPath, envFormat, map[string]string{kg.EnvKey: key}); err != nil {
		feedback.Warn("writing %s: %v", kg.EnvKey, err)
	}
}
