package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/linker"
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
	// Like the real one, only use installs anything; ls and latest just read.
	script := "#!/bin/sh\necho \"$@\" >> " + miseLog + "\n[ \"$1\" = use ] || exit 0\nmkdir -p " + shims + " && printf '#!/bin/sh\\n' > " + shims + "/lerdtest-cargo && chmod +x " + shims + "/lerdtest-cargo\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	prevEnsure, prevBin := ensureRuntimeMise, runtimeMiseBin
	t.Cleanup(func() { ensureRuntimeMise, runtimeMiseBin = prevEnsure, prevBin })
	prevRestart := restartRuntimeSites
	t.Cleanup(func() { restartRuntimeSites = prevRestart })
	restartRuntimeSites = func(string) {}
	ensureRuntimeMise = func(io.Writer) error { return nil }
	runtimeMiseBin = func() string { return fake }
	return home, miseLog
}

func TestScaffoldCatalogue_OffersAFrameworkWhoseRuntimeCanBeInstalled(t *testing.T) {
	runtimeFixture(t)
	c := scaffoldChoiceByName(scaffoldCatalogue(), "rusty")
	if c == nil || c.Runtimes["1"] == nil || c.Runtimes["1"].Name != "lerdtest-rust" || c.Runtimes["1"].Label != "LerdRust" {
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
	if c := scaffoldChoiceByName(scaffoldCatalogue(), "rusty"); c == nil || len(c.Runtimes) != 0 {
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

type runtimePrompter struct {
	answer bool
	asked  []string
}

func (p *runtimePrompter) Confirm(q string, _ bool) bool {
	p.asked = append(p.asked, q)
	return p.answer
}
func (p *runtimePrompter) Choose(string, []string) (int, error) { return 0, nil }

type runtimeReporter struct{ warnings []string }

func (r *runtimeReporter) Step(string) linker.Step { return nopStep{} }
func (r *runtimeReporter) Line(string)             {}
func (r *runtimeReporter) Warn(f string, a ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(f, a...))
}
func (r *runtimeReporter) Val(s string) string { return s }

type nopStep struct{}

func (nopStep) OK(string)  {}
func (nopStep) Fail(error) {}

func runtimeSite(t *testing.T) config.Site {
	t.Helper()
	dir := t.TempDir()
	return config.Site{Name: "rusty", Path: dir, Framework: "rusty"}
}

// Linking a project whose runtime is missing asks to install it, the way the
// create step offers it, so a cloned project does not start into a crash loop.
func TestEnsureSiteRuntime_offersTheInstallOnLink(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	prompt := &runtimePrompter{answer: true}
	r := &runtimeReporter{}
	ensureSiteRuntime(runtimeSite(t), prompt, r)
	if len(prompt.asked) != 1 || !strings.Contains(prompt.asked[0], "LerdRust") {
		t.Fatalf("asked %q", prompt.asked)
	}
	if log, _ := os.ReadFile(miseLog); !strings.Contains(string(log), "lerdtest-rust@latest") {
		t.Fatalf("mise ran %q", log)
	}
	if len(r.warnings) != 0 {
		t.Fatalf("warned %q", r.warnings)
	}
}

// Without a terminal, or when declined, the link goes on and says what to run.
func TestEnsureSiteRuntime_namesTheCommandWithoutAPrompt(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	r := &runtimeReporter{}
	ensureSiteRuntime(runtimeSite(t), nil, r)
	if len(r.warnings) != 1 || !strings.Contains(r.warnings[0], "lerd runtime:install lerdtest-rust") {
		t.Fatalf("warned %q", r.warnings)
	}
	if _, err := os.Stat(miseLog); err == nil {
		t.Fatal("mise ran without consent")
	}
}

// Two definitions asking for different versions of one runtime each get theirs:
// the tool names the version, and a bare name that could mean either is refused.
func TestInstallRuntime_installsTheVersionTheFrameworkDeclares(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	other := "name: rusty2\nversion: \"1\"\nlabel: Rusty2\ndev_server:\n  command: lerdtest-cargo run\n  create: sh -c true\n  runtime: {name: lerdtest-rust, version: \"1.80\", binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty2@1.yaml"), []byte(other), 0644); err != nil {
		t.Fatal(err)
	}
	if err := installRuntime("lerdtest-rust", io.Discard); err == nil || !strings.Contains(err.Error(), "lerdtest-rust@1.80") {
		t.Fatalf("a bare name declared at two versions must ask which: %v", err)
	}
	if err := installRuntime("lerdtest-rust@1.80", io.Discard); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(miseLog); strings.TrimSpace(string(log)) != "use -g lerdtest-rust@1.80" {
		t.Fatalf("mise ran %q", log)
	}
	c := scaffoldChoiceByName(scaffoldCatalogue(), "rusty2")
	if c == nil {
		t.Fatal("rusty2 missing")
	}
}

