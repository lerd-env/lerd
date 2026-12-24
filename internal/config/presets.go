package config

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// runtimeGOOS is a function variable so tests can override the host OS when
// exercising platform-specific preset behaviour. Production code never assigns it.
var runtimeGOOS = func() string { return runtime.GOOS }

// PresetVersion is a single selectable image tag for a multi-version preset
// family (e.g. mysql 5.7, mysql 5.6, mariadb 11). Single-version presets like
// phpmyadmin or pgadmin omit Versions entirely and use the embedded
// CustomService image directly.
type PresetVersion struct {
	Tag   string `yaml:"tag" json:"tag"`
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
	Image string `yaml:"image" json:"image"`
	// HostPort is the host-side port published for this version. Since #704
	// every member of a family shares the family's canonical port (e.g. 3306,
	// 5432); the runtime port-ownership guard shifts a later sibling off it only
	// when another installed service already holds it, so the common single
	// instance lands on the familiar port. Substituted into the family's
	// templated ports, env_vars and connection_url via {{host_port}}.
	HostPort int `yaml:"host_port,omitempty" json:"host_port,omitempty"`
	// Canonical marks this version as the default-preset's bare instance:
	// the service keeps the family name (no -<tag_safe> suffix), uses the
	// preset's top-level ports literally, and skips {{host_port}}/{{tag_safe}}
	// substitution. Exactly one version per multi-version preset may set it.
	Canonical bool `yaml:"canonical,omitempty" json:"canonical,omitempty"`
}

// PresetPlatformImage swaps the resolved image when the host OS matches and
// the current image (after version selection) matches the glob in ImageMatch.
// Lifted from the prior cli.platformImageOverride hardcoded list.
type PresetPlatformImage struct {
	OS         string `yaml:"os"`
	ImageMatch string `yaml:"image_match"`
	Image      string `yaml:"image"`
}

// Preset is the parsed YAML for a bundled service preset. It embeds
// CustomService for the shared fields and adds an optional Versions list +
// DefaultVersion for families that ship multiple selectable image tags. After
// the user picks a tag, Resolve() materialises a concrete CustomService whose
// Name and Image are version-specific while every other field stays shared.
// DashboardLogin is a preset's description of its own login form: where it
// lives, which field takes which provisioned credential, what submits it, and
// what the app stores once it is in, which is also how lerd knows not to fill
// the form again.
type DashboardLogin struct {
	Path   string            `yaml:"path" json:"path"`
	Fields map[string]string `yaml:"fields" json:"fields"`
	Submit string            `yaml:"submit" json:"submit"`
	Done   string            `yaml:"done" json:"done"`
	// Expires names the field inside the stored value holding the moment it
	// stops being a session. Without it a login that expires leaves its key
	// behind, and lerd reads that key as still being in.
	Expires string `yaml:"expires" json:"expires"`
}

// DashboardTokenLogin is a dashboard's own login API: where the credentials are
// POSTed, the response field holding the token, and the page that takes it,
// with {token} and {path} (the page asked for) substituted query-escaped.
type DashboardTokenLogin struct {
	Request string            `yaml:"request" json:"request"`
	Body    map[string]string `yaml:"body" json:"body"`
	Token   string            `yaml:"token" json:"token"`
	Open    string            `yaml:"open" json:"open"`
}

