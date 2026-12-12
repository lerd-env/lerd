package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/services"
)

// These builder tests are platform-agnostic — they exercise pure string
// generation used on macOS in the `exec` and `container` worker modes.
// We test them here so the logic stays covered on Linux CI runs too.

func TestBuildDarwinExecWorkerService_PointsAtGuardScript(t *testing.T) {
	serviceUnit := buildDarwinExecWorkerService("/run/workers/lerd-queue-alpha.sh", "always")

	if !strings.Contains(serviceUnit, "ExecStart=/bin/sh '/run/workers/lerd-queue-alpha.sh'") {
		t.Errorf("service unit should call guard script via /bin/sh, got:\n%s", serviceUnit)
	}
	if !strings.Contains(serviceUnit, "Restart=always") {
		t.Errorf("service unit missing Restart=always")
	}
	if !strings.Contains(serviceUnit, "WantedBy=default.target") {
		t.Errorf("service unit missing default.target WantedBy")
	}
}

func TestBuildDarwinExecWorkerService_ScriptPathSurvivesTheSplit(t *testing.T) {
	// The launchd translator splits ExecStart into argv, so a guard script
	// under a data dir with a space in it has to come back as one argument.
	script := "/Users/me/My Data/lerd/workers/lerd-queue-alpha.sh"
	unit := buildDarwinExecWorkerService(script, "always")
	line := findLine(unit, "ExecStart=")
	if line == "" {
		t.Fatalf("no ExecStart= line")
	}
	args := services.SplitExecStart(strings.TrimPrefix(line, "ExecStart="))
	want := []string{"/bin/sh", script}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("ExecStart argv = %q, want %q", args, want)
	}
}

func TestBuildDarwinExecWorkerGuardScript_WrapsPodmanExec(t *testing.T) {
	pidFile := "/run/workers/lerd-queue-alpha.pid"
	podmanBin := "/opt/homebrew/bin/podman"
	container := "lerd-php84-fpm"
	sitePath := "/Users/u/alpha"
	workerCmd := "php artisan queue:work"
	runCmd := "/opt/homebrew/bin/podman exec -w /Users/u/alpha lerd-php84-fpm php artisan queue:work"

	script := buildDarwinExecWorkerGuardScript(pidFile, podmanBin, container, "lerd-queue-alpha", sitePath, workerCmd, runCmd)

	if !strings.HasPrefix(script, "#!/bin/sh") {
		t.Errorf("guard script should start with shebang, got:\n%s", script)
	}
	for _, want := range []string{pidFile, runCmd, container, sitePath, "LERD_WORKER=lerd-queue-alpha", "'php artisan queue:work'"} {
		if !strings.Contains(script, want) {
			t.Errorf("guard script missing %q:\n%s", want, script)
		}
	}
}

func TestBuildDarwinContainerWorkerUnit_UsesFPMImage(t *testing.T) {
	unit := buildDarwinContainerWorkerUnit(
		"lerd-queue-alpha",     // unitName
		"8.4",                  // phpVersion
		"/Users/u/alpha",       // sitePath
		"/Users/u/home",        // homeDir
		"/lerd/php.conf",       // phpConfFile
		"/lerd/php-user.ini",   // phpUserIniFile
		"/lerd/php-shared.ini", // phpSharedIniFile
		"php artisan queue:work",
		"always",
		false, // custom container
	)

	for _, want := range []string{
		"Image=lerd-php84-fpm:local",
		"ContainerName=lerd-queue-alpha",
		"WorkingDir=/Users/u/alpha",
		"Exec=php artisan queue:work",
		"Restart=always",
		"Volume=/lerd/php-shared.ini:/usr/local/etc/php/conf.d/95-lerd-shared.ini:ro",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("container unit missing %q:\n%s", want, unit)
		}
	}
}

func TestBuildDarwinContainerWorkerUnit_CustomContainerUsesSiteImage(t *testing.T) {
	unit := buildDarwinContainerWorkerUnit(
		"lerd-custom-alpha",
		"",
		"/Users/u/alpha",
		"/Users/u/home",
		"", "", "",
		"node worker.js",
		"always",
		true, // custom container = true, image comes from caller
	)
	if strings.Contains(unit, "lerd-php") {
		t.Errorf("custom container unit should not reference a PHP FPM image:\n%s", unit)
	}
}

