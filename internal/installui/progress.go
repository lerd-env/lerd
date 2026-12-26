package installui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Phase is one row of the progress list. Weight is its rough share of the time
// an install takes, Steps how many steps a first install prints in it.
type Phase struct {
	Name   string
	Weight float64
	Steps  int
}

// maxLines bounds the details kept in memory; the log file has everything.
const maxLines = 4000

// job is a parallel build, a row of its own with its output under it.
type job struct {
	label      string
	start, end time.Time
	err        error
	lines      []string
	partial    string
}

// said takes output as it comes. Colours go, as they would run into the rows
// around it, and a line a lone return rewrites keeps only what follows that.
func (j *job) said(b []byte) {
	lines := strings.Split(strings.ReplaceAll(j.partial+string(b), "\r\n", "\n"), "\n")
	last := len(lines) - 1
	for _, l := range lines[:last] {
		j.lines = append(j.lines, overwritten(ansi.Strip(l)))
	}
	j.partial = lines[last]
	// A progress bar never ends its line, and only its last state counts.
	if i := strings.LastIndex(strings.TrimSuffix(j.partial, "\r"), "\r"); i >= 0 {
		j.partial = j.partial[i+1:]
	}
	if len(j.lines) > maxLines {
		j.lines = append([]string(nil), j.lines[len(j.lines)-maxLines/2:]...)
	}
}

func overwritten(l string) string { return l[strings.LastIndex(l, "\r")+1:] }

// shown is what the details have under the row: the latest while it runs, all of
// it when it failed, nothing once it worked.
func (j *job) shown() []string {
	const latest = 5
	if !j.running() && j.err == nil {
		return nil
	}
	lines := j.lines
	if last := overwritten(strings.TrimSuffix(ansi.Strip(j.partial), "\r")); last != "" {
		lines = append(lines[:len(lines):len(lines)], last)
	}
	if j.running() {
		return lines[max(0, len(lines)-latest):]
	}
	return lines
}

func (j *job) running() bool { return j.end.IsZero() }

func (j *job) elapsed(now time.Time) string {
	if !j.running() {
		now = j.end
	}
	s := int(now.Sub(j.start).Seconds())
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// entry is one line of the details, either text or a job's live row.
type entry struct {
	text string
	job  *job
}

// progress is what the install has said so far. The install writes it and the
// screen reads it, from different goroutines.
type progress struct {
	mu       sync.Mutex
	phases   []Phase
	skipped  map[string]bool
	phase    int // -1 before the first
	steps    int // printed in this phase
	entries  []entry
	partial  string // a line still being written
	counted  bool   // the partial line is already one of steps
	now      string
	warnings []string
	recent   []string // since the last finished step, the lead-up to a question
	started  time.Time
	ended    time.Time
	err      error
}

func newProgress(phases []Phase) *progress {
	return &progress{phases: phases, skipped: map[string]bool{}, phase: -1, started: time.Now()}
}

// write takes the install's output as it comes, colours and half lines included.
func (p *progress) write(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := strings.ReplaceAll(p.partial+string(b), "\r\n", "\n")
	for {
		line, rest, whole := strings.Cut(s, "\n")
		if !whole {
			break
		}
		p.line(line)
		s = rest
	}
	// A lone return rewrites the line, so only what follows it is still there.
	if i := strings.LastIndex(strings.TrimSuffix(s, "\r"), "\r"); i >= 0 {
		s = s[i+1:]
	}
	p.partial = s
	if !p.counted {
		p.counted = p.noteStep(s)
	}
}

func (p *progress) line(l string) {
	if i := strings.LastIndex(l, "\r"); i >= 0 {
		l = l[i+1:]
	}
	if !p.counted {
		p.noteStep(l)
	}
	p.counted = false
	p.add(entry{text: l})
	plain := strings.TrimSpace(ansi.Strip(l))
	if w := warningIn(plain); w != "" {
		p.warnings = append(p.warnings, w)
	}
	if strings.HasSuffix(plain, "✓") {
		p.recent = nil
	} else if plain != "" {
		p.recent = append(p.recent, l)
		p.recent = p.recent[max(0, len(p.recent)-6):]
	}
}

func (p *progress) add(e entry) {
	p.entries = append(p.entries, e)
	if len(p.entries) > maxLines {
		p.entries = append([]entry(nil), p.entries[len(p.entries)-maxLines/2:]...)
	}
}

// noteStep reports whether l is a step, "→ doing something…", and if so makes it
// the one the screen names.
func (p *progress) noteStep(l string) bool {
	label, ok := strings.CutPrefix(strings.TrimSpace(ansi.Strip(l)), "→ ")
	if !ok {
		return false
	}
	p.now, _, _ = strings.Cut(label, "…")
	p.steps++
	return true
}

// warningIn returns the text of a warning line. Install prints them two ways.
func warningIn(plain string) string {
	if _, w, ok := strings.Cut(plain, "⚠ "); ok {
		return strings.TrimSpace(w)
	}
	if i := strings.Index(plain, "WARN"); i >= 0 {
		return strings.TrimSpace(strings.TrimLeft(plain[i+len("WARN"):], ": "))
	}
	return ""
}

func (p *progress) enter(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, ph := range p.phases {
		if ph.Name == name && i > p.phase {
			p.phase, p.steps = i, 0
		}
	}
}

func (p *progress) skip(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.skipped[name] = true
}

// start sets the clock, which the questions must not count towards.
func (p *progress) start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started = time.Now()
}

