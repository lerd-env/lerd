package podman

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestBasePullArgs(t *testing.T) {
	ref := "ghcr.io/geodro/lerd-php85-fpm-base:abc123def456"

	args := basePullArgs(ref, "/tmp/auth.json")
	if args[0] != "pull" {
		t.Errorf("first arg must be pull, got %v", args)
	}
	// --policy is never passed: it's redundant (pull defaults to "always") and
	// absent on podman 5.4 and every 4.x, where it was rejected as an unknown flag.
	if slices.Contains(args, "--policy=always") {
		t.Errorf("basePullArgs must not pass --policy, got %v", args)
	}
	if !slices.Contains(args, "--authfile=/tmp/auth.json") {
		t.Errorf("must include the authfile, got %v", args)
	}
	if args[len(args)-1] != ref {
		t.Errorf("ref must be the last arg, got %v", args)
	}

	noAuth := basePullArgs(ref, "")
	for _, a := range noAuth {
		if strings.HasPrefix(a, "--authfile=") {
			t.Errorf("empty authFile must omit --authfile, got %v", noAuth)
		}
	}
}

// TestBaseImagePullResolvesFromRegistry guards the FPM base-image pull: as long
// as the published ref (ghcr.io/lerd-env) is pullable, it must return that ref
// rather than collapsing to a slow full local build.
func TestBaseImagePullResolvesFromRegistry(t *testing.T) {
	prevExec := execCommand
	t.Cleanup(func() { execCommand = prevExec })
	execCommand = func(name string, args ...string) *exec.Cmd {
		ref := args[len(args)-1]
		if strings.Contains(ref, "ghcr.io/lerd-env/") {
			return fakeExec("", "", 0)(name, args...)
		}
		return fakeExec("", "Error: manifest unknown", 1)(name, args...)
	}

	var buf strings.Builder
	got := tryPullBaseImage("8.5", &buf)
	if got == "" {
		t.Fatalf("pull returned empty (would force a full local build); log:\n%s", buf.String())
	}
	if !strings.Contains(got, "ghcr.io/lerd-env/") {
		t.Errorf("pulled %q, want a ref under ghcr.io/lerd-env/", got)
	}
	if !strings.Contains(got, "lerd-php85-fpm-base") {
		t.Errorf("pulled %q, not the php 8.5 base image", got)
	}
}

func TestBuildCustomExtBlock_Empty(t *testing.T) {
	if got := buildCustomExtBlock("8.5", nil, nil); got != "" {
		t.Errorf("expected empty block for no extensions, got:\n%s", got)
	}
}

func TestBuildCustomPackagesBlock(t *testing.T) {
	if got := buildCustomPackagesBlock(nil); got != "" {
		t.Errorf("expected empty block for no packages, got:\n%s", got)
	}
	// Valid packages are deduped; invalid names (shell metachars) are dropped so
	// they can't break out of the apk command.
	block := buildCustomPackagesBlock([]string{"htop", "vim", "htop", "bad;rm -rf"})
	// Each package installs on its own and tolerantly, so one name the version
	// does not have cannot fail the whole image (see the legacy Alpine 3.16 tier).
	if !strings.Contains(block, "RUN for p in htop vim; do apk add --no-cache \"$p\" || true; done") {
		t.Errorf("block must tolerantly apk add the valid deduped packages:\n%s", block)
	}
	if strings.Contains(block, "bad") {
		t.Errorf("invalid package name must be dropped:\n%s", block)
	}
	if !strings.Contains(block, "rm -rf /var/cache/apk/*") {
		t.Errorf("block must clean the apk cache:\n%s", block)
	}
	// Without chromium, no Playwright env is baked.
	if strings.Contains(block, "PLAYWRIGHT_BROWSERS_PATH") {
		t.Errorf("non-chromium block must not bake PLAYWRIGHT_BROWSERS_PATH:\n%s", block)
	}
}

// Opting chromium in (lerd pest:browser install) must pin Playwright's browser
// path to the cache volume, since `lerd test` execs with the host HOME.
func TestBuildCustomPackagesBlock_ChromiumBakesPlaywrightEnv(t *testing.T) {
	block := buildCustomPackagesBlock([]string{"chromium"})
	if !strings.Contains(block, "ENV PLAYWRIGHT_BROWSERS_PATH=/root/.cache/ms-playwright") {
		t.Errorf("chromium block must bake PLAYWRIGHT_BROWSERS_PATH:\n%s", block)
	}
}

