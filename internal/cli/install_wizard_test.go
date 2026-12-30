package cli

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/installui"
)

func freshFacts() wizardFacts {
	return wizardFacts{first: true, askDNS: true, offerApp: true, askNotify: true, offerMCP: true, nodeAt: "nvm", hostGiB: 16,
		presets: []config.PresetMeta{
			{Name: "alphadb", Label: "AlphaDB", Description: "Alpha database", Category: "databases", DefaultVersion: "8.4",
				Versions: []config.PresetVersion{{Tag: "8.4", Label: "8.4 LTS (default)"}}},
			{Name: "betadb", Description: "Alpha look-alike", Category: "databases", EnvRole: "alphadb"},
			{Name: "gammadb", Description: "Gamma database", Category: "databases"},
			{Name: "box", Description: "Storage", Category: "storage"},
			{Name: "cachet", Description: "Cache", Category: "cache"},
			{Name: "post", Description: "Mail catcher", Category: "mail"},
		},
		conflicts: func(preset string) []string {
			return map[string][]string{"alphadb": {"alpha", "alphadump"}, "betadb": {"alpha", "alphadump"}, "gammadb": {"gsql"}}[preset]
		}}
}

// answersFor is what someone answers who makes these changes and presses enter
// for the rest.
func answersFor(f wizardFacts, changes installui.Answers) installui.Answers {
	return installui.Resolve(installPages(f), changes)
}

