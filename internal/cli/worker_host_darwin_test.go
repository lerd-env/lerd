//go:build darwin

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// trackingHostMgr captures the (name, content) WriteServiceUnit was
// called with so writeWorkerHostUnit's wiring through services.Mgr can
// be asserted without going through the real launchd translator.
type trackingHostMgr struct {
	stopTrackingMgr
	mu       sync.Mutex
	unitName string
	unitBody string
	called   bool
}

func (m *trackingHostMgr) WriteServiceUnit(name, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unitName = name
	m.unitBody = content
	m.called = true
	return nil
}

// trackingRunnerWrite captures what writeWorkerHostUnit hands the runner.
type trackingRunnerWrite struct {
	unitName, unitBody string
	called             bool
}

func swapRunnerWrite(t *testing.T, err error) *trackingRunnerWrite {
	t.Helper()
	tr := &trackingRunnerWrite{}
	prev := writeRunnerUnit
	writeRunnerUnit = func(name, content string) error {
		tr.unitName, tr.unitBody, tr.called = name, content, true
		return err
	}
	t.Cleanup(func() { writeRunnerUnit = prev })
	return tr
}

// withTempXDGAndBin points HOME and XDG dirs at a tempdir and seeds empty fnm
// and node binaries in BinDir, so lerdManagesNode() is true and the guard
// pins Node via fnm. Returns the tempdir.
func withTempXDGAndBin(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	_ = os.MkdirAll(config.BinDir(), 0755)
	_ = os.WriteFile(filepath.Join(config.BinDir(), "fnm"), []byte("#!/bin/sh\nexit 0\n"), 0755)
	_ = os.WriteFile(filepath.Join(config.BinDir(), "node"), []byte("#!/bin/sh\nexit 0\n"), 0755)
	return tmp
}

// TestWriteWorkerHostUnit_writesGuardAndServiceUnit pins the end-to-end
// wiring of the host worker pipeline on macOS. The guard script lands
// at run/workers/<unit>.sh with the correct shebang, cd, and fnm exec
// line; services.Mgr.WriteServiceUnit is invoked with the matching
// systemd-style service body; DaemonReloadFn fires once.
func TestWriteWorkerHostUnit_writesGuardAndServiceUnit(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	mgr := swapRunnerWrite(t, nil)
	reloadCalls := swapDaemonReload(t)

	// Fake a node version pin so resolveNodeVersionForHostWorker is
	// deterministic without depending on the real detector. The
	// detector extracts the major from .nvmrc (22.16.0 → "22"), so
	// that's what should land in the guard script.
	sitePath := filepath.Join(tmp, "site")
	if err := os.MkdirAll(sitePath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sitePath, ".nvmrc"), []byte("22.16.0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	changed, err := writeWorkerHostUnit("lerd-vite-mysite", sitePath, "npm run dev", "always", "")
	if err != nil {
		t.Fatalf("writeWorkerHostUnit: %v", err)
	}
	if !changed {
		t.Errorf("expected changed=true on first write")
	}

	// Guard script written + readable + correctly shaped.
	scriptPath := filepath.Join(config.RunDir(), "workers", "lerd-vite-mysite.sh")
	body, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("reading guard script: %v", err)
	}
	bodyStr := string(body)
	for _, want := range []string{
		"#!/bin/sh",
		"cd '" + sitePath + "'",
		filepath.Join(config.BinDir(), "fnm"),
		// Quoted: the prefix is a line of a generated shell script, so the
		// version has to arrive as an argument rather than as shell syntax.
		"exec --using='22'",
		"-- /bin/sh -c 'npm run dev'",
	} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("guard script missing %q:\n%s", want, bodyStr)
		}
	}

	// Script must be executable (launchd's /bin/sh ExecStart needs it).
	info, _ := os.Stat(scriptPath)
	if info.Mode()&0111 == 0 {
		t.Errorf("guard script not executable: %v", info.Mode())
	}

	// The runner got the unit name and a systemd-style body whose ExecStart
	// points at our guard script.
	if !mgr.called {
		t.Fatalf("writeRunnerUnit was not called")
	}
	if mgr.unitName != "lerd-vite-mysite" {
		t.Errorf("unit name = %q, want lerd-vite-mysite", mgr.unitName)
	}
	if !strings.Contains(mgr.unitBody, "ExecStart=/bin/sh '"+scriptPath+"'") {
		t.Errorf("service unit ExecStart missing or wrong:\n%s", mgr.unitBody)
	}
	if !strings.Contains(mgr.unitBody, "Restart=always") {
		t.Errorf("service unit Restart not threaded through:\n%s", mgr.unitBody)
	}

	if *reloadCalls != 1 {
		t.Errorf("DaemonReloadFn called %d times, want 1", *reloadCalls)
	}
}

