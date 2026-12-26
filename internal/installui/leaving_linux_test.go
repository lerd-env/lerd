package installui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/feedback"
)

var testLeaving = Wording{Window: "Uninstalling Lerd", Tagline: "uninstall", Stopped: "The uninstall stopped", Done: "Lerd is uninstalled",
	Cancelled: "Nothing was removed.", Interrupted: "Uninstall stopped.", Start: func(a Answers) string {
		if a["data"] == "delete" {
			return "uninstall and delete my data"
		}
		return "uninstall"
	}}

func leavingPages() []Page {
	return []Page{
		{Title: Say("What should happen to your data?"), Items: []Item{{Key: "data", Kind: Radio, Options: []Option{{Key: "keep", Title: "Keep it"}, {Key: "delete", Title: "Delete it"}}}}},
		{Title: Say("Ready to uninstall Lerd"), Summary: func(a Answers) []Group {
			gone, kept := []string{"Lerd, its containers and its DNS setup", "PHP images"}, []string{"The code in your projects"}
			if a["data"] == "delete" {
				gone = append(gone, "Databases, settings and certificates")
			} else {
				kept = append(kept, "Databases, settings and certificates")
			}
			return []Group{{Title: "Will be removed", Lines: gone, Gone: true}, {Title: "Will stay", Lines: kept}}
		}},
	}
}

var leftBehind = []string{"config kept at /home/someone/.config/lerd", "data kept at /home/someone/.local/share/lerd"}

func leaving(m model) model {
	m.s.opts.Leaving, m.s.opts.Wording = true, &testLeaving
	m.s.opts.OpenLabel = nil // there is nothing to open
	m.s.opts.Closing = func() []string { return leftBehind }
	return m
}

func TestTheSummaryFitsEveryTerminalSize(t *testing.T) {
	for _, dark := range []bool{true, false} {
		setBackground(dark)
		m := leaving(at("run"))
		m.stage, m.form = asking, newForm(leavingPages())
		m.form.goTo(1)
		everySize(t, m, "keep", "Uninstall", []string{"Will be removed", "Will stay", "PHP images", "DNS setup"})
		m.form.picked["data"] = "delete"
		everySize(t, m, "delete", "Uninstall and delete", []string{"Will be removed", "✗ Databases, settings and certificates"})
	}
	setBackground(true)
}

func TestTheSummaryIsAPageLikeTheOthers(t *testing.T) {
	m := leaving(at("run"))
	m.stage, m.form, m.s.begin = asking, newForm(leavingPages()), make(chan Answers, 1)
	m = keys(m, kEnter)
	if m.stage != asking || !shows(m, "Ready to uninstall Lerd") {
		t.Fatal("the summary did not come after the last question")
	}
	for _, k := range []string{"up", "down", "left", "right", "space", "x"} {
		n, _ := m.answer(k)
		m = n.(model)
	}
	if m.stage != asking || !shows(m, "Ready to uninstall Lerd") {
		t.Fatal("a key other than enter left the summary")
	}
	if b := keys(m, kEsc); !shows(b, "What should happen to your data?") {
		t.Fatal("esc does not go back to the question")
	}
	if keys(m, kEnter, kEnter).stage == asking { // the form is back on the question
		t.Fatal("enter does not go on from the summary")
	}
}

func TestTheFinishOfALeavingRun(t *testing.T) {
	for _, dark := range []bool{true, false} {
		setBackground(dark)
		m := leaving(at("done"))
		everySize(t, m, "gone", "Lerd is uninstalled", []string{"Close", "/home/someone/.config/lerd", "/home/someone/.local/share/lerd"})
		for _, no := range []string{"Dashboard", "First site", "Open"} {
			if m.w, m.h = 100, 30; shows(m, no) {
				t.Errorf("%q is on the finish screen with Lerd gone", no)
			}
		}
		m = leaving(at("donewarn"))
		everySize(t, m, "gone with warnings", "Lerd is uninstalled", []string{"⚠", "Close"})
		m = leaving(at("fail"))
		everySize(t, m, "stopped", "The uninstall stopped", nil)
	}
	setBackground(true)
	m := leaving(at("done"))
	if _, _ = m.key("enter"); <-m.s.choices != closeIt {
		t.Error("the only button does not close")
	}
}

// The logo lights up from the bottom as Lerd comes and goes dark from the top.
func TestTheLogoGoesDark(t *testing.T) {
	m := leaving(at("run"))
	for _, frac := range []float64{0, .25, 1} {
		if m.snap.frac = frac; m.look().frac != 1-frac {
			t.Errorf("at %v the logo is lit to %v", frac, m.look().frac)
		}
	}
	if m.s.opts.Leaving = false; m.look().frac != 1 {
		t.Error("an install no longer lights the logo")
	}
}

// The whole way out: no welcome, the summary, and in the terminal afterwards
// what is left, with the log somewhere that survived.
func TestFromQuestionsToGone(t *testing.T) {
	te := newTerm(t)
	log := filepath.Join(t.TempDir(), "uninstall.log")
	done := make(chan error, 1)
	var got Answers
	go func() {
		out, err := Run(Options{Phases: testPhases(), LogFile: log, Command: "lerd uninstall", Questions: leavingPages, Wait: true,
			Wording: &testLeaving, Leaving: true, Closing: func() []string { return leftBehind }}, func(a Answers) error {
			got = a
			feedback.Start("Removing service units").OK("")
			return nil
		})
		if err == nil && out.OpenDashboard {
			err = errors.New("opened a dashboard that is gone")
		}
		done <- err
	}()
	te.wait("What should happen")
	te.typed("\x1b[B\r")
	te.wait("Uninstall and delete my data")
	te.typed("\r")
	te.wait("Lerd is uninstalled")
	te.typed("\r")
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	te.wait(altOff)
	te.wait("Lerd is uninstalled")
	te.wait(leftBehind[1])
	te.wait(log)
	if got["data"] != "delete" {
		t.Errorf("the uninstall got %v", got)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "Removing service units") {
		t.Errorf("log: %q", b)
	}
}