// Each major names its own runtime, so the create step installs the one the
// picked major declares rather than whichever major was read first.
func TestFrameworkCatalogue_carriesTheRuntimeOfEachMajor(t *testing.T) {
	runtimeFixture(t)
	two := "name: rusty\nversion: \"2\"\nlabel: Rusty\ndev_server:\n  command: lerdtest-cargo run\n  create: sh -c true\n  runtime: {name: lerdtest-rust, version: \"1.80\", label: LerdRust, binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty@2.yaml"), []byte(two), 0644); err != nil {
		t.Fatal(err)
	}
	var rusty *FrameworkChoice
	for _, c := range FrameworkCatalogue() {
		if c.Name == "rusty" {
			rusty = &c
		}
	}
	if rusty == nil || rusty.Runtimes["1"] == nil || rusty.Runtimes["2"] == nil {
		t.Fatalf("got %+v", rusty)
	}
	if rusty.Runtimes["1"].Name != "lerdtest-rust@latest" || rusty.Runtimes["2"].Name != "lerdtest-rust@1.80" {
		t.Fatalf("1 = %q, 2 = %q", rusty.Runtimes["1"].Name, rusty.Runtimes["2"].Name)
	}
}

// An unpinned create scaffolds from the definition installed here, which can be
// an older major than the index's latest, so the default carries its runtime.
func TestFrameworkCatalogue_theDefaultRuntimeIsTheInstalledDefinitions(t *testing.T) {
	runtimeFixture(t)
	writeStoreIndex(t, `{"frameworks":[{"name":"rusty","label":"Rusty","versions":["2","1"],"latest":"2"}]}`)
	for _, c := range FrameworkCatalogue() {
		if c.Name != "rusty" {
			continue
		}
		if c.Runtimes[""] == nil || c.Runtimes[""].Name != "lerdtest-rust@latest" {
			t.Fatalf("an unpinned create would find no runtime to offer: %+v", c.Runtimes)
		}
		return
	}
	t.Fatal("rusty missing")
}

func TestListRuntimes_reportsEachDeclaredRuntimeAndWhetherItIsInstalled(t *testing.T) {
	runtimeFixture(t)
	got := ListRuntimes()
	if len(got) != 1 {
		t.Fatalf("runtimes = %+v", got)
	}
	r := got[0]
	if r.Tool != "lerdtest-rust@latest" || r.Name != "lerdtest-rust" || r.Label != "LerdRust" || r.Installed {
		t.Fatalf("runtime = %+v", r)
	}
	if len(r.Frameworks) != 1 || r.Frameworks[0] != "Rusty" {
		t.Fatalf("frameworks = %v", r.Frameworks)
	}
	if err := installRuntime("lerdtest-rust", io.Discard); err != nil {
		t.Fatal(err)
	}
	if !ListRuntimes()[0].Installed {
		t.Fatal("still reported missing after mise installed it")
	}
}

func TestListRuntimes_isEmptyWithoutADefinitionDeclaringOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	if got := ListRuntimes(); len(got) != 0 {
		t.Fatalf("runtimes = %+v", got)
	}
}

// fakeMiseQueries answers mise's ls and latest the way the real one prints them.
func fakeMiseQueries(t *testing.T, installed []string, latest string) *int {
	t.Helper()
	prev := runtimeMiseQuery
	t.Cleanup(func() { runtimeMiseQuery = prev })
	latestCalls := new(int)
	runtimeMiseQuery = func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ls":
			rows := make([]string, 0, len(installed))
			for _, v := range installed {
				rows = append(rows, fmt.Sprintf(`{"version":%q,"installed":true}`, v))
			}
			return []byte("[" + strings.Join(rows, ",") + "]"), nil
		case "latest":
			*latestCalls++
			if latest == "" {
				return nil, fmt.Errorf("offline")
			}
			return []byte(latest + "\n"), nil
		}
		return nil, fmt.Errorf("unexpected mise %v", args)
	}
	return latestCalls
}

func TestListRuntimes_offersAnUpdateWhenMiseHasANewerVersion(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.80.0", "1.81.0"}, "1.82.0")
	r := ListRuntimes()[0]
	if r.Version != "1.81.0" || r.Latest != "1.82.0" || !r.UpdateAvailable {
		t.Fatalf("runtime = %+v", r)
	}
}

func TestListRuntimes_isCurrentOnTheLatestVersion(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.82.0"}, "1.82.0")
	if r := ListRuntimes()[0]; r.UpdateAvailable {
		t.Fatalf("runtime = %+v", r)
	}
}