func TestBaseContainerfileHash_StripsCustomPackages(t *testing.T) {
	// The {{.CustomPackages}} marker must be stripped when hashing the canonical
	// base, or per-user packages would drift the published base image tag.
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tmpl, "{{.CustomPackages}}") {
		t.Fatal("Containerfile is missing the {{.CustomPackages}} marker")
	}
	if _, err := baseContainerfileHash(); err != nil {
		t.Fatalf("baseContainerfileHash: %v", err)
	}
}

func TestBuildCustomExtBlock_BuiltinDeps(t *testing.T) {
	// imap's PECL build needs Alpine packages that aren't in the base image
	// (otherwise "U8T_CANONICAL is missing"), and it asks interactive prompts.
	block := buildCustomExtBlock("8.5", []string{"imap"}, nil)
	if !strings.Contains(block, "apk add --no-cache imap-dev krb5-dev openssl-dev c-client && ") {
		t.Errorf("imap block must apk add its built-in deps before installing:\n%s", block)
	}
	if !strings.Contains(block, "(lerd-pecl-install imap && docker-php-ext-enable imap)") {
		t.Errorf("imap block must install through lerd-pecl-install, which answers PECL's prompts:\n%s", block)
	}
	if !strings.Contains(block, "|| true; }") {
		t.Errorf("block must keep the `|| true` resilience guard:\n%s", block)
	}
}

func TestBuildCustomExtBlock_UserDepsUnionedWithBuiltin(t *testing.T) {
	userDeps := map[string][]string{
		"imap": {"krb5-dev", "extra-pkg"}, // krb5-dev is also built-in → deduped
		"ssh2": {"libssh2-dev"},
	}
	block := buildCustomExtBlock("8.5", []string{"imap", "ssh2", "yaml"}, userDeps)
	// imap: built-in (imap-dev krb5-dev openssl-dev c-client) ∪ user (krb5-dev extra-pkg)
	if !strings.Contains(block, "apk add --no-cache imap-dev krb5-dev openssl-dev c-client extra-pkg && ") {
		t.Errorf("imap block must union built-in + user deps without duplicates:\n%s", block)
	}
	// ssh2: only user deps
	if !strings.Contains(block, "apk add --no-cache libssh2-dev && ") {
		t.Errorf("ssh2 block must apk add the user-supplied dep:\n%s", block)
	}
	// yaml: no deps anywhere → no apk add
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(line, "lerd-pecl-install yaml") && strings.Contains(line, "apk add") {
			t.Errorf("yaml block should not have an apk add line:\n%s", line)
		}
	}
}

func TestBuildCustomExtBlockWithToolchain(t *testing.T) {
	if got := buildCustomExtBlockWithToolchain("8.5", nil, nil); got != "" {
		t.Errorf("expected empty block for no extensions, got:\n%s", got)
	}
	// The prebuilt base is the runtime image, so phpize has no toolchain there.
	block := buildCustomExtBlockWithToolchain("8.5", []string{"yaml"}, map[string][]string{"yaml": {"yaml-dev"}})
	for _, pkg := range phpizeToolchain {
		if !strings.Contains(block, pkg) {
			t.Errorf("fast-path block must install %q for phpize:\n%s", pkg, block)
		}
	}
	if !strings.Contains(block, "--virtual .lerd-ext-build") {
		t.Errorf("toolchain must install as a virtual package so it can be purged:\n%s", block)
	}
	if !strings.Contains(block, "apk del .lerd-ext-build") {
		t.Errorf("toolchain must be purged in the same layer so the runtime image does not grow:\n%s", block)
	}
	// The extension's own deps still install, and outlive the purge: the
	// compiled .so dlopens against them at runtime.
	if !strings.Contains(block, "apk add --no-cache yaml-dev && ") {
		t.Errorf("extension deps must still install:\n%s", block)
	}
	if strings.Count(block, "\nRUN ") > 1 {
		t.Errorf("one extension should produce one RUN layer:\n%s", block)
	}
	if !strings.Contains(block, "|| true; }") {
		t.Errorf("block must keep the `|| true` resilience guard:\n%s", block)
	}
}

