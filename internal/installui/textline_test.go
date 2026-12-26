package installui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func textPages() []Page {
	return []Page{{Title: Say("Why are you leaving?"), Items: []Item{
		{Key: "why", Kind: Radio, Options: []Option{{Key: "skip", Title: "Skip"}, {Key: "slow", Title: "Too slow"}}},
		{Key: "words", Title: "Anything to add?", Kind: Text, Max: 20, Show: func(a Answers) bool { return a["why"] != "skip" }},
	}}, {Title: Say("The next page"), Items: []Item{{Key: "last", Title: "Last"}}}}
}

func typing(t *testing.T) model {
	t.Helper()
	m := at("run")
	m.stage, m.form = asking, newForm(textPages())
	m = keys(m, tea.KeyPressMsg{Code: tea.KeyDown}, kEnter)
	if m.form.step != 0 || !shows(m, "Anything to add?") {
		t.Fatal("enter on a reason did not go to the text line")
	}
	return m
}

func typed(m model, s string) model {
	for _, r := range s {
		m = keys(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

// j, k, h, l, x and space move or tick elsewhere; in a line of text they are text.
func TestTypingAWholeSentence(t *testing.T) {
	m := typed(typing(t), "jk hl x éș")
	if got := m.form.answers()["words"]; got != "jk hl x éș" {
		t.Fatalf("typed %q", got)
	}
	if !shows(m, "jk hl x éș") {
		t.Error("what was typed is not on the screen")
	}
	m = keys(m, tea.KeyPressMsg{Code: tea.KeyBackspace}, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := m.form.answers()["words"]; got != "jk hl x " {
		t.Errorf("after two backspaces: %q", got)
	}
	if m = keys(m, kEnter); m.form.step != 1 {
		t.Error("enter does not go on from the text line")
	}
	if m.form.answers()["words"] != "jk hl x " {
		t.Error("the text is gone on the next page")
	}
}

func TestTheTextLineTakesAPasteUpToItsLimit(t *testing.T) {
	m := typing(t)
	n, _ := m.Update(tea.PasteMsg{Content: "two\nlines\x1b[31m " + strings.Repeat("é", 50)})
	got := n.(model).form.answers()["words"]
	if len([]rune(got)) != 20 || strings.ContainsAny(got, "\n\x1b") || !strings.HasPrefix(got, "two lines") {
		t.Errorf("pasted %q", got)
	}
	b := at("run")
	b.stage, b.form = asking, newForm(textPages())
	n, _ = b.Update(tea.PasteMsg{Content: "x"})
	if _, asked := n.(model).form.answers()["words"]; asked {
		t.Error("a paste outside the line was taken")
	}
}

func TestSkippingShowsNoTextLine(t *testing.T) {
	m := at("run")
	m.stage, m.form = asking, newForm(textPages())
	if shows(m, "Anything to add?") {
		t.Error("the line is there with nothing to say")
	}
	if m = keys(m, kEnter); m.form.step != 1 {
		t.Error("enter on skip does not go on")
	}
}

func TestTheTextLineFitsEveryTerminalSize(t *testing.T) {
	m := typing(t)
	everySize(t, m, "empty", "Anything to add?", []string{"Too slow", "enter next"})
	m.form.picked["words"] = strings.Repeat("a long story ", 30) + "END"
	everySize(t, m, "long", "END", []string{"Too slow"})
}

// Nobody should have to walk down to the line: picking a reason goes there, and
// so does simply starting to type on one.
func TestTheTextLineComesToTheUser(t *testing.T) {
	fresh := func() model {
		m := at("run")
		m.stage, m.form = asking, newForm(textPages())
		return m
	}
	m := typed(keys(fresh(), kDown, kSpace), "it lags")
	if a := m.form.answers(); a["why"] != "slow" || a["words"] != "it lags" {
		t.Errorf("space, then typing: %v", a)
	}
	m = typed(keys(fresh(), kDown), "slow, sadly")
	if a := m.form.answers(); a["why"] != "slow" || a["words"] != "slow, sadly" {
		t.Errorf("typing on a reason: %v", a)
	}
	if m = keys(m, kEnter); m.form.step != 1 {
		t.Error("one enter after typing does not go on")
	}
	m = typed(fresh(), "hello")
	if a := m.form.answers(); a["why"] != "skip" || m.form.step != 0 {
		t.Errorf("typing on skip did something: %v", a)
	}
	if on := keys(fresh(), kDown); !shows(on, "enter or type to add more") || shows(fresh(), "add more") {
		t.Error("the hint does not say where enter leads")
	}
}

// On the reasons the keys the footer and help name keep their meaning.
func TestTheKeysStillWorkOnAReason(t *testing.T) {
	fresh := func() model {
		m := at("run")
		m.stage, m.form = asking, newForm(append([]Page{{Title: Say("Why?"), Items: []Item{
			{Key: "why", Kind: Radio, Options: []Option{{Key: "skip", Title: "Skip"}, {Key: "slow", Title: "Too slow"}, {Key: "odd", Title: "Odd"}}},
			{Key: "words", Title: "Anything to add?", Kind: Text, Max: 20, Show: func(a Answers) bool { return a["why"] != "skip" }},
		}}}, textPages()[1:]...))
		return m
	}
	m := typed(keys(fresh(), kDown), "jk")
	if a := m.form.answers(); a["words"] != "" || m.form.textLine() != nil {
		t.Errorf("j and k typed instead of moving: %v", a)
	}
	m = typed(keys(fresh(), kDown), "x")
	if a := m.form.answers(); a["why"] != "slow" || a["words"] != "" || m.form.textLine() == nil {
		t.Errorf("x did not pick and go to the line: %v", a)
	}
}