type Preset struct {
	CustomService `yaml:",inline"`
	// DashboardProxy asks lerd-ui to serve this dashboard same-origin under
	// /_svc/<name>/, for a preset whose mount path the binary supplies rather
	// than the YAML (pgadmin's X-Script-Name header, mongo-express's base-URL
	// env; see PresetProxyHeader / PresetProxyEnv).
	//
	// It exists alongside dashboard_external because that flag is not safe here:
	// a released binary understands it and starts proxying, without the half
	// that tells the upstream it moved, so the overlay gets the upstream's own
	// 404. A binary that predates this field ignores it and keeps behaving
	// exactly as it does today. A preset carrying its own mount path in the YAML
	// (rabbitmq's path prefix, phpmyadmin's apache alias) needs no such care and
	// keeps using dashboard_external, which works on every binary.
	DashboardProxy bool `yaml:"dashboard_proxy,omitempty" json:"dashboard_proxy,omitempty"`
	// DashboardProxyStrip asks the proxy to remove its mount prefix before
	// forwarding, for a UI that cannot be told where it is mounted (Solr serves
	// only under /solr, the Mercure hub UI only under /.well-known). It works
	// where that UI's own links are path-relative, which is the common case.
	DashboardProxyStrip bool `yaml:"dashboard_proxy_strip,omitempty" json:"dashboard_proxy_strip,omitempty"`
	// DashboardProxyRebase names HTML attributes whose root-absolute value the
	// proxy rewrites onto the mount while the prefix is stripped. href and src
	// are rebased anyway; this is for a page that hands its own router a base
	// path in an attribute of its own (Mailpit's data-webroot), which nothing
	// else would recognise as a link.
	DashboardProxyRebase []string `yaml:"dashboard_proxy_rebase,omitempty" json:"dashboard_proxy_rebase,omitempty"`
	// DashboardProxyReroute funnels the page's own requests back into the mount,
	// for an app that builds its API URLs from the origin it is served at
	// (Meilisearch's mini-dashboard reads window.location.origin, which under the
	// mount is lerd's root rather than the upstream's). Rebasing cannot reach a
	// URL a script computes at call time, so fetch and XHR are wrapped instead.
	DashboardProxyReroute bool `yaml:"dashboard_proxy_reroute,omitempty" json:"dashboard_proxy_reroute,omitempty"`
	// DashboardProxyAtPath serves the dashboard at the path its own build was
	// compiled for rather than at /_svc/<name>/, for an app whose base path is
	// baked in (RustFS's console is a Next build rooted at /rustfs/console).
	// The /_svc/<name>/ mount still stands, carrying what the page asks of the
	// upstream's root.
	DashboardProxyAtPath bool `yaml:"dashboard_proxy_at_path,omitempty" json:"dashboard_proxy_at_path,omitempty"`
	// DashboardProxyKeepHost forwards the Host the browser sent instead of the
	// upstream's own. An API whose requests are signed needs it: the signature
	// covers the Host header, so rewriting it invalidates every call the page
	// makes.
	DashboardProxyKeepHost bool `yaml:"dashboard_proxy_keep_host,omitempty" json:"dashboard_proxy_keep_host,omitempty"`
	// DashboardLocaleCookies names the cookies a dashboard keeps its own language
	// in (phpMyAdmin's pma_lang). The proxy holds them back while a language is
	// chosen in lerd, since the app prefers them over Accept-Language.
	DashboardLocaleCookies []string `yaml:"dashboard_locale_cookies,omitempty" json:"dashboard_locale_cookies,omitempty"`
	// DashboardFollowsColorScheme asks the proxy to tell the embedded page which
	// colour scheme it is in, for an app that reads prefers-color-scheme from
	// JavaScript rather than from a media query. Flipping the query inside a
	// stylesheet cannot reach that, and the app has a dark design of its own
	// waiting behind it (pgAdmin ships its theme preference set to system).
	DashboardFollowsColorScheme bool `yaml:"dashboard_follows_color_scheme,omitempty" json:"dashboard_follows_color_scheme,omitempty"`
	// DashboardSchemeKey names where the app keeps a colour scheme it was told to
	// remember, so lerd can forget it on the way in. An app that has been given a
	// side once goes on taking it and never asks the question lerd is answering,
	// and inside lerd's own overlay the dashboard's theme is the one that should
	// win. Its own switcher still works for the session.
	DashboardSchemeKey string `yaml:"dashboard_scheme_key,omitempty" json:"dashboard_scheme_key,omitempty"`
	// DashboardLogin describes a login form lerd fills in with the credentials
	// it provisioned the service with, so the dashboard opens where the user
	// wanted to be rather than on a form asking for what lerd already knows.
	DashboardLogin *DashboardLogin `yaml:"dashboard_login,omitempty" json:"dashboard_login,omitempty"`
	// DashboardTokenLogin is for a dashboard that cannot be proxied, so no form
	// can be filled: lerd-ui logs in through its API and opens it on a URL that
	// takes the session token instead.
	DashboardTokenLogin *DashboardTokenLogin  `yaml:"dashboard_token_login,omitempty" json:"dashboard_token_login,omitempty"`
	Versions            []PresetVersion       `yaml:"versions,omitempty"`
	DefaultVersion      string                `yaml:"default_version,omitempty"`
	Default             bool                  `yaml:"default,omitempty"`
	UpdateStrategy      string                `yaml:"update_strategy,omitempty"`
	PlatformOverrides   []PresetPlatformImage `yaml:"platform_overrides,omitempty"`
	// AllowMajorUpgrade lets the cross-strategy "Upgrade" button cross numeric
	// major boundaries. Default false: major upgrades typically require manual
	// data migration and should be installed as a separate alternate instead.
	AllowMajorUpgrade bool `yaml:"allow_major_upgrade,omitempty"`
	// TrackLatest makes fresh installs resolve the actual newest tag from the
	// registry at first start (within same-major + variant constraints). The
	// preset's `image:` field becomes a fallback for offline / registry-down
	// installs. Existing users with a saved image override are untouched —
	// they progress through the Update / Upgrade buttons instead.
	TrackLatest bool `yaml:"track_latest,omitempty"`
	// Domain is the hostname label this service should be served on by default,
	// qualified with the user's TLD (rustfs -> rustfs.test). A service declares
	// it when its own URLs reach a browser: an S3 presigned URL carries its host
	// inside the signature, so the app and the browser must agree on one name
	// before the URL is signed, and the container name resolves in neither. A
	// binary that predates this field ignores it and keeps behaving as it does
	// today, which is why the default ships here rather than in Go.
	Domain string `yaml:"domain,omitempty"`
	// DomainPort is the container port the domain is served from, for a service
	// exposing more than one. Without it the first mapping is assumed, which is
	// the API for an object store but the SMTP port for a mail catcher whose web
	// UI is the thing worth a hostname.
	DomainPort int `yaml:"domain_port,omitempty"`
	// DomainCORS asks for the browser preflight to be answered on the domain. A
	// service declares it when a page talks to it directly rather than through
	// the app: a presigned upload is issued by the app but sent by the browser,
	// which will not send it at all until the preflight is answered from an
	// origin the page was served from. Like the domain itself it lives here so
	// the answer travels with the service definition.
	DomainCORS bool `yaml:"domain_cors,omitempty"`
	// DataVersionFile names a file inside the service's data dir whose contents
	// identify the version that wrote the data (postgres PG_VERSION, mariadb
	// mariadb_upgrade_info). It is matched against Versions[].Tag so a data dir
	// that outlives its config still resolves the server that can open it.
	// Empty for engines with no readable marker, e.g. mysql 8.4 keeps the
	// version in its data dictionary rather than a text file.
	DataVersionFile string `yaml:"data_version_file,omitempty"`
}