// PHP 8.6 images ship no pecl, so a user extension layered onto the prebuilt
// runtime image needs the installer that falls back to the release tarball.
func TestRuntimeStageCarriesThePeclInstaller(t *testing.T) {
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	runtime := tmpl[strings.LastIndex(tmpl, "\nFROM "):]
	if !strings.Contains(runtime, "COPY --from=builder /usr/local/bin/lerd-pecl-install /usr/local/bin/lerd-pecl-install") {
		t.Error("the runtime stage must carry lerd-pecl-install for user extensions built on the fast path")
	}
	for _, block := range []string{
		buildCustomExtBlock("8.6", []string{"excimer"}, nil),
		buildCustomExtBlockWithToolchain("8.6", []string{"excimer"}, nil),
	} {
		if !strings.Contains(block, "lerd-pecl-install excimer") || strings.Contains(block, "pecl install") {
			t.Errorf("a user extension must build through lerd-pecl-install, not pecl directly:\n%s", block)
		}
	}
}

// The builder stage already carries the toolchain, so the local path must not
// install or purge it: purging there would take the stage's own compilers out.
func TestBuildCustomExtBlock_NoToolchainOnLocalPath(t *testing.T) {
	block := buildCustomExtBlock("8.5", []string{"yaml"}, nil)
	if strings.Contains(block, ".lerd-ext-build") {
		t.Errorf("builder-stage block must not manage the toolchain:\n%s", block)
	}
}

func TestBuildCustomExtRuntimeDeps_Empty(t *testing.T) {
	if got := buildCustomExtRuntimeDeps("8.5", nil, nil); got != "" {
		t.Errorf("empty input should produce empty runtime block, got: %q", got)
	}
	if got := buildCustomExtRuntimeDeps("8.5", []string{"yaml"}, nil); got != "" {
		t.Errorf("extension with no apk deps should produce empty block, got: %q", got)
	}
}

func TestBuildCustomExtRuntimeDeps_MatchesBuilderDeps(t *testing.T) {
	// The runtime block must install exactly the apk packages that the
	// builder block (buildCustomExtBlock) installs for the same input.
	// Drift between the two would mean compiled .so files can dlopen at
	// build time but fail at runtime.
	cases := []struct {
		exts     []string
		userDeps map[string][]string
	}{
		{[]string{"imap"}, nil},
		{[]string{"imap", "ssh2"}, map[string][]string{"ssh2": {"libssh2-dev"}}},
		{[]string{"imap"}, map[string][]string{"imap": {"extra-pkg"}}},
	}
	for _, c := range cases {
		runtime := buildCustomExtRuntimeDeps("8.5", c.exts, c.userDeps)
		builder := buildCustomExtBlock("8.5", c.exts, c.userDeps)
		if runtime == "" {
			t.Errorf("exts=%v deps=%v: runtime block unexpectedly empty", c.exts, c.userDeps)
			continue
		}
		// Every package that appears in the builder block's `apk add` must
		// also appear in the runtime block.
		var seen []string
		for _, ext := range c.exts {
			seen = append(seen, apkDepsForExt(ext, c.userDeps)...)
		}
		for _, pkg := range seen {
			if !strings.Contains(runtime, " "+pkg+" ") && !strings.HasSuffix(strings.TrimSpace(runtime), pkg+" && rm -rf /var/cache/apk/*") {
				if !strings.Contains(runtime, pkg) {
					t.Errorf("exts=%v: runtime block missing pkg %q\n  builder: %s\n  runtime: %s", c.exts, pkg, builder, runtime)
				}
			}
		}
	}
}

func TestBuildCustomExtRuntimeDeps_DedupsAcrossExts(t *testing.T) {
	// Two extensions sharing the same dep (krb5-dev appears in imap's
	// built-in list and is also a user dep) must list it exactly once.
	got := buildCustomExtRuntimeDeps(
		"8.5",
		[]string{"imap", "ssh2"},
		map[string][]string{
			"imap": {"krb5-dev"},
			"ssh2": {"krb5-dev", "libssh2-dev"},
		},
	)
	if strings.Count(got, " krb5-dev ") > 1 {
		t.Errorf("krb5-dev should appear once in the runtime apk list, got:\n%s", got)
	}
}