// A runtime installed some other way is the user's to update, not lerd's.
func TestListRuntimes_offersNoUpdateForARuntimeMiseDidNotInstall(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, nil, "1.82.0")
	if r := ListRuntimes()[0]; r.Version != "" || r.UpdateAvailable {
		t.Fatalf("runtime = %+v", r)
	}
}

// Offline, mise cannot say what is newest, which is no reason to claim an update.
func TestListRuntimes_offersNoUpdateWhenTheLatestIsUnknown(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.81.0"}, "")
	if r := ListRuntimes()[0]; r.Version != "1.81.0" || r.UpdateAvailable {
		t.Fatalf("runtime = %+v", r)
	}
}

// Like Node's releases, what mise calls newest is kept for a day, so opening
// the dashboard does not ask the network every time.
func TestListRuntimes_keepsTheLatestForADay(t *testing.T) {
	runtimeFixture(t)
	calls := fakeMiseQueries(t, []string{"1.81.0"}, "1.82.0")
	ListRuntimes()
	if r := ListRuntimes()[0]; r.Latest != "1.82.0" || *calls != 1 {
		t.Fatalf("runtime = %+v after %d lookups", r, *calls)
	}
}

func TestCheckRuntimes_asksPastTheSavedAnswer(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.81.0"}, "1.82.0")
	ListRuntimes()
	calls := fakeMiseQueries(t, []string{"1.81.0"}, "1.83.0")
	got, err := CheckRuntimes()
	if err != nil || *calls != 1 || got[0].Latest != "1.83.0" || !got[0].UpdateAvailable {
		t.Fatalf("runtimes = %+v, err %v, %d lookups", got, err, *calls)
	}
	if r := ListRuntimes()[0]; r.Latest != "1.83.0" {
		t.Fatalf("the check was not kept: %+v", r)
	}
}

// Offline, the check says so and the last answer stays.
func TestCheckRuntimes_reportsAFailedLookup(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.81.0"}, "1.82.0")
	ListRuntimes()
	fakeMiseQueries(t, []string{"1.81.0"}, "")
	if _, err := CheckRuntimes(); err == nil {
		t.Fatal("an offline check reported success")
	}
	if r := ListRuntimes()[0]; r.Latest != "1.82.0" {
		t.Fatalf("the last answer was lost: %+v", r)
	}
}

// Two definitions pinning the same runtime differently each read the release
// their own pin selects, so the pinned row is not offered an "update" that
// would point the global selection back at the older line.
func TestListRuntimes_aPinnedRuntimeReadsItsOwnLine(t *testing.T) {
	runtimeFixture(t)
	pinned := "name: rusty2\nversion: \"1\"\nlabel: Rusty2\ndev_server:\n  command: lerdtest-cargo run\n  runtime: {name: lerdtest-rust, label: LerdRust, version: \"1.80\", binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty2@1.yaml"), []byte(pinned), 0644); err != nil {
		t.Fatal(err)
	}
	prev := runtimeMiseQuery
	t.Cleanup(func() { runtimeMiseQuery = prev })
	runtimeMiseQuery = func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ls":
			return []byte(`[{"version":"1.80.1","installed":true},{"version":"1.82.0","installed":true}]`), nil
		case "latest":
			if args[1] == "lerdtest-rust@1.80" {
				return []byte("1.80.1\n"), nil
			}
			return []byte("1.82.0\n"), nil
		}
		return nil, fmt.Errorf("unexpected mise %v", args)
	}
	for _, r := range ListRuntimes() {
		want := map[string]string{"lerdtest-rust@1.80": "1.80.1", "lerdtest-rust@latest": "1.82.0"}[r.Tool]
		if r.Version != want || r.UpdateAvailable {
			t.Fatalf("%s reads %+v, want %s and no update", r.Tool, r, want)
		}
	}
}

// Only a newer release is an update: a build ahead of what mise calls latest
// must not be offered a step back.
func TestListRuntimes_offersNoStepBack(t *testing.T) {
	runtimeFixture(t)
	fakeMiseQueries(t, []string{"1.83.0"}, "1.82.0")
	if r := ListRuntimes()[0]; r.UpdateAvailable {
		t.Fatalf("runtime = %+v", r)
	}
}

