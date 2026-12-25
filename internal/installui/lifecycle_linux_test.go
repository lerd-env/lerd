package installui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// openFiles counts this process's open descriptors that point at a pipe or name.
func openFiles(t *testing.T, name string) (n int) {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip(err)
	}
	for _, fd := range fds {
		if to, _ := os.Readlink("/proc/self/fd/" + fd.Name()); strings.HasPrefix(to, "pipe:") || to == name {
			n++
		}
	}
	return n
}

// A screen that dies before the questions are answered has nobody to answer them.
func TestAScreenThatDiesIsAnErrorNotAHang(t *testing.T) {
	te, o := newTerm(t), options(t)
	o.Questions = textPages
	ran := false
	done := run(o, func() error { ran = true; return nil })
	te.wait(altOn)
	Active().prog.Kill()
	if err := ended(t, done); err == nil || ran {
		t.Errorf("err %v, install ran: %v", err, ran)
	}
}

// Nor is there anyone to press a button on the last screen.
func TestAScreenThatDiesAtTheEndKeepsTheResult(t *testing.T) {
	for _, want := range []error{nil, errors.New("no network")} {
		te, o := newTerm(t), options(t)
		done := run(o, func() error { return want })
		te.wait(altOn)
		s := Active()
		for end := time.Now().Add(5 * time.Second); !s.p.snap(false).done && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
		s.prog.Kill()
		if err := ended(t, done); !errors.Is(err, want) {
			t.Errorf("err %v, want %v", err, want)
		}
	}
}

func TestAFinishedScreenLeavesNothingOpen(t *testing.T) {
	newTerm(t)
	o := options(t)
	o.Wait = false
	before := openFiles(t, o.LogFile)
	for range 3 {
		if err := ended(t, run(o, func() error { fmt.Println("hello"); return nil })); err != nil {
			t.Fatal(err)
		}
	}
	if after := openFiles(t, o.LogFile); after > before {
		t.Errorf("%d pipes and logs left open", after-before)
	}
	if b, _ := os.ReadFile(o.LogFile); !strings.Contains(string(b), "hello") {
		t.Errorf("log: %q", b)
	}
}

// The reason a build failed is in its output, not in its exit status.
func TestAFailedJobShowsItsOutput(t *testing.T) {
	s := &Screen{p: newProgress(testPhases())}
	good, bad := s.StartJob("PHP 8.4"), s.StartJob("PHP 8.5")
	fmt.Fprint(good, "good line\n")
	fmt.Fprint(bad, "\x1b[31mE: Unable to loc")
	fmt.Fprint(bad, "ate package foo\x1b[0m\n10%\r20%\n⚠ not a warning of ours\n")
	if log := strings.Join(s.p.snap(true).log, "\n"); !strings.Contains(log, "good line") {
		t.Errorf("a running job does not show what it does: %q", log)
	}
	good.Done(nil)
	bad.Done(errors.New("exit status 100"))
	snap := s.p.snap(true)
	log := strings.Join(snap.log, "\n")
	if !strings.Contains(log, "E: Unable to locate package foo") || !strings.Contains(log, "20%") || strings.Contains(log, "10%") {
		t.Errorf("details: %q", log)
	}
	if strings.Contains(log, "good line") {
		t.Error("a job that worked still fills the details")
	}
	if len(snap.warnings) != 0 {
		t.Errorf("a build's own output became a warning: %q", snap.warnings)
	}
}

// The install may move the dashboard to another port.
func TestTheDashboardAddressIsTheOneAfterTheInstall(t *testing.T) {
	te, o := newTerm(t), options(t)
	url := "http://lerd.localhost"
	o.Dashboard = func() string { return url }
	done := run(o, func() error { url = "http://lerd.localhost:18080"; return nil })
	te.wait("lerd.localhost:18080")
	te.typed("\x1b[C\r")
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(te.text(), "lerd.localhost:18080") {
		t.Errorf("the closing line: %q", te.text())
	}
}
