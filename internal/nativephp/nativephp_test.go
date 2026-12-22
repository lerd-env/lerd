package nativephp

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Each PHP version gets its own FPM listener, derived from the version so the
// port is stable across restarts without any state to persist.
func TestPortFor(t *testing.T) {
	cases := []struct {
		version string
		want    int
	}{
		{"8.1", 9481},
		{"8.4", 9484},
		{"8.5", 9485},
		{"7.4", 9474},
	}
	for _, c := range cases {
		got, err := PortFor(c.version)
		if err != nil {
			t.Fatalf("PortFor(%q): %v", c.version, err)
		}
		if got != c.want {
			t.Errorf("PortFor(%q) = %d, want %d", c.version, got, c.want)
		}
	}
}

func TestPortForRejectsGarbage(t *testing.T) {
	for _, v := range []string{"", "8", "abc", "8.x", "8.1.2"} {
		if _, err := PortFor(v); err == nil {
			t.Errorf("PortFor(%q) should have failed", v)
		}
	}
}

// Two versions must never collide, or one FPM silently shadows the other.
func TestPortForIsUnique(t *testing.T) {
	seen := map[int]string{}
	for _, v := range []string{"7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5", "8.6"} {
		p, err := PortFor(v)
		if err != nil {
			t.Fatalf("PortFor(%q): %v", v, err)
		}
		if prev, dup := seen[p]; dup {
			t.Fatalf("port %d shared by %s and %s", p, prev, v)
		}
		seen[p] = v
	}
}

// A native FPM must load the same conf.d files the containers bind-mount, in the
// same order, or php:ini, dumps, the debug window and xdebug all stop working
// the moment a site switches runtime.
func TestIniScanDirsOrdering(t *testing.T) {
	dirs := IniScanDirs("8.4")
	if len(dirs) < 2 {
		t.Fatalf("expected several scan dirs, got %v", dirs)
	}
	wantOrder := []string{"mail", "shared", "devtools", "dumps", "8.4"}
	var idx []int
	for _, want := range wantOrder {
		found := -1
		for i, d := range dirs {
			if filepathBase(d) == want {
				found = i
				break
			}
		}
		if found < 0 {
			t.Fatalf("scan dirs %v missing %q", dirs, want)
		}
		idx = append(idx, found)
	}
	for i := 1; i < len(idx); i++ {
		if idx[i] <= idx[i-1] {
			t.Errorf("scan dir %q must come after %q; got %v", wantOrder[i], wantOrder[i-1], dirs)
		}
	}
}