func TestListRuntimes_namesTheSitesThatRunOnEachRuntime(t *testing.T) {
	runtimeFixture(t)
	for _, s := range []config.Site{
		{Name: "app", Domains: []string{"app.test"}, Path: t.TempDir(), Framework: "rusty"},
		{Name: "napping", Domains: []string{"napping.test"}, Path: t.TempDir(), Framework: "rusty", Paused: true},
		{Name: "other", Domains: []string{"other.test"}, Path: t.TempDir(), Framework: "laravel"},
		// Unlinked under a parked dir: kept only so it is not linked again.
		{Name: "gone", Domains: []string{"gone.test"}, Path: t.TempDir(), Framework: "rusty", Ignored: true},
	} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	list := ListRuntimes()
	if len(list) != 1 {
		t.Fatalf("runtimes = %+v", list)
	}
	// A paused site still needs the runtime the moment it is unpaused.
	if got := strings.Join(list[0].Sites, ","); got != "app.test,napping.test" {
		t.Fatalf("sites = %q", got)
	}
}

// miseHolding makes the fixture's mise report the runtime installed until
// unuse runs, which drops it unless keep is set, as when another config needs it.
func miseHolding(t *testing.T, home, miseLog string, keep bool) {
	t.Helper()
	state := filepath.Join(home, "mise-holds")
	if err := os.WriteFile(state, nil, 0644); err != nil {
		t.Fatal(err)
	}
	drop := "rm -f " + state
	if keep {
		drop = "true"
	}
	fake := filepath.Join(home, "fake-mise-holding")
	script := "#!/bin/sh\necho \"$@\" >> " + miseLog + "\n" +
		"case \"$1\" in\n" +
		// A project's own pin (3.0.0) stays installed whatever lerd's global request does.
		"ls) case \"$*\" in *--current*) if [ -e .pin ]; then printf '[{\"version\":\"%s\",\"source\":{\"path\":\"%s/.tool-versions\"}}]' \"$(cat .pin)\" \"$PWD\"; else echo '[{\"version\":\"1.82.0\",\"source\":{\"path\":\"/global/config.toml\"}}]'; fi ;; *--global*) [ -e " + state + " ] && echo '[{\"version\":\"1.82.0\",\"installed\":true}]' || echo '[]' ;; *) if [ -e " + state + ".new ]; then echo '[{\"version\":\"3.0.0\",\"installed\":true},{\"version\":\"3.3.7\",\"installed\":true}]'; elif [ -e " + state + ".gone ]; then echo '[]'; else echo '[{\"version\":\"3.0.0\",\"installed\":true}]'; fi ;; esac ;;\n" +
		"install) touch " + state + ".new ;;\n" +
		"ls-remote) [ -e " + state + ".lsfail ] && exit 1; printf '3.0.0\\n3.3.7\\n3.4.1\\n3.5.0rc1\\n' ;;\n" +
		"unuse) " + drop + " ;;\n" +
		"uninstall) touch " + state + ".gone ;;\n" +
		"esac\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	runtimeMiseBin = func() string { return fake }
}

func TestRemoveRuntime_unusesTheVersionTheDefinitionDeclares(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := removeRuntime("lerdtest-rust", io.Discard); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(miseLog)
	// By name: the default may be any version picked on the page, not the definition's.
	if !strings.Contains(string(log), "unuse -g lerdtest-rust\n") {
		t.Fatalf("mise ran %q", log)
	}
}

func TestRemoveRuntime_refusesWhileASiteRunsOnIt(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: t.TempDir(), Framework: "rusty", Paused: true}); err != nil {
		t.Fatal(err)
	}
	if err := removeRuntime("lerdtest-rust", io.Discard); err == nil || !strings.Contains(err.Error(), "app.test") {
		t.Fatalf("err = %v", err)
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "unuse") {
		t.Fatal("mise unuse ran for a runtime a site needs")
	}
}

func TestRemoveRuntime_leavesARuntimeInstalledOutsideLerd(t *testing.T) {
	_, miseLog := runtimeFixture(t)
	if err := removeRuntime("lerdtest-rust", io.Discard); err == nil || !strings.Contains(err.Error(), "outside lerd") {
		t.Fatalf("err = %v", err)
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "unuse") {
		t.Fatal("mise unuse ran for a runtime lerd did not install")
	}
}

func TestRemoveRuntime_saysSoWhenMiseKeepsIt(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, true)
	if err := removeRuntime("lerdtest-rust", io.Discard); err == nil || !strings.Contains(err.Error(), "still") {
		t.Fatalf("err = %v", err)
	}
}

