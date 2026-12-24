package installui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/geodro/lerd/internal/feedback"
)

// term is a real pseudo terminal with the test as the person in front of it.
type term struct {
	t   *testing.T
	pt  *os.File
	mu  sync.Mutex
	buf strings.Builder
}

func newTerm(t *testing.T) *term {
	pt, tty, err := pty.Open()
	if err != nil {
		t.Skip("no pseudo terminals here:", err)
	}
	_ = pty.Setsize(pt, &pty.Winsize{Rows: 30, Cols: 100})
	in, out := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = tty, tty
	t.Setenv("TERM", "xterm-256color")
	te := &term{t: t, pt: pt}
	go func() {
		b := make([]byte, 64<<10)
		for {
			n, err := pt.Read(b)
			te.mu.Lock()
			te.buf.Write(b[:n])
			te.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { os.Stdin, os.Stdout = in, out; tty.Close(); pt.Close() })
	return te
}

func (te *term) text() string { te.mu.Lock(); defer te.mu.Unlock(); return te.buf.String() }

// wait returns what came before s once s shows up, and forgets both.
func (te *term) wait(s string) string {
	te.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		te.mu.Lock()
		if before, after, ok := strings.Cut(te.buf.String(), s); ok {
			te.buf.Reset()
			te.buf.WriteString(after)
			te.mu.Unlock()
			return before
		}
		te.mu.Unlock()
	}
	te.t.Fatalf("%q never showed up in %q", s, te.text())
	return ""
}

func (te *term) typed(s string) { _, _ = te.pt.WriteString(s) }

const altOn, altOff = "\x1b[?1049h", "\x1b[?1049l"

func options(t *testing.T) Options {
	return Options{Phases: testPhases(), LogFile: filepath.Join(t.TempDir(), "install.log"), Dashboard: "http://lerd.localhost",
		OpenLabel: func() string { return "Open in the browser" }, Wait: true}
}

func run(o Options, f func() error) chan error {
	done := make(chan error, 1)
	go func() {
		out, err := Run(o, f)
		if err == nil && out.OpenDashboard {
			err = errors.New("opened")
		}
		done <- err
	}()
	return done
}

func ended(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

// A question gets the plain terminal, with what led up to it, the answer reaches
// the install and not the screen, and the screen comes back for the next step.
func TestAQuestionGetsTheTerminal(t *testing.T) {
	te, o := newTerm(t), options(t)
	answer := ""
	done := run(o, func() error {
		Enter("Tools")
		feedback.Line("Node.js detected at /usr/bin/node")
		feedback.Prompt("Let lerd manage it?", true)
		b := make([]byte, 64)
		n, err := os.Stdin.Read(b)
		answer = strings.TrimSpace(string(b[:n]))
		feedback.Start("Downloading binaries").OK("")
		return err
	})
	te.wait(altOn)
	te.wait(altOff)
	if led := te.wait("Let lerd manage it?"); !strings.Contains(led, "Node.js detected at /usr/bin/node") {
		t.Errorf("the question comes without its lead-up: %q", led)
	}
	te.typed("nope\r")
	te.wait(altOn)
	te.wait("Lerd is ready")
	te.typed("\x1b[C")
	te.typed("\r")
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	if answer != "nope" {
		t.Errorf("the install read %q", answer)
	}
	te.wait(altOff)
	te.wait("Full log: " + o.LogFile)
	log, _ := os.ReadFile(o.LogFile)
	if s := string(log); !strings.Contains(s, "Downloading binaries") || !strings.Contains(s, "Let lerd manage it?") || strings.Contains(s, "\x1b") {
		t.Errorf("log file: %q", s)
	}
}

func TestAFailureCanBeTriedAgain(t *testing.T) {
	te, o := newTerm(t), options(t)
	tries := 0
	done := run(o, func() error {
		tries++
		if tries == 1 {
			return errors.New("no network")
		}
		feedback.Warn("still a bit slow")
		return nil
	})
	te.wait("The install stopped")
	te.typed("\r")
	te.wait("Lerd is ready")
	te.typed("\r")
	if err := ended(t, done); err == nil || err.Error() != "opened" || tries != 2 {
		t.Fatalf("err=%v after %d tries", err, tries)
	}
	te.wait(altOff)
	te.wait("still a bit slow")
}

func TestGivingUpReturnsTheError(t *testing.T) {
	te, o := newTerm(t), options(t)
	broken := errors.New("no network")
	done := run(o, func() error { return broken })
	te.wait("The install stopped")
	te.typed("q")
	if err := ended(t, done); !errors.Is(err, broken) {
		t.Fatalf("got %v", err)
	}
	if log, _ := os.ReadFile(o.LogFile); !strings.Contains(string(log), "✗ no network") {
		t.Errorf("the log does not say why: %q", log)
	}
}

// Without the wait it ends by itself, and everything the install changed about
// the process is put back.
func TestItCleansUpAfterItself(t *testing.T) {
	te, o := newTerm(t), options(t)
	o.Wait = false
	stdout, stderr := os.Stdout, os.Stderr
	done := run(o, func() error {
		fmt.Println("to stdout")
		fmt.Fprintln(os.Stderr, "to stderr")
		_, _ = io.WriteString(Active().StartJob("PHP 8.4"), "build output")
		return nil
	})
	if err := ended(t, done); err != nil {
		t.Fatal(err)
	}
	te.wait(altOff)
	if os.Stdout != stdout || os.Stderr != stderr || Active() != nil {
		t.Error("the process still prints to the screen")
	}
	log, _ := os.ReadFile(o.LogFile)
	if s := string(log); !strings.Contains(s, "to stdout") || !strings.Contains(s, "to stderr") {
		t.Errorf("log file: %q", s)
	}
}
