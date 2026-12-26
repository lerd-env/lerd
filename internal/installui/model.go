package installui

import (
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	frameTime = 50 * time.Millisecond
	openTime  = .35 // seconds the logo takes to reach its corner
	slideTime = .8  // and to move aside after the welcome
	lineDelay = .04 // the first page comes in line by line
)

// stage is how far the user is. The install itself is the last one.
type stage int

const (
	welcoming stage = iota
	loading         // the questions, or what the password is for, are being worked out
	asking
	password
	running
)

type model struct {
	s      *Screen
	w, h   int
	clock  float64
	snap   snapshot
	shine  float64 // seconds since the install finished, -1 before
	open   bool    // details asked for
	opened float64 // 0 to 1, how far the logo is on its way there
	scroll int     // details lines scrolled back
	button int     // on the finish screen: 0 opens the dashboard, 1 closes
	label  string  // of the open button, looked up once it is on screen
	url    string  // of the dashboard, likewise

	stage     stage
	form      *form   // nil until the questions are worked out
	intro     float64 // seconds since the welcome came up
	leave     float64 // seconds since the key that ended it, 0 before
	reasons   []string
	refused   bool // sudo said no
	prompting bool // sudo has the terminal
}

func newModel(s *Screen) model {
	m := model{s: s, w: 80, h: 24, shine: -1, snap: s.p.snap(false), stage: loading, leave: 99}
	if s.opts.Welcome {
		m.stage, m.leave = welcoming, 0
	}
	return m
}

type tick struct{}

func next() tea.Cmd { return tea.Tick(frameTime, func(time.Time) tea.Msg { return tick{} }) }

func (m model) Init() tea.Cmd { return tea.Batch(next(), tea.RequestBackgroundColor) }

func (m model) complete() bool { return m.snap.done && m.snap.err == nil }
func (m model) failed() bool   { return m.snap.done && m.snap.err != nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		setBackground(msg.IsDark())
	case lend:
		return m, tea.Exec(msg.l, func(error) tea.Msg { close(msg.l.back); return lent{} })
	case pagesReady:
		m.form = newForm(msg)
		if m.stage == loading {
			return m.ask()
		}
	case reasonsReady:
		if m.stage == loading {
			if len(msg) == 0 {
				return m.begin(), nil
			}
			m.stage, m.reasons, m.refused = password, msg, false
		}
	case sudoDone:
		if m.refused = msg.err != nil; !m.refused {
			go m.s.keepPassword()
			return m.begin(), nil
		}
	case tick:
		m = m.advance()
		if m.stage == welcoming && m.leave >= slideTime {
			m, cmd := m.ask()
			return m, tea.Batch(cmd, next())
		}
		return m, next()
	case tea.PasteMsg:
		if m.stage == asking {
			m.form.typeIn(msg.Content)
		}
	case tea.KeyPressMsg:
		if m.stage == running {
			return m.key(msg.String())
		}
		// On a reason, the keys the footer names keep their meaning.
		if m.stage == asking && msg.Text != "" && !strings.Contains("jkhlq", msg.Text) && m.form.leadsToText() {
			m.form.pick()
			m.form.toTextLine()
			if msg.Text == " " || msg.Text == "x" { // these only pick
				return m, nil
			}
		}
		if m.stage == asking && m.form.textLine() != nil {
			switch {
			case msg.Text != "":
				m.form.typeIn(msg.Text)
				return m, nil
			case msg.String() == "backspace":
				m.form.erase()
				return m, nil
			}
		}
		return m.answer(msg.String())
	}
	return m, nil
}

type (
	pagesReady   []Page
	reasonsReady []string
)

// ask opens the questions, or goes on when there are none.
func (m model) ask() (model, tea.Cmd) {
	switch {
	case m.form == nil:
		m.stage = loading
	case m.form.empty():
		return m.checkPassword()
	default:
		m.stage = asking
	}
	return m, nil
}

// checkPassword asks what root is needed for, off this goroutine as it runs commands.
func (m model) checkPassword() (model, tea.Cmd) {
	m.stage = loading
	why, a := m.s.opts.Password, m.form.answers()
	return m, func() tea.Msg {
		if why == nil {
			return reasonsReady(nil)
		}
		return reasonsReady(why(a))
	}
}

func (m model) begin() model {
	m.stage = running
	m.s.begin <- m.form.answers()
	return m
}

// quitsBefore says whether k ends the screen before the install starts. Not q
// on the password page, where a password typed by reflex must go nowhere.
func (m model) quitsBefore(k string) bool {
	return k == "ctrl+c" || (k == "q" && m.stage != password)
}