// A failed runner unit write must surface, or the caller believes the worker
// is in place while nothing will ever start it.
func TestWriteWorkerHostUnit_servicesMgrErrorPropagates(t *testing.T) {
	withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapRunnerWrite(t, errFake)
	swapDaemonReload(t)

	_, err := writeWorkerHostUnit("lerd-vite-mysite", "/site", "npm run dev", "always", "")
	if err == nil {
		t.Fatalf("expected error from writeRunnerUnit; got nil")
	}
}

// TestResolveNodeVersionForHostWorker_cascade pins the version
// resolution order: detector → config.Node.DefaultVersion → fallback.
func TestResolveNodeVersionForHostWorker_cascade(t *testing.T) {
	t.Run("detector wins when .nvmrc exists", func(t *testing.T) {
		tmp := withTempXDGAndBin(t)
		site := filepath.Join(tmp, "site")
		_ = os.MkdirAll(site, 0755)
		_ = os.WriteFile(filepath.Join(site, ".nvmrc"), []byte("20.11.0\n"), 0644)

		// Detector extracts the major from .nvmrc semver strings, so
		// "20.11.0" becomes "20". The host-worker resolver returns
		// whatever the detector emits.
		if got := resolveNodeVersionForHostWorker(site); got != "20" {
			t.Errorf("got %q, want 20", got)
		}
	})

	t.Run("config default when no project hint", func(t *testing.T) {
		tmp := withTempXDGAndBin(t)
		site := filepath.Join(tmp, "site")
		_ = os.MkdirAll(site, 0755)
		// No .nvmrc, no package.json engines.

		cfg, _ := config.LoadGlobal()
		cfg.Node.DefaultVersion = "21"
		if err := config.SaveGlobal(cfg); err != nil {
			t.Fatal(err)
		}

		if got := resolveNodeVersionForHostWorker(site); got != "21" {
			t.Errorf("got %q, want 21 (cfg.Node.DefaultVersion)", got)
		}
	})

	t.Run("hardcoded fallback when nothing else is set", func(t *testing.T) {
		tmp := withTempXDGAndBin(t)
		site := filepath.Join(tmp, "site")
		_ = os.MkdirAll(site, 0755)
		// cfg.Node.DefaultVersion left empty.
		cfg, _ := config.LoadGlobal()
		cfg.Node.DefaultVersion = ""
		_ = config.SaveGlobal(cfg)

		if got := resolveNodeVersionForHostWorker(site); got != defaultMacOSNodeVersion {
			t.Errorf("got %q, want %q", got, defaultMacOSNodeVersion)
		}
	})
}

// errorMgr forces WriteServiceUnit to fail.
type errorMgr struct {
	stopTrackingMgr
	writeErr error
}

func (m *errorMgr) WriteServiceUnit(string, string) error { return m.writeErr }

var errFake = errFakeWriter("fake-write-failure")

type errFakeWriter string

func (e errFakeWriter) Error() string { return string(e) }

// silence linter — services package import is reachable through swapMgr.
var _ services.ServiceManager = (*trackingHostMgr)(nil)

