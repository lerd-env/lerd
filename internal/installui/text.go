package installui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func join(parts ...[]string) []string { return slices.Concat(parts...) }

// fitting returns the first, fullest version that fits in h lines.
func fitting(h int, tries ...[]string) []string {
	for _, t := range tries {
		if len(t) <= h {
			return t
		}
	}
	return tries[len(tries)-1][:max(0, min(h, len(tries[len(tries)-1])))]
}

// wrap breaks s into at most n lines, saying with an ellipsis that it was cut.
func wrap(s string, w, n int) []string {
	lines := strings.Split(ansi.Wrap(strings.Join(strings.Fields(s), " "), max(8, w), " "), "\n")
	if len(lines) > n {
		lines = lines[:n]
		lines[n-1] = ansi.Truncate(lines[n-1], max(1, w-1), "") + "…"
	}
	return lines
}

func (m model) bar(w int) []string {
	secs := int(m.snap.elapsed.Seconds())
	pct, clock := fmt.Sprintf(" %3d%%", int(m.snap.frac*100+.01)), fmt.Sprintf("  %d:%02d", secs/60, secs%60)
	room := w - len(pct) - len(clock)
	if room < 8 {
		return []string{bold(fg(bright, strings.TrimSpace(pct+clock)))}
	}
	line := beam(room, m.snap.frac, m.clock)
	if m.failed() { // still, so it reads as stopped
		at := int(m.snap.frac * float64(room))
		line = fg(muted, strings.Repeat("━", at)) + fg(track, strings.Repeat("─", room-at))
	}
	return []string{line + bold(fg(bright, pct)) + fg(muted, clock)}
}

func (m model) phaseRow(i int) string {
	name := m.snap.phases[i].Name
	switch {
	case i < m.snap.phase:
		return fg(green, "✓ ") + fg(bright, name)
	case i == m.snap.phase && m.failed():
		return bold(fg(brand, "✗ ")) + bold(fg(bright, name))
	case i == m.snap.phase:
		return fg(brand, spin(m.clock)+" ") + bold(fg(pink, name))
	}
	return fg(track, "· ") + fg(muted, name)
}

func (m model) phaseRows() (all, now []string) {
	for i := range m.snap.phases {
		all = append(all, m.phaseRow(i))
	}
	if i := m.snap.phase; i >= 0 && i < len(all) {
		now = all[i : i+1]
	}
	return
}

// activity is what runs right now: the builds, or the step last printed.
func (m model) activity(w int) (out []string) {
	what := m.snap.jobs
	if len(what) == 0 && m.snap.now != "" {
		what = []string{m.snap.now}
	}
	if len(what) > 3 {
		what = append(slices.Clone(what[:2]), fmt.Sprintf("and %d more", len(what)-2))
	}
	for _, l := range what {
		out = append(out, fg(pink, "› ")+fg(bright, ansi.Truncate(l, max(1, w-2), "…")))
	}
	return
}

// warningLine is the one line shown when there is no room, or no end yet, for
// the list.
func (m model) warningLine(w int) []string {
	switch n := len(m.snap.warnings); {
	case n == 0:
		return nil
	case n == 1:
		return []string{fg(gold, "⚠ "+ansi.Truncate(m.snap.warnings[0], max(1, w-2), "…"))}
	case m.snap.done:
		return []string{fg(gold, fmt.Sprintf("⚠ %d warnings, d shows them", n))}
	default:
		return []string{fg(gold, fmt.Sprintf("⚠ %d warnings, all listed at the end", n))}
	}
}

func (m model) warningList(w int) (out []string) {
	for _, l := range m.snap.warnings {
		for i, part := range wrap(l, w-2, 2) {
			lead := "  "
			if i == 0 {
				lead = "⚠ "
			}
			out = append(out, fg(gold, lead+part))
		}
	}
	return
}

func (m model) buttons() []string {
	button := func(n int, s string) string {
		if m.button == n {
			return fg(brand, "▌ ") + bold(fg(pink, s))
		}
		return "  " + fg(muted, s)
	}
	if m.s.opts.Leaving {
		return []string{button(m.button, "Close")}
	}
	return []string{button(0, m.label) + "   " + button(1, "Close")}
}

func (m model) failure(w, lines int) []string {
	out := []string{bold(fg(brand, "✗ ")) + bold(fg(bright, m.s.words().Stopped))}
	for _, l := range wrap(m.snap.err.Error(), w-2, lines) {
		out = append(out, "  "+fg(bright, l))
	}
	return out
}

var gap = []string{""}

func (m model) title() string {
	return bold(fg(brand, "LERD")) + fg(muted, "  "+m.s.words().Tagline)
}

func (m model) firstSite() string {
	return fg(muted, "First site  ") + bold(fg(bright, "cd your-project && lerd link"))
}

