package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// offline points the manifest fetch at a dead endpoint so Load exercises the
// embedded fallback without touching the network, and isolates the disk cache
// and bin dir in a temp XDG data home.
func offline(t *testing.T) {
	t.Helper()
	t.Setenv("LERD_TOOLS_URL", "http://127.0.0.1:1/tools.yaml")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}

var platforms = []struct{ goos, goarch string }{
	{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
}

func TestEmbedded_ResolvesEveryToolOnEveryPlatform(t *testing.T) {
	offline(t)
	m := Load(context.Background())
	for _, name := range []string{"composer", "mise", "fnm", "laravel-cli", "php-host-8.3", "php-host-8.4", "php-host-8.5"} {
		tool, ok := m.Tools[name]
		if !ok {
			t.Fatalf("embedded manifest is missing %s", name)
		}
		for _, p := range platforms {
			url, err := m.URL(name, p.goos, p.goarch)
			if err != nil {
				t.Errorf("URL(%s, %s/%s): %v", name, p.goos, p.goarch, err)
				continue
			}
			if strings.Contains(url, "latest") || strings.Contains(url, "stable") {
				t.Errorf("%s URL %q floats on a channel instead of pinning a version", name, url)
			}
			if !strings.Contains(url, tool.Version) {
				t.Errorf("%s URL %q does not contain pinned version %q", name, url, tool.Version)
			}
		}
	}
}

func TestURL_ExpandsAssetTemplate(t *testing.T) {
	offline(t)
	m := Load(context.Background())
	got, err := m.URL("mise", "linux", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	v := m.Tools["mise"].Version
	want := "https://github.com/jdx/mise/releases/download/" + v + "/mise-" + v + "-linux-arm64.tar.gz"
	if got != want {
		t.Errorf("URL = %q, want %q", got, want)
	}
}

func TestURL_UnknownToolAndPlatform(t *testing.T) {
	offline(t)
	m := Load(context.Background())
	if _, err := m.URL("nope", "linux", "amd64"); err == nil {
		t.Error("expected error for unknown tool")
	}
	if _, err := m.URL("fnm", "plan9", "386"); err == nil {
		t.Error("expected error for unsupported platform")
	}
}

func TestLoad_OverlaysPublishedPins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tools:\n  composer:\n    version: \"9.9.9\"\n    url: https://getcomposer.org/download/{version}/composer.phar\n")
	}))
	defer srv.Close()
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	m := Load(context.Background())
	url, err := m.URL("composer", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(url, "9.9.9") {
		t.Errorf("published composer pin not applied, URL = %q", url)
	}
	// Tools absent from the published manifest keep their embedded pins.
	if _, err := m.URL("fnm", "linux", "amd64"); err != nil {
		t.Errorf("embedded fnm pin lost after overlay: %v", err)
	}
}

func TestLoad_RejectsInvalidPublishedValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tools:\n  composer:\n    version: \"../../evil\"\n    url: https://getcomposer.org/download/{version}/composer.phar\n  fnm:\n    version: v1.0.0\n    url: http://insecure.example/{version}\n")
	}))
	defer srv.Close()
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	m := Load(context.Background())
	if v := m.Tools["composer"].Version; v != embeddedManifest().Tools["composer"].Version {
		t.Errorf("path-traversal version overrode the embedded pin: %q", v)
	}
	if u := m.Tools["fnm"].URL; !strings.HasPrefix(u, "https://") {
		t.Errorf("non-HTTPS URL overrode the embedded pin: %q", u)
	}
}

func TestLoad_CachesPublishedManifestOnDisk(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, "tools:\n  composer:\n    version: \"9.9.9\"\n    url: https://getcomposer.org/download/{version}/composer.phar\n")
	}))
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	Load(context.Background())
	srv.Close() // second Load must not need the network
	m := Load(context.Background())
	if calls.Load() != 1 {
		t.Errorf("fetches = %d, want 1 (second load served from cache)", calls.Load())
	}
	if v := m.Tools["composer"].Version; v != "9.9.9" {
		t.Errorf("cached composer pin = %q, want 9.9.9", v)
	}
}

