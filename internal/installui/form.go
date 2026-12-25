package installui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Page is one step of the questions. One with nothing to ask is left out.
type Page struct {
	Name  string
	Title func(Answers) string
	Note  string // one line under the title, left out when space is short
	Items []Item
	// Summary makes this the page that says what was chosen, with nothing to pick.
	Summary func(Answers) []Group
}

// Group is a heading of a Summary and what is under it.
type Group struct {
	Title string
	Lines []string
	Gone  bool // marked as going away
}

type Kind int

const (
	Check  Kind = iota // on or off
	Radio              // one of Options, the first unless Pick says otherwise
	Slider             // a number between Min and Max
	Text               // a line typed in, up to Max characters
)

type Item struct {
	Key, Title string
	Kind       Kind
	Help       func(Answers) string
	// Show hides the item when it returns false. It sees the answers above it.
	Show func(Answers) bool
	// Under places the item below that radio option, only while it is picked.
	Under   string
	On      bool // Check
	Options []Option
	Pick    string

	Min, Max, Step int64
	Suggest        func(Answers) int64
	Label          func(int64) string
}

type Option struct {
	Key, Title string
	Help       func(Answers) string
	Show       func(Answers) bool
}

// Say is a Help or a Title that never changes.
func Say(s string) func(Answers) string { return func(Answers) string { return s } }

// Answers holds what was picked by item key: "yes" or "no", the option's key, or
// a number. An item that was not shown has no answer, and a nil map has none.
type Answers map[string]string

// Yes reports a ticked box, and whether the question was there at all.
func (a Answers) Yes(key string) (yes, asked bool) {
	v, asked := a[key]
	return v == "yes", asked
}

func (a Answers) Number(key string) int64 {
	n, _ := strconv.ParseInt(a[key], 10, 64)
	return n
}

// form is the questions while they are being answered.
type form struct {
	pages  []Page
	picked Answers // what the user changed, the rest is at its default
	step   int
	row    int
}

func newForm(pages []Page) *form {
	f := &form{pages: pages, picked: Answers{}}
	f.goTo(0)
	return f
}

func shown(show func(Answers) bool, a Answers) bool { return show == nil || show(a) }

// answers goes through the items in order, as each may depend on those above it.
func (f *form) answers() Answers {
	a, options := Answers{}, map[string]bool{}
	for _, p := range f.pages {
		for _, it := range p.Items {
			if !shown(it.Show, a) || (it.Under != "" && !options[it.Under]) {
				continue
			}
			v, chosen := f.picked[it.Key]
			switch it.Kind {
			case Check:
				if !chosen {
					v = map[bool]string{true: "yes", false: "no"}[it.On]
				}
			case Radio:
				if !chosen {
					v = it.Pick
				}
				open := it.open(a)
				if len(open) == 0 {
					continue
				}
				// A pick that another answer has since ruled out falls back.
				if !slices.ContainsFunc(open, func(n int) bool { return it.Options[n].Key == v }) {
					v = it.Options[open[0]].Key
				}
				options[v] = true
			case Slider:
				n, _ := strconv.ParseInt(v, 10, 64)
				if !chosen {
					n = it.Suggest(a)
				}
				v = strconv.FormatInt(max(it.Min, min(n, it.Max)), 10)
			}
			a[it.Key] = v
		}
	}
	return a
}

// open lists the options that can be picked.
func (it Item) open(a Answers) (out []int) {
	for n, o := range it.Options {
		if shown(o.Show, a) {
			out = append(out, n)
		}
	}
	return
}

// row is one line the cursor can be on: an item, or one option of a radio.
type row struct{ item, opt int }

func (f *form) rows(p Page, a Answers) (out []row) {
	under := func(option string) {
		for i, it := range p.Items {
			if _, ok := a[it.Key]; ok && it.Under == option {
				out = append(out, row{i, -1})
			}
		}
	}
	for i, it := range p.Items {
		if _, ok := a[it.Key]; !ok || it.Under != "" {
			continue
		}
		if it.Kind != Radio {
			out = append(out, row{i, -1})
			continue
		}
		open := it.open(a)
		for _, n := range open {
			if len(open) > 1 { // one option left is no choice
				out = append(out, row{i, n})
			}
			if a[it.Key] == it.Options[n].Key {
				under(it.Options[n].Key)
			}
		}
	}
	return
}

// steps are the pages that have something to ask with these answers.
func (f *form) steps(a Answers) (out []Page) {
	for _, p := range f.pages {
		if p.Summary != nil || len(f.rows(p, a)) > 0 {
			out = append(out, p)
		}
	}
	return
}

// at is the open page and its rows. Only for a form that has something to ask.
func (f *form) at() (Page, []row, Answers) {
	a := f.answers()
	p := f.steps(a)[f.step]
	return p, f.rows(p, a), a
}

func (f *form) empty() bool { return len(f.steps(f.answers())) == 0 }
func (f *form) last() bool  { return f.step == len(f.steps(f.answers()))-1 }

