//go:build linux

package cli

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestWriteHostWorkerUnitFile_useFnmExec(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	// node shim present => lerd manages Node, so host workers route through fnm.
	os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh"), 0755)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, ".node-version"), []byte("20"), 0644)

	changed, err := writeWorkerUnitFile(
		"lerd-vite-mysite", "Vite", "mysite",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	)
	if err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}
	if !changed {
		t.Error("first write reported changed=false, want true")
	}

	unitPath := filepath.Join(tmp, "systemd", "user", "lerd-vite-mysite.service")
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)

	if strings.Contains(unit, "podman") {
		t.Error("host worker must not use podman exec")
	}
	if !strings.Contains(unit, "fnm") {
		t.Error("host worker must use fnm exec")
	}
	// Quoted, and quoted again for the surrounding sh -c: the version comes from
	// the repository, so it has to reach fnm as an argument rather than as shell
	// syntax the unit would execute.
	if !strings.Contains(unit, `--using='"'"'20'"'"'`) {
		t.Errorf("expected a quoted --using=20 from .node-version, got:\n%s", unit)
	}
	if !strings.Contains(unit, "WorkingDirectory=") {
		t.Error("host worker must set WorkingDirectory")
	}
	if !strings.Contains(unit, "npm run dev") {
		t.Error("host worker must include the command")
	}
	if !strings.Contains(unit, "Restart=on-failure") {
		t.Error("host worker must respect restart policy")
	}
	if strings.Contains(unit, "BindsTo=") {
		t.Error("host worker must not bind to FPM container")
	}
	// Boot ordering: host tools like Vite run wayfinder (php artisan) at
	// startup and crash if the FPM container isn't up yet. After+Wants
	// orders Vite behind FPM and pulls it up, without BindsTo's teardown.
	if !strings.Contains(unit, "After=network.target lerd-php84-fpm.service") {
		t.Errorf("host worker must order after the FPM unit; got:\n%s", unit)
	}
	if !strings.Contains(unit, "Wants=lerd-php84-fpm.service") {
		t.Errorf("host worker must pull up the FPM unit at boot; got:\n%s", unit)
	}
	// What the worker's shims start in the container is found by this tag.
	if !strings.Contains(unit, "Environment=LERD_WORKER=lerd-vite-mysite\n") {
		t.Errorf("host worker must tag its processes with its unit; got:\n%s", unit)
	}
}

// A bun project (bun.lockb present, bun installed at ~/.bun/bin) must run its
// Vite worker through bun directly, rewriting `npm run dev` to `bun run dev`,
// with the bun bin dir on PATH and no fnm wrapping.
func TestWriteHostWorkerUnitFile_useBun(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	home := t.TempDir()
	t.Setenv("HOME", home)
	bunBinDir := filepath.Join(home, ".bun", "bin")
	os.MkdirAll(bunBinDir, 0755)
	os.WriteFile(filepath.Join(bunBinDir, "bun"), []byte("#!/bin/sh"), 0755)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "bun.lockb"), []byte("x"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-vite-bunsite", "Vite", "bunsite",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-bunsite.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)

	if !strings.Contains(unit, "bun run dev") {
		t.Errorf("bun project must rewrite npm to bun; got:\n%s", unit)
	}
	if strings.Contains(unit, "fnm") {
		t.Errorf("bun project must not use fnm; got:\n%s", unit)
	}
	if !strings.Contains(unit, bunBinDir) {
		t.Errorf("bun bin dir must be on PATH; got:\n%s", unit)
	}
}

// When lerd is NOT managing Node (no node shim) and there is no system Node on
// PATH, but bun is installed, an npm project's Vite worker falls back to bun
// (the node:unmanage path) instead of a dead `fnm exec`.
func TestWriteHostWorkerUnitFile_bunFallbackWhenNodeUnmanaged(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	home := t.TempDir()
	t.Setenv("HOME", home)
	bunBinDir := filepath.Join(home, ".bun", "bin")
	os.MkdirAll(bunBinDir, 0755)
	os.WriteFile(filepath.Join(bunBinDir, "bun"), []byte("#!/bin/sh"), 0755)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	// No node shim => Node unmanaged. Pin PATH to a dir without `node` so the
	// system-node probe fails and the bun fallback fires deterministically.
	t.Setenv("PATH", binDir)

	// npm project (package.json, no bun.lockb): not a bun project by detection.
	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "package.json"), []byte("{}"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-vite-npmsite", "Vite", "npmsite",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-npmsite.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)
	if !strings.Contains(unit, "bun run dev") {
		t.Errorf("unmanaged Node + bun should fall back to bun run dev; got:\n%s", unit)
	}
	if strings.Contains(unit, "fnm") {
		t.Errorf("fallback must not reference fnm; got:\n%s", unit)
	}
}