// amqp links librabbitmq, which the base image lacks, so `lerd php:ext add amqp`
// must build and run without the user knowing to pass --apk-deps.
func TestCustomExtBlocks_AmqpNeedsRabbitmqC(t *testing.T) {
	if block := buildCustomExtBlock("8.4", []string{"amqp"}, nil); !strings.Contains(block, "rabbitmq-c-dev") {
		t.Errorf("builder block must install rabbitmq-c-dev for amqp:\n%s", block)
	}
	if runtime := buildCustomExtRuntimeDeps("8.4", []string{"amqp"}, nil); !strings.Contains(runtime, "rabbitmq-c-dev") {
		t.Errorf("runtime block must install rabbitmq-c-dev for amqp, got: %q", runtime)
	}
}

func TestApkDepsForExt_Dedup(t *testing.T) {
	got := apkDepsForExt("imap", map[string][]string{"imap": {" krb5-dev ", "extra", "", "imap-dev"}})
	want := []string{"imap-dev", "krb5-dev", "openssl-dev", "c-client", "extra"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("apkDepsForExt(imap) = %v, want %v", got, want)
	}
	if apkDepsForExt("redis", nil) != nil {
		t.Errorf("apkDepsForExt(redis, nil) should be nil")
	}
}

func TestParseApkDeps(t *testing.T) {
	good := map[string][]string{
		"":                         nil,
		"   ":                      nil,
		"libssh2-dev":              {"libssh2-dev"},
		"imap-dev krb5-dev":        {"imap-dev", "krb5-dev"},
		"a, b ,c":                  {"a", "b", "c"},
		"libmemcached-dev\tzlib1g": {"libmemcached-dev", "zlib1g"},
		"openssl-dev c-client":     {"openssl-dev", "c-client"},
	}
	for in, want := range good {
		got, err := ParseApkDeps(in)
		if err != nil {
			t.Errorf("ParseApkDeps(%q) unexpected error: %v", in, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ParseApkDeps(%q) = %v, want %v", in, got, want)
		}
	}
	for _, bad := range []string{"foo; rm -rf /", "$(whoami)", "a&&b", "with space evil`"} {
		if _, err := ParseApkDeps(bad); err == nil {
			t.Errorf("ParseApkDeps(%q) should have errored", bad)
		}
	}
}

// git is needed at runtime by composer for VCS-typed repositories and
// any plugin that shells out to it. Re-dropped accidentally by #364.
func TestPhpFpmContainerfile_RuntimeIncludesGit(t *testing.T) {
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatalf("read containerfile: %v", err)
	}
	_, runtime, ok := strings.Cut(tmpl, "# ── Runtime stage")
	if !ok {
		t.Fatal("runtime stage marker missing from Containerfile")
	}
	if !strings.Contains(runtime, "\n        git \\\n") {
		t.Errorf("runtime stage must apk add git so composer can clone VCS repos:\n%s", runtime)
	}
}

// The base image's docker.conf sends the pool access log to stderr, which
// journald records at priority err, so every 200 reads as an error (#2151).
func TestPhpFpmContainerfile_DisablesPoolAccessLog(t *testing.T) {
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatalf("read containerfile: %v", err)
	}
	_, runtime, ok := strings.Cut(tmpl, "# ── Runtime stage")
	if !ok {
		t.Fatal("runtime stage marker missing from Containerfile")
	}
	for _, line := range strings.Split(runtime, "\n") {
		if strings.HasPrefix(line, "RUN printf") && strings.HasSuffix(line, "> /usr/local/etc/php-fpm.d/zz-lerd.conf") {
			if !strings.Contains(line, `\naccess.log=/dev/null\n`) {
				t.Errorf("zz-lerd.conf must set access.log=/dev/null to override docker.conf's stderr access log:\n%s", line)
			}
			return
		}
	}
	t.Fatal("runtime stage no longer writes zz-lerd.conf")
}