// answer takes the keys before the install starts.
func (m model) answer(k string) (tea.Model, tea.Cmd) {
	if m.quitsBefore(k) {
		go m.s.cancel()
		return m, nil
	}
	switch m.stage {
	case welcoming:
		if (k == "enter" || k == "space") && m.leave == 0 {
			m.intro, m.leave = max(m.intro, buildTime+1), .01
		}
	case asking:
		f := m.form
		switch k {
		case "up", "k", "shift+tab":
			f.move(-1)
		case "down", "j", "tab":
			f.move(1)
		case "left", "h":
			f.slide(-1)
		case "right", "l":
			f.slide(1)
		case "space", "x":
			f.pick()
		case "esc":
			f.back()
		case "enter":
			if !f.next() {
				return m.checkPassword()
			}
		}
	case password:
		// Other keys are dropped, so a password typed by reflex ends up nowhere.
		switch k {
		case "enter":
			return m, m.askSudo()
		case "esc":
			if !m.form.empty() {
				m.stage = asking
			}
		case "s":
			if m.refused { // whoever cannot give it gets asked, or warned, as steps need it
				return m.begin(), nil
			}
		}
	}
	return m, nil
}

func (m model) advance() model {
	step := frameTime.Seconds()
	m.clock += step
	m.intro += step
	if m.leave > 0 {
		m.leave += step
	}
	if m.open {
		m.opened = min(1, m.opened+step/openTime)
	} else {
		m.opened = max(0, m.opened-step/openTime)
	}
	m.snap = m.s.p.snap(m.opened > 0)
	switch {
	case !m.complete():
		m.shine = -1
	case m.shine < 0:
		m.shine = 0
		if !m.s.opts.Leaving {
			m.label, m.url = m.s.opts.OpenLabel(), m.s.opts.Dashboard()
		}
	default:
		m.shine += step
	}
	return m
}

func (m model) key(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "ctrl+c":
		if !m.snap.done {
			// Not from here: it waits for this program to end.
			go m.s.stopInstall()
			return m, nil
		}
		return m.choose(closeIt)
	case "q", "esc":
		if m.snap.done {
			return m.choose(closeIt)
		}
	case "d":
		m.open, m.scroll = !m.open, 0
	case "left":
		m.button = 0
	case "right":
		m.button = 1
	case "tab":
		m.button = 1 - m.button
	case "up", "k":
		if m.open {
			m.scroll = min(m.scroll+1, len(m.snap.log))
		}
	case "down", "j":
		m.scroll = max(0, m.scroll-1)
	case "pgup":
		if m.open {
			m.scroll = min(m.scroll+m.h/2, len(m.snap.log))
		}
	case "pgdown":
		m.scroll = max(0, m.scroll-m.h/2)
	case "enter":
		switch {
		case m.failed():
			return m.choose(retry)
		case m.complete() && m.button == 0 && !m.s.opts.Leaving:
			return m.choose(openIt)
		case m.complete():
			return m.choose(closeIt)
		}
	}
	return m, nil
}

// choose answers Run, which acts on the first answer only.
func (m model) choose(c choice) (tea.Model, tea.Cmd) {
	select {
	case m.s.choices <- c:
	default:
	}
	return m, nil
}

func (m model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = m.s.words().Window
	return v
}

func (m model) render() string {
	margin := 2
	if m.w < 60 {
		margin = 1
	}
	// Past this size the frame stays put in the middle instead of stretching.
	w, h := max(1, min(m.w-2*margin, 120)), min(m.h-2, 42)
	if m.h < 16 {
		h = m.h - 1
	}
	body := m.body(w, max(1, h))
	lines := make([]string, max(0, (m.h-1-len(body))/2))
	for _, l := range body {
		lines = append(lines, strings.Repeat(" ", max(0, (m.w-w)/2))+l)
	}
	for len(lines) < m.h-1 {
		lines = append(lines, "")
	}
	lines = append(lines[:max(0, m.h-1)], strings.Repeat(" ", margin)+m.keys())
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.w, "")
	}
	return strings.Join(lines, "\n")
}

func (m model) keys() string {
	k := func(key, does string) string { return bold(fg(pink, key)) + fg(muted, " "+does+"   ") }
	var out string
	switch {
	case m.prompting || m.stage == welcoming:
		return ""
	case m.stage < running:
		if (m.stage == asking && m.form.step > 0) || (m.stage == password && !m.form.empty()) {
			out = k("esc", "back")
		}
		if m.stage == password && m.refused {
			out += k("s", "go on without")
		}
		if m.stage == password {
			return out + k("ctrl+c", "quit")
		}
		return out + k("q", "quit")
	case m.failed():
		out = k("enter", "try again") + k("q", "quit")
	case m.complete():
		out = k("enter", "close")
		if !m.s.opts.Leaving {
			out = k("←/→", "choose") + k("enter", "select")
		}
	}
	if m.open {
		out += k("d", "hide details") + k("↑/↓", "scroll")
	} else {
		out += k("d", "details")
	}
	if !m.snap.done {
		out += k("ctrl+c", "stop")
	}
	return out
}

// look lights the logo with the progress, or puts it out when Lerd goes.
func (m model) look() look {
	if m.s.opts.Leaving {
		return look{built: 99, frac: 1 - m.snap.frac, shine: -1}
	}
	return look{built: 99, frac: m.snap.frac, shine: m.shine}
}

