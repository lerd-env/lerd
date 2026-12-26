package cli

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/installui"
	"github.com/geodro/lerd/internal/winshim"
)

var everything = uninstallFacts{images: true, ca: true, desktopApp: true, survey: true,
	envs: []string{"/home/me/Code/shop", "/home/me/Code/blog"}, globals: []string{"yarn", "eslint"}, npm: "/usr/bin/npm"}

func uninstallPicks(f uninstallFacts, changes installui.Answers) installui.Answers {
	return installui.Resolve(uninstallPages(f), changes)
}

// Enter on every page takes all of Lerd off the machine but the data, leaves the
// projects alone, and tells nobody why.
func TestUninstallWizard_DefaultsRemoveAllButTheData(t *testing.T) {
	p := uninstallPlanFrom(everything, uninstallPicks(everything, nil))
	want := uninstallPlan{removeMCP: true, removeMkcertCA: true, purgeImages: true, removeDesktopApp: true}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("plan = %+v\nwant   %+v", p, want)
	}
}

func TestUninstallWizard_UntickedStays(t *testing.T) {
	p := uninstallPlanFrom(everything, uninstallPicks(everything, installui.Answers{askImages: "no", askCA: "no", askAIFiles: "no", askDesktopGone: "no"}))
	if !reflect.DeepEqual(p, uninstallPlan{}) {
		t.Fatalf("plan = %+v, want nothing beyond lerd itself removed", p)
	}
}

func TestUninstallWizard_EveryPickReachesThePlan(t *testing.T) {
	p := uninstallPlanFrom(everything, uninstallPicks(everything, installui.Answers{askData: "delete", askImages: "yes", askCA: "yes",
		askAIFiles: "yes", askDesktopGone: "yes", askEnvs: "yes", askWhy: "heavy", askWords: "  too much RAM "}))
	want := uninstallPlan{removeData: true, removeMCP: true, removeMkcertCA: true, purgeImages: true, removeDesktopApp: true,
		restoreEnvs: everything.envs, reinstallNPM: "/usr/bin/npm", reason: "heavy", comment: "too much RAM"}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("plan = %+v\nwant   %+v", p, want)
	}
}

// The packages only go with the data, so there is nothing to ask when it stays.
func TestUninstallWizard_GlobalPackagesOnlyWithTheData(t *testing.T) {
	if _, asked := uninstallPicks(everything, nil).Yes(askGlobals); asked {
		t.Error("asked about npm packages that stay where they are")
	}
	no := uninstallPicks(everything, installui.Answers{askData: "delete", askGlobals: "no"})
	if p := uninstallPlanFrom(everything, no); p.reinstallNPM != "" {
		t.Error("a no still moves the packages")
	}
	f := everything
	f.npm = ""
	if _, asked := uninstallPicks(f, installui.Answers{askData: "delete"}).Yes(askGlobals); asked {
		t.Error("offered an npm this machine does not have")
	}
}

func TestUninstallWizard_AsksOnlyAboutWhatIsThere(t *testing.T) {
	a := uninstallPicks(uninstallFacts{}, installui.Answers{askData: "delete"})
	for _, key := range []string{askImages, askCA, askDesktopGone, askEnvs, askGlobals, askWhy} {
		if v, asked := a[key]; asked {
			t.Errorf("%s = %q was asked with nothing to remove", key, v)
		}
	}
}

func summaryText(a installui.Answers) (gone, stays string) {
	for _, g := range uninstallSummary(a) {
		if s := strings.Join(g.Lines, "\n"); g.Gone {
			gone += s
		} else {
			stays += s
		}
	}
	return
}

func TestUninstallWizard_TheLastPageSaysWhatGoesAndWhatStays(t *testing.T) {
	gone, stays := summaryText(uninstallPicks(everything, installui.Answers{askCA: "no"}))
	if strings.Contains(gone, "Databases") || !strings.Contains(stays, "Databases") || !strings.Contains(stays, "HTTPS") {
		t.Errorf("keeping: gone %q, stays %q", gone, stays)
	}
	if got := uninstallStart(uninstallPicks(everything, nil)); got != "uninstall" {
		t.Errorf("start = %q", got)
	}
	del := uninstallPicks(everything, installui.Answers{askData: "delete", askCA: "yes"})
	gone, stays = summaryText(del)
	if !strings.Contains(gone, "Databases") || strings.Contains(stays, "Databases") || !strings.Contains(gone, "HTTPS") || !strings.Contains(stays, "projects") {
		t.Errorf("deleting: gone %q, stays %q", gone, stays)
	}
	if got := uninstallStart(del); got != "uninstall and delete my data" {
		t.Errorf("start = %q", got)
	}
}

