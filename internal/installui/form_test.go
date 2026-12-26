package installui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const longHelp = "One machine for all of them. It holds on to memory it has used, even when a service sleeps. Change it later."

// testPages has every kind of question and every kind of dependency.
func testPages() []Page {
	gb := func(n int64) string { return fmt.Sprintf("%d GB", n) }
	return []Page{
		{Name: "Sites", Title: Say("How should your sites open?"), Items: []Item{
			{Key: "sites", Kind: Radio, Options: []Option{{Key: "dns", Title: "https://myapp.test", Help: Say(longHelp)}, {Key: "localhost", Title: "http://myapp.localhost"}}},
			{Key: "ports", Title: "Ports", Kind: Radio, Options: []Option{{Key: "low", Title: "80 and 443"}, {Key: "high", Title: "18080 and 18443", Help: Say(longHelp)}}},
		}},
		{Name: "Nothing", Title: Say("never shown"), Items: []Item{{Key: "never", Show: func(Answers) bool { return false }}}},
		{Name: "Containers", Title: Say("Where should services run?"), Items: []Item{
			{Key: "php", Kind: Radio, Options: []Option{{Key: "native", Title: "On your Mac"}, {Key: "container", Title: "In containers"}}},
			{Key: "run", Title: "Services", Kind: Radio, Options: []Option{{Key: "podman", Title: "Podman VM", Help: Say(longHelp)},
				{Key: "apple", Title: "Apple containers", Show: func(a Answers) bool { return a["php"] == "native" }}}},
			{Key: "memory", Title: "Memory", Kind: Slider, Under: "podman", Min: 2, Max: 8, Step: 1, Label: gb, Suggest: func(a Answers) int64 {
				if a["php"] == "native" {
					return 2
				}
				return 4
			}},
		}},
		{Name: "Extras", Title: Say("Anything else?"), Note: "You can change this later.", Items: []Item{
			{Key: "app", Title: "Desktop app", On: true, Help: Say(longHelp)},
			{Key: "notify", Title: "Native notifications", On: true, Show: func(a Answers) bool { return a["app"] == "no" }},
			{Key: "mcp", Title: "Let AI assistants use Lerd (MCP)"},
		}},
	}
}

// asks is a screen on the questions, or on the welcome when greet is set.
func asks(t *testing.T, greet bool, why ...string) model {
	t.Helper()
	s := &Screen{opts: Options{Welcome: greet, OpenLabel: func() string { return "" }, Password: func(Answers) []string { return why }},
		p: newProgress(testPhases()), begin: make(chan Answers, 1), stopped: make(chan struct{})}
	t.Cleanup(func() { close(s.stopped) })
	n, _ := newModel(s).Update(pagesReady(testPages()))
	return n.(model)
}

var (
	kEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	kSpace = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	kDown  = tea.KeyPressMsg{Code: tea.KeyDown}
	kRight = tea.KeyPressMsg{Code: tea.KeyRight}
	kEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
)

// keys presses them one by one and runs what a key set off.
func keys(m model, ks ...tea.KeyPressMsg) model {
	for _, k := range ks {
		n, cmd := m.Update(k)
		m = n.(model)
		if m.stage == loading && cmd != nil {
			n, _ = m.Update(cmd())
			m = n.(model)
		}
	}
	return m
}

func begun(m model) Answers {
	select {
	case a := <-m.s.begin:
		return a
	default:
		return nil
	}
}

func TestEnterAllTheWayTakesTheDefaults(t *testing.T) {
	m := keys(asks(t, false), kEnter, kEnter, kEnter)
	want := Answers{"sites": "dns", "ports": "low", "php": "native", "run": "podman", "memory": "2", "app": "yes", "mcp": "no"}
	if a := begun(m); m.stage != running || fmt.Sprint(a) != fmt.Sprint(want) {
		t.Fatalf("stage %d, answers %v", m.stage, a)
	}
}

