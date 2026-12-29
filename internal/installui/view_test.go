package installui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const longError = "composer download: Get https://getcomposer.org/download/composer.phar: dial tcp: lookup getcomposer.org: i/o timeout"

// at is a screen in a given state: "run", "jobs", "warn", "done", "donewarn", "fail".
func at(state string) model {
	s := &Screen{opts: Options{Phases: testPhases(), Dashboard: func() string { return "http://lerd.localhost" }, OpenLabel: func() string { return "Open the Lerd app" }},
		p: newProgress(testPhases()), choices: make(chan choice, 1)}
	for _, ph := range testPhases()[:6] {
		s.p.enter(ph.Name)
		s.p.write([]byte(" → Working on " + ph.Name + "… ✓\n"))
	}
	if state == "jobs" {
		for v := range 5 {
			s.p.startJob(fmt.Sprintf("PHP 8.%d", v+1))
		}
	}
	if strings.HasSuffix(state, "warn") {
		for range 3 {
			s.p.write([]byte(" ⚠ " + longError + "\n"))
		}
	}
	switch {
	case strings.HasPrefix(state, "done"):
		s.p.finish(nil)
	case state == "fail":
		s.p.finish(errors.New(longError))
	}
	m := newModel(s)
	m.stage = running
	return m.advance()
}

func TestFitsEveryTerminalSize(t *testing.T) {
	for _, dark := range []bool{true, false} {
		setBackground(dark)
		for state, want := range map[string][]string{
			"run": {"PHP"}, "jobs": {"PHP"}, "warn": {"PHP", "⚠"}, "done": {"Lerd is ready", "Close"},
			"donewarn": {"Lerd is ready", "⚠", "Close"}, "fail": {"The install stopped"},
		} {
			for _, opened := range []float64{0, .5, 1} {
				m := at(state)
				m.open, m.opened = opened > 0, opened
				m.snap = m.s.p.snap(true)
				for w := 1; w <= 240; w += 3 + w/8 {
					for h := 1; h <= 70; h += 1 + h/12 {
						m.w, m.h = w, h
						raw := m.render()
						lines := strings.Split(raw, "\n")
						name := fmt.Sprintf("%s %dx%d open=%v", state, w, h, opened)
						if len(lines) != h {
							t.Fatalf("%s: %d rows", name, len(lines))
						}
						for _, l := range lines {
							if ansi.StringWidth(l) > w {
								t.Fatalf("%s: line too wide", name)
							}
						}
						// Halfway the logo is on its way and the text comes back after.
						if opened == .5 || w < 34 || h < 8 {
							continue
						}
						p := ansi.Strip(raw)
						for _, s := range want {
							if !strings.Contains(p, s) {
								t.Fatalf("%s: %q missing\n%s", name, s, p)
							}
						}
					}
				}
			}
		}
	}
	setBackground(true)
}

func words(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), " ") }

func TestTheReasonOfAFailureIsWhole(t *testing.T) {
	m := at("fail")
	for _, s := range [][2]int{{80, 24}, {100, 30}, {60, 45}} {
		m.w, m.h = s[0], s[1]
		out := []string{}
		for _, l := range strings.Split(ansi.Strip(m.render()), "\n") {
			out = append(out, strings.TrimLeft(l, " @*:"))
		}
		if p := strings.Join(strings.Fields(strings.Join(out, " ")), " "); !strings.Contains(p, "i/o timeout") || !strings.Contains(p, "enter try again") {
			t.Fatalf("%v:\n%s", s, m.render())
		}
	}
}

func press(m model, k tea.KeyPressMsg) model { n, _ := m.Update(k); return n.(model) }

func TestKeysAnswerOnlyWhenThereIsAQuestion(t *testing.T) {
	enter, right := tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyRight}
	letter := func(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }
	got := func(m model) any {
		select {
		case c := <-m.s.choices:
			return c
		default:
			return nil
		}
	}
	run := at("run")
	for _, k := range []tea.KeyPressMsg{enter, letter('q')} {
		if c := got(press(run, k)); c != nil {
			t.Fatalf("%v during the install answers %v", k, c)
		}
	}
	for name, c := range map[string]struct {
		m    model
		want choice
	}{
		"enter opens":       {press(at("done"), enter), openIt},
		"close":             {press(press(at("done"), right), enter), closeIt},
		"q closes":          {press(at("done"), letter('q')), closeIt},
		"enter tries again": {press(at("fail"), enter), retry},
		"q gives up":        {press(at("fail"), letter('q')), closeIt},
	} {
		if g := got(c.m); g != c.want {
			t.Errorf("%s: %v, want %v", name, g, c.want)
		}
	}
	if !shows(press(run, letter('d')), "hide details") {
		t.Error("d does not open the details")
	}
}

func shows(m model, s string) bool { return strings.Contains(words(m.render()), s) }

func TestDoneNoLongerSaysItIsSettingUp(t *testing.T) {
	for state, want := range map[string]bool{"run": true, "done": false, "donewarn": false} {
		m := at(state)
		m.w, m.h = 120, 45
		if shows(m, "setting up") != want {
			t.Errorf("%s: %v", state, !want)
		}
	}
}

func TestTheBarGoesOnceItIsDone(t *testing.T) {
	for state, want := range map[string]bool{"run": true, "fail": true, "done": false, "donewarn": false} {
		for _, details := range []bool{false, true} {
			m := at(state)
			m.w, m.h, m.open = 120, 45, details
			if shows(m, "%") != want {
				t.Errorf("%s, details %v: bar shown %v", state, details, !want)
			}
		}
	}
}

// d opens the log, not the warnings, and enter on the finish does what its button says.
func TestTheFinishHintsSayWhatTheKeysDo(t *testing.T) {
	m := at("donewarn")
	if got := strings.Join(m.warningLine(80), ""); !strings.Contains(got, "listed when you close") {
		t.Errorf("warning hint %q", got)
	}
	if !shows(m, "enter select") || shows(m, "enter ok") {
		t.Error("the footer does not say enter picks the button")
	}
	l := at("done")
	l.s.opts.Leaving = true
	if !shows(l, "enter close") {
		t.Error("the uninstall finish does not say enter closes")
	}
}

// Someone updating has their sites already.
func TestAnUpdateNamesItsVersionNotTheFirstSite(t *testing.T) {
	update := Wording{Tagline: "updating to v9.9.9", Done: "Lerd is updated to v9.9.9"}
	for _, details := range []bool{false, true} {
		m := at("done")
		m.w, m.h, m.open = 120, 45, details
		if !shows(m, "First site") {
			t.Errorf("details %v: an install lost the hint", details)
		}
		m.s.opts.Wording = &update
		if shows(m, "First site") || !shows(m, update.Done) {
			t.Errorf("details %v: wrong finish for an update", details)
		}
	}
}