// The 24h cache means a freshly published pin is invisible for up to a day.
// The manual check is the way out of that window, so it has to reach the
// endpoint even when the cache is minutes old.
func TestRefresh_BypassesTheDiskCache(t *testing.T) {
	var calls atomic.Int32
	version := "9.9.9"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprintf(w, "tools:\n  composer:\n    version: %q\n    url: https://getcomposer.org/download/{version}/composer.phar\n", version)
	}))
	defer srv.Close()
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	Load(context.Background())
	version = "9.9.10"
	m := Refresh(context.Background())

	if calls.Load() != 2 {
		t.Errorf("fetches = %d, want 2 (the refresh must not be served from cache)", calls.Load())
	}
	if v := m.Tools["composer"].Version; v != "9.9.10" {
		t.Errorf("composer pin = %q, want the newly published 9.9.10", v)
	}
	// The refreshed answer replaces the cache, so the next passive Load agrees
	// with what the user was just shown rather than reverting for a day.
	if v := Load(context.Background()).Tools["composer"].Version; v != "9.9.10" {
		t.Errorf("cached composer pin = %q after a refresh, want 9.9.10", v)
	}
}

// A refresh with nothing to reach must leave the last good pins in place
// rather than falling back to the embedded ones.
func TestRefresh_OfflineKeepsTheCachedPins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tools:\n  composer:\n    version: \"9.9.9\"\n    url: https://getcomposer.org/download/{version}/composer.phar\n")
	}))
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	Load(context.Background())
	srv.Close()

	if v := Refresh(context.Background()).Tools["composer"].Version; v != "9.9.9" {
		t.Errorf("composer pin = %q after an offline refresh, want the cached 9.9.9", v)
	}
}

func TestLoad_FailedFetchBacksOff(t *testing.T) {
	offline(t)
	Load(context.Background())
	// The failure marker must make the next Load skip the (dead) endpoint
	// instead of stalling on it again within the TTL.
	if _, err := os.Stat(manifestCachePath()); err != nil {
		t.Fatalf("no backoff marker written after failed fetch: %v", err)
	}
	start := time.Now()
	Load(context.Background())
	if time.Since(start) > 2*time.Second {
		t.Error("second Load after a failed fetch still waited on the network")
	}
}

func TestInstalledVersion_StampAndProbe(t *testing.T) {
	offline(t)
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	// Missing binary reports empty.
	if v := InstalledVersion("fnm"); v != "" {
		t.Errorf("InstalledVersion for missing binary = %q, want empty", v)
	}

	// A stamped binary reports the stamp without probing.
	bin := filepath.Join(config.BinDir(), "fnm")
	if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteStamp("fnm", "v1.39.0"); err != nil {
		t.Fatal(err)
	}
	if v := InstalledVersion("fnm"); v != "v1.39.0" {
		t.Errorf("InstalledVersion = %q, want v1.39.0", v)
	}

	// A binary newer than its stamp (self-updated) invalidates the stamp and
	// falls back to probing.
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(bin+".version", old, old); err != nil {
		t.Fatal(err)
	}
	orig := probeOutput
	probeOutput = func(path string, args ...string) ([]byte, error) { return []byte("v2.0.0\n"), nil }
	defer func() { probeOutput = orig }()
	if v := InstalledVersion("fnm"); v != "v2.0.0" {
		t.Errorf("InstalledVersion after newer binary = %q, want probed v2.0.0", v)
	}
}

func TestInstalledVersion_ProbeParsesVersionField(t *testing.T) {
	offline(t)
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.BinDir(), "fnm"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := probeOutput
	probeOutput = func(path string, args ...string) ([]byte, error) { return []byte("fnm 1.39.0\n"), nil }
	defer func() { probeOutput = orig }()
	if v := InstalledVersion("fnm"); v != "1.39.0" {
		t.Errorf("InstalledVersion = %q, want 1.39.0", v)
	}
}