func TestAnswersDependOnEachOther(t *testing.T) {
	m := asks(t, false)
	m = keys(m, kDown, kSpace, kSpace) // a radio always has one answer
	if a := m.form.answers(); a["sites"] != "localhost" {
		t.Fatalf("space did not pick: %v", a)
	}
	m = keys(m, kEnter)
	m = keys(m, kDown, kDown, kDown, kDown, kSpace)
	if a := m.form.answers(); a["run"] != "apple" || a["memory"] != "" {
		t.Fatalf("Apple containers still ask for the VM's memory: %v", a)
	}
	m.form.goTo(1)
	m = keys(m, kDown, kSpace)
	if a := m.form.answers(); a["run"] != "podman" || a["memory"] != "4" {
		t.Fatalf("a ruled out pick stays: %v", a)
	}
	m = keys(m, kDown)
	for range 9 {
		m = keys(m, kRight)
	}
	if a := m.form.answers(); a["memory"] != "8" {
		t.Fatalf("the slider ends at %v", a["memory"])
	}
	m = keys(m, kEnter, kSpace)
	if a := m.form.answers(); a["notify"] != "yes" || a["app"] != "no" {
		t.Fatalf("no notifications question without the app: %v", a)
	}
	if m = keys(m, kEsc, kEsc, kEsc); m.form.step != 0 {
		t.Fatal("esc does not go back to the first page")
	}
}

func TestQuestionsFitEveryTerminalSize(t *testing.T) {
	for _, dark := range []bool{true, false} {
		setBackground(dark)
		m := asks(t, false, "Serve sites on ports 80 and 443", "Keep sites up after you log out", "Trust Lerd's HTTPS certificate", "Send .test domains to Lerd")
		for step := range 3 {
			m.form.goTo(step)
			_, rows, a := m.form.at()
			for n, r := range rows {
				m.form.row = n
				p, _, _ := m.form.at()
				it := p.Items[r.item]
				label := it.Title
				if r.opt >= 0 {
					label = it.Options[r.opt].Title
				}
				everySize(t, m, fmt.Sprintf("step %d row %d", step, n), label[:min(len(label), 20)], append(helpLines(it, r, a), "enter ", p.Note))
			}
		}
		m.stage, m.reasons = password, m.s.opts.Password(nil)
		everySize(t, m, "password", "password", m.reasons)
		m.refused = true
		everySize(t, m, "refused", "password", nil)
		m.stage = loading
		everySize(t, m, "loading", "Checking this machine", nil)
	}
	setBackground(true)
}

// everySize wants label from the smallest usable size and roomy where there is room.
func everySize(t *testing.T, m model, name, label string, roomy []string) {
	t.Helper()
	for w := 1; w <= 240; w += 3 + w/8 {
		for h := 1; h <= 70; h += 1 + h/12 {
			m.w, m.h = w, h
			raw := m.render()
			lines, p := strings.Split(raw, "\n"), ansi.Strip(raw)
			if len(lines) != h {
				t.Fatalf("%s %dx%d: %d rows", name, w, h, len(lines))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > w {
					t.Fatalf("%s %dx%d: line too wide", name, w, h)
				}
			}
			if w >= 40 && h >= 4 && !strings.Contains(p, label) {
				t.Fatalf("%s %dx%d: %q missing\n%s", name, w, h, label, p)
			}
			for _, s := range roomy {
				if w >= 50 && h >= 22 && !strings.Contains(p, s) {
					t.Fatalf("%s %dx%d: %q cut\n%s", name, w, h, s, p)
				}
			}
		}
	}
}