// A site whose framework declares no runtime still runs on one when its
// .lerd.yaml commands call a program that runtime provides.
func TestListRuntimes_countsSitesWhoseCommandsCallTheRuntime(t *testing.T) {
	runtimeFixture(t)
	proxied, worker, wrapped, shim, plain := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	files := map[string]string{
		proxied: "proxy:\n  command: sh -c 'cd app && exec lerdtest-cargo run'\n",
		worker:  "custom_workers:\n  tick:\n    command: /opt/bin/lerdtest-cargo run --bin tick\n",
		wrapped: "proxy:\n  command: env -u RUST_LOG lerdtest-cargo run\n",
		shim:    "proxy:\n  command: /home/someone/.local/share/mise/shims/lerdtest-cargo run\n",
		plain:   "proxy:\n  command: npm run dev -- --cargo-like lerdtest-cargo-ish\n",
	}
	for dir, yml := range files {
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(yml), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for name, dir := range map[string]string{"proxied": proxied, "worker": worker, "wrapped": wrapped, "shim": shim, "plain": plain} {
		if err := config.AddSite(config.Site{Name: name, Domains: []string{name + ".test"}, Path: dir}); err != nil {
			t.Fatal(err)
		}
	}
	list := ListRuntimes()
	if len(list) != 1 {
		t.Fatalf("runtimes = %+v", list)
	}
	got := append([]string(nil), list[0].Sites...)
	sort.Strings(got)
	if strings.Join(got, ",") != "proxied.test,shim.test,worker.test,wrapped.test" {
		t.Fatalf("sites = %v", got)
	}
}

// A sites.yaml lerd cannot read says nothing about what runs on the runtime,
// so removal stops rather than reading it as no sites.
func TestRemoveRuntime_refusesWhenTheSitesCannotBeRead(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.DataDir(), "sites.yaml"), []byte("sites: [unclosed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := removeRuntime("lerdtest-rust", io.Discard); err == nil {
		t.Fatal("removed a runtime without knowing which sites need it")
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "unuse") {
		t.Fatal("mise unuse ran")
	}
}

// Two definitions declaring one runtime with different programs: a site
// calling either program runs on it.
func TestListRuntimes_takesEveryDefinitionsPrograms(t *testing.T) {
	runtimeFixture(t)
	def := "name: rustier\nversion: \"1\"\nlabel: Rustier\ndev_server:\n  command: lerdtest-rustc main.rs\n  create: sh -c true\n  runtime: {name: lerdtest-rust, label: LerdRust, binary: [lerdtest-rustc]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rustier@1.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("proxy:\n  command: lerdtest-rustc main.rs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "solo", Domains: []string{"solo.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	if list := ListRuntimes(); len(list) != 1 || strings.Join(list[0].Sites, ",") != "solo.test" {
		t.Fatalf("runtimes = %+v", list)
	}
}

// A version a project's own mise config keeps is not lerd's: once lerd's
// global request is gone the page offers no update or removal for it.
func TestRemoveRuntime_leavesAProjectsOwnVersionAlone(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := removeRuntime("lerdtest-rust", io.Discard); err != nil {
		t.Fatal(err)
	}
	list := ListRuntimes()
	if len(list) != 1 || list[0].Version != "" {
		t.Fatalf("runtimes = %+v", list)
	}
	// Still shown, so the page says the machine has it.
	if strings.Join(list[0].OtherVersions, ",") != "3.0.0" {
		t.Fatalf("other versions = %v", list[0].OtherVersions)
	}
}

func TestSetRuntimeDefault_makesAnInstalledVersionTheGlobalOne(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := setRuntimeDefault("lerdtest-rust", "3.0.0"); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(miseLog); !strings.Contains(string(log), "use -g lerdtest-rust@3.0.0\n") {
		t.Fatalf("mise ran %q", log)
	}
}

func TestSetRuntimeDefault_refusesAVersionMiseDoesNotHold(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := setRuntimeDefault("lerdtest-rust", "9.9.9"); err == nil || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("err = %v", err)
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "use -g") {
		t.Fatalf("mise ran %q", log)
	}
}

func TestRemoveRuntimeVersion_uninstallsJustThatVersion(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := removeRuntimeVersion("lerdtest-rust", "3.0.0", io.Discard); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(miseLog)
	if !strings.Contains(string(log), "uninstall lerdtest-rust@3.0.0\n") || strings.Contains(string(log), "unuse") {
		t.Fatalf("mise ran %q", log)
	}
}

func TestRemoveRuntimeVersion_refusesTheDefaultAndUnknownVersions(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	// The default goes through removeRuntime, which drops lerd's global request too.
	for _, v := range []string{"1.82.0", "9.9.9"} {
		if err := removeRuntimeVersion("lerdtest-rust", v, io.Discard); err == nil || !strings.Contains(err.Error(), v) {
			t.Fatalf("%s: err = %v", v, err)
		}
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "uninstall") {
		t.Fatalf("mise ran %q", log)
	}
}