func (p *progress) finish(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended, p.err = time.Now(), err
}

// restart clears the run for another try, keeping the details of the last one.
func (p *progress) restart() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phase, p.steps, p.now = -1, 0, ""
	p.warnings, p.recent, p.err = nil, nil, nil
	p.started, p.ended = time.Now(), time.Time{}
	p.skipped = map[string]bool{}
}

func (p *progress) startJob(label string) *job {
	p.mu.Lock()
	defer p.mu.Unlock()
	j := &job{label: label, start: time.Now()}
	p.add(entry{job: j})
	p.steps++
	return j
}

func (p *progress) endJob(j *job, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j.end, j.err = time.Now(), err
}

func (p *progress) jobSays(j *job, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j.said(b)
}

func (p *progress) leadUp() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.recent) == 0 {
		return ""
	}
	s := strings.Join(p.recent, "\n") + "\n"
	p.recent = nil
	return s
}

// snapshot is the state one frame is drawn from.
type snapshot struct {
	phases   []Phase
	phase    int
	frac     float64
	now      string
	jobs     []string
	log      []string
	warnings []string
	elapsed  time.Duration
	done     bool
	err      error
}

// snap copies the state; the details only when they are on screen.
func (p *progress) snap(withLog bool) snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := time.Now()
	s := snapshot{phase: -1, now: p.now, warnings: append([]string(nil), p.warnings...), done: !p.ended.IsZero(), err: p.err}
	s.elapsed = t.Sub(p.started)
	if s.done {
		s.elapsed = p.ended.Sub(p.started)
	}
	var total, sum float64
	for i, ph := range p.phases {
		if p.skipped[ph.Name] {
			continue
		}
		total += ph.Weight
		switch {
		case i < p.phase:
			sum += ph.Weight
		case i == p.phase:
			s.phase = len(s.phases)
			// Never full before the phase ends, however many steps it turns out to have.
			sum += ph.Weight * float64(max(0, p.steps-1)) / float64(max(ph.Steps, p.steps))
		}
		s.phases = append(s.phases, ph)
	}
	if total > 0 {
		s.frac = sum / total
	}
	if s.done && s.err == nil {
		s.frac, s.phase = 1, len(s.phases)
	}
	for _, e := range p.entries {
		if e.job != nil && e.job.running() {
			s.jobs = append(s.jobs, e.job.label+"  "+e.job.elapsed(t))
		}
	}
	if withLog {
		for _, e := range p.entries {
			if e.job == nil {
				s.log = append(s.log, e.text)
				continue
			}
			mark := fg(gold, "…")
			switch {
			case e.job.err != nil:
				mark = fg(brand, "✗")
			case !e.job.running():
				mark = fg(green, "✓")
			}
			s.log = append(s.log, " "+mark+" "+e.job.label+"  "+e.job.elapsed(t))
			for _, l := range e.job.shown() {
				s.log = append(s.log, "   "+l)
			}
		}
		if p.partial != "" {
			s.log = append(s.log, p.partial)
		}
	}
	return s
}