func TestPasswordStep(t *testing.T) {
	m := keys(asks(t, false, "Serve sites on ports 80 and 443"), kEnter, kEnter, kEnter)
	if m.stage != password || begun(m) != nil {
		t.Fatal("no password step before the install")
	}
	for _, r := range "qsd2 " {
		m = keys(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if m.stage != password {
		t.Fatal("typing at the password step did something")
	}
	if back := keys(m, kEsc); back.stage != asking || back.form.step != 2 {
		t.Fatal("esc does not go back to the questions")
	}
	sudo := func(m model, err error) model { n, _ := m.Update(sudoDone{err}); return n.(model) }
	m = sudo(m, errors.New("wrong"))
	if m.stage != password || begun(m) != nil || !shows(m, "try again") {
		t.Fatal("a refused password started the install")
	}
	if n := keys(m, tea.KeyPressMsg{Code: 's', Text: "s"}); n.stage != running || begun(n) == nil {
		t.Fatal("no way on for someone without the password")
	}
	if m = sudo(m, nil); m.stage != running || begun(m) == nil {
		t.Fatal("the right password does not start the install")
	}
}

func TestNothingToAskGoesStraightToTheInstall(t *testing.T) {
	s := &Screen{p: newProgress(testPhases()), begin: make(chan Answers, 1)}
	n, cmd := newModel(s).Update(pagesReady(nil))
	n, _ = n.Update(cmd())
	if m := n.(model); m.stage != running || begun(m) == nil {
		t.Fatalf("stopped at stage %d", m.stage)
	}
}

// The welcome waits for a key, and enter ahead of the questions is not lost.
func TestWelcome(t *testing.T) {
	m := asks(t, true)
	form := m.form
	m.form = nil
	for range 200 {
		m = tickOnce(m)
	}
	if m.stage != welcoming || !shows(m, "press enter to begin") {
		t.Fatalf("the welcome is gone by itself\n%s", m.render())
	}
	m = keys(m, kEnter)
	for range 20 {
		m = tickOnce(m)
	}
	if m.stage != loading || !shows(m, "Checking this machine") {
		t.Fatal("no sign of life while the questions are worked out")
	}
	n, _ := m.Update(pagesReady(form.pages))
	if m = n.(model); m.stage != asking {
		t.Fatal("the questions do not open once they are ready")
	}
}

func tickOnce(m model) model { n, _ := m.Update(tick{}); return n.(model) }

func TestSplashFitsEveryTerminalSize(t *testing.T) {
	m := asks(t, true)
	for _, f := range [][2]float64{{.3, 0}, {1.2, 0}, {4, 0}, {4, .4}, {4, .79}} {
		m.intro, m.leave = f[0], f[1]
		label := ""
		if f == [2]float64{4, 0} {
			label = "press enter to begin"
		}
		everySize(t, m, fmt.Sprint("splash ", f), label, nil)
	}
}

// The logo must arrive exactly where the questions draw it, or it jumps.
func TestLogoLandsWhereTheQuestionsKeepIt(t *testing.T) {
	for _, s := range [][2]int{{80, 24}, {100, 30}, {150, 45}} {
		m := asks(t, true)
		m.w, m.h, m.intro, m.leave = s[0], s[1], 9, slideTime-.0001
		moving := strings.Split(ansi.Strip(m.render()), "\n")
		m.stage, m.leave = asking, slideTime
		still := strings.Split(ansi.Strip(m.render()), "\n")
		same := 0
		for i := range moving {
			if a := strings.TrimRight(moving[i], " "); a != "" && strings.HasPrefix(still[i], a) {
				same++
			}
		}
		if logo, _ := layout(min(s[0]-4, 120), min(s[1]-2, 42)); same != logo.h {
			t.Fatalf("%v: %d of %d logo rows line up", s, same, logo.h)
		}
	}
}

// q quits ahead of the install, but not where a password typed by reflex would
// end the screen.
func TestQQuitsBeforeTheInstall(t *testing.T) {
	m := asks(t, false, "Serve sites on ports 80 and 443")
	if !m.quitsBefore("q") || !shows(m, "q quit") {
		t.Fatal("q does not quit the questions, or the footer does not say so")
	}
	m = keys(m, kEnter, kEnter, kEnter)
	if m.stage != password || m.quitsBefore("q") || !m.quitsBefore("ctrl+c") {
		t.Fatal("on the password page q quits, or ctrl+c does not")
	}
}