// Every reason on the page is one the feedback Worker knows, plus skipping.
func TestUninstallWizard_ReasonsMatchTheSurvey(t *testing.T) {
	for _, p := range uninstallPages(everything) {
		for _, it := range p.Items {
			if it.Key != askWhy {
				continue
			}
			var got, want []string
			for _, o := range it.Options {
				got = append(got, o.Key)
			}
			for _, r := range uninstallReasons {
				want = append(want, r.key)
			}
			if !slices.Equal(got, append([]string{skipWhy}, want...)) {
				t.Errorf("reasons = %v", got)
			}
			return
		}
	}
	t.Fatal("no page asks why")
}

// The Windows side is one per PC and belongs to the distro and user that set it
// up, so another distro's uninstall leaves it.
func TestOtherWindowsSideOwner(t *testing.T) {
	distros := func(names ...string) func() ([]string, error) {
		return func() ([]string, error) { return names, nil }
	}
	users := func(name string) bool { return name == "me" || name == "anna" }
	for name, c := range map[string]struct {
		cfg     winshim.Config
		distros func() ([]string, error)
		want    string
	}{
		"this one":                 {winshim.Config{Distro: "Ubuntu", User: "me"}, distros("Ubuntu"), ""},
		"this one, other case":     {winshim.Config{Distro: "ubuntu", User: "me"}, distros("Ubuntu"), ""},
		"from before users":        {winshim.Config{Distro: "Ubuntu"}, distros("Ubuntu"), ""},
		"another distro":           {winshim.Config{Distro: "Debian", User: "me"}, distros("Ubuntu", "Debian"), "Debian"},
		"a distro that is gone":    {winshim.Config{Distro: "Debian", User: "me"}, distros("Ubuntu"), ""},
		"no list to check it with": {winshim.Config{Distro: "Debian", User: "me"}, func() ([]string, error) { return nil, errors.New("no") }, "Debian"},
		"another user here":        {winshim.Config{Distro: "Ubuntu", User: "anna"}, distros("Ubuntu"), "Ubuntu (user anna)"},
		"a user that is gone":      {winshim.Config{Distro: "Ubuntu", User: "bob"}, distros("Ubuntu"), ""},
	} {
		if got := otherWindowsSideOwner(c.cfg, "Ubuntu", "me", c.distros, users); got != c.want {
			t.Errorf("%s: owner = %q, want %q", name, got, c.want)
		}
	}
}

func TestParseDistroList(t *testing.T) {
	utf16 := []byte("U\x00b\x00u\x00n\x00t\x00u\x00\r\x00\n\x00\xe9\x00t\x00e\x00\r\x00\n\x00")
	if got := parseDistroList(utf16); !slices.Equal(got, []string{"Ubuntu", "éte"}) {
		t.Errorf("distros = %q", got)
	}
	if got := parseDistroList([]byte("Ubuntu\r\nDebian\r\n")); !slices.Equal(got, []string{"Ubuntu", "Debian"}) {
		t.Errorf("distros in UTF-8 = %q", got)
	}
}

func TestUninstallLeavesAnotherDistrosWindowsSide(t *testing.T) {
	for owner, removed := range map[string]bool{"": true, "Debian": false} {
		did, note := false, ""
		err := takeBackWindowsSide(owner, func() error { did = true; return nil }, func(s string) { note = s })
		if err != nil || did != removed {
			t.Errorf("owner %q: removed = %v, err = %v", owner, did, err)
		}
		if owner != "" && !strings.Contains(note, owner) {
			t.Errorf("nothing says the Windows side was kept for %s: %q", owner, note)
		}
	}
}

// The Podman VM is offered on its own, and only where there is one.
func TestUninstallWizard_ThePodmanVMIsOfferedWhenThereIsOne(t *testing.T) {
	if _, asked := uninstallPicks(everything, nil).Yes(askVM); asked {
		t.Error("asked about a Podman VM this machine does not have")
	}
	f := everything
	f.vm, f.vmIsLerds = true, true
	if p := uninstallPlanFrom(f, uninstallPicks(f, nil)); !p.removeVM {
		t.Error("enter keeps the Podman VM")
	}
	if p := uninstallPlanFrom(f, uninstallPicks(f, installui.Answers{askVM: "no"})); p.removeVM {
		t.Error("an unticked Podman VM is removed")
	}
}