func TestStatusAll_FlagsUpdates(t *testing.T) {
	offline(t)
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	pin := embeddedManifest().Tools["fnm"].Version

	// fnm matches the pin (v-prefix differences must not count as updates),
	// composer is stamped behind the pin, mise is absent.
	if err := os.WriteFile(filepath.Join(config.BinDir(), "fnm"), []byte("b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteStamp("fnm", strings.TrimPrefix(pin, "v")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.BinDir(), "composer.phar"), []byte("b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteStamp("composer", "0.0.1"); err != nil {
		t.Fatal(err)
	}

	byName := map[string]ToolStatus{}
	for _, s := range StatusAll(context.Background()) {
		byName[s.Name] = s
	}
	if s := byName["fnm"]; !s.Present || s.UpdateAvailable {
		t.Errorf("fnm status = %+v, want present with no update", s)
	}
	if s := byName["composer"]; !s.Present || !s.UpdateAvailable || s.Installed != "0.0.1" {
		t.Errorf("composer status = %+v, want present with update available", s)
	}
	if s := byName["mise"]; s.Present || s.UpdateAvailable {
		t.Errorf("mise status = %+v, want absent without update", s)
	}
	if _, ok := byName["mkcert"]; ok {
		t.Error("mkcert is still reported as a managed tool")
	}
}

func TestLoad_FetchFailureFallsBackToEmbedded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("LERD_TOOLS_URL", srv.URL)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	m := Load(context.Background())
	if len(m.Tools) != len(embeddedManifest().Tools) {
		t.Errorf("fallback manifest has %d tools, want %d", len(m.Tools), len(embeddedManifest().Tools))
	}
}

// The published manifest is fetched from a branch at runtime, so it reaches
// every install without going through a release. A URL it can redirect to any
// host would make editing one file enough to change what every machine
// downloads and marks executable.
func TestValidRejectsAnUnknownDownloadHost(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want bool
	}{
		{"github release", "https://github.com/Schniz/fnm/releases/download/{version}/{asset}", true},
		{"composer", "https://getcomposer.org/download/{version}/composer.phar", true},
		{"unknown host", "https://evil.example.invalid/payload", false},
		{"lookalike suffix", "https://evil-github.com/x", false},
		{"subdomain of an allowed host", "https://evil.github.com.attacker.invalid/x", false},
		{"plain http", "http://github.com/x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Tool{Version: "1.2.3", URL: tc.url}).valid(); got != tc.want {
				t.Errorf("valid() = %v for %s, want %v", got, tc.url, tc.want)
			}
		})
	}
}

// A rig or a mirror opts in explicitly, the same way it redirects the manifest.
func TestValidHonoursTheHostOverride(t *testing.T) {
	tl := Tool{Version: "1.2.3", URL: "https://mirror.internal.invalid/fnm"}
	if tl.valid() {
		t.Fatal("the override host must not be trusted before it is set")
	}
	t.Setenv("LERD_TOOLS_HOSTS", "mirror.internal.invalid")
	if !tl.valid() {
		t.Error("an explicitly allowed host was still rejected")
	}
}

// A malformed digest is a broken manifest, not something to download against.
func TestValidRejectsAMalformedDigest(t *testing.T) {
	base := Tool{Version: "1.2.3", URL: "https://github.com/x/y/releases/download/{version}/{asset}"}
	good := base
	good.Digests = map[string]string{"linux/amd64": strings.Repeat("a", 64)}
	if !good.valid() {
		t.Error("a well-formed sha256 was rejected")
	}
	bad := base
	bad.Digests = map[string]string{"linux/amd64": "not-a-sha"}
	if bad.valid() {
		t.Error("a malformed sha256 was accepted")
	}
}

