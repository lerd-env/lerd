package sitedoctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"gopkg.in/yaml.v3"
)

const toolsDef = `
name: rs
dev_server:
  command: cargo run
  tools:
    - name: cargo-watch
      binary: [cargo-watch]
      why: rebuilds and restarts the server on save
      install: cargo install --locked cargo-watch
    - name: a fast linker
      binary: [mold, ld.lld]
      why: links in a fraction of the time
      snippet:
        files: [.cargo/config.toml, ~/.cargo/config.toml]
        contains: fuse-ld
        content: |
          [target.x86_64-unknown-linux-gnu]
          rustflags = ["-C", "link-arg=-fuse-ld=mold"]
`

func toolsFixture(t *testing.T, installed ...string) (string, *config.Framework) {
	t.Helper()
	home, bin, project := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, b := range installed {
		if err := os.WriteFile(filepath.Join(bin, b), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	prev := buildToolLook
	t.Cleanup(func() { buildToolLook = prev })
	buildToolLook = func(_, name string) bool {
		_, err := os.Stat(filepath.Join(bin, name))
		return err == nil
	}
	var fw config.Framework
	if err := yaml.Unmarshal([]byte(toolsDef), &fw); err != nil {
		t.Fatal(err)
	}
	return project, &fw
}

func byName(cs []Check, name string) Check {
	for _, c := range cs {
		if c.Label == name {
			return c
		}
	}
	return Check{}
}

func TestBuildTools_aMissingToolIsAWarningWithItsInstallCommand(t *testing.T) {
	project, fw := toolsFixture(t)
	cs := checkBuildTools(project, fw)
	c := byName(cs, "cargo-watch")
	if c.Status != StatusWarn || !strings.Contains(c.Detail, "cargo install --locked cargo-watch") || !strings.Contains(c.Detail, "rebuilds and restarts") {
		t.Fatalf("got %+v", c)
	}
	for _, c := range cs {
		if c.Status == StatusFail {
			t.Fatalf("a build tool is never required: %+v", c)
		}
	}
}

func TestBuildTools_anyOfTheBinariesCounts(t *testing.T) {
	project, fw := toolsFixture(t, "cargo-watch", "ld.lld")
	_ = os.MkdirAll(filepath.Join(project, ".cargo"), 0o755)
	_ = os.WriteFile(filepath.Join(project, ".cargo", "config.toml"), []byte("rustflags = [\"-C\", \"link-arg=-fuse-ld=lld\"]\n"), 0o644)
	cs := checkBuildTools(project, fw)
	if c := byName(cs, "cargo-watch"); c.Status != StatusOK {
		t.Fatalf("installed: %+v", c)
	}
	if c := byName(cs, "a fast linker"); c.Status != StatusOK {
		t.Fatalf("lld installed and configured: %+v", c)
	}
}

// Installed but unused is the common case for a linker: print what to add,
// never write the project's file.
func TestBuildTools_installedButUnusedPrintsTheSnippetAndWritesNothing(t *testing.T) {
	project, fw := toolsFixture(t, "mold")
	c := byName(checkBuildTools(project, fw), "a fast linker")
	if c.Status != StatusWarn || !strings.Contains(c.Detail, ".cargo/config.toml") || !strings.Contains(c.Detail, `link-arg=-fuse-ld=mold`) {
		t.Fatalf("got %+v", c)
	}
	if _, err := os.Stat(filepath.Join(project, ".cargo")); !os.IsNotExist(err) {
		t.Fatal("the doctor wrote into the project")
	}
}

func TestBuildTools_aUserWideConfigCountsToo(t *testing.T) {
	project, fw := toolsFixture(t, "mold")
	home := os.Getenv("HOME")
	_ = os.MkdirAll(filepath.Join(home, ".cargo"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".cargo", "config.toml"), []byte("rustflags = [\"-C\", \"link-arg=-fuse-ld=mold\"]\n"), 0o644)
	if c := byName(checkBuildTools(project, fw), "a fast linker"); c.Status != StatusOK {
		t.Fatalf("configured in ~/.cargo: %+v", c)
	}
}

func TestBuildTools_noneDeclaredNoChecks(t *testing.T) {
	if cs := checkBuildTools(t.TempDir(), &config.Framework{DevServer: &config.FrameworkDevServer{}}); len(cs) != 0 {
		t.Fatalf("got %+v", cs)
	}
	if cs := checkBuildTools(t.TempDir(), nil); len(cs) != 0 {
		t.Fatalf("got %+v", cs)
	}
}

func TestRun_reportsTheBuildTools(t *testing.T) {
	project, fw := toolsFixture(t)
	resp := RunWith(context.Background(), project, fw, Options{Quick: true})
	if c := byName(resp.Checks, "cargo-watch"); c.Status != StatusWarn {
		t.Fatalf("the doctor run left out the build tools: %+v", resp.Checks)
	}
	if resp.Failures != 0 {
		t.Fatalf("a suggestion counted as a failure: %+v", resp)
	}
}

// The dashboard keys doctor rows by name, so two tools sharing one breaks it.
func TestBuildTools_eachToolHasItsOwnName(t *testing.T) {
	project, fw := toolsFixture(t)
	seen := map[string]bool{}
	for _, c := range checkBuildTools(project, fw) {
		if seen[c.Name] {
			t.Fatalf("two checks named %q", c.Name)
		}
		seen[c.Name] = true
	}
	if !seen["build_tool_a_fast_linker"] {
		t.Fatalf("got %v", seen)
	}
}

func TestBuildTools_aMissingToolOffersItsInstallWhenTheInstallerIsThere(t *testing.T) {
	project, fw := toolsFixture(t, "cargo")
	c := byName(checkBuildTools(project, fw), "cargo-watch")
	if c.Fix != "build_tool_install_cargo_watch" {
		t.Fatalf("want an install fix, got %+v", c)
	}
	cmd, ok := BuildToolInstall(project, fw, c.Fix)
	if !ok || cmd != "cargo install --locked cargo-watch" {
		t.Fatalf("want the declared install command, got %q %v", cmd, ok)
	}
}

func TestBuildTools_noInstallFixWithoutTheInstaller(t *testing.T) {
	project, fw := toolsFixture(t)
	if c := byName(checkBuildTools(project, fw), "cargo-watch"); c.Fix != "" {
		t.Fatalf("cargo is not installed, so nothing can run the install: %+v", c)
	}
	if _, ok := BuildToolInstall(project, fw, "build_tool_install_cargo_watch"); ok {
		t.Fatal("the fix endpoint must refuse what the check would not offer")
	}
}

func TestBuildTools_noInstallFixForARootInstall(t *testing.T) {
	project, fw := toolsFixture(t, "sudo", "dnf")
	fw.DevServer.Tools[1].Install = "sudo dnf install mold"
	if c := byName(checkBuildTools(project, fw), "a fast linker"); c.Fix != "" {
		t.Fatalf("an install that needs root is shown, never run: %+v", c)
	}
}

func TestBuildTools_installFixRefusesAnUnknownTool(t *testing.T) {
	project, fw := toolsFixture(t, "cargo")
	if _, ok := BuildToolInstall(project, fw, "build_tool_install_rm_rf"); ok {
		t.Fatal("only a tool the definition declares can be installed")
	}
}

func runtimeFW(t *testing.T) *config.Framework {
	t.Helper()
	var fw config.Framework
	if err := yaml.Unmarshal([]byte("name: rs\ndev_server:\n  command: cargo run\n  runtime: {name: rust, label: Rust, binary: [cargo]}\n"), &fw); err != nil {
		t.Fatal(err)
	}
	return &fw
}

// A site whose runtime is missing cannot start, so the doctor fails it and
// offers the install, rather than leaving only a bare 502 to go on.
func TestRuntimeCheck_failsAMissingRuntimeWithTheInstall(t *testing.T) {
	project, _ := toolsFixture(t)
	c, ok := checkRuntime(project, runtimeFW(t))
	if !ok || c.Status != StatusFail || c.Fix != "runtime_install_rust@latest" || c.Label != "Rust" || !strings.Contains(c.Detail, "lerd runtime:install rust@latest") {
		t.Fatalf("got %+v", c)
	}
}

func TestRuntimeCheck_passesAnInstalledRuntime(t *testing.T) {
	project, _ := toolsFixture(t, "cargo")
	if c, ok := checkRuntime(project, runtimeFW(t)); !ok || c.Status != StatusOK || c.Fix != "" {
		t.Fatalf("got %+v", c)
	}
	if _, ok := checkRuntime(project, &config.Framework{}); ok {
		t.Fatal("a framework declaring no runtime gets no row")
	}
}

// An installed tool the project does not use can be turned on for every
// project: the fix adds the snippet to the user-wide file, never the project's.
func TestBuildTools_theSnippetFixWritesTheUserWideFile(t *testing.T) {
	project, fw := toolsFixture(t, "mold")
	c := byName(checkBuildTools(project, fw), "a fast linker")
	if c.Fix != "build_tool_snippet_a_fast_linker" {
		t.Fatalf("want a snippet fix, got %+v", c)
	}
	if _, err := ApplyBuildToolSnippet(project, fw, c.Fix); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".cargo", "config.toml"))
	if !strings.Contains(string(data), "link-arg=-fuse-ld=mold") {
		t.Fatalf("~/.cargo/config.toml = %q", data)
	}
	if _, err := os.Stat(filepath.Join(project, ".cargo")); !os.IsNotExist(err) {
		t.Fatal("the fix wrote into the project")
	}
	if c := byName(checkBuildTools(project, fw), "a fast linker"); c.Status != StatusOK {
		t.Fatalf("once added the tool is in use: %+v", c)
	}
}

