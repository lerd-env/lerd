package installui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func testPhases() []Phase {
	return []Phase{{"Podman Machine", 3, 2}, {"Prepare", 1, 5}, {"Tools", 2, 2}, {"DNS & HTTPS", 1, 2}, {"Web server", 1, 5},
		{"PHP", 6, 3}, {"Services", 3, 12}, {"Finish", 2, 6}}
}

func TestStepsAreReadFromTheOutput(t *testing.T) {
	p := newProgress(testPhases())
	p.enter("Tools")
	p.write([]byte(" \x1b[2m→\x1b[0m \x1b[2mDownloading binaries…\x1b[0m "))
	if s := p.snap(true); s.now != "Downloading binaries" || len(s.log) != 1 {
		t.Fatalf("a step still running: now=%q log=%q", s.now, s.log)
	}
	// The rest of the line arrives later and is the same step.
	p.write([]byte("✓\n"))
	if p.steps != 1 {
		t.Fatalf("%d steps, want 1", p.steps)
	}
	p.write([]byte(" → Node.js detected at /usr/bin/node\n"))
	if s := p.snap(false); s.now != "Node.js detected at /usr/bin/node" || p.steps != 2 {
		t.Fatalf("now=%q after %d steps", s.now, p.steps)
	}
	if got := p.leadUp(); !strings.Contains(got, "Node.js detected") || strings.Contains(got, "Downloading") {
		t.Fatalf("the lead-up to a question is %q", got)
	}
}

func TestReturnsRewriteTheLine(t *testing.T) {
	p := newProgress(testPhases())
	p.write([]byte("10%\r20%\r30%"))
	p.write([]byte("\r100%\r\nnext\n"))
	if got := strings.Join(p.snap(true).log, "|"); got != "100%|next" {
		t.Fatalf("log is %q", got)
	}
}

func TestWarningsInBothShapes(t *testing.T) {
	for line, want := range map[string]string{
		" ⚠ could not reach the store":                  "could not reach the store",
		" → Fetching the index… ⚠ no network":           "no network",
		"    WARN: persist DNS choice: denied":          "persist DNS choice: denied",
		"    WARN app.test: no vhost":                   "app.test: no vhost",
		" → Creating directories… ✓":                    "",
		" → Building PHP images, this may take a while": "",
	} {
		p := newProgress(testPhases())
		p.write([]byte(line + "\n"))
		if got := strings.Join(p.snap(false).warnings, "|"); got != want {
			t.Errorf("%q gives %q, want %q", line, got, want)
		}
	}
}

// The bar may only go forward, whatever steps a run has, and is full at the end
// and only there.
func TestTheBarOnlyGoesForward(t *testing.T) {
	for _, steps := range []int{0, 1, 3, 40} {
		p := newProgress(testPhases())
		p.skip("DNS & HTTPS")
		last := -1.0
		check := func() {
			t.Helper()
			f := p.snap(false).frac
			if f < last || f >= 1 {
				t.Fatalf("%d steps: %v after %v", steps, f, last)
			}
			last = f
		}
		for _, ph := range testPhases() {
			p.enter(ph.Name)
			check()
			for range steps {
				p.write([]byte(" → working… ✓\n"))
				check()
			}
		}
		p.enter("Prepare") // going back is ignored
		check()
		p.finish(nil)
		if s := p.snap(false); s.frac != 1 || len(s.phases) != 7 {
			t.Fatalf("ends at %v with %d phases", s.frac, len(s.phases))
		}
	}
}

func TestRestartKeepsTheDetails(t *testing.T) {
	p := newProgress(testPhases())
	p.enter("Tools")
	p.write([]byte(" ⚠ first try\n"))
	p.finish(errors.New("no network"))
	if s := p.snap(false); !s.done || s.err == nil || s.frac == 1 {
		t.Fatalf("a failed run: %+v", s)
	}
	p.restart()
	s := p.snap(true)
	if s.done || s.err != nil || len(s.warnings) != 0 || s.phase != -1 || !strings.Contains(strings.Join(s.log, ""), "first try") {
		t.Fatalf("after a restart: %+v", s)
	}
}

func TestJobsAreRowsUntilTheyEnd(t *testing.T) {
	p := newProgress(testPhases())
	a, b := p.startJob("PHP 8.4"), p.startJob("PHP 8.5")
	if s := p.snap(true); len(s.jobs) != 2 || !strings.Contains(s.jobs[0], "PHP 8.4  00:00") {
		t.Fatalf("jobs %q", s.jobs)
	}
	p.endJob(a, nil)
	p.endJob(b, errors.New("exit status 1"))
	s := p.snap(true)
	log := ansi.Strip(strings.Join(s.log, "\n"))
	if len(s.jobs) != 0 || !strings.Contains(log, "✓ PHP 8.4") || !strings.Contains(log, "✗ PHP 8.5") {
		t.Fatalf("jobs %q log %q", s.jobs, log)
	}
}
