// Package tools resolves the pinned versions and download URLs of the host
// tools lerd installs from tools.yaml, which is embedded as the offline fallback
// and fetched from GitHub before use so a bad pin is fixable without a release.
package tools

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/origin"
	"gopkg.in/yaml.v3"
)

//go:embed tools.yaml
var embedded []byte

// fetchTimeout bounds the best-effort manifest fetch; past it the embedded
// pins stand, so an offline install is delayed by at most this long.
// cacheTTL is how long a fetched (or failed) result is reused from disk, so
// status paths don't hit the network, or stall offline, more than daily.
var (
	fetchTimeout = 5 * time.Second
	cacheTTL     = 24 * time.Hour
)

// Tool is one pinned download: a version and an HTTPS URL template in which
// {version} and {asset} expand. Assets maps GOOS/GOARCH to the release asset
// name, which may itself contain {version}. Digests maps the same GOOS/GOARCH
// key to the asset's sha256, and is optional so a manifest published without one
// still installs on binaries that predate the field.
type Tool struct {
	Version string            `yaml:"version"`
	URL     string            `yaml:"url"`
	Assets  map[string]string `yaml:"assets"`
	Digests map[string]string `yaml:"digests,omitempty"`
	// Sizes is the asset's byte count per GOOS/GOARCH, so a command can say what
	// it is about to fetch before it starts. Optional, like Digests.
	Sizes map[string]int64 `yaml:"sizes,omitempty"`
	// Published dates the build behind this pin, per GOOS/GOARCH like the two
	// above. A rebuild that replaces what a version ships without changing the
	// version itself moves this and nothing else, so it is what says an install
	// is holding the older one. Optional, like the two above.
	Published map[string]string `yaml:"published,omitempty"`
	// OnDemand marks a tool lerd fetches only when a site needs it, such as a
	// phar a framework definition names in vendor_bin_tools. It is never
	// installed up front and shows on the Tools page once it has been fetched.
	OnDemand bool `yaml:"on_demand,omitempty"`
	// Shim puts the tool on PATH as a command that runs with lerd's php and
	// composer. Read from the embedded pins only, since it ends up in a script.
	Shim *Shim `yaml:"shim,omitempty"`
}

// Shim is the command a tool runs as. The tool's archive holds a binary of the
// same name.
type Shim struct {
	Command  string   `yaml:"command"`
	PinCache PinCache `yaml:"pin_cache,omitempty"`
}

// PinCache is where a tool that updates itself remembers the latest release. The
// shim writes the pin to File, under the home folder, ahead of the Before command.
type PinCache struct {
	Before string `yaml:"before"`
	File   string `yaml:"file"`
}

// Manifest is the parsed tools.yaml.
type Manifest struct {
	Tools map[string]Tool `yaml:"tools"`
}