// ext/ftp compiles FTPS in only when OpenSSL was configured; a phpize build
// leaves PHP_OPENSSL unset and silently ships an ftp without ftp_ssl_connect
// (#1576). The configure flag was renamed in 8.4, so both branches matter.
func TestPhpFpmContainerfile_BuildsFTPWithSSL(t *testing.T) {
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatalf("read containerfile: %v", err)
	}
	builder, _, ok := strings.Cut(tmpl, "# ── Runtime stage")
	if !ok {
		t.Fatal("runtime stage marker missing from Containerfile")
	}
	for _, want := range []string{
		"openssl-dev",
		"docker-php-ext-configure ftp --with-openssl-dir=/usr",
		"docker-php-ext-configure ftp --with-ftp-ssl",
	} {
		if !strings.Contains(builder, want) {
			t.Errorf("builder stage must contain %q or ext-ftp loses FTPS support", want)
		}
	}
}

func TestPhpExtensionLoaded(t *testing.T) {
	out := "Core\ndate\nimap\nPDO\nZend OPcache\n"
	cases := map[string]bool{
		"imap":         true,
		"IMAP":         true,
		" imap ":       true,
		"date":         true,
		"Zend OPcache": true,
		"pdo":          true,
		"imagick":      false,
		"":             false,
	}
	for ext, want := range cases {
		if got := phpExtensionLoaded(out, ext); got != want {
			t.Errorf("phpExtensionLoaded(out, %q) = %v, want %v", ext, got, want)
		}
	}
}

func TestNeedsFPMRebuild_CacheMatches_NoActiveVersions_NoRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, err := ContainerfileHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644); err != nil {
		t.Fatal(err)
	}

	if NeedsFPMRebuild(nil) {
		t.Error("expected no rebuild when cache matches and no active versions")
	}
}

func TestNeedsFPMRebuild_CacheMatches_LabelMatches_NoRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	imageLabelFn = func(image, key string) string { return current }
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if NeedsFPMRebuild([]string{"8.4"}) {
		t.Error("expected no rebuild when both cache and label match the embedded Containerfile")
	}
}

func TestNeedsFPMRebuild_CacheMatches_LabelMismatch_TriggersRebuild(t *testing.T) {
	// Poisoned-state recovery: an older lerd binary advanced the cache file
	// without rebuilding, so the cache says "up to date" but the active
	// image carries the old hash as its label.
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	imageLabelFn = func(image, key string) string { return "deadbeefoldhash" }
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if !NeedsFPMRebuild([]string{"8.4"}) {
		t.Error("expected rebuild when image label disagrees with the embedded Containerfile hash (the poisoned-state recovery path)")
	}
}

func TestNeedsFPMRebuild_CacheMatches_LegacyImageWithoutLabel_TriggersRebuild(t *testing.T) {
	// Images built by an even older lerd that predates the label entirely
	// must also recover automatically.
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	imageLabelFn = func(image, key string) string { return "" }
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if !NeedsFPMRebuild([]string{"8.4"}) {
		t.Error("expected rebuild when the image carries no fpm-containerfile-hash label (pre-label lerd build)")
	}
}

func TestNeedsFPMRebuild_CacheMismatch_TriggersRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	// Stored hash from a hypothetical old template.
	_ = os.WriteFile(config.PHPImageHashFile(), []byte("stale-cached-hash"), 0644)

	if !NeedsFPMRebuild(nil) {
		t.Error("expected rebuild when the cache file disagrees with the embedded Containerfile")
	}
}

func TestNeedsFPMRebuild_OrphanLegacyImagesDoNotForceRebuild(t *testing.T) {
	// Pre-v1.22.0 images for PHP versions the user has since removed
	// (lerd-php72-fpm:local, etc.) carry no hash label. The first label
	// scan iterated every lerd-php*-fpm:local image on disk and would
	// return true forever on those orphans, even when every active
	// version had a correct label.
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	imageLabelFn = func(image, key string) string {
		switch image {
		case "lerd-php83-fpm:local", "lerd-php84-fpm:local", "lerd-php85-fpm:local":
			return current
		default:
			return "" // orphan, no label
		}
	}
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if NeedsFPMRebuild([]string{"8.3", "8.4", "8.5"}) {
		t.Error("expected no rebuild: every active version's label matches current, orphans must be ignored")
	}
}

