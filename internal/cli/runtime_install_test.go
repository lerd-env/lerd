package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// runtimeFixture installs a store definition declaring a runtime whose binary
// is missing, and a fake mise that "installs" it into mise's shims.
func runtimeFixture(t *testing.T) (home, miseLog string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := os.MkdirAll(config.StoreFrameworksDir(), 0755); err != nil {
		t.Fatal(err)
	}
	def := "name: rusty\nversion: \"1\"\nlabel: Rusty\ndev_server:\n  command: lerdtest-cargo run\n  create: sh -c true\n  runtime: {name: lerdtest-rust, label: LerdRust, binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty@1.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	miseLog = filepath.Join(home, "mise.log")
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	fake := filepath.Join(home, "fake-mise")
	script := "#!/bin/sh\necho \"$@\" >> " + miseLog + "\nmkdir -p " + shims + " && printf '#!/bin/sh\\n' > " + shims + "/lerdtest-cargo && chmod +x " + shims + "/lerdtest-cargo\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	prevEnsure, prevBin := ensureRuntimeMise, runtimeMiseBin
	t.Cleanup(func() { ensureRuntimeMise, runtimeMiseBin = prevEnsure, prevBin })
	ensureRuntimeMise = func(io.Writer) error { return nil }
	runtimeMiseBin = func() string { return fake }
	return home, miseLog
}

func TestScaffoldCatalogue_OffersAFrameworkWhoseRuntimeCanBeInstalled(t *testing.T) {
	runtimeFixture(t)
	c := scaffoldChoiceByName(scaffoldCatalogue(), "rusty")
	if c == nil || c.Runtime == nil || c.Runtime.Name != "lerdtest-rust" || c.Runtime.Label != "LerdRust" {
		t.Fatalf("a missing runtime lerd can install keeps the framework, naming it: %+v", c)
	}
}

func TestInstallRuntime_usesMiseAndThenFindsTheBinary(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	if err := installRuntime("lerdtest-rust", io.Discard); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(miseLog)
	if strings.TrimSpace(string(log)) != "use -g lerdtest-rust@latest" {
		t.Fatalf("mise ran %q", log)
	}
	if c := scaffoldChoiceByName(scaffoldCatalogue(), "rusty"); c == nil || c.Runtime != nil {
		t.Fatalf("once installed the framework needs nothing: %+v", c)
	}
}

func TestInstallRuntime_refusesARuntimeNoDefinitionDeclares(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	if err := installRuntime("python", io.Discard); err == nil || !strings.Contains(err.Error(), "python") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(miseLog); err == nil {
		t.Fatal("mise ran for an undeclared runtime")
	}
}

func TestNew_namesTheRuntimeToInstall(t *testing.T) {
	runtimeFixture(t)
	err := runNew(filepath.Join(t.TempDir(), "app"), "rusty", "", "", nil)
	if err == nil || !strings.Contains(err.Error(), "lerd runtime:install lerdtest-rust") {
		t.Fatalf("err = %v", err)
	}
}