// body places the logo and the text for the current size.
func (m model) body(w, h int) []string {
	out := make([]string, h)
	put := func(x, y int, lines []string) {
		for i, l := range lines {
			if y+i >= 0 && y+i < h {
				out[y+i] = pad(out[y+i], x) + l
			}
		}
	}
	draw := func(b box) { put(b.x, b.y, asciiLogo(b.w, b.h, m.look())) }
	logo, text := layout(w, h)
	if m.stage == welcoming {
		m.splash(w, h, logo, put)
		return out
	}
	if m.opened >= 1 {
		m.details(w, h, draw, put)
		return out
	}
	if corner, _ := detailLayout(w, h); m.opened > 0 && logo.h > 0 && corner.h > 0 {
		draw(between(logo, corner, m.opened))
		return out
	}
	if logo.h > 0 {
		draw(logo)
	}
	lines := m.text(text.w, text.h)
	y := text.y
	if text.h == h {
		y = (h - len(lines)) / 2
	}
	put(text.x, y, lines[:min(len(lines), 1+int((m.leave-slideTime)/lineDelay))])
	return out
}

// splash builds the logo in the centre, greets, then moves it to its place.
func (m model) splash(w, h int, logo box, put func(x, y int, lines []string)) {
	hello := []string{
		bold(fg(bright, "Welcome to ")) + bold(fg(brand, "Lerd")),
		fg(muted, "Local PHP development, in containers."),
		"",
		fg(muted, "press ") + bold(fg(pink, "enter")) + fg(muted, " to begin"),
	}
	top, room := 0, h
	if logo.h > 0 {
		top = logo.h + 1
		room -= top
	}
	switch {
	case room < 2:
		hello = hello[3:]
	case room < 4:
		hello = []string{hello[0], hello[3]}
	}
	y := (h - top - len(hello)) / 2
	if logo.h > 0 {
		s := smooth(m.leave / slideTime)
		mid := func(a, b int) int { return int(math.Round(float64(a) + float64(b-a)*s)) }
		put(mid((w-logo.w)/2, logo.x), mid(y, logo.y), asciiLogo(logo.w, logo.h, look{built: m.intro, power: 1 - s, shine: -1}))
	}
	if m.leave > 0 {
		return
	}
	for i, l := range hello {
		if logo.h > 0 && m.intro < buildTime+.18*float64(i) {
			break
		}
		put(max(0, (w-lipgloss.Width(l))/2), y+top+i, []string{l})
	}
}

func smooth(s float64) float64 { s = clamp(s); return s * s * (3 - 2*s) }

type box struct{ x, y, w, h int }

const (
	textW   = 42 // widest line beside the logo
	maxText = 56 // the bar may grow to this
	textH   = 20 // tallest text block, the finish screen on macOS
	minLogo = 9  // rows below which the logo is unreadable
	maxLogo = 28
	gutter  = 8

	detailGutter = 4
)

// layout puts the text beside the logo when there is width, under it when there
// is height, and alone, with an empty logo box, otherwise.
func layout(w, h int) (logo, text box) {
	fits := func(w, rows int) bool { return rows >= minLogo && float64(w) >= minLogo*2*logoRatio }
	if room := w - gutter - textW; fits(room, h*4/5) {
		lw, lh := logoSize(room, min(h*4/5, maxLogo))
		tw := min(maxText, w-lw-gutter)
		x := (w - lw - gutter - tw) / 2
		return box{x, (h - lh) / 2, lw, lh}, box{x + lw + gutter, 0, tw, h}
	}
	tw := min(w, maxText)
	if under := h - textH - 2; fits(w, under) {
		lw, lh := logoSize(w, min(under, maxLogo))
		y := (h - lh - 2 - textH) / 2
		return box{(w - lw) / 2, y, lw, lh}, box{(w - tw) / 2, y + lh + 2, tw, textH}
	}
	return box{}, box{0, 0, tw, h}
}

// detailLayout gives the strip above the details about a quarter of the screen.
func detailLayout(w, h int) (logo, text box) {
	strip := max(h/4, 7)
	if h < 18 {
		strip = max(min(h, 3), h/3)
	}
	top := 0
	if h >= 22 {
		top = 1
	}
	if lw, lh := logoSize(w, strip); h >= 18 && w-lw-detailGutter >= textW {
		logo = box{0, top, lw, lh}
	}
	text = box{0, top, w, strip}
	if logo.h > 0 {
		text.x = logo.w + detailGutter
		text.w -= text.x
	}
	return
}

// between is the logo on its way from beside the text to its corner.
func between(a, b box, s float64) box {
	s = smooth(s)
	mid := func(a, b int) int { return int(math.Round(float64(a) + float64(b-a)*s)) }
	w, h := logoSize(999, max(1, mid(a.h, b.h)))
	return box{mid(a.x, b.x), mid(a.y, b.y), w, h}
}
