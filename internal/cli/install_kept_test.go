package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/installui"
)

// keptFacts is a machine Lerd was uninstalled from with its data kept: alphadb and
// gammadb-9 ran there, and box.
func keptFacts() wizardFacts {
	f := freshFacts()
	f.first, f.dnsWas, f.tld = false, true, "test"
	off := false
	f.kept = &keptSetup{node: &off, ports: nginxPair{80, 443}, appOff: true, services: []config.PresetMeta{
		{Name: "alphadb", Label: "AlphaDB", Category: "databases"},
		{Name: "gammadb-9", Category: "databases"},
		{Name: "box", Category: "storage"},
	}}
	return f
}

func TestAReinstallHasTheSavedChoicesPicked(t *testing.T) {
	f := keptFacts()
	a := answersFor(f, nil)
	for key, want := range map[string]string{askSites: "dns", servicePrefix + "alphadb": "yes", servicePrefix + "gammadb-9": "yes", servicePrefix + "betadb": "no",
		servicePrefix + "box": "yes", servicePrefix + "cachet": "no", servicePrefix + "post": "no", askNode: "no", askApp: "no", askMCP: "yes", askDatabase: "", askPorts: ""} {
		if a[key] != want {
			t.Errorf("%s = %q, want %q", key, a[key], want)
		}
	}
	f.dnsWas = false
	if a := answersFor(f, nil); a[askSites] != "localhost" {
		t.Errorf("sites = %q, want what was saved", a[askSites])
	}
	if p := installPages(f)[0]; !strings.Contains(p.Note, "picked") {
		t.Errorf("nothing says the choices are the saved ones: %q", p.Note)
	}
}

func TestAReinstallOnlyInstallsWhatIsNew(t *testing.T) {
	f := keptFacts()
	c := f.choices(answersFor(f, nil))
	if s := c.services(); len(s) != 0 {
		t.Errorf("installs %v again", s)
	}
	if s := c.unpicked(); len(s) != 0 {
		t.Errorf("drops %v", s)
	}
	c = f.choices(answersFor(f, installui.Answers{servicePrefix + "alphadb": "no", servicePrefix + "post": "yes"}))
	if s := c.services(); !slices.Equal(s, []string{"post"}) {
		t.Errorf("installs %v, want only the new one", s)
	}
	if s := c.unpicked(); !slices.Equal(s, []string{"alphadb"}) {
		t.Errorf("drops %v, want only the unticked one", s)
	}
}

func TestAReinstallCanChangeThePorts(t *testing.T) {
	f := keptFacts()
	f.kept.ports, f.highPorts = nginxPair{18080, 18443}, nginxPair{18080, 18443}
	c := f.choices(answersFor(f, nil))
	if p, asked := c.ports(); !asked || p == nil || *p != f.highPorts {
		t.Errorf("kept as they were: %v %v", p, asked)
	}
	c = f.choices(answersFor(f, installui.Answers{askPorts: "standard"}))
	if p, _ := c.ports(); p == nil || *p != (nginxPair{80, 443}) {
		t.Errorf("back to the usual ports: %v", p)
	}
}

func TestAReinstallAsksWhereThingsRunOnAMac(t *testing.T) {
	f := keptFacts()
	f.reask, f.appleReady, f.savedPHP, f.savedContainers = true, true, config.PHPRuntimeContainer, config.ContainerRuntimePodman
	f.kept.memoryMiB = 6144
	a := answersFor(f, nil)
	if a[askPHP] != config.PHPRuntimeContainer || a[askContainers] != config.ContainerRuntimePodman || a.Number(askMemory) != 6144 {
		t.Errorf("%v", a)
	}
	// The size was for PHP in the VM too.
	if a := answersFor(f, installui.Answers{askPHP: config.PHPRuntimeNative}); a.Number(askMemory) == 6144 {
		t.Error("moving PHP out of the VM kept the size picked for it")
	}
}