// goTo opens a page with the cursor on the picked option, or the first row.
func (f *form) goTo(step int) {
	f.step, f.row = step, 0
	if f.empty() {
		return
	}
	p, rows, a := f.at()
	for n, r := range rows {
		if r.opt >= 0 && a[p.Items[r.item].Key] == p.Items[r.item].Options[r.opt].Key {
			f.row = n
			return
		}
	}
}

func (f *form) move(by int) {
	_, rows, _ := f.at()
	f.row = max(0, min(f.row+by, len(rows)-1))
}

// pick ticks the box or picks the option under the cursor.
func (f *form) pick() {
	p, rows, a := f.at()
	if len(rows) == 0 {
		return
	}
	r := rows[f.row]
	it := p.Items[r.item]
	switch it.Kind {
	case Radio:
		f.picked[it.Key] = it.Options[r.opt].Key
	case Check:
		f.picked[it.Key] = map[string]string{"yes": "no", "no": "yes"}[a[it.Key]]
	default:
		return
	}
	// Rows come and go with the answer; stay on the same one.
	_, rows, _ = f.at()
	f.row = max(0, slices.Index(rows, r))
}

// leadsToText reports whether picking the option under the cursor brings a line
// to type in.
func (f *form) leadsToText() bool {
	p, rows, a := f.at()
	if len(rows) == 0 || rows[f.row].opt < 0 {
		return false
	}
	it := p.Items[rows[f.row].item]
	a[it.Key] = it.Options[rows[f.row].opt].Key
	return slices.ContainsFunc(p.Items, func(i Item) bool { return i.Kind == Text && shown(i.Show, a) })
}

// toTextLine moves the cursor down to the page's line to type in, if it is there.
func (f *form) toTextLine() bool {
	p, rows, _ := f.at()
	for n := f.row + 1; n < len(rows); n++ {
		if p.Items[rows[n].item].Kind == Text {
			f.row = n
			return true
		}
	}
	return false
}

// textLine is the item being typed in, or nil when the cursor is elsewhere.
func (f *form) textLine() *Item {
	if f == nil || f.empty() {
		return nil
	}
	p, rows, _ := f.at()
	if len(rows) == 0 || p.Items[rows[f.row].item].Kind != Text {
		return nil
	}
	return &p.Items[rows[f.row].item]
}

// typeIn adds s to the line under the cursor, as one line without control codes.
func (f *form) typeIn(s string) {
	it := f.textLine()
	if it == nil {
		return
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(ansi.Strip(s)))
	all := []rune(f.picked[it.Key] + s)
	f.picked[it.Key] = string(all[:min(int64(len(all)), it.Max)])
}

func (f *form) erase() {
	if it := f.textLine(); it != nil {
		all := []rune(f.picked[it.Key])
		f.picked[it.Key] = string(all[:max(0, len(all)-1)])
	}
}

func (f *form) slide(by int64) {
	p, rows, a := f.at()
	if len(rows) == 0 {
		return
	}
	it := p.Items[rows[f.row].item]
	if it.Kind == Slider {
		f.picked[it.Key] = strconv.FormatInt(max(it.Min, min(a.Number(it.Key)+by*it.Step, it.Max)), 10)
	}
}

// next goes on, and reports false on the last page.
func (f *form) next() bool {
	p, rows, _ := f.at()
	if len(rows) > 0 && p.Items[rows[f.row].item].Kind == Radio {
		f.pick()            // enter on an option means that one
		if f.toTextLine() { // or enter would skip it
			return true
		}
	}
	if f.last() {
		return false
	}
	f.goTo(f.step + 1)
	return true
}

func (f *form) back() {
	if f.step > 0 {
		f.goTo(f.step - 1)
	}
}

// lines draws the page's rows and says which line the cursor is on.
func (f *form) lines() (out []string, cursor int) {
	p, rows, a := f.at()
	for n, r := range rows {
		it := p.Items[r.item]
		on, title, mark := a[it.Key] == "yes", it.Title, "[✓]"
		if r.opt >= 0 {
			// A radio with a title is a group of its own on the page.
			if it.Title != "" && (n == 0 || rows[n-1].item != r.item) && !(n > 0 && p.Items[rows[n-1].item].Under != "") {
				if n > 0 {
					out = append(out, "")
				}
				out = append(out, fg(bright, it.Title))
			}
			o := it.Options[r.opt]
			on, title, mark = a[it.Key] == o.Key, o.Title, "(●)"
		}
		lead, text := "  ", fg(muted, title)
		if on || it.Kind == Slider {
			text = fg(bright, title)
		}
		if n == f.row {
			cursor = len(out)
			lead, text = fg(brand, "▌ "), bold(fg(pink, title))
		}
		if it.Kind == Text {
			out = append(out, "", lead+it.typed(a[it.Key], n == f.row))
			if n == f.row {
				cursor++
			}
			continue
		}
		if it.Kind == Slider {
			out = append(out, lead+"    "+text+" "+it.track(a.Number(it.Key)))
			continue
		}
		box := fg(muted, mark[:1]+" "+mark[len(mark)-1:])
		if on {
			box = fg(muted, mark[:1]) + bold(fg(green, mark[1:len(mark)-1])) + fg(muted, mark[len(mark)-1:])
		}
		out = append(out, lead+box+" "+text)
	}
	return
}