// TOML refuses a table declared twice, so a file that already has the
// snippet's table is left to the user, and the fix is not offered.
func TestBuildTools_noSnippetFixWhenTheTableIsThere(t *testing.T) {
	project, fw := toolsFixture(t, "mold")
	home := os.Getenv("HOME")
	_ = os.MkdirAll(filepath.Join(home, ".cargo"), 0o755)
	existing := "[target.x86_64-unknown-linux-gnu]\nlinker = \"clang\"\n"
	_ = os.WriteFile(filepath.Join(home, ".cargo", "config.toml"), []byte(existing), 0o644)
	c := byName(checkBuildTools(project, fw), "a fast linker")
	if c.Fix != "" {
		t.Fatalf("a second [target...] table would break the file: %+v", c)
	}
	if _, err := ApplyBuildToolSnippet(project, fw, "build_tool_snippet_a_fast_linker"); err == nil {
		t.Fatal("the endpoint must refuse what the check would not offer")
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".cargo", "config.toml")); string(data) != existing {
		t.Fatalf("the file changed: %q", data)
	}
}

// Whatever spelling the table has, a comment after it or a dotted key, the fix
// never leaves a file TOML refuses: it checks the file with the snippet added.
func TestBuildTools_snippetFixSeesATableHoweverItIsWritten(t *testing.T) {
	for _, existing := range []string{
		"[target.x86_64-unknown-linux-gnu] # linker settings\nlinker = \"clang\"\n",
		"target.x86_64-unknown-linux-gnu.linker = \"clang\"\n",
	} {
		project, fw := toolsFixture(t, "mold")
		cfg := filepath.Join(os.Getenv("HOME"), ".cargo", "config.toml")
		_ = os.MkdirAll(filepath.Dir(cfg), 0o755)
		_ = os.WriteFile(cfg, []byte(existing), 0o644)
		if c := byName(checkBuildTools(project, fw), "a fast linker"); c.Fix != "" {
			t.Errorf("%q: offered a fix that would break the file", existing)
		}
		if _, err := ApplyBuildToolSnippet(project, fw, "build_tool_snippet_a_fast_linker"); err == nil {
			t.Errorf("%q: applied a fix that breaks the file", existing)
		}
		if data, _ := os.ReadFile(cfg); string(data) != existing {
			t.Errorf("%q: the file changed to %q", existing, data)
		}
	}
}

// Two tabs pressing the same fix add the snippet once.
func TestBuildTools_concurrentSnippetFixesAddItOnce(t *testing.T) {
	project, fw := toolsFixture(t, "mold")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = ApplyBuildToolSnippet(project, fw, "build_tool_snippet_a_fast_linker")
		}()
	}
	wg.Wait()
	data, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".cargo", "config.toml"))
	if n := strings.Count(string(data), "[target.x86_64-unknown-linux-gnu]"); n != 1 {
		t.Fatalf("table added %d times:\n%s", n, data)
	}
}