var (
	versionRe = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+){1,3}$`)
	sha256Re  = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// downloadHosts is where a published manifest may point. The manifest is fetched
// from a branch at runtime rather than shipped in the release, so it reaches
// every install without review; without this, editing one file would redirect
// what every host downloads and marks executable. Extendable through
// LERD_TOOLS_HOSTS for the same reason LERD_TOOLS_URL exists.
var downloadHosts = []string{
	"dl.static-php.dev",
	"getcomposer.org",
	"github.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
	"raw.githubusercontent.com",
}

// AllowedDownloadHost reports whether an https URL points somewhere a tool may
// be fetched from. A bare suffix match would let evil-github.com through, so the
// host is compared whole.
func AllowedDownloadHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, allowed := range append(downloadHosts, origin.ExtraToolHosts()...) {
		if host == allowed {
			return true
		}
	}
	return false
}

// valid guards published values before they reach a download URL: a plain
// version string, an https template pointing at an allowed host, and, where the
// manifest gives one, a well-formed sha256 per asset.
func (t Tool) valid() bool {
	if !versionRe.MatchString(t.Version) || !AllowedDownloadHost(t.URL) {
		return false
	}
	for _, d := range t.Digests {
		if !sha256Re.MatchString(d) {
			return false
		}
	}
	for _, n := range t.Sizes {
		if n < 0 {
			return false
		}
	}
	return true
}

// Digest returns the published sha256 for an asset, empty when the manifest
// pins none for this platform.
func (m *Manifest) Digest(name, goos, goarch string) string {
	return m.Tools[name].Digests[goos+"/"+goarch]
}

// PublishedAt returns when an asset was built, empty when the manifest carries
// no date for it. A pin whose version is unchanged still names a different
// build when this moves.
func (m *Manifest) PublishedAt(name, goos, goarch string) string {
	return m.Tools[name].Published[goos+"/"+goarch]
}

// Size returns the published byte count for an asset, zero when the manifest
// pins none for this platform.
func (m *Manifest) Size(name, goos, goarch string) int64 {
	return m.Tools[name].Sizes[goos+"/"+goarch]
}

// Load returns the pinned tool manifest: the embedded copy, overlaid with
// every valid entry of the published tools.yaml when it is reachable.
func Load(ctx context.Context) *Manifest {
	m := embeddedManifest()
	for _, src := range sources() {
		for name, t := range publishedTools(ctx, src) {
			if t.valid() {
				m.Tools[name] = t
			}
		}
	}
	return m
}

// source is one published manifest: where to fetch it and where its copy is
// cached. The native PHP pins are a second one because the builds live in
// their own repository, and they merge into the first rather than replacing it.
type source struct {
	urls  []string
	cache string
}

// nativePinsGOOS is the platform the native builds are published for. A var so
// the merge can be tested from any machine.
var nativePinsGOOS = runtime.GOOS

func sources() []source {
	srcs := []source{{origin.ToolsManifestURLs(), manifestCachePath()}}
	// The builds only run on macOS, so anywhere else these pins name downloads
	// that can never be installed, and fetching them is a daily request for a
	// manifest nothing will read.
	if nativePinsGOOS == "darwin" {
		srcs = append(srcs, source{origin.NativePHPManifestURLs(), nativeCachePath()})
	}
	return srcs
}

// Refresh reloads the manifest with the disk cache bypassed, for the manual
// "check for updates" path. The 24h cache is what keeps a passive status
// rebuild off the network, so a newly published pin is otherwise invisible for
// up to a day; this is the way out of that window. A fetch that cannot reach
// the endpoint leaves the cached pins in place rather than reverting to the
// embedded ones, so being offline never reads as "nothing to update".
func Refresh(ctx context.Context) *Manifest {
	for _, src := range sources() {
		if fetched, data := fetchPublished(ctx, src.urls); fetched != nil {
			writeCache(src.cache, data)
		}
	}
	return Load(ctx)
}

// RefreshNativePHP refreshes only the native PHP builds' manifest and says
// whether it was fetched, so the PHP page's check does not hang on the tools one.
func RefreshNativePHP(ctx context.Context) bool {
	fetched, data := fetchPublished(ctx, origin.NativePHPManifestURLs())
	if fetched == nil {
		return false
	}
	writeCache(nativeCachePath(), data)
	return true
}

func manifestCachePath() string {
	return filepath.Join(config.DataDir(), "tools-manifest.yaml")
}

func nativeCachePath() string {
	return filepath.Join(config.DataDir(), "native-php-manifest.yaml")
}

// publishedTools returns the published pins, preferring a fresh disk cache
// over the network. A failed fetch re-stamps the cache mtime so a dead
// endpoint is retried at most once per cacheTTL, with stale data (or the
// embedded pins, via an empty marker) standing in until it answers again.
func publishedTools(ctx context.Context, src source) map[string]Tool {
	path := src.cache
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) < cacheTTL {
		data, _ := os.ReadFile(path)
		return parseTools(data)
	}
	if fetched, data := fetchPublished(ctx, src.urls); fetched != nil {
		writeCache(path, data)
		return fetched
	}
	data, err := os.ReadFile(path)
	writeCache(path, data)
	if err != nil {
		return nil
	}
	return parseTools(data)
}

func writeCache(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	os.WriteFile(path, data, 0o644) //nolint:errcheck
}

func parseTools(data []byte) map[string]Tool {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil
	}
	return m.Tools
}

func embeddedManifest() *Manifest {
	var m Manifest
	if err := yaml.Unmarshal(embedded, &m); err != nil {
		m.Tools = map[string]Tool{}
	}
	return &m
}

// fetchPublished is best-effort: any network, status or parse problem returns
// nils and the caller falls back to cached or embedded pins.
func fetchPublished(ctx context.Context, urls []string) (map[string]Tool, []byte) {
	client := &http.Client{Timeout: fetchTimeout}
	for _, url := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		if parsed := parseTools(data); parsed != nil {
			return parsed, data
		}
	}
	return nil, nil
}

// Names lists the managed tools in display order.
func Names() []string {
	return append([]string{"composer", "mise", "fnm"}, ShimmedNames()...)
}

// shims maps each embedded tool that runs as a command to that command.
var shims = sync.OnceValue(func() map[string]Shim {
	out := map[string]Shim{}
	for name, t := range embeddedManifest().Tools {
		if t.Shim != nil {
			out[name] = *t.Shim
		}
	}
	return out
})

// ShimmedNames lists the tools that run as a command, in a stable order.
func ShimmedNames() []string { return slices.Sorted(maps.Keys(shims())) }

// ShimFor returns the command the named tool runs as, when it has one.
func ShimFor(name string) (Shim, bool) {
	s, ok := shims()[name]
	return s, ok
}

// Path is where the named tool lives once lerd has fetched it.
func Path(name string) string { return binPath(name) }

// Managed resolves name to the tool the Tools page lists and may update: one
// lerd installs up front, or an on-demand one already fetched. The returned
// name is lerd's own copy, so a name from a request never reaches a path.
func Managed(name string) (string, bool) {
	for _, n := range Names() {
		if n == name {
			return n, true
		}
	}
	for _, n := range onDemandNames() {
		if n == name && fileExists(binPath(n)) {
			return n, true
		}
	}
	return "", false
}

// OnDemand reports whether this binary ships the tool as on-demand. Read from
// the embedded pins only: a tool a newer published manifest adds is unknown.
func OnDemand(name string) bool {
	return slices.Contains(onDemandNames(), name)
}

// onDemandNames lists the on-demand tools in a stable order, parsed once.
var onDemandNames = sync.OnceValue(func() []string {
	var out []string
	for name, t := range embeddedManifest().Tools {
		if t.OnDemand {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
})

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// PharDir holds the on-demand tools, the PHP ones lerd runs inside a site.
func PharDir() string {
	return filepath.Join(config.DataDir(), "phars")
}

func binPath(name string) string {
	// Off lerd's bin dir, which is on PATH: no host PHP runs a phar directly.
	if OnDemand(name) {
		return filepath.Join(PharDir(), name+".phar")
	}
	switch name {
	case "composer":
		return filepath.Join(config.BinDir(), "composer.phar")
	case "mise":
		// mise's own install location, where lerd puts it too so the user's
		// shell runs the same mise lerd drives.
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".local", "bin", "mise")
	}
	return filepath.Join(config.BinDir(), name)
}

// stampPath is the version sidecar. mise's stays in lerd's bin dir rather than
// beside a binary in the user's ~/.local/bin.
func stampPath(name string) string {
	if name == "mise" {
		return filepath.Join(config.BinDir(), "mise.version")
	}
	return binPath(name) + ".version"
}

// LerdOwned reports whether lerd may replace the tool. A mise the user
// installed sits exactly where lerd's would, so only the stamp lerd writes when
// it installs one marks that copy as lerd's.
func LerdOwned(name string) bool {
	if name == "fnm" {
		// lerd no longer installs fnm, so its own is the one in its bin dir.
		return fileExists(binPath(name))
	}
	if name != "mise" {
		return true
	}
	_, err := os.Stat(stampPath(name))
	return err == nil
}

// ForgetStamp drops the record of a tool that was removed.
func ForgetStamp(name string) error {
	if err := os.Remove(stampPath(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// OnStampWritten runs after a tool install is recorded. The CLI tells lerd-ui,
// and lerd-ui drops its cached update answers. Nil in tests and other binaries.
var OnStampWritten func()

// WriteStamp records the installed version of a tool in its sidecar, so
// status can report it without executing anything.
func WriteStamp(name, version string) error {
	if err := recordStamp(name, version); err != nil {
		return err
	}
	if OnStampWritten != nil {
		OnStampWritten()
	}
	return nil
}

// recordStamp writes the version without announcing an install, for a version
// read off a binary that was already there.
func recordStamp(name, version string) error {
	path := stampPath(name)
	// mise's stamp is not beside its binary, so its dir may not exist yet.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(version+"\n"), 0o644)
}

// WritePublished records when the build now on disk was published, and clears
// the record when the pin carries no date. Kept beside the version stamp rather
// than inside it, so a binary that predates the field reads as having no date
// rather than as having an unparseable version.
func WritePublished(name, published string) error {
	path := binPath(name) + ".published"
	if published == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(path, []byte(published+"\n"), 0o644)
}

// InstalledPublished reports the publish date recorded for an installed tool,
// empty when the binary is gone or nothing was recorded.
func InstalledPublished(name string) string {
	path := binPath(name)
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	b, err := os.ReadFile(path + ".published")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// InstalledVersion reports the version of an installed tool: the stamp
// sidecar while it is trustworthy (not older than the binary, which would
// mean something else replaced it, e.g. composer self-update), else a
// version probe. Empty when the binary is missing or undeterminable.
//
// A probed answer is stamped on the way out. The stamp is otherwise only
// written when lerd downloads a tool, and composer is only downloaded when it
// is absent, so an install that already had composer.phar before stamping
// existed never got one. With composer unprobeable by execution, it read as
// unknown forever and, because the update check needs a known version, was
// never offered an update either.
func InstalledVersion(name string) string {
	if !LerdOwned(name) {
		return ""
	}
	path := binPath(name)
	binInfo, err := os.Stat(path)
	if err != nil {
		return ""
	}
	stamp := stampPath(name)
	// mise updates itself in place, often right after lerd installs it, so its
	// stamp says nothing about the binary; asking it costs one quick exec.
	if stampInfo, err := os.Stat(stamp); err == nil && name != "mise" &&
		!binInfo.ModTime().After(stampInfo.ModTime().Add(time.Minute)) {
		if b, err := os.ReadFile(stamp); err == nil {
			if v := strings.TrimSpace(string(b)); versionRe.MatchString(v) {
				return v
			}
		}
	}
	v := probeVersion(name, path)
	if v != "" {
		// Not an install: announcing one made lerd-ui rebuild its status, which
		// reads mise's version again, in a loop while a dashboard was open.
		_ = recordStamp(name, v)
	}
	return v
}

// probeOutput runs a binary's version flag, a seam for tests.
var probeOutput = func(path string, args ...string) ([]byte, error) {
	return exec.Command(path, args...).Output()
}

// composerVersionRe matches the version constant composer compiles into its
// phar. Anchored on the declaration: the archive also carries a version string
// for every bundled dependency, and a looser match would report one of those.
var composerVersionRe = regexp.MustCompile(`const VERSION = '([^']+)'`)