func TestWizardDefaultsOnAFreshMachine(t *testing.T) {
	got := answersFor(freshFacts(), nil)
	want := installui.Answers{"sites": "dns", "database": "alphadb", "service:box": "no", "service:cachet": "yes", "service:post": "yes",
		"node": "yes", "shim:alpha,alphadump": "no", "app": "yes", "mcp": "yes", "autostart": "yes"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if s := (installChoices{Answers: got}).services(); !slices.Equal(s, []string{"alphadb", "cachet", "post"}) {
		t.Errorf("installs %v", s)
	}
}

// Only what applies to this machine is asked, so a re-run with everything
// settled goes straight to the install.
func TestWizardAsksOnlyWhatIsOpen(t *testing.T) {
	if a := answersFor(wizardFacts{conflicts: func(string) []string { return nil }}, nil); len(a) != 0 {
		t.Errorf("a settled re-run is asked %v", a)
	}
	rerun := wizardFacts{tld: "localhost", dnsWant: true, hasSites: true, conflicts: func(p string) []string {
		if p == "" {
			return []string{"alphadump"}
		}
		return nil
	}}
	if a := answersFor(rerun, nil); fmt.Sprint(a) != fmt.Sprint(installui.Answers{"tld": "yes", "shim:alphadump": "no"}) {
		t.Errorf("re-run: %v", a)
	}
	offline := freshFacts()
	offline.presets = nil
	if a := answersFor(offline, nil); a["database"] != "" || len((installChoices{Answers: a}).services()) != 0 {
		t.Errorf("without the store: %v", a)
	}
}

// Leaving .test on a machine that has sites asks about them on the same screen.
func TestExistingSitesFollowTheEnding(t *testing.T) {
	f := freshFacts()
	f.dnsWas, f.tld, f.hasSites = true, "test", true
	if a := answersFor(f, nil); a["tld"] != "" {
		t.Error("asked with nothing to move")
	}
	if a := answersFor(f, installui.Answers{"sites": "localhost"}); a["tld"] != "yes" {
		t.Error("not asked, so the install would ask in the terminal")
	}
}

func TestShimQuestionFollowsTheDatabase(t *testing.T) {
	for db, want := range map[string]string{"alphadb": "shim:alpha,alphadump", "betadb": "shim:alpha,alphadump", "gammadb": "shim:gsql", noDatabase: ""} {
		a := answersFor(freshFacts(), installui.Answers{"database": db})
		var got []string
		for k := range a {
			if strings.HasPrefix(k, shimPrefix) {
				got = append(got, k)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %q", db, got, want)
		}
	}
}

func TestDatabasesPutStandInsAfterTheirDefault(t *testing.T) {
	var names []string
	for _, p := range freshFacts().databases() {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, " "); got != "alphadb betadb gammadb" {
		t.Fatal(got)
	}
	if s := about(freshFacts().presets[0]); s != "Alpha database. Installs 8.4 LTS." {
		t.Errorf("%q", s)
	}
}

func TestMacQuestions(t *testing.T) {
	f := freshFacts()
	f.mac, f.appleReady = true, true
	if a := answersFor(f, nil); a["php"] != "native" || a["containers"] != "apple" || a["memory"] != "" {
		t.Errorf("defaults: %v", a)
	}
	if a := answersFor(f, installui.Answers{"php": "container", "containers": "apple"}); a["containers"] != "podman" || a["memory"] != "3072" {
		t.Errorf("Apple containers without native PHP: %v", a)
	}
	if a := answersFor(f, installui.Answers{"containers": "apple"}); a["containers"] != "apple" || a["memory"] != "" {
		t.Errorf("Apple containers: %v", a)
	}
	f.appleReady = false // an Intel Mac
	if a := answersFor(f, installui.Answers{"containers": "apple"}); a["containers"] != "podman" {
		t.Errorf("Intel: %v", a)
	}
}

func TestBusyPortsAreAsked(t *testing.T) {
	f := freshFacts()
	f.busyPorts, f.highPorts = []string{"80"}, nginxPair{18080, 18443}
	c := f.choices(answersFor(f, nil))
	if p, asked := c.ports(); p != nil || !asked {
		t.Errorf("default: %v %v", p, asked)
	}
	c.Answers = answersFor(f, installui.Answers{"ports": "high"})
	if p, _ := c.ports(); p == nil || *p != f.highPorts {
		t.Errorf("high: %v", p)
	}
	if p, asked := (installChoices{}).ports(); p != nil || asked {
		t.Error("a plain run counts as asked")
	}
}

// What the screen did not ask is still asked in the terminal, and only that.
func TestUnaskedQuestionsFallBack(t *testing.T) {
	asked := 0
	ask := func(string) (bool, bool) { asked++; return true, true }
	c := installChoices{Answers: installui.Answers{"app": "no", "shim:alpha,alphadump": "yes"}}
	if yes, ok := c.asker("app", ask)(""); yes || !ok || asked != 0 {
		t.Error("asked again, or lost the no")
	}
	if yes, _ := c.asker("mcp", ask)(""); !yes || asked != 1 {
		t.Error("did not ask")
	}
	prompt := c.shims(func(string) (bool, bool) { asked++; return false, true })
	if yes, ok := prompt("alphadump"); !yes || !ok || asked != 1 {
		t.Error("shim answer not used")
	}
	if yes, _ := prompt("other"); yes || asked != 2 {
		t.Error("a tool that was not on the screen is not asked about")
	}
	if _, ok := (installChoices{}).shims(nil)("alphadump"); ok {
		t.Error("decided with nobody to ask")
	}
}

func TestDNSAnswerWinsOverWhatAFailedTrySaved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for answer, want := range map[string]bool{"dns": true, "localhost": false} {
		got, have, _, _ := resolveDNSChoice(false, true, "", installChoices{Answers: installui.Answers{"sites": answer}})
		if got != want || !have {
			t.Errorf("%s: %v", answer, got)
		}
	}
}

func TestRuntimesFollowThePicksAndFallBack(t *testing.T) {
	php, containers, cur := installPHPRuntimeFn, installContainerRuntimeFn, currentPHPRuntimeFn
	defer func() { installPHPRuntimeFn, installContainerRuntimeFn, currentPHPRuntimeFn = php, containers, cur }()
	currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeContainer, nil }
	var calls []string
	broken := false
	installPHPRuntimeFn = func(m string) error {
		calls = append(calls, m)
		if broken && m == "native" {
			return errors.New("no build")
		}
		return nil
	}
	installContainerRuntimeFn = func(m string) error { calls = append(calls, m); return nil }
	for _, c := range []struct {
		php, containers string
		broken          bool
		want            string
	}{
		{"", "", false, ""},
		{"container", "podman", false, ""},
		{"native", "podman", false, "native"},
		{"native", "apple", false, "native apple"},
		{"native", "apple", true, "native container"},
	} {
		calls, broken = nil, c.broken
		installChoices{Answers: installui.Answers{"php": c.php, "containers": c.containers}}.applyRuntimes()
		if got := strings.Join(calls, " "); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestPickedMachineSizeIsUsedAtOnce(t *testing.T) {
	defer func() { pickedMachineMiB = 0 }()
	installChoices{Answers: installui.Answers{"php": "container", "memory": "4608"}}.useMachineChoice()
	if got := machineMemoryTargetMiB(nil, 16); got != 4608 {
		t.Errorf("%d MiB", got)
	}
	installChoices{Answers: installui.Answers{"php": "native", "containers": "apple"}}.useMachineChoice()
	if got := machineMemoryTargetMiB(nil, 32); got != nativeVMMemoryMiB {
		t.Errorf("%d MiB for a machine Apple containers leave idle", got)
	}
}

func TestTLDAfter(t *testing.T) {
	for _, c := range []struct {
		tld       string
		was, want bool
		out       string
	}{{"test", true, false, "localhost"}, {"localhost", false, true, "test"}, {"mine", true, false, "mine"}, {"test", true, true, "test"}} {
		if got := tldAfter(c.tld, c.was, c.want); got != c.out {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestASecondDatabaseIsNeverTheDefault(t *testing.T) {
	f := freshFacts()
	f.hasDatabase = true
	if a := answersFor(f, nil); a["database"] != noDatabase {
		t.Errorf("enter all the way installs %s next to the one already there", a["database"])
	}
}

func TestServicePagesSayMoreCanComeLater(t *testing.T) {
	for _, p := range installPages(freshFacts()) {
		want := p.Name == "Database" || p.Name == "Services"
		if (p.Note != "") != want || len(p.Note) > 42 {
			t.Errorf("%s: note %q", p.Name, p.Note)
		}
	}
}

// Taking the recommended size drops the one an earlier try saved, or the machine
// would keep starting with that.
func TestTheRecommendedMachineSizeClearsAnOlderPick(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	saved := func() int64 {
		cfg, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.MachineMemoryMiB
	}
	pick := func(mib int64) {
		t.Helper()
		if err := (installChoices{Answers: installui.Answers{askMemory: strconv.FormatInt(mib, 10)}}).saveMachineChoice(); err != nil {
			t.Fatal(err)
		}
	}
	recommended := wizardFacts{hostGiB: wizardHostGiB()}.machineMiB(false)
	pick(recommended + 1024)
	if saved() != recommended+1024 {
		t.Fatalf("saved %d", saved())
	}
	if err := (installChoices{}).saveMachineChoice(); err != nil || saved() == 0 {
		t.Errorf("an install that did not ask changed it: %d, %v", saved(), err)
	}
	pick(recommended)
	if saved() != 0 {
		t.Errorf("still %d", saved())
	}
}

func TestAServiceThatFailsToInstallDoesNotStopTheRest(t *testing.T) {
	pick, pull := installPickFn, pullPicksFn
	t.Cleanup(func() { installPickFn, pullPicksFn = pick, pull })
	pullPicksFn = func([]string) {}
	var tried []string
	installPickFn = func(name string) error {
		tried = append(tried, name)
		if name == "box" {
			return errors.New("no such image")
		}
		return nil
	}
	f := freshFacts()
	c := f.choices(answersFor(f, installui.Answers{servicePrefix + "box": "yes", servicePrefix + "cachet": "yes", servicePrefix + "post": "yes"}))
	c.installServices()
	want := c.services()
	if len(want) < 3 || !slices.Equal(tried, want) {
		t.Errorf("tried %v, want all of %v", tried, want)
	}
}

func TestThePackagesPageShowsWhenSitesStillNeedPodman(t *testing.T) {
	apple := installui.Answers{askPHP: config.PHPRuntimeNative, askContainers: config.ContainerRuntimeApple}
	f := wizardFacts{packages: func(bool) []neededPackage { return []neededPackage{{name: "engine", required: true}} }}
	shows := func() bool { return packagesPage(f).Items[0].Show(apple) }
	if shows() {
		t.Error("asks for Podman on a Mac that goes without it")
	}
	f.needsPodman = true
	if !shows() {
		t.Error("the sites need Podman, and it comes up only halfway through")
	}
}