func TestNeedsFPMRebuild_ActiveVersionLabelMismatchTriggersRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	imageLabelFn = func(image, key string) string {
		if image == "lerd-php84-fpm:local" {
			return "stale-label-from-poisoned-cache"
		}
		return current
	}
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if !NeedsFPMRebuild([]string{"8.3", "8.4"}) {
		t.Error("expected rebuild: active version 8.4's label disagrees with current")
	}
}

func TestNeedsFPMRebuild_HashError_TriggersRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}

	prevHash := containerfileHashFn
	containerfileHashFn = func() (string, error) { return "", errors.New("embed unreadable") }
	t.Cleanup(func() { containerfileHashFn = prevHash })

	if !NeedsFPMRebuild(nil) {
		t.Error("expected rebuild when the Containerfile hash cannot be computed")
	}
}

func TestNeedsFPMRebuild_NoCacheNoActiveVersions_NoRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}

	if NeedsFPMRebuild(nil) {
		t.Error("expected no rebuild on a fresh install (no cache, no active versions): nothing to update")
	}
}

func TestFPMImageName(t *testing.T) {
	cases := map[string]string{
		"8.3": "lerd-php83-fpm:local",
		"8.4": "lerd-php84-fpm:local",
		"7.2": "lerd-php72-fpm:local",
	}
	for version, want := range cases {
		if got := FPMImageName(version); got != want {
			t.Errorf("FPMImageName(%q) = %q, want %q", version, got, want)
		}
	}
}

func TestFPMBuildArgs_ContainsHashLabel(t *testing.T) {
	args := fpmBuildArgs("lerd-php84-fpm:local", "abc123", "cust1", "sha256:base", false)
	if !sliceContainsPair(args, "--label", fpmContainerfileHashLabel+"=abc123") {
		t.Errorf("build args missing the containerfile-hash label\nargs: %v", args)
	}
	if sliceContains(args, "--no-cache") {
		t.Errorf("force=false should not add --no-cache, got: %v", args)
	}
}

func TestFPMBuildArgs_ForceAddsNoCache(t *testing.T) {
	args := fpmBuildArgs("lerd-php84-fpm:local", "abc123", "cust1", "sha256:base", true)
	if !sliceContains(args, "--no-cache") {
		t.Errorf("force=true should add --no-cache, got: %v", args)
	}
	// Label must still be present in the force path so a forced rebuild
	// stamps the current hash and clears any poisoned-state label drift.
	if !sliceContainsPair(args, "--label", fpmContainerfileHashLabel+"=abc123") {
		t.Errorf("force path lost the containerfile-hash label\nargs: %v", args)
	}
}

// Both labels have to be stamped: the custom-set label is the only thing that
// can tell a later build that this image predates a newly declared extension.
func TestFPMBuildArgs_ContainsCustomSetLabel(t *testing.T) {
	for _, force := range []bool{false, true} {
		args := fpmBuildArgs("lerd-php84-fpm:local", "abc123", "cust1", "sha256:base", force)
		if !sliceContainsPair(args, "--label", fpmCustomSetHashLabel+"=cust1") {
			t.Errorf("force=%v: build args missing the custom-set label\nargs: %v", force, args)
		}
	}
}

func TestFPMBuildArgs_TagsImageName(t *testing.T) {
	args := fpmBuildArgs("lerd-php85-fpm:local", "h", "", "", false)
	if !sliceContainsPair(args, "-t", "lerd-php85-fpm:local") {
		t.Errorf("missing -t <image> pair\nargs: %v", args)
	}
}

// sliceContains reports whether needle appears in haystack.
func sliceContains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}
	return false
}

// sliceContainsPair reports whether haystack contains `flag` immediately
// followed by `value` (the exec.Command space-separated arg/value form).
func sliceContainsPair(haystack []string, flag, value string) bool {
	for i := 0; i < len(haystack)-1; i++ {
		if haystack[i] == flag && haystack[i+1] == value {
			return true
		}
	}
	return false
}