// composerPharMaxScan bounds the read. A composer phar is a few megabytes; well
// past this it is not one, and reading it would not be worth the memory.
const composerPharMaxScan = 64 << 20

// composerVersion reads composer's version out of the phar without running it.
// Executing it would need a PHP runtime lerd only has in containers, so the
// bytes are the only source available on the host.
func composerVersion(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.Size() > composerPharMaxScan {
		return ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	m := composerVersionRe.FindSubmatch(body)
	if m == nil {
		return ""
	}
	// A build from source carries something like 1.0.0+no-version-set, which is
	// not a release version. Reporting nothing beats reporting that.
	if v := strings.TrimSpace(string(m[1])); versionRe.MatchString(v) {
		return v
	}
	return ""
}

// probeVersion asks the binary itself, except composer, which is a phar and is
// read rather than run.
func probeVersion(name, path string) string {
	var arg string
	switch name {
	case "fnm", "mise":
		arg = "--version"
	case "composer":
		return composerVersion(path)
	default:
		if _, ok := ShimFor(name); !ok {
			return ""
		}
		arg = "--version"
	}
	out, err := probeOutput(path, arg)
	if err != nil {
		return ""
	}
	for _, f := range strings.Fields(string(out)) {
		if versionRe.MatchString(f) {
			return f
		}
	}
	return ""
}

// ToolStatus is one row of the tools report shared by the CLI, UI and MCP.
type ToolStatus struct {
	Name            string `json:"name"`
	Installed       string `json:"installed,omitempty"`
	Pinned          string `json:"pinned"`
	Present         bool   `json:"present"`
	UpdateAvailable bool   `json:"update_available"`
	// External marks a tool lerd uses but did not install: shown, never pinned
	// or updated.
	External bool `json:"external,omitempty"`
}

// StatusAll compares each installed tool with its pin, then adds the Node
// manager lerd drives if the user installed it, so the report covers what lerd
// actually runs.
func StatusAll(ctx context.Context) []ToolStatus {
	m := Load(ctx)
	out := make([]ToolStatus, 0, len(Names()))
	for _, name := range Names() {
		// lerd's own fnm is listed only while it drives Node.
		if !LerdOwned(name) || (name == "fnm" && node.Active().Name() != "fnm") {
			continue
		}
		pin := m.Tools[name].Version
		installed := InstalledVersion(name)
		_, err := os.Stat(binPath(name))
		present := err == nil
		out = append(out, ToolStatus{
			Name: name, Installed: installed, Pinned: pin, Present: present,
			UpdateAvailable: present && installed != "" && pin != "" && !sameVersion(installed, pin),
		})
	}
	for _, name := range onDemandNames() {
		if !fileExists(binPath(name)) {
			continue
		}
		pin, installed := m.Tools[name].Version, InstalledVersion(name)
		out = append(out, ToolStatus{
			Name: name, Installed: installed, Pinned: pin, Present: true,
			UpdateAvailable: installed != "" && pin != "" && !sameVersion(installed, pin),
		})
	}
	if s, ok := externalManager(); ok {
		out = append(out, s)
	}
	if s, ok := hostNginxStatus(); ok {
		out = append(out, s)
	}
	if s, ok := podmanStatus(); ok {
		out = append(out, s)
	}
	return out
}

// externalManager reports the active Node manager when it is the user's own.
// mise is probed directly: InstalledVersion would stamp it, and the stamp is
// what marks a mise as lerd's to replace.
func externalManager() (ToolStatus, bool) {
	switch node.Active().Name() {
	case "mise":
		bin := node.MiseBinary()
		if bin == "" || LerdOwned("mise") {
			return ToolStatus{}, false
		}
		return ToolStatus{Name: "mise", Installed: probeVersion("mise", bin), Present: true, External: true}, true
	case "fnm":
		bin := node.UserFnm()
		if bin == "" {
			return ToolStatus{}, false
		}
		return ToolStatus{Name: "fnm", Installed: probeVersion("fnm", bin), Present: true, External: true}, true
	case "nvm":
		if !node.ScriptPresent() {
			return ToolStatus{}, false
		}
		return ToolStatus{Name: "nvm", Installed: node.NvmVersion(), Present: true, External: true}, true
	}
	return ToolStatus{}, false
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// URL resolves the download URL for the named tool on goos/goarch.
func (m *Manifest) URL(name, goos, goarch string) (string, error) {
	t, ok := m.Tools[name]
	if !ok {
		return "", fmt.Errorf("no pinned version for %s", name)
	}
	asset := ""
	if len(t.Assets) > 0 {
		asset, ok = t.Assets[goos+"/"+goarch]
		if !ok {
			return "", fmt.Errorf("%s has no release asset for %s/%s", name, goos, goarch)
		}
		asset = strings.ReplaceAll(asset, "{version}", t.Version)
	}
	url := strings.NewReplacer("{version}", t.Version, "{asset}", asset).Replace(t.URL)
	if strings.ContainsAny(url, "{}") {
		return "", fmt.Errorf("unresolved placeholder in %s URL %q", name, url)
	}
	return url, nil
}

// BuildIsStale reports whether the published build is not the one on disk: a
// different version, or the same version rebuilt since it was fetched. A
// rebuild that replaces what a version ships keeps the version it already had,
// so the publish date is the only thing separating the two, and an install that
// predates the date being published has none recorded and takes it once.
//
// Shared so the CLI's fetch and the dashboard's update badge cannot disagree
// about what counts as an update.
func BuildIsStale(pinned, installed, publishedAt, installedPublished string) bool {
	if installed != pinned {
		return true
	}
	return publishedAt != "" && publishedAt != installedPublished
}