func TestBuildDarwinHostWorkerService_PointsAtGuardScript(t *testing.T) {
	unit := buildDarwinHostWorkerService("/run/workers/lerd-vite-alpha.sh", "always")

	if !strings.Contains(unit, "ExecStart=/bin/sh '/run/workers/lerd-vite-alpha.sh'") {
		t.Errorf("host worker service unit should /bin/sh the guard, got:\n%s", unit)
	}
	if !strings.Contains(unit, "Restart=always") {
		t.Errorf("host worker service unit missing Restart=always")
	}
	if !strings.Contains(unit, "Description=Lerd Worker (host mode)") {
		t.Errorf("host worker service unit missing host-mode description")
	}

	line := findLine(unit, "ExecStart=")
	rhs := strings.TrimPrefix(line, "ExecStart=")
	if fields := strings.Fields(rhs); len(fields) != 2 {
		t.Errorf("ExecStart RHS must split into 2 fields for the launchd translator; got %d: %q", len(fields), rhs)
	}
}

func TestBuildDarwinHostWorkerGuardScript_WrapsFnmExec(t *testing.T) {
	fnm := "/Users/u/.local/share/lerd/bin/fnm"
	binDir := "/Users/u/.local/share/lerd/bin"
	sitePath := "/Users/u/alpha"
	command := "npm run dev"

	execPrefix := "'" + fnm + "' exec --using=22 --"
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site", execPrefix, binDir, sitePath, command, "", "", "", "", "", nil)

	if !strings.HasPrefix(script, "#!/bin/sh") {
		t.Errorf("guard script should start with shebang, got:\n%s", script)
	}
	for _, want := range []string{
		"cd '/Users/u/alpha'",
		"'/Users/u/.local/share/lerd/bin/fnm' exec --using=22",
		"-- /bin/sh -c 'npm run dev'",
		"export PATH=",
		"export LERD_WORKER='lerd-vite-site'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("guard script missing %q:\n%s", want, script)
		}
	}
}

func TestBuildDarwinHostWorkerGuardScript_EscapesSingleQuotes(t *testing.T) {
	// A worker command containing a single quote must survive the
	// '"'"' shell-escape idiom we use to keep the surrounding 'sh -c …'
	// quoting intact. Without the escape, the trailing ' would close
	// the sh -c string early and the rest of the command would parse
	// as separate shell tokens.
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site",
		"'/bin/fnm' exec --using=22 --", "/Users/u/.local/share/lerd/bin", "/site",
		`node -e 'console.log("x")'`, "", "", "", "", "", nil,
	)
	if !strings.Contains(script, `'"'"'console.log("x")'"'"'`) {
		t.Errorf("expected escaped single quotes in guard script, got:\n%s", script)
	}
}

// Vite's Inertia/Wayfinder plugin shells out to `php artisan` from inside
// `npm run dev`. lerd's BinDir holds the php/composer/laravel shims, so
// it must lead PATH for the subprocess to find them — issue #375.
func TestBuildDarwinHostWorkerGuardScript_PrependsLerdBinDirToPath(t *testing.T) {
	binDir := "/Users/u/.local/share/lerd/bin"
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site", "'/bin/fnm' exec --using=22 --", binDir, "/site", "npm run dev", "", "", "", "", "", nil)
	want := `export PATH="/Users/u/.local/share/lerd/bin:/opt/homebrew/bin:`
	if !strings.Contains(script, want) {
		t.Errorf("guard script must prepend lerd BinDir to PATH; got:\n%s", script)
	}
}

// An unmanaged system node resolved outside the guard's static PATH (nvm,
// homebrew-less installs, …) is passed through extraBinDirs and must lead
// PATH so npm resolves at launchd time — issue #1143.
func TestBuildDarwinHostWorkerGuardScript_BakesResolvedNodeDirs(t *testing.T) {
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site",
		"", "/Users/u/.local/share/lerd/bin", "/site", "npm run dev",
		"/Users/u/.nvm/versions/node/v22.9.1/bin", "", "", "", "", nil,
	)
	if !strings.Contains(script, `export PATH="/Users/u/.nvm/versions/node/v22.9.1/bin:/Users/u/.local/share/lerd/bin:`) {
		t.Errorf("guard script must lead PATH with the resolved node dir; got:\n%s", script)
	}
	if !strings.Contains(script, "exec /bin/sh -c 'npm run dev'") {
		t.Errorf("unmanaged node must run the command directly; got:\n%s", script)
	}
}