// gone is the finish screen of a run that took Lerd away: what is still there,
// all of it also printed in the terminal once the screen is closed.
func (m model) gone(w, h int, bar, all, ready []string) []string {
	var left []string
	for _, l := range m.s.closing() {
		for i, part := range wrap(l, w-2, 3) {
			lead := "  "
			if i == 0 {
				lead = "· "
			}
			left = append(left, fg(muted, lead+part))
		}
	}
	warn, b := m.warningLine(w), m.buttons()
	list := m.warningList(w)
	if len(left)+len(list) > 0 {
		left = join(gap, left)
	}
	return fitting(h, join(bar, gap, all, gap, ready, left, list, gap, b), join(bar, gap, ready, left, list, gap, b),
		join(bar, ready, left, warn, b), join(bar, ready, warn, b), join(ready, b), ready)
}

// text returns the fullest version of the current state that fits in w by h.
func (m model) text(w, h int) []string {
	head := []string{m.title(), ""}
	switch m.stage {
	case loading:
		wait := []string{fg(brand, spin(m.clock)+" ") + fg(bright, "Checking this machine")}
		return fitting(h, join(head, wait), wait)
	case asking:
		return m.form.text(head, m.s.words().Start, w, h)
	case password:
		return m.password(head, h)
	}
	bar := m.bar(w)
	all, now := m.phaseRows()
	warn := m.warningLine(w)
	switch {
	case m.failed():
		f := m.failure(w, 6)
		return fitting(h, join(head, bar, gap, all, gap, f), join(bar, gap, all, gap, f), join(bar, gap, f), f, m.failure(w, 2), f[:1])
	case m.complete():
		ready := []string{bold(fg(green, "✓ "+m.s.words().Done))}
		if m.s.opts.Leaving {
			return m.gone(w, h, bar, all, ready)
		}
		url := []string{fg(muted, "Dashboard   ") + fg(pink, m.s.opts.Dashboard)}
		first := []string{m.firstSite()}
		b := m.buttons()
		if len(warn) == 0 {
			return fitting(h, join(bar, gap, all, gap, ready, gap, url, first, gap, b),
				join(bar, gap, ready, gap, url, first, gap, b), join(bar, ready, first, b), join(ready, b), ready)
		}
		list, short := m.warningList(w), []string{ready[0] + fg(gold, "  ⚠")}
		return fitting(h, join(bar, gap, ready, gap, url, first, gap, list, gap, b), join(bar, ready, url, first, gap, list, gap, b),
			join(bar, ready, first, warn, b), join(bar, ready, warn, b), join(short, b), short)
	}
	// Room for three builds, so the text does not jump as they come and go.
	doing := m.activity(w)
	room := join(doing, make([]string, 3-len(doing)))
	return fitting(h, join(head, bar, gap, all, gap, room, warn), join(bar, gap, all, gap, room, warn),
		join(bar, now, doing, warn), join(bar, now, warn), join(bar, now), bar)
}

// chips is the phase list on as few lines as it needs.
func (m model) chips(w int) (out []string) {
	line := ""
	for i := range m.snap.phases {
		c := m.phaseRow(i)
		switch {
		case line == "":
			line = c
		case lipgloss.Width(line)+3+lipgloss.Width(c) > w:
			out = append(out, line)
			line = c
		default:
			line += "   " + c
		}
	}
	return append(out, line)
}

// strip is the text squeezed into the band above the details.
func (m model) strip(w, h int) []string {
	bar, warn := m.bar(w), m.warningLine(w)
	switch {
	case m.failed():
		return fitting(h, join(m.failure(w, 3), gap, bar), join(m.failure(w, 3), bar), m.failure(w, 1), m.failure(w, 1)[:1])
	case m.complete():
		ready, b := []string{bold(fg(green, "✓ "+m.s.words().Done))}, m.buttons()
		first := []string{m.firstSite()}
		if m.s.opts.Leaving {
			first = nil
		}
		short := ready
		if len(warn) > 0 {
			short = []string{ready[0] + fg(gold, "  ⚠")}
		}
		return fitting(h, join(ready, gap, bar, gap, first, warn, b), join(bar, ready, first, warn, b), join(bar, ready, warn, b), join(bar, short, b), join(short, b), short)
	}
	head := []string{m.title()}
	_, now := m.phaseRows()
	chips := m.chips(w)
	return fitting(h, join(head, gap, bar, gap, chips, warn), join(bar, gap, chips, warn), join(bar, now, warn), join(bar, now), bar)
}

func (m model) details(w, h int, draw func(box), put func(x, y int, lines []string)) {
	logo, text := detailLayout(w, h)
	if logo.h > 0 {
		draw(logo)
	}
	lines := m.strip(text.w, text.h)
	put(text.x, text.y+max(0, (text.h-len(lines))/2), lines)

	end := text.y + text.h
	room := h - end - 2
	if room < 1 {
		return
	}
	const rule = "── details "
	put(0, end+1, []string{fg(track, rule+strings.Repeat("─", max(0, w-lipgloss.Width(rule))))})
	var log []string
	for _, l := range m.snap.log {
		// Errors are long, and the end is often the part that says why.
		for i, part := range strings.Split(ansi.Wrap(l, max(8, w-3), " "), "\n") {
			if i > 0 {
				part = "   " + part
			}
			log = append(log, part)
		}
	}
	last := len(log) - min(m.scroll, max(0, len(log)-room))
	put(0, end+2, log[max(0, last-room):last])
}