// When lerd is NOT managing Node and the user's node/npm live somewhere the
// unit's rebuilt PATH doesn't cover (nvm, snap, a self-installed fnm, …), the
// generator must resolve where they actually are and bake that dir into the
// unit's PATH instead of leaving `npm` unresolvable — issue #1143.
func TestWriteHostWorkerUnitFile_unmanagedNodeBakesResolvedDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	// No node shim => Node unmanaged.

	nodeDir := filepath.Join(tmp, "nodebin")
	os.MkdirAll(nodeDir, 0755)
	os.WriteFile(filepath.Join(nodeDir, "node"), []byte("#!/bin/sh"), 0755)
	os.WriteFile(filepath.Join(nodeDir, "npm"), []byte("#!/bin/sh"), 0755)
	t.Setenv("PATH", binDir+":"+nodeDir)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "package.json"), []byte("{}"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-vite-sysnode", "Vite", "sysnode",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-sysnode.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)
	if !strings.Contains(unit, "Environment=PATH="+nodeDir+":") {
		t.Errorf("unit PATH must lead with the resolved node dir; got:\n%s", unit)
	}
	if strings.Contains(unit, "fnm") {
		t.Errorf("unmanaged Node must not route through fnm; got:\n%s", unit)
	}
	if !strings.Contains(unit, "npm run dev") {
		t.Errorf("command must run unrewritten; got:\n%s", unit)
	}
}

// A Rust host-proxy site runs `cargo run`, which rustup installs into
// ~/.cargo/bin, a dir the unit's fixed PATH would otherwise miss.
func TestWriteHostWorkerUnitFile_rustAddsCargoBin(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	// An empty PATH keeps a bun or node on the test host out of the unit's PATH.
	t.Setenv("PATH", t.TempDir())
	cargoBin := filepath.Join(home, ".cargo", "bin")
	writeFiles(t, home, ".cargo/bin/cargo")
	sitePath := t.TempDir()
	writeFiles(t, sitePath, "Cargo.toml")

	if _, err := writeWorkerUnitFile(
		"lerd-app-rusty", "App", "rusty",
		sitePath, "", "", "cargo run",
		"always", "", "", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-app-rusty.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	if unit := string(data); !strings.Contains(unit, "Environment=PATH="+config.BinDir()+":"+cargoBin+":") {
		t.Errorf("unit PATH must carry ~/.cargo/bin right after lerd's shims; got:\n%s", unit)
	}
}

// mise and asdf shim dirs hold a shim for every tool they manage, php included,
// so they must not get ahead of lerd's shims for a site that also has, say, a
// requirements.txt. Go's installer dirs go last, as go.dev says to add them.
func TestWriteHostWorkerUnitFile_toolDirsFollowLerdShims(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	writeFiles(t, home, ".local/share/mise/shims/php", "go/bin/air")
	sitePath := t.TempDir()
	writeFiles(t, sitePath, "requirements.txt", "go.mod")

	if _, err := writeWorkerUnitFile(
		"lerd-app-mixed", "App", "mixed",
		sitePath, "", "", "go run .",
		"always", "", "", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-app-mixed.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)
	mise := filepath.Join(home, ".local", "share", "mise", "shims")
	if !strings.Contains(unit, "Environment=PATH="+config.BinDir()+":"+mise+":") {
		t.Errorf("mise shims must follow lerd's shims; got:\n%s", unit)
	}
	if !strings.Contains(unit, ":/usr/bin:/bin:") || !strings.Contains(unit, ":"+filepath.Join(home, "go", "bin")+"\n") {
		t.Errorf("~/go/bin must come after the system dirs; got:\n%s", unit)
	}
}

// NixOS has no bash in /usr/bin or /bin, so npm's `env bash` shebang fails
// unless the unit's fixed PATH also carries the NixOS profiles.
func TestWriteHostWorkerUnitFile_nixosProfiles(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Skipf("no current user: %v", err)
	}
	for _, nixos := range []bool{true, false} {
		t.Run(fmt.Sprintf("nixos=%v", nixos), func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", tmp)
			t.Setenv("XDG_DATA_HOME", tmp)
			t.Setenv("PATH", t.TempDir())
			root := t.TempDir()
			old := hostRoot
			hostRoot = root
			t.Cleanup(func() { hostRoot = old })
			want := ":/usr/bin:/bin\n"
			if nixos {
				writeFiles(t, root, "etc/profiles/per-user/"+u.Username+"/bin/npm", "run/current-system/sw/bin/bash")
				want = ":/usr/bin:/bin:" + filepath.Join(root, "etc/profiles/per-user", u.Username, "bin") +
					":" + filepath.Join(root, "run/current-system/sw/bin") + "\n"
			}

			if _, err := writeHostWorkerUnitFile("lerd-app-mysite", "App", "mysite", t.TempDir(), "true", "on-failure", "", ""); err != nil {
				t.Fatalf("writeHostWorkerUnitFile: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-app-mysite.service"))
			if err != nil {
				t.Fatalf("read unit: %v", err)
			}
			if unit := string(data); !strings.Contains(unit, want) {
				t.Errorf("unit PATH must end with %q; got:\n%s", want, unit)
			}
		})
	}
}