// A host worker that launches a process tree (npm → electron-vite → Electron)
// leaves the grandchildren alive when launchd signals only the job leader, so
// the guard records its own pid as the group leader and the stop path gets a
// reap sidecar that tears the whole group down.
func TestWriteWorkerHostUnit_writesProcessGroupReap(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)

	sitePath := filepath.Join(tmp, "site")
	if err := os.MkdirAll(sitePath, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeWorkerHostUnit("lerd-native-mysite", sitePath, "php artisan native:serve", "on-failure", ""); err != nil {
		t.Fatalf("writeWorkerHostUnit: %v", err)
	}

	workersDir := filepath.Join(config.RunDir(), "workers")
	pidFile := filepath.Join(workersDir, "lerd-native-mysite.pid")

	guard, err := os.ReadFile(filepath.Join(workersDir, "lerd-native-mysite.sh"))
	if err != nil {
		t.Fatalf("reading guard script: %v", err)
	}
	if !strings.Contains(string(guard), "echo $$ > '"+pidFile+"'") {
		t.Errorf("guard script must record its pid at %s:\n%s", pidFile, guard)
	}

	reap, err := os.ReadFile(filepath.Join(workersDir, "lerd-native-mysite.reap"))
	if err != nil {
		t.Fatalf("reading reap sidecar: %v", err)
	}
	for _, want := range []string{"'" + pidFile + "'", `kill -TERM -"$pg"`, `kill -KILL -"$pg"`} {
		if !strings.Contains(string(reap), want) {
			t.Errorf("reap sidecar missing %q:\n%s", want, reap)
		}
	}
}

// A native site's worker runs the native php on the host, which loads no ini
// files unless PHP_INI_SCAN_DIR points at lerd's conf.d set, so the CA bundle,
// mail and dumps settings would all be missing from queued jobs.
func TestWriteWorkerHostUnit_nativePHPGetsIniScanDir(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)

	sitePath := filepath.Join(tmp, "site")
	if err := os.MkdirAll(sitePath, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeWorkerHostUnit("lerd-queue-mysite", sitePath, "php artisan queue:work", "always", "8.5"); err != nil {
		t.Fatalf("writeWorkerHostUnit: %v", err)
	}

	guard, err := os.ReadFile(filepath.Join(config.RunDir(), "workers", "lerd-queue-mysite.sh"))
	if err != nil {
		t.Fatalf("reading guard script: %v", err)
	}
	for _, want := range []string{
		`export PATH="` + nativephp.ShimDir("8.5") + ":",
		"export PHP_INI_SCAN_DIR=" + podman.ShellQuote(nativephp.IniScanDir("8.5")) + "\n",
	} {
		if !strings.Contains(string(guard), want) {
			t.Errorf("guard script missing %q:\n%s", want, guard)
		}
	}
}

// A Rust site runs `cargo run`, which rustup installs into ~/.cargo/bin, a dir
// the guard script's PATH would otherwise miss.
func TestWriteWorkerHostUnit_rustAddsCargoBin(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)
	t.Setenv("PATH", t.TempDir())
	writeFiles(t, tmp, ".cargo/bin/cargo")
	sitePath := filepath.Join(tmp, "site")
	writeFiles(t, sitePath, "Cargo.toml")

	if _, err := writeWorkerHostUnit("lerd-app-rusty", sitePath, "cargo run", "always", ""); err != nil {
		t.Fatalf("writeWorkerHostUnit: %v", err)
	}
	guard, err := os.ReadFile(filepath.Join(config.RunDir(), "workers", "lerd-app-rusty.sh"))
	if err != nil {
		t.Fatalf("reading guard script: %v", err)
	}
	if want := `export PATH="` + config.BinDir() + ":" + filepath.Join(tmp, ".cargo", "bin") + ":"; !strings.Contains(string(guard), want) {
		t.Errorf("guard script missing %q:\n%s", want, guard)
	}
}