// Only a site on that version holds it back; one on the default does not.
func TestRemoveRuntimeVersion_refusesWhileASiteRunsOnThatVersion(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	onDefault := t.TempDir()
	if err := config.AddSite(config.Site{Name: "deflt", Domains: []string{"deflt.test"}, Path: onDefault, Framework: "rusty"}); err != nil {
		t.Fatal(err)
	}
	pinned := t.TempDir()
	if err := os.WriteFile(filepath.Join(pinned, ".pin"), []byte("3.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: pinned, Framework: "rusty"}); err != nil {
		t.Fatal(err)
	}
	if err := removeRuntimeVersion("lerdtest-rust", "3.0.0", io.Discard); err == nil || !strings.Contains(err.Error(), "app.test") || strings.Contains(err.Error(), "deflt.test") {
		t.Fatalf("err = %v", err)
	}
	if err := os.Remove(filepath.Join(pinned, ".pin")); err != nil {
		t.Fatal(err)
	}
	if err := removeRuntimeVersion("lerdtest-rust", "3.0.0", io.Discard); err != nil {
		t.Fatalf("with every site on the default: %v", err)
	}
}

// Like Node's lists: a site with its own pin sits under that version, any
// other under the default.
func TestListRuntimes_groupsSitesByTheVersionTheyRun(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	pinned, plain := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(pinned, ".pin"), []byte("3.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"pinned": pinned, "plain": plain} {
		if err := config.AddSite(config.Site{Name: name, Domains: []string{name + ".test"}, Path: dir, Framework: "rusty"}); err != nil {
			t.Fatal(err)
		}
	}
	got := ListRuntimes()[0].SitesByVersion
	if strings.Join(got["3.0.0"], ",") != "pinned.test" || strings.Join(got["1.82.0"], ",") != "plain.test" {
		t.Fatalf("sites by version = %v", got)
	}
}

// A version goes in beside the others; the default stays as it was.
func TestInstallRuntimeVersion_installsBesideTheDefault(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	var out strings.Builder
	if err := installRuntimeVersion("lerdtest-rust", "3.3", &out); err != nil {
		t.Fatal(err)
	}
	// mise warns the version is not activated; the last word says why that is fine.
	if !strings.Contains(out.String(), "LerdRust 3.3.7 is installed beside the default") {
		t.Fatalf("output = %q", out.String())
	}
	log, _ := os.ReadFile(miseLog)
	if !strings.Contains(string(log), "install lerdtest-rust@3.3\n") || strings.Contains(string(log), "use -g") {
		t.Fatalf("mise ran %q", log)
	}
}

func TestInstallRuntimeVersion_refusesWhatIsNotAVersion(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	for _, v := range []string{"", "latest; rm -rf ~", "../3.3", "-v"} {
		if err := installRuntimeVersion("lerdtest-rust", v, io.Discard); err == nil {
			t.Fatalf("%q was accepted", v)
		}
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "install") {
		t.Fatalf("mise ran %q", log)
	}
}

// mise saying yes is not enough: the version has to be there after.
func TestInstallRuntimeVersion_saysSoWhenNothingArrived(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if err := installRuntimeVersion("lerdtest-rust", "4.1", io.Discard); err == nil || !strings.Contains(err.Error(), "4.1") {
		t.Fatalf("err = %v", err)
	}
}

// The page names the program it found, or the one it looks for, rather than
// repeating the runtime's name under its own title.
func TestListRuntimes_namesTheProgramAndWhereItIs(t *testing.T) {
	runtimeFixture(t)
	if list := ListRuntimes(); len(list) != 1 || list[0].Binary != "lerdtest-cargo" || list[0].Path != "" {
		t.Fatalf("before install: %+v", list)
	}
	if err := installRuntime("lerdtest-rust", io.Discard); err != nil {
		t.Fatal(err)
	}
	if list := ListRuntimes(); !strings.HasSuffix(list[0].Path, "/lerdtest-cargo") {
		t.Fatalf("after install: %+v", list)
	}
}

// mise's "installed but not activated" advice contradicts installing beside the
// default, so only that warning is dropped; progress and errors pass through.
func TestDropNotActivatedWarning_keepsEverythingElse(t *testing.T) {
	var out strings.Builder
	w := dropNotActivatedWarning(&out)
	in := "mise python@3.15.2 Python 3.15.2\nmise ✓ python@3.15.2  2.0s\n" +
		"mise WARN  python installed but not activated — it is not in any config file.\n" +
		"To install and activate, run:\n  mise use python\n" +
		"mise ERROR something real\n"
	for _, chunk := range []string{in[:20], in[20:90], in[90:]} {
		if _, err := io.WriteString(w, chunk); err != nil {
			t.Fatal(err)
		}
	}
	want := "mise python@3.15.2 Python 3.15.2\nmise ✓ python@3.15.2  2.0s\nmise ERROR something real\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
}

// siteVersionFixture links a site on the fixture's runtime and records restarts.
func siteVersionFixture(t *testing.T) (dir, miseLog string, restarted *[]string) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	// macOS hands out /var temp dirs that lerd stores resolved, under /private/var.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: dir, Framework: "rusty"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	prev := restartSiteDevServer
	t.Cleanup(func() { restartSiteDevServer = prev })
	restartSiteDevServer = func(s config.Site) { got = append(got, s.Name) }
	return dir, miseLog, &got
}