// With Node unmanaged, no bun, and nothing resolvable anywhere, writing the
// unit must fail instead of producing a unit that crash-loops on
// `npm: command not found` — issue #1143.
func TestWriteHostWorkerUnitFile_unmanagedNoNodeHoldsBack(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	t.Setenv("PATH", binDir)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "package.json"), []byte("{}"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-vite-nonode", "Vite", "nonode",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err == nil {
		t.Fatal("want an error when no Node is resolvable, got nil")
	}
	if _, err := os.Stat(filepath.Join(tmp, "systemd", "user", "lerd-vite-nonode.service")); err == nil {
		t.Error("unit file must not be written when no Node is resolvable")
	}
}

// A host-proxy command that doesn't touch the Node toolchain must keep running
// directly even when the repo carries a package.json and no Node is around.
func TestWriteHostWorkerUnitFile_unmanagedNoNodeNonNodeCommandRuns(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	t.Setenv("PATH", binDir)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "package.json"), []byte("{}"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-app-gosite", "Dev Server", "gosite",
		sitePath, "", "", "./server --port 8000",
		"always", "", "", "", true,
	); err != nil {
		t.Fatalf("non-Node command must still write its unit: %v", err)
	}
}

// A host-proxy site in a non-Node language (no package.json / .nvmrc /
// .node-version) must run its command directly, not through fnm, so it doesn't
// depend on Node being installed.
func TestWriteHostWorkerUnitFile_nonNodeRunsDirectly(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)

	// A Python project: no Node markers at all.
	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "manage.py"), []byte("# django"), 0644)

	if _, err := writeWorkerUnitFile(
		"lerd-app-pysite", "Dev Server", "pysite",
		sitePath, "", "", "python manage.py runserver 0.0.0.0:8000",
		"always", "", "", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}

	unit, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-app-pysite.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	s := string(unit)
	if strings.Contains(s, "fnm") {
		t.Errorf("non-Node host worker must not route through fnm:\n%s", s)
	}
	if !strings.Contains(s, "python manage.py runserver") {
		t.Errorf("command missing from unit:\n%s", s)
	}
	if !strings.Contains(s, "/bin/sh -c") {
		t.Errorf("command should still be wrapped in /bin/sh -c:\n%s", s)
	}
}

func TestWriteWorkerUnitFile_hostFalse_usesPodman(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	changed, err := writeWorkerUnitFile(
		"lerd-horizon-mysite", "Horizon", "mysite",
		"/srv/mysite", "", "8.4", "php artisan horizon",
		"always", "", "lerd-php84-fpm", "", false,
	)
	if err != nil {
		t.Fatalf("writeWorkerUnitFile (container): %v", err)
	}
	if !changed {
		t.Error("first write reported changed=false")
	}

	unitPath := filepath.Join(tmp, "systemd", "user", "lerd-horizon-mysite.service")
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)

	if !strings.Contains(unit, "podman") {
		t.Error("container worker must use podman exec")
	}
	if !strings.Contains(unit, "BindsTo=lerd-php84-fpm.service") {
		t.Error("container worker must bind to FPM unit")
	}
	// A host worker's stop finds what it left in the container by tag, and must
	// not take this one, whose command may start with the same words.
	if !strings.Contains(unit, "--env=LERD_SITE=mysite --env=LERD_WORKER=lerd-horizon-mysite ") {
		t.Errorf("container worker must tag its exec with its unit:\n%s", unit)
	}
}