// The native php binary has no lerd ini paths compiled in, so the guard must
// hand it the same scan dirs `lerd php` uses or the worker loads no ini at all.
func TestBuildDarwinHostWorkerGuardScript_ExportsPhpIniScanDir(t *testing.T) {
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site", "", "/lerd/bin", "/site", "php artisan queue:work", "/lerd/run/native/8.5/bin", "", "", "", "/lerd/php/shared:/lerd/run/native/8.5/conf.d", []string{"LERD_SITE=acme", "LERD_INSTANCE=eu"})
	for _, want := range []string{"export PHP_INI_SCAN_DIR='/lerd/php/shared:/lerd/run/native/8.5/conf.d'\n", "export LERD_SITE='acme'\n", "export LERD_INSTANCE='eu'\n"} {
		if !strings.Contains(script, want) {
			t.Errorf("guard script must export %q; got:\n%s", want, script)
		}
	}

	plain := buildDarwinHostWorkerGuardScript("lerd-vite-site", "", "/lerd/bin", "/site", "npm run dev", "", "", "", "", "", nil)
	if strings.Contains(plain, "PHP_INI_SCAN_DIR") {
		t.Errorf("non-native guard must leave PHP_INI_SCAN_DIR alone; got:\n%s", plain)
	}
}

func findLine(body, prefix string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

func TestWorkerBuilders_ForceColour(t *testing.T) {
	t.Setenv("NO_COLOR", "") // the assertions below are the colour-on path
	unit := buildDarwinContainerWorkerUnit(
		"lerd-queue-alpha", "8.4", "/Users/u/alpha", "/Users/u/home",
		"/lerd/php.conf", "/lerd/php-user.ini", "/lerd/php-shared.ini",
		"php artisan queue:work", "always", false,
	)
	if !strings.Contains(unit, `Environment="FORCE_COLOR=1"`) {
		t.Errorf("container worker unit should force colour:\n%s", unit)
	}

	custom := buildDarwinContainerWorkerUnit(
		"lerd-custom-alpha", "", "/Users/u/alpha", "/Users/u/home",
		"", "", "", "node worker.js", "always", true,
	)
	if !strings.Contains(custom, `Environment="FORCE_COLOR=1"`) {
		t.Errorf("custom container worker unit should force colour:\n%s", custom)
	}

	guard := buildDarwinHostWorkerGuardScript("lerd-vite-site", "'/bin/fnm' exec --using=22 --", "/lerd/bin", "/site", "npm run dev", "", "", "", "", "", nil)
	if !strings.Contains(guard, "export FORCE_COLOR=1") {
		t.Errorf("host worker guard should export the colour vars:\n%s", guard)
	}

	exec := buildWorkerExecCommand("/usr/bin/podman", "/site", "acme", "lerd-queue-acme", "lerd-php84-fpm", "php artisan queue:work", nil)
	if !strings.Contains(exec, "--env=FORCE_COLOR=1") {
		t.Errorf("exec worker command should pass the colour vars:\n%s", exec)
	}
	if !strings.HasSuffix(exec, "lerd-php84-fpm php artisan queue:work") {
		t.Errorf("exec worker command should end with container and command:\n%s", exec)
	}
}

// The worker's own env has to land before the container name, or podman reads
// it as part of the command instead of as a flag.
func TestBuildWorkerExecCommand_EnvArgsPrecedeContainer(t *testing.T) {
	exec := buildWorkerExecCommand("/usr/bin/podman", "/site", "acme", "lerd-queue-acme", "lerd-php84-fpm", "php artisan queue:work",
		[]string{"--env=CHOKIDAR_INTERVAL=2000"})

	if !strings.Contains(exec, "--env=CHOKIDAR_INTERVAL=2000") {
		t.Fatalf("exec worker command should carry the env args:\n%s", exec)
	}
	if strings.Index(exec, "--env=CHOKIDAR_INTERVAL=2000") > strings.Index(exec, "lerd-php84-fpm") {
		t.Errorf("env args must come before the container name:\n%s", exec)
	}
	if !strings.HasSuffix(exec, "lerd-php84-fpm php artisan queue:work") {
		t.Errorf("exec worker command should end with container and command:\n%s", exec)
	}
}

func TestWorkerBuilders_RespectNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	guard := buildDarwinHostWorkerGuardScript("lerd-vite-site", "'/bin/fnm' exec --using=22 --", "/lerd/bin", "/site", "npm run dev", "", "", "", "", "", nil)
	if strings.Contains(guard, "FORCE_COLOR") {
		t.Errorf("NO_COLOR should suppress the colour exports:\n%s", guard)
	}
	if got := workerColorArgs(); got != "" {
		t.Errorf("workerColorArgs() = %q, want empty under NO_COLOR", got)
	}
}

// The darwin unit cache recovers a worker's working directory by reading it back
// out of the guard script, since a launchd job exposes no WorkingDirectory
// property. These pin that round trip: a builder that stops emitting the shape
// the parser reads would silently take orphan detection down with it.

func TestDarwinHostWorkerGuard_WorkingDirIsReadableBack(t *testing.T) {
	site := "/Users/u/Projects/app-feat-login"
	guard := buildDarwinHostWorkerGuardScript("lerd-vite-site", "'/bin/fnm' exec --using=22 --", "/lerd/bin", site, "npm run dev", "", "", "", "", "", nil)
	if got := services.WorkerGuardWorkingDir(guard); got != site {
		t.Errorf("WorkerGuardWorkingDir = %q, want %q\n%s", got, site, guard)
	}
}