// A prerelease has no plain <version>-fpm-alpine tag upstream until GA, so the
// FROM lines must resolve to the -rc tag the registry actually publishes.
func TestPhpFpmContainerfile_PrereleaseBuildsFromPrereleaseTag(t *testing.T) {
	tmpl, err := GetQuadletTemplate("lerd-php-fpm.Containerfile")
	if err != nil {
		t.Fatalf("read containerfile: %v", err)
	}
	for _, v := range config.PrereleasePHPVersions {
		cf := strings.ReplaceAll(tmpl, "{{.Version}}", config.UpstreamPHPTag(v))
		if strings.Contains(cf, "php:"+v+"-fpm-alpine") {
			t.Errorf("PHP %s builds FROM php:%s-fpm-alpine, a tag upstream does not publish yet", v, v)
		}
		if !strings.Contains(cf, "php:"+v+"-rc-fpm-alpine") {
			t.Errorf("PHP %s does not build FROM the prerelease tag", v)
		}
	}
}

// The custom-extension block must skip anything the image already ships: a bare
// `docker-php-ext-install ftp` layered on the base image rebuilds ext/ftp
// without the OpenSSL configure flags the base build passes, so ftp_ssl_connect
// disappears again (#1576).
func TestBuildCustomExtBlock_SkipsBundledExtensions(t *testing.T) {
	for name, block := range map[string]string{
		"builder":   buildCustomExtBlock("8.5", []string{"ftp", "yaml"}, nil),
		"toolchain": buildCustomExtBlockWithToolchain("8.5", []string{"ftp", "yaml"}, nil),
	} {
		if strings.Contains(block, "ftp") {
			t.Errorf("%s block rebuilds the bundled ftp extension:\n%s", name, block)
		}
		if !strings.Contains(block, "yaml") {
			t.Errorf("%s block dropped the custom yaml extension:\n%s", name, block)
		}
	}
	if got := buildCustomExtBlock("8.5", []string{"ftp"}, nil); got != "" {
		t.Errorf("a bundled-only set must produce no block, got:\n%s", got)
	}
	if got := buildCustomExtRuntimeDeps("8.5", []string{"ftp"}, map[string][]string{"ftp": {"openssl-dev"}}); got != "" {
		t.Errorf("a bundled extension must not pull runtime deps, got:\n%s", got)
	}
}

// An installed version nothing serves is never built by install, so its image
// keeps whatever recipe it was last built from. Judging the freshness of the
// versions install does build by that one made every install rebuild all of
// them, immediately after building them.
func TestNeedsFPMRebuild_IgnoresVersionsOutsideTheGivenSet(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := ContainerfileHash()
	_ = os.WriteFile(config.PHPImageHashFile(), []byte(current), 0644)

	prevLabel := imageLabelFn
	// 8.6 is installed but unused, so it still carries an older recipe.
	imageLabelFn = func(image, key string) string {
		if strings.Contains(image, "86") {
			return "an-older-recipe"
		}
		return current
	}
	t.Cleanup(func() { imageLabelFn = prevLabel })

	if NeedsFPMRebuild([]string{"8.4", "8.5"}) {
		t.Error("a version outside the set being built must not force a rebuild of the ones in it")
	}
	// It still has to be caught when it is one of the versions install builds.
	if !NeedsFPMRebuild([]string{"8.4", "8.6"}) {
		t.Error("a stale image inside the set must still force a rebuild")
	}
}

// Chromium trusts the NSS database under HOME=/root, not the system store, so an
// image with chromium imports lerd's CA there too, after the system store has it.
func TestMkcertTrustBlock(t *testing.T) {
	plain := mkcertTrustBlock([]string{"imagemagick"})
	if !strings.Contains(plain, "update-ca-certificates") || strings.Contains(plain, "certutil") {
		t.Fatalf("without chromium:\n%s", plain)
	}
	withChromium := mkcertTrustBlock([]string{"chromium", "xvfb"})
	for _, want := range []string{"nss-tools", "-d sql:/root/.pki/nssdb -N --empty-password", `-A -t "C,," -n lerd-mkcert -i /usr/local/share/ca-certificates/mkcert-ca.crt`} {
		if !strings.Contains(withChromium, want) {
			t.Errorf("with chromium, missing %q in:\n%s", want, withChromium)
		}
	}
	if strings.Index(withChromium, "update-ca-certificates") > strings.Index(withChromium, "certutil") {
		t.Error("the NSS import must come after the CA file is in place")
	}
}