// TestWriteHostWorkerUnitFile_shellCommandPreserved pins the fix for the
// raw-ExecStart bug: framework worker commands containing shell
// metacharacters (&&, |, env-var expansion, redirects) must be wrapped in
// /bin/sh -c so systemd's argv-style splitting doesn't pass them as
// literal arguments to fnm. Without the wrap, "npm run build && npm run
// preview" would invoke fnm with "&&" as an argument and silently fail.
func TestWriteHostWorkerUnitFile_shellCommandPreserved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	// node shim present => lerd manages Node, so host workers route through fnm.
	os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh"), 0755)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, ".node-version"), []byte("20"), 0644)

	cases := []struct {
		name    string
		command string
		want    string
	}{
		{
			name:    "simple command works as before",
			command: "npm run dev",
			want:    "npm run dev",
		},
		{
			name:    "command with && passes through to shell",
			command: "npm run build && npm run preview",
			want:    "npm run build && npm run preview",
		},
		{
			name:    "command with pipe",
			command: "tail -f log | grep error",
			want:    "tail -f log | grep error",
		},
		{
			name:    "command with single quote escapes safely",
			command: "echo 'hello world'",
			want:    "echo",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			os.RemoveAll(filepath.Join(tmp, "systemd"))
			_, err := writeWorkerUnitFile(
				"lerd-vite-shellcase", "Test", "shellcase",
				sitePath, "", "8.4", c.command,
				"on-failure", "", "lerd-php84-fpm", "", true,
			)
			if err != nil {
				t.Fatalf("writeWorkerUnitFile: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-shellcase.service"))
			if err != nil {
				t.Fatalf("read unit: %v", err)
			}
			unit := string(data)
			// ExecStart must invoke /bin/sh -c with the raw command so
			// shell metacharacters work. Verify the wrapper presence
			// and that the command substring survives.
			if !strings.Contains(unit, "/bin/sh -c") && !strings.Contains(unit, "/bin/sh' -c") {
				t.Errorf("ExecStart should wrap in /bin/sh -c for shell parsing; got:\n%s", unit)
			}
			if !strings.Contains(unit, c.want) {
				t.Errorf("command substring %q missing from unit:\n%s", c.want, unit)
			}
		})
	}
}

// Vite's Inertia/Wayfinder plugin shells out to `php artisan` from
// inside `npm run dev`. lerd's BinDir holds the php shim, so the host
// worker's PATH must lead with BinDir — issue #375.
func TestWriteHostWorkerUnitFile_pathLeadsWithLerdBinDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)
	// node shim present => lerd manages Node, so host workers route through fnm.
	os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh"), 0755)

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, ".node-version"), []byte("20"), 0644)

	_, err := writeWorkerUnitFile(
		"lerd-vite-mysite", "Vite", "mysite",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	)
	if err != nil {
		t.Fatalf("writeWorkerUnitFile: %v", err)
	}

	unitPath := filepath.Join(tmp, "systemd", "user", "lerd-vite-mysite.service")
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)
	want := "Environment=PATH=" + config.BinDir() + ":"
	if !strings.Contains(unit, want) {
		t.Errorf("host worker unit must prepend lerd BinDir to PATH; got:\n%s", unit)
	}
}

func TestWorkerStartForSite_worktreeUnitNaming(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	// Register a site so FindSite works
	sitePath := t.TempDir()
	reg := &config.SiteRegistry{Sites: []config.Site{{Name: "mysite", Domains: []string{"mysite.test"}, Path: sitePath}}}
	if err := config.SaveSites(reg); err != nil {
		t.Fatalf("SaveSites: %v", err)
	}

	// Create a worktree path different from site path
	wtPath := t.TempDir()
	os.WriteFile(filepath.Join(wtPath, ".node-version"), []byte("20"), 0644)

	binDir := filepath.Join(tmp, "lerd", "bin")
	os.MkdirAll(binDir, 0755)
	os.WriteFile(filepath.Join(binDir, "fnm"), []byte("#!/bin/sh"), 0755)

	w := config.FrameworkWorker{
		Label:   "Vite",
		Command: "npm run dev",
		Restart: "on-failure",
		Host:    true,
	}

	err := WorkerStartForSite("mysite", wtPath, "8.4", "vite", w, false)
	// Will fail to start the unit (no real systemd), but unit file should be written
	// with per-worktree naming
	_ = err

	systemdDir := filepath.Join(tmp, "systemd", "user")
	entries, _ := os.ReadDir(systemdDir)
	var found bool
	for _, e := range entries {
		if strings.Contains(e.Name(), "lerd-vite-mysite-") && strings.HasSuffix(e.Name(), ".service") {
			found = true
			break
		}
	}
	if !found {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("expected per-worktree unit name lerd-vite-mysite-<dir>, got: %v", names)
	}
}