func filepathBase(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func TestFPMConfig(t *testing.T) {
	got, err := FPMConfig("8.4", "/tmp/lerd-native-84.log")
	if err != nil {
		t.Fatalf("FPMConfig: %v", err)
	}
	// nginx dials in from the podman VM, so a loopback-only bind would refuse
	// every request.
	if !strings.Contains(got, "listen = 9484") {
		t.Errorf("want a listener on the version's port, got:\n%s", got)
	}
	if strings.Contains(got, "listen = 127.0.0.1") {
		t.Error("a loopback-only bind is unreachable from the nginx container")
	}
	// launchd supervises the process, so FPM must stay in the foreground.
	if !strings.Contains(got, "daemonize = no") {
		t.Error("FPM must not daemonize under launchd")
	}
	// The site's own env reaches the app through the FPM process environment.
	if !strings.Contains(got, "clear_env = no") {
		t.Error("clear_env must stay off")
	}
	if !strings.Contains(got, "/tmp/lerd-native-84.log") {
		t.Error("error_log should point at the given path")
	}
}

func TestFPMConfigRejectsBadVersion(t *testing.T) {
	if _, err := FPMConfig("nope", "/tmp/x.log"); err == nil {
		t.Error("FPMConfig should reject an unparseable version")
	}
}

// Regenerating must not churn the file, or every call restarts FPM for nothing.
func TestFPMConfigIsDeterministic(t *testing.T) {
	a, _ := FPMConfig("8.4", "/tmp/x.log")
	b, _ := FPMConfig("8.4", "/tmp/x.log")
	if a != b {
		t.Error("FPMConfig must be deterministic")
	}
}

func TestBinaryPathIsVersioned(t *testing.T) {
	a := BinaryPath("8.4")
	b := BinaryPath("8.5")
	if a == b {
		t.Fatal("each PHP version needs its own binary path")
	}
	if !strings.HasSuffix(a, "php-native-8.4") {
		t.Errorf("BinaryPath(8.4) = %q, want a php-native-8.4 suffix", a)
	}
	// Must never collide with the container shim named "php" in the same dir.
	if filepathBase(a) == "php" {
		t.Error("native binary must not be named php; that is the container shim")
	}
}

// Switching a site to native with no binary installed must say so, not start a
// listener that nothing answers on.
func TestEnsureInstalledReportsMissingBinary(t *testing.T) {
	err := EnsureInstalled("8.4", "/nonexistent/php-native-8.4")
	if err == nil {
		t.Fatal("expected an error for a missing binary")
	}
	if !strings.Contains(err.Error(), "8.4") {
		t.Errorf("error should name the version, got: %v", err)
	}
}

// FPM serves requests, the CLI runs artisan and composer. They are separate
// binaries and must not share a path.
func TestFPMBinaryPathDiffersFromCLI(t *testing.T) {
	if BinaryPath("8.4") == FPMBinaryPath("8.4") {
		t.Fatal("cli and fpm binaries must not share a path")
	}
	if !strings.Contains(FPMBinaryPath("8.4"), "fpm") {
		t.Errorf("FPMBinaryPath should be identifiable, got %q", FPMBinaryPath("8.4"))
	}
}

// Workers run "php artisan ..." through a shell, so a dir holding a php ->
// native-CLI symlink goes on PATH ahead of BinDir, whose php is the container
// shim. Without this a native site's workers would silently run in a container.
func TestShimDirIsPerVersionAndSeparateFromBinDir(t *testing.T) {
	d84 := ShimDir("8.4")
	if d84 == ShimDir("8.5") {
		t.Error("shim dir must be per version")
	}
	if d84 == config.BinDir() {
		t.Error("shim dir must not be BinDir, whose php is the container shim")
	}
}

func TestEnsureShimCreatesAndRepoints(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	first := filepath.Join(tmp, "php-native-8.4")
	if err := os.WriteFile(first, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	dir, err := EnsureShim("8.4", first)
	if err != nil {
		t.Fatalf("EnsureShim: %v", err)
	}
	got, err := os.Readlink(filepath.Join(dir, "php"))
	if err != nil || got != first {
		t.Fatalf("shim link = %q (%v), want %q", got, err, first)
	}

	// A reinstall points the same link somewhere new rather than failing.
	second := filepath.Join(tmp, "php-native-8.4.new")
	if err := os.WriteFile(second, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureShim("8.4", second); err != nil {
		t.Fatalf("EnsureShim repoint: %v", err)
	}
	if got, _ := os.Readlink(filepath.Join(dir, "php")); got != second {
		t.Errorf("shim link = %q, want %q after repoint", got, second)
	}
}

// The conf.d files the containers mount name container paths (the dump bridge
// is auto-prepended from /usr/local/etc/lerd). PHP fatals on an
// auto_prepend_file it cannot open, so the override re-points the bridge and
// its assets at the host copies rather than turning capture off.
func TestOverrideIniPointsTheBridgeAtHostPaths(t *testing.T) {
	got := overrideIni("8.4")
	if strings.Contains(got, "/usr/local/etc/lerd") {
		t.Errorf("override must not carry container paths:\n%s", got)
	}
	for _, want := range []string{"auto_prepend_file=", "dump-bridge.php", "lerd.assets_dir=", "lerd.dump_host=tcp://127.0.0.1:9913", "lerd.provided_env_dir=" + config.NativeProvidedEnvDir() + "\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("override missing %q:\n%s", want, got)
		}
	}
	// An empty prepend would disable dump()/dd() entirely.
	if strings.Contains(got, "auto_prepend_file=\n") {
		t.Errorf("the prepend must point somewhere, not be cleared:\n%s", got)
	}
}

// It must be scanned after the copied container inis or it cannot win.
func TestOverrideDirIsScannedLast(t *testing.T) {
	dirs := IniScanDirs("8.4")
	last := dirs[len(dirs)-1]
	if last != OverrideDir("8.4") {
		t.Errorf("last scan dir = %q, want the override dir %q", last, OverrideDir("8.4"))
	}
}

// The settings page lists what is installed. Under the native runtime that is
// the binaries on disk, not the container images, or it offers versions that
// cannot serve anything.
func TestListInstalledFindsNativeBinaries(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	binDir := config.BinDir()
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Both SAPIs are needed for a version to be usable.
	for _, name := range []string{"php-native-8.3", "php-native-fpm-8.3", "php-native-8.4", "php-native-fpm-8.4"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// A CLI with no FPM cannot serve, so it must not be listed.
	if err := os.WriteFile(filepath.Join(binDir, "php-native-8.5"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	got := ListInstalled()
	want := []string{"8.3", "8.4"}
	if len(got) != len(want) {
		t.Fatalf("ListInstalled = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ListInstalled = %v, want %v", got, want)
		}
	}
}

// Query capture is an engine-level extension. When the build ships one next to
// the binary the runtime has to load it, and when it does not the ini must stay
// silent rather than naming a file PHP would warn about on every request.
func TestOverrideLoadsDevtoolsOnlyWhenPresent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)

	if got := overrideIni("8.4"); strings.Contains(got, "lerd_devtools") {
		t.Errorf("no extension present, so nothing should be loaded:\n%s", got)
	}

	so := filepath.Join(ModulesDir("8.4"), "lerd_devtools-8.4.so")
	if err := os.MkdirAll(filepath.Dir(so), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(so, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	got := overrideIni("8.4")
	// lerd_devtools registers a zend_module_entry, so it loads with extension=.
	// zend_extension= is for the other kind and PHP refuses the module outright.
	if !strings.Contains(got, "extension="+so) {
		t.Errorf("a present extension must be loaded:\n%s", got)
	}
	if strings.Contains(got, "zend_extension="+so) {
		t.Errorf("lerd_devtools is a module, not a zend extension:\n%s", got)
	}
}

// The shared 99-xdebug.ini is container-shaped, so the host's xdebug.so and the
// loopback IDE address come from here, and only when the build shipped xdebug.
func TestOverrideLoadsXdebugOnlyWhenPresent(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	if got := overrideIni("8.5"); strings.Contains(got, "xdebug") {
		t.Errorf("no xdebug.so present, so nothing should be loaded:\n%s", got)
	}

	so := filepath.Join(ModulesDir("8.5"), "xdebug.so")
	if err := os.MkdirAll(filepath.Dir(so), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(so, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	got := overrideIni("8.5")
	for _, want := range []string{"zend_extension=" + so, "xdebug.client_host=127.0.0.1"} {
		if !strings.Contains(got, want) {
			t.Errorf("override missing %q:\n%s", want, got)
		}
	}
}

// A dev laptop leaves sites idle for hours, and pm=dynamic keeps start_servers
// workers resident per version the whole time. ondemand lets an untouched pool
// fall to zero children; the master holds the opcache shared memory, so nothing
// is re-warmed when one is forked again.
func TestFPMConfigLetsIdlePoolsFallToZero(t *testing.T) {
	got, err := FPMConfig("8.4", "/tmp/x.log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "pm = ondemand") {
		t.Errorf("want an ondemand pool, got:\n%s", got)
	}
	if !strings.Contains(got, "pm.process_idle_timeout") {
		t.Error("ondemand without an idle timeout never reaps a worker")
	}
	// ondemand ignores these, and leaving them in reads as if they applied.
	for _, dead := range []string{"pm.start_servers", "pm.min_spare_servers", "pm.max_spare_servers"} {
		if strings.Contains(got, dead) {
			t.Errorf("%s has no meaning under ondemand:\n%s", dead, got)
		}
	}
	// The ceiling still has to be there, or one site can fork without bound.
	if !strings.Contains(got, "pm.max_children") {
		t.Error("a pool with no ceiling can fork without bound")
	}
}

func stubSystemRoots(t *testing.T, bundle, keychainPEM string) {
	t.Helper()
	origBundle, origKeychain := systemCABundle, systemKeychainRoots
	systemCABundle = bundle
	systemKeychainRoots = func() []byte { return []byte(keychainPEM) }
	t.Cleanup(func() { systemCABundle, systemKeychainRoots = origBundle, origKeychain })
}

// Native PHP reads the system roots, which lack the lerd CA, so a request to
// another .test site fails with cURL error 60. The bundle must carry both, or
// pointing PHP at the lerd CA alone would break every public HTTPS call.
func TestWriteOverridesTrustsLerdCAAlongsideSystemRoots(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("CAROOT", filepath.Join(tmp, "ca"))
	system := filepath.Join(tmp, "cert.pem")
	if err := os.WriteFile(system, []byte("SYSTEM ROOTS\n"), 0644); err != nil {
		t.Fatal(err)
	}
	stubSystemRoots(t, system, "")
	if err := os.MkdirAll(filepath.Join(tmp, "ca"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "ca", "rootCA.pem"), []byte("LERD CA\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := WriteOverrides("8.4"); err != nil {
		t.Fatalf("WriteOverrides: %v", err)
	}
	bundle, err := os.ReadFile(CABundlePath())
	if err != nil {
		t.Fatalf("reading bundle: %v", err)
	}
	if string(bundle) != "SYSTEM ROOTS\nLERD CA\n" {
		t.Errorf("bundle = %q, want system roots then the lerd CA", bundle)
	}
	ini, _ := os.ReadFile(filepath.Join(OverrideDir("8.4"), "zz-native.ini"))
	for _, want := range []string{"curl.cainfo=" + CABundlePath() + "\n", "openssl.cafile=" + CABundlePath() + "\n"} {
		if !strings.Contains(string(ini), want) {
			t.Errorf("override missing %q:\n%s", want, ini)
		}
	}
}

// macOS leaves /etc/ssl/cert.pem years behind the roots it trusts itself, so a
// host on a newer root fails in PHP while every other program accepts it.
func TestWriteCABundlePrefersKeychainRoots(t *testing.T) {
	const pem = "-----BEGIN CERTIFICATE-----\nKEYCHAIN\n-----END CERTIFICATE-----\n"
	for _, tc := range []struct{ name, keychain, want string }{
		{"keychain roots", pem, pem + "LERD CA\n"},
		{"keychain unreadable", "", "STALE ROOTS\nLERD CA\n"},
		{"keychain holds no certificate", "no certificates found\n", "STALE ROOTS\nLERD CA\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_DATA_HOME", tmp)
			t.Setenv("CAROOT", tmp)
			system := filepath.Join(tmp, "cert.pem")
			if err := os.WriteFile(system, []byte("STALE ROOTS\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tmp, "rootCA.pem"), []byte("LERD CA\n"), 0644); err != nil {
				t.Fatal(err)
			}
			stubSystemRoots(t, system, tc.keychain)

			if err := writeCABundle(); err != nil {
				t.Fatalf("writeCABundle: %v", err)
			}
			if got, _ := os.ReadFile(CABundlePath()); string(got) != tc.want {
				t.Errorf("bundle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSystemKeychainRootsReadsTheMacRootStore(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the system roots keychain exists only on macOS")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(systemKeychainRoots()) {
		t.Error("no certificate read from the macOS system roots keychain")
	}
}

// Before mkcert has made a CA there is nothing to add, and naming a missing
// bundle would break public HTTPS too, so PHP keeps its own defaults.
func TestWriteOverridesLeavesCADefaultsWithoutLerdCA(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("CAROOT", filepath.Join(tmp, "missing"))

	if _, err := WriteOverrides("8.4"); err != nil {
		t.Fatalf("WriteOverrides: %v", err)
	}
	ini, _ := os.ReadFile(filepath.Join(OverrideDir("8.4"), "zz-native.ini"))
	if strings.Contains(string(ini), "cainfo") || strings.Contains(string(ini), "cafile") {
		t.Errorf("no lerd CA, so the CA settings must be left alone:\n%s", ini)
	}
	if _, err := os.Stat(CABundlePath()); !os.IsNotExist(err) {
		t.Errorf("no bundle should be written without a lerd CA, stat err = %v", err)
	}
}

// Running FPM pools keep pointing at the bundle they loaded, so a command that
// cannot see the CA must leave the bundle in place rather than pull it away.
func TestWriteOverridesKeepsBundleWhenCAGoesMissing(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("CAROOT", filepath.Join(tmp, "missing"))
	if err := os.MkdirAll(filepath.Dir(CABundlePath()), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CABundlePath(), []byte("EARLIER BUNDLE\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := WriteOverrides("8.4"); err != nil {
		t.Fatalf("WriteOverrides: %v", err)
	}
	if got, _ := os.ReadFile(CABundlePath()); string(got) != "EARLIER BUNDLE\n" {
		t.Errorf("bundle = %q, want the earlier one left in place", got)
	}
}

// Two native commands starting together both refresh the bundle; a shared
// temp name would let one rename it away from under the other.
func TestWriteCABundleSurvivesConcurrentWriters(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("CAROOT", tmp)
	system := filepath.Join(tmp, "cert.pem")
	if err := os.WriteFile(system, []byte("SYSTEM ROOTS\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "rootCA.pem"), []byte("LERD CA\n"), 0644); err != nil {
		t.Fatal(err)
	}
	stubSystemRoots(t, system, "")

	const writers = 32
	errs := make(chan error, writers)
	for range writers {
		go func() { errs <- writeCABundle() }()
	}
	for range writers {
		if err := <-errs; err != nil {
			t.Errorf("concurrent writeCABundle: %v", err)
		}
	}
}

// nginx keeps up to 8 connections per worker to a native pool, and each one
// holds a PHP worker while it is open, so a pool smaller than that starves
// requests on one nginx worker behind another's idle connections.
func TestFPMConfigFitsNginxsKeptConnections(t *testing.T) {
	got, err := FPMConfig("8.4", "/tmp/x.log")
	if err != nil {
		t.Fatal(err)
	}
	var children int
	for _, line := range strings.Split(got, "\n") {
		if v, ok := strings.CutPrefix(line, "pm.max_children = "); ok {
			children, _ = strconv.Atoi(v)
		}
	}
	if children < 8*16 {
		t.Errorf("pm.max_children = %d, want room for 8 kept connections on each of 16 nginx workers", children)
	}
}