// One set of tools can come from a kept service and from one on offer.
func TestAToolIsAskedAboutOnce(t *testing.T) {
	f := keptFacts()
	f.conflicts = func(string) []string { return []string{"alpha"} }
	n := 0
	for _, it := range toolsPage(f).Items {
		if it.Key == shimPrefix+"alpha" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestAReinstallIsKnownByWhatTheUninstallLeft(t *testing.T) {
	toolHome(t)
	if readKeptSetup() != nil {
		t.Fatal("a machine without Lerd counts as a reinstall")
	}
	if err := config.SetKeptServices(nil); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveCustomService(&config.CustomService{Name: "gammadb-9", Image: "x", Preset: "gammadb", Category: "databases"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveCustomService(&config.CustomService{Name: "mine", Image: "x"}); err != nil {
		t.Fatal(err)
	}
	k := readKeptSetup()
	if k == nil || len(k.services) != 1 || k.services[0].Name != "gammadb-9" {
		t.Fatalf("%+v, want the service Lerd can install again and not the user's own", k)
	}
	if err := config.ClearKeptServices(); err != nil {
		t.Fatal(err)
	}
	if readKeptSetup() != nil {
		t.Error("an install that has finished counts as a reinstall")
	}
}

func TestAnUntickedServiceKeepsItsDataAndStaysAway(t *testing.T) {
	toolHome(t)
	var removed []string
	was := removeKeptServiceFn
	t.Cleanup(func() { removeKeptServiceFn = was })
	removeKeptServiceFn = func(name string) error { removed = append(removed, name); return nil }
	if err := config.SaveCustomService(&config.CustomService{Name: "gammadb-9", Image: "x", Preset: "gammadb"}); err != nil {
		t.Fatal(err)
	}
	f := keptFacts()
	f.choices(answersFor(f, installui.Answers{servicePrefix + "alphadb": "no", servicePrefix + "gammadb-9": "no"})).dropUnpicked()
	if !slices.Equal(removed, []string{"gammadb-9"}) {
		t.Errorf("removed %v", removed)
	}
	if !config.ServiceIsRemoved("alphadb") || config.ServiceIsRemoved("box") {
		t.Error("a site that lists the unticked one would bring it back, or a ticked one stays away")
	}
}

func TestAServiceThereInItsDefaultVersionIsNotOfferedAgain(t *testing.T) {
	f := keptFacts()
	f.presets = append(slices.DeleteFunc(f.presets, func(p config.PresetMeta) bool { return p.Name == "gammadb" }),
		config.PresetMeta{Name: "gammadb", Label: "GammaDB", Category: "databases", DefaultVersion: "9", Versions: []config.PresetVersion{{Tag: "9"}, {Tag: "10"}}})
	a := answersFor(f, nil)
	if _, twice := a[servicePrefix+"gammadb"]; twice {
		t.Error("gammadb is listed next to gammadb-9, which is the same one")
	}
	if a[servicePrefix+"gammadb-9"] != "yes" {
		t.Error("the one that was there is gone from the list")
	}
}

func TestAnotherVersionIsNamedLikeItsService(t *testing.T) {
	preset := config.PresetMeta{Name: "gammadb", Label: "GammaDB"}
	for _, c := range []struct{ name, version, want string }{
		{"gammadb", "", "GammaDB"}, {"gammadb-9-1", "9.1", "GammaDB 9.1"}, {"reports", "9.1", ""},
	} {
		s := &config.CustomService{Name: c.name, Preset: "gammadb", PresetVersion: c.version}
		if got := keptLabel(s, preset); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPortsGivenAsOptionsAreNotAskedAboutOnAReinstall(t *testing.T) {
	f := keptFacts()
	f.kept.ports, f.highPorts = nginxPair{18080, 18443}, nginxPair{} // no pair is looked up when the options name one
	a := answersFor(f, nil)
	if a[askPorts] != "" {
		t.Errorf("the ports question shows, with %q picked", a[askPorts])
	}
	if p, asked := f.choices(a).ports(); asked || p != nil {
		t.Errorf("the options lose to %v", p)
	}
}

func TestPortsHeldByLerdsOwnNginxAreStillThePickedOnes(t *testing.T) {
	was := portsNginxRunningFn
	t.Cleanup(func() { portsNginxRunningFn = was })
	list, pair := "LISTEN 0 5 127.0.0.1:18080 0.0.0.0:*\n", nginxPair{18080, 18443}
	for _, ours := range []bool{true, false} {
		portsNginxRunningFn = func() bool { return ours }
		if got := usableByNginx(list, pair); got != ours {
			t.Errorf("held by Lerd %v: usable %v", ours, got)
		}
	}
	if !usableByNginx("", pair) {
		t.Error("free ports are not usable")
	}
}

// Starting at login is asked with the full set of questions, picked as saved,
// so a retried install or a reinstall keeps it off when it was turned off.
func TestStartAtLoginIsAsked(t *testing.T) {
	if a := answersFor(freshFacts(), nil); a[askAutostart] != "yes" {
		t.Errorf("fresh: %q", a[askAutostart])
	}
	for _, f := range []wizardFacts{keptFacts(), freshFacts()} {
		f.autostartOff = true
		if a := answersFor(f, nil); a[askAutostart] != "no" {
			t.Errorf("turned off before (first=%v): %q", f.first, a[askAutostart])
		}
	}
	f := freshFacts()
	f.first = false
	if _, asked := answersFor(f, nil)[askAutostart]; asked {
		t.Error("a rerun asked again")
	}
}

// Ticked is saved first, as install skips images and starts while it is off.
// Unticked goes through lerd autostart disable once everything is up.
func TestStartAtLoginIsAppliedWhereItDoesNoHarm(t *testing.T) {
	toolHome(t)
	var disabled []bool
	prev := applyAutostartFn
	t.Cleanup(func() { applyAutostartFn = prev })
	applyAutostartFn = func(d bool) error { disabled = append(disabled, d); return nil }
	off := installChoices{Answers: installui.Answers{askAutostart: "no"}}
	off.autostartBefore()
	if cfg, _ := config.LoadGlobal(); cfg != nil && cfg.Autostart.Disabled {
		t.Fatal("unticked was saved before the install ran")
	}
	off.autostartAfter()
	if len(disabled) != 1 || !disabled[0] {
		t.Fatalf("unticked was not turned off at the end: %v", disabled)
	}

	cfg, _ := config.LoadGlobal()
	cfg.Autostart.Disabled = true
	config.SaveGlobal(cfg)
	on := installChoices{Answers: installui.Answers{askAutostart: "yes"}}
	on.autostartBefore()
	if cfg, _ := config.LoadGlobal(); cfg.Autostart.Disabled {
		t.Error("ticked again, yet it stays off for the install")
	}
	on.autostartAfter()
	(installChoices{Answers: installui.Answers{}}).autostartAfter()
	if len(disabled) != 1 {
		t.Errorf("turned off without being unticked: %v", disabled)
	}
}