// typed shows the end of a line too long for the page, where the typing is.
func (it Item) typed(v string, focused bool) string {
	const room = textW - 6
	if over := ansi.StringWidth(v) - room; over > 0 {
		v = ansi.TruncateLeft(v, over+1, "…")
	}
	block := ""
	if focused {
		block = fg(pink, "█")
	}
	if v == "" {
		return fg(muted, "› ") + block + fg(muted, it.Title)
	}
	return fg(muted, "› ") + fg(bright, v) + block
}

func (it Item) track(v int64) string {
	const w = 14
	at := int((v - it.Min) * (w - 1) / max(1, it.Max-it.Min))
	return fg(brand, strings.Repeat("━", at)) + bold(fg(pink, "●")) + fg(track, strings.Repeat("━", w-1-at)) +
		" " + bold(fg(bright, it.Label(v)))
}

func helpLines(it Item, r row, a Answers) []string {
	help := it.Help
	if r.opt >= 0 {
		help = it.Options[r.opt].Help
	}
	if help == nil {
		return nil
	}
	return strings.Split(ansi.Wordwrap(help(a), textW-4, ""), "\n")
}

// help explains the row under the cursor, in the space the longest one on the
// page needs, so nothing below it moves.
func (f *form) help() (out []string) {
	p, rows, a := f.at()
	tall := 0
	for _, r := range rows {
		tall = max(tall, len(helpLines(p.Items[r.item], r, a)))
	}
	for _, l := range helpLines(p.Items[rows[f.row].item], rows[f.row], a) {
		out = append(out, "  "+fg(muted, l))
	}
	return append(out, make([]string, tall-len(out))...)
}

func (f *form) hint(w int, start string) string {
	p, rows, _ := f.at()
	do := map[Kind]string{Check: "space toggle", Radio: "space pick", Slider: "←/→ change", Text: "type here"}[p.Items[rows[f.row].item].Kind]
	next := "enter next"
	if f.leadsToText() {
		do, next = "", "enter or type to add more"
	}
	if f.last() {
		next = "enter " + start
	}
	if w < textW {
		return "  " + fg(muted, strings.TrimSpace(do+"  "+next))
	}
	return "  " + fg(muted, "↑/↓ move  "+strings.TrimSpace(do+"  "+next))
}

// text is the open page in the fullest version that fits in w by h.
func (f *form) text(head []string, start func(Answers) string, w, h int) []string {
	p, _, a := f.at()
	step := []string{fg(muted, fmt.Sprintf("Step %d of %d", f.step+1, len(f.steps(a))))}
	title := []string{bold(fg(bright, p.Title(a))), ""}
	noted := title
	if p.Note != "" {
		noted = []string{title[0], fg(muted, p.Note), ""}
	}
	if p.Summary != nil {
		return summary(head, step, title, p.Summary(a), start(a), w, h)
	}
	rows, cursor := f.lines()
	hint, help := []string{f.hint(w, start(a))}, f.help()
	if len(rows) > h {
		first := max(0, min(cursor-h/2, len(rows)-h))
		return rows[first : first+h]
	}
	return fitting(h, join(head, step, noted, rows, gap, help, gap, hint), join(step, noted, rows, gap, help, gap, hint),
		join(noted, rows, gap, help, hint),
		join(title, rows, gap, help, hint), join(title, rows, gap, hint), join(rows, gap, hint), join(rows, hint), rows)
}

// summary keeps the button however small the terminal is, and drops the lists as
// a whole: half of one would hide what is about to happen.
func summary(head, step, title []string, groups []Group, start string, w, h int) []string {
	var full, tight []string
	for _, g := range groups {
		block := []string{fg(muted, g.Title)}
		for _, l := range g.Lines {
			mark := fg(green, "✓ ")
			if g.Gone {
				mark = fg(brand, "✗ ")
			}
			for i, part := range wrap(l, w-2, 3) {
				if i > 0 {
					mark = "  "
				}
				block = append(block, mark+fg(bright, part))
			}
		}
		full, tight = join(full, block, gap), join(tight, block)
	}
	button := []string{fg(brand, "▌ ") + bold(fg(pink, strings.ToUpper(start[:1])+start[1:])) + fg(muted, "   enter")}
	return fitting(h, join(head, step, title, full, button), join(step, title, full, button), join(title, full, button),
		join(title[:1], tight, button), join(title[:1], gap, button), join(title[:1], button), button)
}

// Resolve returns the answers pages give when only changes were made to them.
func Resolve(pages []Page, changes Answers) Answers {
	f := newForm(pages)
	for k, v := range changes {
		f.picked[k] = v
	}
	return f.answers()
}