// A site's own version goes into its .tool-versions, as mise reads it, and the
// dev server restarts onto it.
func TestSetSiteRuntimeVersion_pinsItInTheProjectAndRestarts(t *testing.T) {
	dir, miseLog, restarted := siteVersionFixture(t)
	if err := setSiteRuntimeVersion("app.test", "lerdtest-rust", "3.0.0"); err != nil {
		t.Fatal(err)
	}
	want := "use --path " + filepath.Join(dir, ".tool-versions") + " lerdtest-rust@3.0.0\n"
	if log, _ := os.ReadFile(miseLog); !strings.Contains(string(log), want) {
		t.Fatalf("mise ran %q", log)
	}
	if strings.Join(*restarted, ",") != "app" {
		t.Fatalf("restarted %v", *restarted)
	}
}

// --site takes the site's name as every other command does, not only a domain.
func TestSetSiteRuntimeVersion_takesTheSiteName(t *testing.T) {
	dir, miseLog, _ := siteVersionFixture(t)
	if err := setSiteRuntimeVersion("app", "lerdtest-rust", "3.0.0"); err != nil {
		t.Fatal(err)
	}
	want := "use --path " + filepath.Join(dir, ".tool-versions") + " lerdtest-rust@3.0.0\n"
	if log, _ := os.ReadFile(miseLog); !strings.Contains(string(log), want) {
		t.Fatalf("mise ran %q", log)
	}
}

// A site lerd does not know is named as such, not called one off the runtime.
func TestSetSiteRuntimeVersion_namesASiteThatIsNotLinked(t *testing.T) {
	siteVersionFixture(t)
	err := setSiteRuntimeVersion("nosuch", "lerdtest-rust", "3.0.0")
	if err == nil || !strings.Contains(err.Error(), "no site named nosuch") {
		t.Fatalf("err = %v", err)
	}
}

// Back to the default: the pin comes out, and an emptied file goes with it.
func TestSetSiteRuntimeVersion_backToTheDefaultDropsThePin(t *testing.T) {
	dir, miseLog, _ := siteVersionFixture(t)
	file := filepath.Join(dir, ".tool-versions")
	if err := os.WriteFile(file, []byte("\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := setSiteRuntimeVersion("app.test", "lerdtest-rust", ""); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(miseLog); !strings.Contains(string(log), "unuse --no-prune --path "+file+" lerdtest-rust\n") {
		t.Fatalf("mise ran %q", log)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("an emptied .tool-versions was left behind")
	}
}

func TestSetSiteRuntimeVersion_refusesAVersionMiseDoesNotHoldOrASiteNotOnIt(t *testing.T) {
	_, miseLog, restarted := siteVersionFixture(t)
	if err := setSiteRuntimeVersion("app.test", "lerdtest-rust", "9.9.9"); err == nil || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("err = %v", err)
	}
	if err := config.AddSite(config.Site{Name: "php", Domains: []string{"php.test"}, Path: t.TempDir(), Framework: "laravel"}); err != nil {
		t.Fatal(err)
	}
	if err := setSiteRuntimeVersion("php.test", "lerdtest-rust", "3.0.0"); err == nil || !strings.Contains(err.Error(), "php.test") {
		t.Fatalf("err = %v", err)
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "use --path") || len(*restarted) > 0 {
		t.Fatalf("mise ran %q, restarted %v", log, *restarted)
	}
}