// PresetMeta is the lightweight description of a bundled preset, suitable for
// listing in CLI tables and the web UI without parsing every field.
type PresetMeta struct {
	Name           string          `json:"name"`
	Label          string          `json:"label,omitempty"`
	Description    string          `json:"description"`
	Dashboard      string          `json:"dashboard,omitempty"`
	DependsOn      []string        `json:"depends_on,omitempty"`
	Image          string          `json:"image"`
	Versions       []PresetVersion `json:"versions,omitempty"`
	DefaultVersion string          `json:"default_version,omitempty"`
	Category       string          `json:"category,omitempty"`
	Family         string          `json:"family,omitempty"`
	EnvRole        string          `json:"env_role,omitempty"`
	Icon           string          `json:"icon,omitempty"`
	Color          string          `json:"color,omitempty"`
	AdminFor       []string        `json:"admin_for,omitempty"`
	AdminRank      int             `json:"admin_rank,omitempty"`
	SuggestFor     []string        `json:"suggest_for,omitempty"`
}

// ListPresets returns the metadata for all bundled service presets, sorted by
// name.
func ListPresets() ([]PresetMeta, error) {
	var out []PresetMeta
	for _, name := range presetNames() {
		p, err := LoadPreset(name)
		if err != nil {
			continue
		}
		// Multi-version presets surface a dropdown instead of a top-level image.
		image := p.Image
		if len(p.Versions) > 0 {
			image = ""
		}
		// All versions (including canonical) are exposed so the picker shows
		// the default install explicitly. The canonical's label typically
		// carries a "(default)" hint and DefaultVersion preselects it.
		out = append(out, PresetMeta{
			Name:           p.Name,
			Label:          p.Label,
			Description:    p.Description,
			Dashboard:      p.Dashboard,
			DependsOn:      p.DependsOn,
			Image:          image,
			Versions:       p.Versions,
			DefaultVersion: p.DefaultVersion,
			Category:       p.Category,
			Family:         p.Family,
			EnvRole:        p.EnvRole,
			Icon:           p.Icon,
			Color:          NormalizeBrandColor(p.Color),
			AdminFor:       p.AdminFor,
			AdminRank:      p.AdminRank,
			SuggestFor:     p.SuggestFor,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// FillsRole reports whether a site can take this preset up for role: it is
// the preset of that name or a drop-in for it, pgvector for postgres, mariadb
// for mysql. The web UI's presetsFillingRole mirrors it.
func (p *Preset) FillsRole(role string) bool {
	return p.Name == role || p.EnvRole == role || (p.EnvRole == "" && p.Family == role)
}

// presetCache memoises parsed Presets so the daemon doesn't re-parse on every
// snapshot rebuild. Store cache files are created/rewritten by other processes
// (install, service update, 24h refresh), so entries key on mtime+size.
var presetCache sync.Map // map[string]presetCacheEntry

type presetCacheEntry struct {
	preset *Preset
	mtime  time.Time // zero when no store cache file existed at parse time
	size   int64
}

// LoadPreset returns the parsed Preset for a bundled file by name.
func LoadPreset(name string) (*Preset, error) {
	// Stat before reading: if a rewrite lands in between, the entry keeps the
	// pre-rewrite key and the next load re-parses, never serving stale as fresh.
	mtime, size := storePresetStat(name)
	if cached, ok := presetCache.Load(name); ok {
		entry := cached.(presetCacheEntry)
		if entry.mtime.Equal(mtime) && entry.size == size {
			return entry.preset, nil
		}
	}
	data, ok := readPresetBytes(name)
	if !ok {
		return nil, fmt.Errorf("unknown preset %q", name)
	}
	if err := ValidatePresetYAML(data, name); err != nil {
		return nil, err
	}
	var p Preset
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parsing preset %s: %w", name, err)
	}
	if len(p.Versions) > 0 && p.DefaultVersion == "" {
		p.DefaultVersion = p.Versions[0].Tag
	}
	presetCache.Store(name, presetCacheEntry{preset: &p, mtime: mtime, size: size})
	return &p, nil
}

// ValidatePresetYAML parses and validates raw preset YAML, returning a
// descriptive error on the first issue found. Exposed for tests that need to
// assert validation rules without round-tripping through the store cache.
func ValidatePresetYAML(data []byte, name string) error {
	var p Preset
	if err := yaml.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("parsing preset %s: %w", name, err)
	}
	if p.Name == "" {
		return fmt.Errorf("preset %s: missing required field \"name\"", name)
	}
	if len(p.Versions) == 0 {
		if p.Image == "" {
			return fmt.Errorf("preset %s: missing required field \"image\"", name)
		}
		return nil
	}
	if p.Image != "" {
		return fmt.Errorf("preset %s: top-level \"image\" must be empty when \"versions\" is set", name)
	}
	canonicalCount := 0
	for i, v := range p.Versions {
		if v.Tag == "" || v.Image == "" {
			return fmt.Errorf("preset %s: versions[%d] missing tag or image", name, i)
		}
		if v.Canonical {
			canonicalCount++
		}
	}
	if canonicalCount > 1 {
		return fmt.Errorf("preset %s: at most one version may be canonical, found %d", name, canonicalCount)
	}
	return nil
}

// PresetExists reports whether a bundled preset with the given name exists.
func PresetExists(name string) bool {
	return presetSourceExists(name)
}

// PresetVersionServiceName returns the resolved service (container) name for
// a specific version of a multi-version preset. Canonical versions keep the
// bare preset name; non-canonical versions get the sanitised-tag suffix. Use
// this anywhere code needs to map a (preset, version) pair to the on-disk
// custom service name (e.g. install-state probes).
func PresetVersionServiceName(presetName string, v PresetVersion) string {
	if v.Canonical {
		return presetName
	}
	return presetName + "-" + SanitizeImageTag(v.Tag)
}

// SanitizeImageTag returns a container-name-safe form of an image tag by
// replacing every character that systemd/podman do not accept in unit names
// with a hyphen. "5.7" -> "5-7", "8.0.34" -> "8-0-34", "11.4+focal" -> "11-4-focal".
func SanitizeImageTag(tag string) string {
	var b strings.Builder
	for _, r := range tag {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// Resolve materialises the preset into a concrete CustomService for the picked
// version. For single-version presets the embedded CustomService is returned
// as-is and version is ignored. For multi-version presets, version names a tag
// in Versions; an empty version selects DefaultVersion. The resolved service's
// Name is "<family>-<sanitized-tag>" and its Image is taken from the version
// entry. EnvVars and ConnectionURL are scanned for {{tag}} and {{tag_safe}}
// placeholders so the family-shared template can reference the picked tag.
func (p *Preset) Resolve(version string) (*CustomService, error) {
	if len(p.Versions) == 0 {
		svc := p.CustomService
		svc.Preset = p.Name
		svc.Plugin = PresetPlugin(p.Name)
		svc.Files = nil // files live on the preset, read via PresetFiles; never on the resolved service
		return &svc, nil
	}
	if version == "" {
		version = p.DefaultVersion
	}
	var picked *PresetVersion
	for i := range p.Versions {
		if p.Versions[i].Tag == version {
			picked = &p.Versions[i]
			break
		}
	}
	if picked == nil {
		return nil, fmt.Errorf("preset %q has no version %q", p.Name, version)
	}
	name := p.CustomService.Name
	if !picked.Canonical {
		name = p.Name + "-" + SanitizeImageTag(picked.Tag)
	}
	return p.materialise(picked, name, picked.HostPort), nil
}

// InstalledVersion returns the version tag an installed service runs. A bare-named
// install from the preset's single image recorded none, so it is the canonical
// version, but only while it runs that image line, never across a canonical flip.
func (p *Preset) InstalledVersion(svc *CustomService) string {
	if svc.PresetVersion != "" || len(p.Versions) == 0 || svc.Name != p.Name {
		return svc.PresetVersion
	}
	canon := p.canonicalVersion()
	if canon == nil || !sameImageLine(svc.Image, canon.Image) {
		return ""
	}
	return canon.Tag
}

// splitImageTag splits an image reference at its tag; a registry port's colon
// sits before the last slash, so it is never taken for the tag.
func splitImageTag(image string) (repo, tag string) {
	at := strings.LastIndex(image, ":")
	if at < 0 || at < strings.LastIndex(image, "/") {
		return image, ""
	}
	return image[:at], image[at+1:]
}

// imageTagParts splits a tag around its version: 3.13.7-management-alpine is
// prefix "", numbers "3.13.7", suffix "-management-alpine".
var imageTagParts = regexp.MustCompile(`^(\D*)(\d+(?:\.\d+)*)(.*)$`)

// sameImageLine reports whether running is a patch of pinned: same repository,
// same text around the version, same major and pinned minor. mongo:7.0.48 fits
// mongo:7 and 8.13.5 fits 8.13.4; mysql:8.0.36 does not fit mysql:8.4.
func sameImageLine(running, pinned string) bool {
	if running == pinned {
		return true
	}
	runRepo, runTag := splitImageTag(running)
	pinRepo, pinTag := splitImageTag(pinned)
	if runRepo != pinRepo {
		return false
	}
	r, p := imageTagParts.FindStringSubmatch(runTag), imageTagParts.FindStringSubmatch(pinTag)
	if r == nil || p == nil || r[1] != p[1] || r[3] != p[3] {
		return false
	}
	// Compare as many parts as the pin names, up to the minor: only a patch moves.
	runParts, pinParts := strings.Split(r[2], "."), strings.Split(p[2], ".")
	keep := min(len(pinParts), 2)
	return len(runParts) >= keep && slices.Equal(runParts[:keep], pinParts[:keep])
}

// canonicalVersion returns the version flagged canonical, or nil when none is.
func (p *Preset) canonicalVersion() *PresetVersion {
	for i := range p.Versions {
		if p.Versions[i].Canonical {
			return &p.Versions[i]
		}
	}
	return nil
}

// CanonicalTag returns the tag of the version marked canonical, or empty
// when no version is flagged (single-version presets or all-alternate families).
func (p *Preset) CanonicalTag() string {
	if v := p.canonicalVersion(); v != nil {
		return v.Tag
	}
	return ""
}

// ResolvePinned is like Resolve but always returns the preset's bare family
// name even when the picked version is not flagged canonical. Used so a
// canonical flip in the YAML doesn't rename installed services.
func (p *Preset) ResolvePinned(tag string) (*CustomService, error) {
	if len(p.Versions) == 0 {
		return nil, fmt.Errorf("preset %q has no versions, cannot pin", p.Name)
	}
	var picked *PresetVersion
	for i := range p.Versions {
		if p.Versions[i].Tag == tag {
			picked = &p.Versions[i]
			break
		}
	}
	if picked == nil {
		return nil, fmt.Errorf("preset %q has no version %q", p.Name, tag)
	}
	// The bare canonical instance always occupies the canonical port; only the
	// image follows the pinned version, so {{host_port}} must not drift onto a
	// non-canonical version's alternate port (e.g. a migrated pg16 → 18).
	hostPort := picked.HostPort
	if canon := p.canonicalVersion(); canon != nil {
		hostPort = canon.HostPort
	}
	return p.materialise(picked, p.CustomService.Name, hostPort), nil
}

// materialise builds the service for one picked version under the given name,
// filling the {{name}}, {{tag}}, {{tag_safe}} and {{host_port}} placeholders.
func (p *Preset) materialise(picked *PresetVersion, name string, hostPort int) *CustomService {
	safe := SanitizeImageTag(picked.Tag)
	svc := p.CustomService
	svc.Files = nil // files live on the preset, read via PresetFiles; never on the resolved service
	svc.Image = picked.Image
	svc.Preset = p.Name
	svc.Plugin = PresetPlugin(p.Name)
	svc.PresetVersion = picked.Tag
	svc.Name = name
	var hostPortText string
	if hostPort > 0 {
		hostPortText = fmt.Sprintf("%d", hostPort)
	}
	repl := strings.NewReplacer(
		"{{name}}", svc.Name,
		"{{tag}}", picked.Tag,
		"{{tag_safe}}", safe,
		"{{host_port}}", hostPortText,
	)
	if len(svc.Ports) > 0 {
		out := make([]string, len(svc.Ports))
		for i, port := range svc.Ports {
			out[i] = repl.Replace(port)
		}
		svc.Ports = out
	}
	if len(svc.EnvVars) > 0 {
		out := make([]string, len(svc.EnvVars))
		for i, kv := range svc.EnvVars {
			out[i] = repl.Replace(kv)
		}
		svc.EnvVars = out
	}
	if svc.ConnectionURL != "" {
		svc.ConnectionURL = repl.Replace(svc.ConnectionURL)
	}
	if svc.Dashboard != "" {
		svc.Dashboard = repl.Replace(svc.Dashboard)
	}
	return &svc
}

// ApplyPlatformOverride swaps svc.Image with a platform-specific replacement
// when the runtime OS matches and the current image satisfies ImageMatch.
// The override image may use {{tag}} as a placeholder for the current image's
// tag — this lets `track_latest`-resolved tags (e.g. 16.4-3.5-alpine) survive
// the override swap. goos is usually runtime.GOOS, parameterised for tests.
func (p *Preset) ApplyPlatformOverride(svc *CustomService, goos string) {
	for _, po := range p.PlatformOverrides {
		if po.OS != goos {
			continue
		}
		if matched, _ := path.Match(po.ImageMatch, svc.Image); !matched {
			if _, rest, ok := splitImageRegistry(svc.Image); ok {
				if matched, _ = path.Match(po.ImageMatch, rest); !matched {
					continue
				}
			} else {
				continue
			}
		}
		out := po.Image
		if strings.Contains(out, "{{tag}}") {
			tag := ""
			if at := strings.LastIndex(svc.Image, ":"); at > 0 {
				tag = svc.Image[at+1:]
			}
			out = strings.ReplaceAll(out, "{{tag}}", tag)
		}
		svc.Image = out
		return
	}
}

// splitImageRegistry separates the registry hostname (or implicit docker.io)
// from the rest of an image reference. Returns ok=false if the image has no
// recognisable registry segment.
func splitImageRegistry(image string) (registry, rest string, ok bool) {
	slash := strings.Index(image, "/")
	if slash < 0 {
		return "", image, true
	}
	first := image[:slash]
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return first, image[slash+1:], true
	}
	return "", image, true
}

var (
	defaultPresetNamesMu   sync.Mutex
	defaultPresetNamesKey  string
	defaultPresetNamesList []string
	defaultPresetNamesSet  map[string]bool
	// False while a default has no definition, so installed units have a say.
	defaultPresetNamesSettled bool
)

// DefaultPresetNames returns sorted names of every preset whose YAML declares
// default: true. While those are missing it adds the services lerd installed
// earlier, known by their unit, so they still start, stop and list.
func DefaultPresetNames() []string {
	names, _ := defaultPresetIndex()
	return slices.Clone(names)
}

// IsDefaultPreset reports whether name belongs to a default preset (the
// successor to the previous "built-in service" concept).
func IsDefaultPreset(name string) bool {
	_, set := defaultPresetIndex()
	return set[name]
}

// defaultPresetIndex returns the default names as a list and a set. They are
// re-read only when a file was added to or replaced in the store cache, which
// moves the directory's mtime, so a long-running lerd-ui sees a refresh.
func defaultPresetIndex() ([]string, map[string]bool) {
	defaultPresetNamesMu.Lock()
	defer defaultPresetNamesMu.Unlock()
	dir := StorePresetsDir()
	key := dir
	if info, err := os.Stat(dir); err == nil {
		key += "@" + info.ModTime().String()
	}
	// Units come and go without touching the cache directory, so a list that
	// depends on them is not remembered.
	if defaultPresetNamesSet == nil || key != defaultPresetNamesKey || !defaultPresetNamesSettled {
		loadDefaultPresetIndex()
		defaultPresetNamesKey = key
	}
	return defaultPresetNamesList, defaultPresetNamesSet
}

// resetPresetCaches drops everything parsed so far, for a test that swaps the
// layer it was parsed from.
func resetPresetCaches() {
	presetCache.Clear()
	defaultPresetNamesMu.Lock()
	defaultPresetNamesSet = nil
	defaultPresetNamesMu.Unlock()
	defaultPresetCacheMu.Lock()
	clear(defaultPresetCache)
	defaultPresetCacheMu.Unlock()
}

func loadDefaultPresetIndex() {
	defaultPresetNamesSet = map[string]bool{}
	defaultPresetNamesList = nil
	for _, name := range presetNames() {
		p, err := LoadPreset(name)
		if err != nil || !p.Default {
			continue
		}
		defaultPresetNamesSet[name] = true
		defaultPresetNamesList = append(defaultPresetNamesList, name)
	}
	cached, recorded := DefaultPresetsCached(), recordedDefaultPresets()
	defaultPresetNamesSettled = cached && !slices.ContainsFunc(recorded, func(name string) bool { return !defaultPresetNamesSet[name] })
	if !defaultPresetNamesSettled {
		for _, name := range ManagedServiceNames() {
			known := !cached || slices.Contains(recorded, name)
			if known && !defaultPresetNamesSet[name] && !CustomServiceExists(name) {
				defaultPresetNamesSet[name] = true
				defaultPresetNamesList = append(defaultPresetNamesList, name)
			}
		}
	}
	sort.Strings(defaultPresetNamesList)
}

// DefaultPresetMeta returns the resolved canonical CustomService for a default
// preset by name. The resolved service carries the preset's env_vars,
// dashboard, connection_url, ports and family, plus any platform image
// override. Returns an error for unknown or non-default preset names.
//
// The result is the canonical instance only — it does not consult the user's
// global config Services map for image overrides. Callers that need user
// overrides applied should layer that on themselves; serviceops.EnsureDefaultPresetQuadlet
// (introduced in Phase C) is the integration point.
func DefaultPresetMeta(name string) (*CustomService, error) {
	if !IsDefaultPreset(name) {
		return nil, fmt.Errorf("not a default preset: %q", name)
	}
	cached, err := cachedDefaultPresetMeta(name)
	if err != nil {
		return nil, err
	}
	out := *cached
	if len(cached.EnvVars) > 0 {
		out.EnvVars = append([]string(nil), cached.EnvVars...)
	}
	if len(cached.Ports) > 0 {
		out.Ports = append([]string(nil), cached.Ports...)
	}
	return &out, nil
}

// DefaultPresetEnvVars returns the resolved env_vars slice for a default
// preset, or nil for any other name. Used by the env writer (lerd env) and
// the web UI to surface the same .env hints regardless of caller.
func DefaultPresetEnvVars(name string) []string {
	svc, err := DefaultPresetMeta(name)
	if err != nil {
		return nil
	}
	return svc.EnvVars
}

// DefaultPresetDashboard returns the dashboard URL for a default preset, or
// empty for non-defaults / presets that don't expose a dashboard. It reads the
// cached meta directly rather than through DefaultPresetMeta, which deep-copies
// the struct and clones its slices — wasteful here since callers (the services
// snapshot, rebuilt for every service every refresh) only want one string.
func DefaultPresetDashboard(name string) string {
	if !IsDefaultPreset(name) {
		return ""
	}
	svc, err := cachedDefaultPresetMeta(name)
	if err != nil {
		return ""
	}
	return svc.Dashboard
}

// PresetPorts returns the resolved default host port mappings for any bundled
// preset — default-stack (mysql, redis) or optional (gotenberg, mongo) alike —
// or nil when name isn't a preset we ship. The ports live in the preset YAML the
// same way regardless of the default flag, so the ports UI keys off ownership,
// not default-stack membership. Like DefaultPresetDashboard it reads the cached
// meta directly instead of through DefaultPresetMeta, which deep-copies the struct
// and clones its slices — wasteful for the services snapshot, which rebuilds every
// service every refresh and only reads the ports. The returned slice is the cached
// instance's own; callers must not mutate it.
func PresetPorts(name string) []string {
	if !PresetExists(name) {
		return nil
	}
	svc, err := cachedDefaultPresetMeta(name)
	if err != nil {
		return nil
	}
	return svc.Ports
}

// DefaultPresetConnectionURL returns the developer-facing connection URL for
// a default preset, or empty for non-defaults / presets without one.
func DefaultPresetConnectionURL(name string) string {
	svc, err := DefaultPresetMeta(name)
	if err != nil {
		return ""
	}
	return svc.ConnectionURL
}

var (
	defaultPresetCacheMu sync.Mutex
	defaultPresetCache   = map[string]defaultPresetCacheEntry{}
)

// defaultPresetCacheEntry keys a resolved preset on its store cache file, the
// way presetCacheEntry does, so a refresh replaces it.
type defaultPresetCacheEntry struct {
	svc   *CustomService
	mtime time.Time
	size  int64
}

func cachedDefaultPresetMeta(name string) (*CustomService, error) {
	defaultPresetCacheMu.Lock()
	defer defaultPresetCacheMu.Unlock()
	mtime, size := storePresetStat(name)
	if c, ok := defaultPresetCache[name]; ok && c.mtime.Equal(mtime) && c.size == size {
		return c.svc, nil
	}
	p, err := LoadPreset(name)
	if err != nil {
		return nil, err
	}
	svc, err := p.Resolve("")
	if err != nil {
		return nil, err
	}
	p.ApplyPlatformOverride(svc, runtimeGOOS())
	defaultPresetCache[name] = defaultPresetCacheEntry{svc: svc, mtime: mtime, size: size}
	return svc, nil
}