// systemd expands $VAR and %-specifiers inside ExecStart before sh sees the
// line, so the nvm prelude's ${__lerd_nb%/node} arrived empty.
func TestWriteHostWorkerUnitFile_escapesSystemdExpansion(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	if _, err := writeHostWorkerUnitFile(
		"lerd-echo-mysite", "Echo", "mysite", t.TempDir(),
		`b="${__lerd_nb%/node}"; echo $b 100%`, "on-failure", "", "",
	); err != nil {
		t.Fatalf("writeHostWorkerUnitFile: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-echo-mysite.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	want := `ExecStart=/bin/sh -c 'b="$${__lerd_nb%%/node}"; echo $$b 100%%'`
	if !strings.Contains(string(data), want) {
		t.Errorf("want %s in unit, got:\n%s", want, data)
	}
}

// A dev server's unit writes its generated config back before every start, so a
// restart after npm ci deleted it does not fail; a unit for anything else does not.
func TestWriteHostWorkerUnitFile_restoresDevServerFilesBeforeStart(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	read := func(unit string) string {
		data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", unit+".service"))
		if err != nil {
			t.Fatalf("read unit: %v", err)
		}
		return string(data)
	}

	vite := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vite, "node_modules", "vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeHostWorkerUnitFile("lerd-vite-mysite", "Vite", "mysite", vite, "true", "on-failure", "", ""); err != nil {
		t.Fatal(err)
	}
	if unit := read("lerd-vite-mysite"); !strings.Contains(unit, "ExecStartPre=-") || !strings.Contains(unit, "dev-server-files") {
		t.Errorf("dev server unit does not restore its files before starting:\n%s", unit)
	}

	if _, err := writeHostWorkerUnitFile("lerd-app-mysite", "App", "mysite", t.TempDir(), "true", "on-failure", "", ""); err != nil {
		t.Fatal(err)
	}
	if unit := read("lerd-app-mysite"); strings.Contains(unit, "ExecStartPre") {
		t.Errorf("a unit with no dev server got a pre-start step:\n%s", unit)
	}
}

// A dev server stopped while npm is still starting it can miss the SIGTERM, and
// systemd's default would then hold every stop, sleep or restart for 90s.
func TestWriteHostWorkerUnitFile_capsTheStopWait(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	if _, err := writeWorkerUnitFile(
		"lerd-vite-mysite", "Vite", "mysite",
		t.TempDir(), "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-mysite.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	if !strings.Contains(string(data), "\nTimeoutStopSec=10\n") {
		t.Errorf("host worker unit must cap its stop at 10s, got:\n%s", data)
	}
}

// With Node declined, an unpinned site's worker runs the user's own nvm default,
// the same Node `lerd npm` installs its packages with, not lerd's default_version.
func TestWriteHostWorkerUnitFile_unmanagedNvmUnpinnedUsesUserDefault(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	nvm := filepath.Join(home, ".nvm")
	t.Setenv("NVM_DIR", nvm)
	for _, v := range []string{"v20.1.0", "v22.1.0"} {
		bin := filepath.Join(nvm, "versions", "node", v, "bin")
		os.MkdirAll(bin, 0755)
		os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh"), 0755)
		os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/bin/sh"), 0755)
	}
	os.MkdirAll(filepath.Join(nvm, "alias"), 0755)
	os.WriteFile(filepath.Join(nvm, "alias", "default"), []byte("20\n"), 0644)
	cfg, _ := config.LoadGlobal()
	cfg.SetNodeManaged(false)
	cfg.SetNodeManager("nvm")
	cfg.Node.DefaultVersion = "22"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}

	sitePath := t.TempDir()
	os.WriteFile(filepath.Join(sitePath, "package.json"), []byte("{}"), 0644)
	if _, err := writeWorkerUnitFile(
		"lerd-vite-nvmdef", "Vite", "nvmdef",
		sitePath, "", "8.4", "npm run dev",
		"on-failure", "", "lerd-php84-fpm", "", true,
	); err != nil {
		t.Fatalf("writeWorkerUnitFile (host): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "systemd", "user", "lerd-vite-nvmdef.service"))
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	want := "Environment=PATH=" + filepath.Join(nvm, "versions", "node", "v20.1.0", "bin") + ":"
	if !strings.Contains(string(data), want) {
		t.Errorf("unit must run the user's nvm default 20; got:\n%s", data)
	}
}