func TestDarwinHostWorkerGuard_WorkingDirWithQuoteIsReadableBack(t *testing.T) {
	site := "/Users/u/it's/app"
	guard := buildDarwinHostWorkerGuardScript("lerd-vite-site", "", "/lerd/bin", site, "npm run dev", "", "", "", "", "", nil)
	if got := services.WorkerGuardWorkingDir(guard); got != site {
		t.Errorf("WorkerGuardWorkingDir = %q, want %q\n%s", got, site, guard)
	}
}

func TestDarwinExecWorkerGuard_WorkingDirIsReadableBack(t *testing.T) {
	site := "/Users/u/Projects/app-feat-login"
	run := buildWorkerExecCommand("/usr/bin/podman", site, "acme", "lerd-queue-acme", "lerd-php84-fpm", "php artisan queue:work", nil)
	guard := buildDarwinExecWorkerGuardScript("/run/w.pid", "/usr/bin/podman", "lerd-php84-fpm", "lerd-queue-acme", site, "php artisan queue:work", run)
	if got := services.WorkerGuardWorkingDir(guard); got != site {
		t.Errorf("WorkerGuardWorkingDir = %q, want %q\n%s", got, site, guard)
	}
}

// A container-mode worker pins no directory, and the reap line names the site
// path inside a quoted snippet. Reading that back as a working directory would
// make every such unit look like a worktree's.
func TestDarwinContainerWorkerGuard_PinsNoWorkingDir(t *testing.T) {
	site := "/Users/u/Projects/app"
	guard := buildDarwinExecWorkerGuardScript("/run/w.pid", "/usr/bin/podman", "lerd-php84-fpm", "lerd-queue-acme", site, "php artisan queue:work",
		"/usr/bin/podman start -a lerd-queue-app")
	if got := services.WorkerGuardWorkingDir(guard); got != "" {
		t.Errorf("WorkerGuardWorkingDir = %q, want empty for a guard that pins no directory\n%s", got, guard)
	}
}

// A worker's debug rows are attributed to a site by LERD_SITE. The Linux unit
// has always passed it and the exec path did not, so every job a macOS worker
// ran was reported site-less and filtered out of that site's debug view.
func TestBuildWorkerExecCommand_CarriesTheSiteName(t *testing.T) {
	exec := buildWorkerExecCommand("/usr/bin/podman", "/site", "acme", "lerd-queue-acme", "lerd-php84-fpm", "php artisan queue:work", nil)

	if !strings.Contains(exec, `--env=LERD_SITE='acme'`) {
		t.Fatalf("exec worker command should pass the site name:\n%s", exec)
	}
	// The guard and the reap find the worker by this tag, not by its command.
	if i := strings.Index(exec, `--env=LERD_WORKER='lerd-queue-acme'`); i < 0 || i > strings.Index(exec, "lerd-php84-fpm") {
		t.Errorf("exec worker command should tag the worker before the container name:\n%s", exec)
	}
	if strings.Index(exec, "LERD_SITE") > strings.Index(exec, "lerd-php84-fpm") {
		t.Errorf("the site env must come before the container name:\n%s", exec)
	}
}

// The name lands in a generated shell script, so one with a space is one
// argument, not a command that ends early.
func TestBuildWorkerExecCommand_QuotesASiteNameWithASpace(t *testing.T) {
	exec := buildWorkerExecCommand("/usr/bin/podman", "/site", "my app", "lerd-queue-my-app", "lerd-php84-fpm", "php artisan queue:work", nil)

	if !strings.Contains(exec, `--env=LERD_SITE='my app'`) {
		t.Errorf("a site name with a space should be quoted:\n%s", exec)
	}
}

// Language toolchain dirs follow lerd's shims so a mise or asdf php never wins,
// and fallback dirs follow the system ones, as go.dev says to add them.
func TestBuildDarwinHostWorkerGuardScript_toolAndFallbackDirs(t *testing.T) {
	script := buildDarwinHostWorkerGuardScript("lerd-vite-site", "", "/lerd/bin", "/site", "go run .", "", "/u/.local/share/mise/shims", "/usr/local/go/bin:/u/go/bin", "", "", nil)
	want := `export PATH="/lerd/bin:/u/.local/share/mise/shims:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/local/go/bin:/u/go/bin:$PATH"`
	if !strings.Contains(script, want) {
		t.Errorf("guard script PATH: want %s, got:\n%s", want, script)
	}
}