// Release lines come from the versions alone: majors once they reach 10, as
// Node's have, major.minor below that.
func TestReleaseLines_groupsByWhatTheVersionsShow(t *testing.T) {
	cases := map[string]struct{ in, want []string }{
		"one major, minor lines": {
			in:   []string{"1.24.0", "1.25.0", "1.25.3", "1.26.0", "1.26.11", "1.27.0rc1", "1.27.4"},
			want: []string{"1.27", "1.26", "1.25", "1.24"},
		},
		"majors past 10": {
			in:   []string{"20.1.0", "20.19.2", "21.7.3", "22.0.0", "22.12.0", "23.11.1", "24.4.0", "25.1.0", "25.2.0", "25.3.0"},
			want: []string{"25", "24", "23", "22", "21", "20"},
		},
		"a low major with several behind it": {
			in:   []string{"2.7.8", "3.3.6", "3.4.1", "4.0.0"},
			want: []string{"4.0", "3.4", "3.3", "2.7"},
		},
		"pre-releases and builds left out": {
			in:   []string{"3.13.1", "3.14.0", "3.15.0a1", "3.15.0-dev", "pypy3.10-7.3.17"},
			want: []string{"3.14", "3.13"},
		},
	}
	for name, c := range cases {
		if got := releaseLines(c.in); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
	// Only the newest few lines are offered.
	var many []string
	for i := 0; i < 20; i++ {
		many = append(many, fmt.Sprintf("1.%d.0", i))
	}
	if got := releaseLines(many); len(got) != 8 || got[0] != "1.19" {
		t.Errorf("many: got %v", got)
	}
}

// The install dropdown's lines come from mise's list, cached with the latest.
func TestListRuntimes_offersReleaseLinesFromMise(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	if got := strings.Join(ListRuntimes()[0].Lines, ","); got != "3.4,3.3,3.0" {
		t.Fatalf("lines = %q", got)
	}
}

// A definition pinned to a line only takes a default within it, which is all
// its page can show as lerd's.
func TestSetRuntimeDefault_staysWithinTheDefinitionsPin(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	def := "name: rusty\nversion: \"1\"\nlabel: Rusty\ndev_server:\n  command: lerdtest-cargo run\n  create: sh -c true\n  runtime: {name: lerdtest-rust, version: \"1.80\", label: LerdRust, binary: [lerdtest-cargo]}\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "rusty@1.yaml"), []byte(def), 0644); err != nil {
		t.Fatal(err)
	}
	miseHolding(t, home, miseLog, false)
	if err := setRuntimeDefault("lerdtest-rust", "3.0.0"); err == nil || !strings.Contains(err.Error(), "1.80") {
		t.Fatalf("err = %v", err)
	}
	if log, _ := os.ReadFile(miseLog); strings.Contains(string(log), "use -g") {
		t.Fatalf("mise ran %q", log)
	}
}

// gitWorktree lays out a worktree of sitePath the way git does, enough for
// DetectWorktrees, and returns its checkout dir.
func gitWorktree(t *testing.T, sitePath, branch string) string {
	t.Helper()
	wt := t.TempDir()
	meta := filepath.Join(sitePath, ".git", "worktrees", branch)
	if err := os.MkdirAll(meta, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(meta, "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(meta, "gitdir"), []byte(filepath.Join(wt, ".git")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return wt
}

// A worktree's own pin counts like a site's: it lists under that version and
// holds its removal back.
func TestRemoveRuntimeVersion_refusesWhileAWorktreeRunsOnIt(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	main := t.TempDir()
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: main, Framework: "rusty"}); err != nil {
		t.Fatal(err)
	}
	wt := gitWorktree(t, main, "feat")
	if err := os.WriteFile(filepath.Join(wt, ".pin"), []byte("3.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := ListRuntimes()[0].WorktreesByVersion["3.0.0"]; strings.Join(got, ",") != "feat.app.test" {
		t.Fatalf("3.0.0 held by worktrees %v", got)
	}
	if err := removeRuntimeVersion("lerdtest-rust", "3.0.0", io.Discard); err == nil || !strings.Contains(err.Error(), "feat.app.test") {
		t.Fatalf("err = %v", err)
	}
}

// A site pinned to the very version that is the default still reads as pinned,
// so its dropdown can drop the pin.
func TestListRuntimes_tellsAPinFromTheDefault(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	pinned, plain := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(pinned, ".pin"), []byte("1.82.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"pinned": pinned, "plain": plain} {
		if err := config.AddSite(config.Site{Name: name, Domains: []string{name + ".test"}, Path: dir, Framework: "rusty"}); err != nil {
			t.Fatal(err)
		}
	}
	pins := ListRuntimes()[0].SitePins
	if pins["pinned.test"] != "1.82.0" || pins["plain.test"] != "" {
		t.Fatalf("pins = %v", pins)
	}
}

// A release list mise could not give is not kept as an empty one: once an
// install brings mise up, the next look has the lines.
func TestListRuntimes_retriesReleaseLinesAfterAFailure(t *testing.T) {
	home, miseLog := runtimeFixture(t)
	miseHolding(t, home, miseLog, false)
	fail := filepath.Join(home, "mise-holds.lsfail")
	if err := os.WriteFile(fail, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := ListRuntimes()[0].Lines; len(got) != 0 {
		t.Fatalf("lines with mise failing = %v", got)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	if err := installRuntimeVersion("lerdtest-rust", "3.3", io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ListRuntimes()[0].Lines, ","); got != "3.4,3.3,3.0" {
		t.Fatalf("lines after the install = %q", got)
	}
}