// A dev server's guard script writes its generated config back before the tool
// starts, so a restart after npm ci deleted it does not fail.
func TestWriteWorkerHostUnit_restoresDevServerFilesBeforeStart(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)

	sitePath := filepath.Join(tmp, "site")
	if err := os.MkdirAll(filepath.Join(sitePath, "node_modules", "vite"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeWorkerHostUnit("lerd-vite-mysite", sitePath, "npm run dev", "always", ""); err != nil {
		t.Fatalf("writeWorkerHostUnit: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(config.RunDir(), "workers", "lerd-vite-mysite.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "dev-server-files") {
		t.Errorf("guard script does not restore the dev server files:\n%s", body)
	}
}

// A worktree's worker reaches the writer under its "site/worktree" display name,
// which is no registered site, and must still run natively when the site does.
func TestWriteWorkerUnitFile_nativeWorktreeWorkerRunsOnHost(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)
	runner := swapRunnerWrite(t, nil)

	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(tmp, "shipnitro")
	wtPath := filepath.Join(tmp, "shipnitro-develop")
	for _, p := range []string{mainPath, wtPath} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "shipnitro", Domains: []string{"shipnitro.test"}, Path: mainPath, PHPVersion: "8.4"}); err != nil {
		t.Fatal(err)
	}

	unit, display := workerNames("shipnitro", wtPath, "horizon")
	if _, err := writeWorkerUnitFile(unit, "Horizon", display, wtPath, "", "8.4", "php artisan horizon", "always", "", "lerd-php84-fpm", "", false); err != nil {
		t.Fatalf("writeWorkerUnitFile: %v", err)
	}

	guard, err := os.ReadFile(filepath.Join(config.RunDir(), "workers", unit+".sh"))
	if err != nil {
		t.Fatalf("reading guard script: %v", err)
	}
	if !strings.Contains(string(guard), nativephp.ShimDir("8.4")) {
		t.Errorf("worktree worker does not run native php:\n%s", guard)
	}
	if strings.Contains(runner.unitBody+string(guard), "lerd-php84-fpm") {
		t.Errorf("worktree worker still execs into the FPM container:\n%s\n%s", runner.unitBody, guard)
	}
}

// A native instance's worker names its site and instance to PHP, which picks
// that instance's values by them, as the exec-mode worker's --env flags do.
func TestWriteWorkerUnitFile_nativeInstanceWorkerNamesItsInstance(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)
	swapRunnerWrite(t, nil)

	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	sitePath := filepath.Join(tmp, "acme")
	if err := os.MkdirAll(sitePath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sitePath, ".lerd.yaml"), []byte("instances:\n  eu: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: sitePath, PHPVersion: "8.4"}); err != nil {
		t.Fatal(err)
	}
	unit := config.InstanceWorkerUnit("queue", "acme", "eu")
	if _, err := writeWorkerUnitFile(unit, "Queue", "acme", sitePath, "eu", "8.4", `echo "$LERD_SITE $LERD_INSTANCE" > got`, "always", "", "lerd-php84-fpm", "", false); err != nil {
		t.Fatalf("writeWorkerUnitFile: %v", err)
	}
	if out, err := exec.Command("/bin/sh", filepath.Join(config.RunDir(), "workers", unit+".sh")).CombinedOutput(); err != nil {
		t.Fatalf("running the guard: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(sitePath, "got"))
	if err != nil || string(got) != "acme eu\n" {
		t.Errorf("the worker saw %q, %v; want acme and eu", got, err)
	}
}

// A native instance worker in a worktree names the parent site and the
// worktree's branch, so it loads that worktree's values and not the main
// checkout's, which point at the main checkout's database.
func TestWriteWorkerUnitFile_nativeWorktreeInstanceWorkerNamesItsBranch(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	swapMgr(t, &trackingHostMgr{})
	swapDaemonReload(t)
	swapRunnerWrite(t, nil)

	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	app, wt := filepath.Join(root, "acme"), filepath.Join(root, "acme-feat")
	if err := os.MkdirAll(app, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, ".lerd.yaml"), []byte("instances:\n  eu: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "add", ".lerd.yaml"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "init"},
		{"worktree", "add", "-q", "-b", "feat", wt},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = app
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: app, PHPVersion: "8.4"}); err != nil {
		t.Fatal(err)
	}
	unit := config.InstanceWorkerUnit("queue", "acme", "eu")
	if _, err := writeWorkerUnitFile(unit, "Queue", "acme/acme-feat", wt, "eu", "8.4", `echo "$LERD_SITE $LERD_INSTANCE $LERD_BRANCH" > got`, "always", "", "lerd-php84-fpm", "", false); err != nil {
		t.Fatalf("writeWorkerUnitFile: %v", err)
	}
	if out, err := exec.Command("/bin/sh", filepath.Join(config.RunDir(), "workers", unit+".sh")).CombinedOutput(); err != nil {
		t.Fatalf("running the guard: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(wt, "got"))
	if err != nil || string(got) != "acme eu feat\n" {
		t.Errorf("the worker saw %q, %v; want acme eu feat", got, err)
	}
}