func TestManifestDigestLookup(t *testing.T) {
	m := &Manifest{Tools: map[string]Tool{
		"fnm": {Digests: map[string]string{"linux/amd64": strings.Repeat("b", 64)}},
	}}
	if got := m.Digest("fnm", "linux", "amd64"); got != strings.Repeat("b", 64) {
		t.Errorf("Digest = %q", got)
	}
	if got := m.Digest("fnm", "darwin", "arm64"); got != "" {
		t.Errorf("an unpinned platform must report no digest, got %q", got)
	}
	if got := m.Digest("nope", "linux", "amd64"); got != "" {
		t.Errorf("an unknown tool must report no digest, got %q", got)
	}
}

// The embedded manifest is what an offline install falls back to, so its own
// URLs have to satisfy the rule the published one is held to.
func TestEmbeddedManifestPassesItsOwnGuard(t *testing.T) {
	for name, tl := range embeddedManifest().Tools {
		if !tl.valid() {
			t.Errorf("embedded pin %q would be rejected if it were published: %+v", name, tl)
		}
	}
}

// pharWith writes a composer.phar carrying the version constant composer embeds,
// padded either side so the scan has to find it rather than read the whole file
// as one token.
func pharWith(t *testing.T, body string) string {
	t.Helper()
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config.BinDir(), "composer.phar")
	blob := strings.Repeat("x", 4096) + body + strings.Repeat("y", 4096)
	if err := os.WriteFile(path, []byte(blob), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// composer cannot be probed by running it: it is a phar and lerd has no host
// PHP. Its version came only from the stamp, which is written only on download,
// so every install that already had composer.phar when stamping shipped read as
// unknown forever, and never got offered an update either.
func TestInstalledVersion_ComposerWithoutAStamp(t *testing.T) {
	offline(t)
	pharWith(t, "const VERSION = '2.10.2'")

	if v := InstalledVersion("composer"); v != "2.10.2" {
		t.Errorf("InstalledVersion = %q, want 2.10.2 read from the phar", v)
	}
}

// Reading the phar is a few megabytes, so the answer is stamped on the way out
// and later reads take the cheap path.
func TestInstalledVersion_ComposerStampsWhatItRead(t *testing.T) {
	offline(t)
	path := pharWith(t, "const VERSION = '2.10.2'")

	if v := InstalledVersion("composer"); v != "2.10.2" {
		t.Fatalf("InstalledVersion = %q, want 2.10.2", v)
	}
	stamped, err := os.ReadFile(path + ".version")
	if err != nil {
		t.Fatalf("no stamp was written: %v", err)
	}
	if got := strings.TrimSpace(string(stamped)); got != "2.10.2" {
		t.Errorf("stamp = %q, want 2.10.2", got)
	}
}

// A composer behind the pin has to be flagged, which is what an unknown version
// silently suppressed.
func TestStatusAll_FlagsAnUnstampedComposerBehindThePin(t *testing.T) {
	offline(t)
	pharWith(t, "const VERSION = '1.0.0'")

	for _, s := range StatusAll(context.Background()) {
		if s.Name != "composer" {
			continue
		}
		if s.Installed != "1.0.0" {
			t.Errorf("Installed = %q, want 1.0.0", s.Installed)
		}
		if !s.UpdateAvailable {
			t.Errorf("composer at 1.0.0 against pin %s was not flagged", s.Pinned)
		}
		return
	}
	t.Fatal("composer missing from StatusAll")
}

// Only the anchored declaration counts. A phar carries version strings from
// every bundled dependency, so a looser match would report one of those.
func TestInstalledVersion_ComposerIgnoresDependencyVersions(t *testing.T) {
	offline(t)
	pharWith(t, "VERSION = '9.9.9'\nconst VERSION = '2.10.2'\nconst BRANCH_ALIAS_VERSION = ''")

	if v := InstalledVersion("composer"); v != "2.10.2" {
		t.Errorf("InstalledVersion = %q, want 2.10.2", v)
	}
}

// A dev build reports no version rather than a wrong one, and writes no stamp.
func TestInstalledVersion_ComposerDevBuildStaysUnknown(t *testing.T) {
	offline(t)
	path := pharWith(t, "const VERSION = '1.0.0+no-version-set'")

	if v := InstalledVersion("composer"); v != "" {
		t.Errorf("InstalledVersion = %q, want empty for a build with no release version", v)
	}
	if _, err := os.Stat(path + ".version"); err == nil {
		t.Error("a stamp was written for an unreadable version")
	}
}

// A valid stamp still short-circuits the scan.
func TestInstalledVersion_ComposerPrefersTheStamp(t *testing.T) {
	offline(t)
	pharWith(t, "const VERSION = '2.10.2'")
	if err := WriteStamp("composer", "2.9.9"); err != nil {
		t.Fatal(err)
	}
	if v := InstalledVersion("composer"); v != "2.9.9" {
		t.Errorf("InstalledVersion = %q, want the stamped 2.9.9", v)
	}
}

// The fallback PHP is pinned for every platform lerd runs on, with a digest for
// each: it is the one tool downloaded from outside GitHub, and it is fetched
// only when a project's own runtime has already turned out to be incomplete.
func TestEmbeddedManifest_hostPHPIsPinnedAndDigestedEverywhere(t *testing.T) {
	m := embeddedManifest()
	for _, name := range []string{"php-host-8.3", "php-host-8.4", "php-host-8.5"} {
		for _, p := range []struct{ goos, goarch string }{
			{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
		} {
			url, err := m.URL(name, p.goos, p.goarch)
			if err != nil {
				t.Errorf("URL(%s, %s/%s): %v", name, p.goos, p.goarch, err)
				continue
			}
			if !strings.HasPrefix(url, "https://dl.static-php.dev/") {
				t.Errorf("%s %s/%s URL = %q", name, p.goos, p.goarch, url)
			}
			if d := m.Digest(name, p.goos, p.goarch); !sha256Re.MatchString(d) {
				t.Errorf("%s %s/%s digest = %q, want a sha256", name, p.goos, p.goarch, d)
			}
			if n := m.Size(name, p.goos, p.goarch); n <= 0 {
				t.Errorf("%s %s/%s size = %d, want the byte count the download discloses", name, p.goos, p.goarch, n)
			}
		}
		if v := m.Tools[name].Version; !strings.HasPrefix(v, strings.TrimPrefix(name, "php-host-")+".") {
			t.Errorf("%s pins version %q, want a patch of that minor", name, v)
		}
	}
}

// A rebuild of an already published patch keeps its version, so the publish
// date is what tells an install it is holding the older build. It is recorded
// beside the version stamp and cleared when a pin carries no date, so a manifest
// that stops publishing one does not leave a stale answer behind.
func TestPublishedStampRoundTrip(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const name = "php-native-8.4"

	if got := InstalledPublished(name); got != "" {
		t.Errorf("with no binary, published = %q, want empty", got)
	}

	path := binPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("bin dir: %v", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	if got := InstalledPublished(name); got != "" {
		t.Errorf("with nothing recorded, published = %q, want empty", got)
	}

	const stamp = "2026-09-28T12:00:00Z"
	if err := WritePublished(name, stamp); err != nil {
		t.Fatalf("WritePublished: %v", err)
	}
	if got := InstalledPublished(name); got != stamp {
		t.Errorf("published = %q, want %q", got, stamp)
	}

	if err := WritePublished(name, ""); err != nil {
		t.Fatalf("clearing: %v", err)
	}
	if got := InstalledPublished(name); got != "" {
		t.Errorf("after clearing, published = %q, want empty", got)
	}
	// Clearing twice is how a pin with no date behaves on every later install.
	if err := WritePublished(name, ""); err != nil {
		t.Fatalf("clearing an absent stamp: %v", err)
	}
}

// writeHostMise puts a mise binary where both lerd and mise's own installer put
// it, and returns its path.
func writeHostMise(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin", "mise")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.BinDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func statusOf(name string) (ToolStatus, bool) {
	for _, s := range StatusAll(context.Background()) {
		if s.Name == name {
			return s, true
		}
	}
	return ToolStatus{}, false
}

// A mise lerd installed and mise then moved off the pin, the way
// `mise self-update` does, is reported against the pin like the other tools.
func TestStatusAll_FlagsALerdInstalledMiseThatSelfUpdated(t *testing.T) {
	offline(t)
	bin := writeHostMise(t)
	pin := embeddedManifest().Tools["mise"].Version
	if err := WriteStamp("mise", pin); err != nil {
		t.Fatal(err)
	}
	reported := strings.TrimPrefix(pin, "v")
	orig := probeOutput
	t.Cleanup(func() { probeOutput = orig })
	probeOutput = func(path string, args ...string) ([]byte, error) {
		if path != bin || len(args) != 1 || args[0] != "--version" {
			t.Errorf("probed %s %v, want %s --version", path, args, bin)
		}
		return []byte(reported + " linux-x64 (2026-09-20)\n"), nil
	}
	if s, _ := statusOf("mise"); !s.Present || s.UpdateAvailable {
		t.Fatalf("mise at its pin = %+v, want present with no update", s)
	}

	reported = "2026.10.2"
	if s, _ := statusOf("mise"); !s.Present || !s.UpdateAvailable || s.Installed != "2026.10.2" {
		t.Fatalf("self-updated mise = %+v, want present at 2026.10.2 with an update", s)
	}
}

// `mise self-update` run right after lerd installed mise leaves the binary
// barely newer than the stamp; the version still has to come from the binary.
func TestInstalledVersion_SeesAMiseThatSelfUpdatedRightAway(t *testing.T) {
	offline(t)
	writeHostMise(t)
	if err := WriteStamp("mise", embeddedManifest().Tools["mise"].Version); err != nil {
		t.Fatal(err)
	}
	orig := probeOutput
	t.Cleanup(func() { probeOutput = orig })
	probeOutput = func(string, ...string) ([]byte, error) {
		return []byte("2026.10.2 linux-x64 (2026-10-04)\n"), nil
	}

	if v := InstalledVersion("mise"); v != "2026.10.2" {
		t.Fatalf("InstalledVersion(mise) = %q, want the self-updated 2026.10.2", v)
	}
}

// useNodeManager points the global config at a Node manager for one test.
func useNodeManager(t *testing.T, manager string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "node:\n  manager: " + manager + "\n"
	if err := os.WriteFile(config.GlobalConfigFile(), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A mise the user installed themselves sits in the same place. lerd drives it,
// so it is listed, but as theirs: no pin, no update, and probing it must not
// write the stamp that would claim it.
func TestStatusAll_ShowsTheUsersMiseReadOnly(t *testing.T) {
	offline(t)
	writeHostMise(t)
	useNodeManager(t, "mise")
	orig := probeOutput
	t.Cleanup(func() { probeOutput = orig })
	probeOutput = func(string, ...string) ([]byte, error) { return []byte("2026.10.2\n"), nil }

	s, ok := statusOf("mise")
	if !ok {
		t.Fatal("the mise lerd drives is missing from the tools")
	}
	if !s.External || !s.Present || s.Installed != "2026.10.2" {
		t.Errorf("mise = %+v, want external, present, at 2026.10.2", s)
	}
	if s.Pinned != "" || s.UpdateAvailable {
		t.Errorf("the user's mise was offered lerd's pin: %+v", s)
	}
	if v := InstalledVersion("mise"); v != "" {
		t.Errorf("InstalledVersion(mise) = %q for a mise lerd did not install", v)
	}
	if _, err := os.Stat(filepath.Join(config.BinDir(), "mise.version")); err == nil {
		t.Error("probing the user's mise stamped it as lerd's")
	}
}

// A mise that happens to be on the host says nothing about lerd when another
// manager drives Node.
func TestStatusAll_LeavesOutAUsersMiseLerdDoesNotDrive(t *testing.T) {
	offline(t)
	writeHostMise(t)
	useNodeManager(t, "fnm")

	if s, ok := statusOf("mise"); ok {
		t.Fatalf("listed a mise lerd does not use: %+v", s)
	}
}

// A mise lerd installed stays managed, listed once.
func TestStatusAll_ListsLerdsOwnMiseOnce(t *testing.T) {
	offline(t)
	writeHostMise(t)
	useNodeManager(t, "mise")
	if err := WriteStamp("mise", "2026.10.2"); err != nil {
		t.Fatal(err)
	}
	orig := probeOutput
	t.Cleanup(func() { probeOutput = orig })
	probeOutput = func(string, ...string) ([]byte, error) { return []byte("2026.10.2\n"), nil }

	seen := 0
	for _, s := range StatusAll(context.Background()) {
		if s.Name != "mise" {
			continue
		}
		seen++
		if s.External {
			t.Errorf("lerd's own mise reads as the user's: %+v", s)
		}
	}
	if seen != 1 {
		t.Errorf("mise listed %d times, want once", seen)
	}
}

// nvm is never lerd's, so it can only ever appear read only.
func TestStatusAll_ShowsAnNvmLerdDrives(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	useNodeManager(t, "nvm")
	dir := t.TempDir()
	t.Setenv("NVM_DIR", dir)
	script := "nvm() {\n  case $1 in\n    \"--version\" | \"-v\")\n      nvm_echo '0.40.3'\n    ;;\n  esac\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "nvm.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	s, ok := statusOf("nvm")
	if !ok {
		t.Fatal("the nvm lerd drives is missing from the tools")
	}
	if !s.External || !s.Present || s.Installed != "0.40.3" || s.UpdateAvailable {
		t.Errorf("nvm = %+v, want external, present, at 0.40.3, no update", s)
	}
}

// An nvm.sh whose version cannot be read still counts as the tool lerd drives.
func TestStatusAll_ShowsAnNvmOfUnknownVersion(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	useNodeManager(t, "nvm")
	dir := t.TempDir()
	t.Setenv("NVM_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "nvm.sh"), []byte("# nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, ok := statusOf("nvm")
	if !ok || s.Installed != "" || !s.Present {
		t.Errorf("nvm = %+v (listed %v), want present with no version", s, ok)
	}
}

// Selecting nvm with no nvm on the host leaves nothing to show.
func TestStatusAll_LeavesOutAMissingNvm(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	useNodeManager(t, "nvm")
	t.Setenv("NVM_DIR", t.TempDir())

	if s, ok := statusOf("nvm"); ok {
		t.Fatalf("listed an nvm that is not there: %+v", s)
	}
}

// wp-cli is fetched only when a site needs it, so it is pinned and digested
// like every other download but kept out of what lerd installs up front.
func TestEmbedded_onDemandPharIsPinnedAndDigested(t *testing.T) {
	offline(t)
	m := Load(context.Background())
	tool, ok := m.Tools["wp-cli"]
	if !ok || !tool.OnDemand {
		t.Fatalf("wp-cli = %+v, want an on-demand pin", tool)
	}
	if slices.Contains(Names(), "wp-cli") {
		t.Error("an on-demand tool must not be installed with lerd")
	}
	for _, p := range platforms {
		if d := m.Digest("wp-cli", p.goos, p.goarch); len(d) != 64 {
			t.Errorf("wp-cli has no sha256 for %s/%s", p.goos, p.goarch)
		}
	}
}

// An on-demand tool lives outside lerd's bin dir, which is on PATH, so a phar
// no host PHP can run never shadows a command.
func TestPath_onDemandToolStaysOffPATH(t *testing.T) {
	offline(t)
	if got := Path("composer"); got != filepath.Join(config.BinDir(), "composer.phar") {
		t.Errorf("Path(composer) = %s", got)
	}
	if got := Path("wp-cli"); filepath.Dir(got) == config.BinDir() {
		t.Errorf("Path(wp-cli) = %s, want it outside the bin dir", got)
	}
}

func TestStatusAll_listsAnOnDemandToolOnceDownloaded(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	for _, s := range StatusAll(context.Background()) {
		if s.Name == "wp-cli" {
			t.Fatalf("wp-cli listed before anything downloaded it: %+v", s)
		}
	}
	if err := os.MkdirAll(filepath.Dir(Path("wp-cli")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path("wp-cli"), []byte("phar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteStamp("wp-cli", "2.0.0"); err != nil {
		t.Fatal(err)
	}
	var got *ToolStatus
	for _, s := range StatusAll(context.Background()) {
		if s.Name == "wp-cli" {
			got = &s
		}
	}
	if got == nil || !got.Present || !got.UpdateAvailable || got.Installed != "2.0.0" {
		t.Errorf("wp-cli status = %+v, want present with an update to the pin", got)
	}
	managed := func(n string) bool { _, ok := Managed(n); return ok }
	if !managed("wp-cli") || !managed("composer") || managed("php-host-8.3") || managed("nope") {
		t.Error("Managed must cover the up-front tools and downloaded on-demand ones only")
	}
}

func writeFnm(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fnm"), []byte("b"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// lerd no longer installs fnm: an absent one is neither listed nor updatable, and
// its own is, while it drives Node.
func TestStatusAll_ListsLerdsFnmOnlyWhileItDrivesNode(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	useNodeManager(t, "fnm")

	if s, ok := statusOf("fnm"); ok {
		t.Errorf("listed an fnm that is not there: %+v", s)
	}
	if LerdOwned("fnm") {
		t.Error("an absent fnm can still be installed through a tool update")
	}

	writeFnm(t, config.BinDir())
	if s, ok := statusOf("fnm"); !ok || !s.Present || s.External {
		t.Errorf("lerd's own fnm = %+v (listed %v), want present and managed", s, ok)
	}
	if !LerdOwned("fnm") {
		t.Error("lerd's own fnm can no longer be updated")
	}

	useNodeManager(t, "nvm")
	if s, ok := statusOf("fnm"); ok {
		t.Errorf("listed an fnm another manager replaced: %+v", s)
	}
}

// The user's own fnm is read only, like their nvm.
func TestStatusAll_ShowsTheUsersFnmReadOnly(t *testing.T) {
	offline(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	useNodeManager(t, "fnm")
	writeFnm(t, filepath.Join(home, ".cargo", "bin"))
	orig := probeOutput
	t.Cleanup(func() { probeOutput = orig })
	probeOutput = func(string, ...string) ([]byte, error) { return []byte("fnm 1.39.0\n"), nil }

	s, ok := statusOf("fnm")
	if !ok || !s.External || s.Installed != "1.39.0" || s.Pinned != "" || s.UpdateAvailable {
		t.Errorf("fnm = %+v (listed %v), want external at 1.39.0 with no pin", s, ok)
	}
	if LerdOwned("fnm") {
		t.Error("the user's fnm reads as lerd's to replace")
	}
}

// The PHP page's check answers for the native builds alone, so a tools
// manifest that cannot be reached does not make it report a failure.
func TestRefreshNativePHP_IgnoresTheToolsManifest(t *testing.T) {
	php := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tools:\n  composer:\n    version: \"9.9.9\"\n    url: https://getcomposer.org/download/{version}/composer.phar\n")
	}))
	defer php.Close()
	t.Setenv("LERD_NATIVE_PHP_URL", php.URL)
	t.Setenv("LERD_TOOLS_URL", "http://127.0.0.1:1")
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	if !RefreshNativePHP(context.Background()) {
		t.Error("the native PHP manifest was served, yet the refresh reported a failure")
	}
	php.Close()
	if RefreshNativePHP(context.Background()) {
		t.Error("the native PHP manifest was unreachable, yet the refresh reported success")
	}
}
