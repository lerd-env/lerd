package installui

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// SudoReady reports whether sudo runs without asking for a password now. Not
// sudo -v, which wants one as soon as any rule does, needed or not.
func SudoReady() bool { return exec.Command("sudo", "-n", "true").Run() == nil }

// NeedsPassword keeps the screen up for a root step the password given at the
// start still covers.
func (s *Screen) NeedsPassword() bool { return !SudoReady() }

// keepPassword renews sudo's record of the password while the install runs, so a
// slow download does not mean typing it again.
func (s *Screen) keepPassword() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-t.C:
			if !SudoReady() {
				return
			}
		}
	}
}

type sudoDone struct{ err error }

// sudoPrompt hands the terminal to sudo, which asks by itself: Lerd never sees
// the password. The screen stays as it was, with the prompt under it.
type sudoPrompt struct {
	frame  string
	row    int
	in     io.Reader
	out, e io.Writer
}

func (s *sudoPrompt) SetStdin(r io.Reader)  { s.in = r }
func (s *sudoPrompt) SetStdout(w io.Writer) { s.out = w }
func (s *sudoPrompt) SetStderr(w io.Writer) { s.e = w }

func (s *sudoPrompt) Run() error {
	fmt.Fprintf(s.out, "\x1b[?1049h\x1b[2J\x1b[H%s\x1b[%d;1H\x1b[?25h", strings.ReplaceAll(s.frame, "\n", "\r\n"), s.row)
	defer fmt.Fprint(s.out, "\x1b[?1049l")
	// ctrl+c is a real signal here, sent to Lerd as well. Caught, not ignored,
	// or sudo would inherit that.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	c := exec.Command("sudo", "-v")
	c.Stdin, c.Stdout, c.Stderr = s.in, s.out, s.e
	return c.Run()
}

func (m model) askSudo() tea.Cmd {
	// The lines at the bottom are sudo's: the prompt, and room for its retries.
	const room = 5
	s := &sudoPrompt{row: 1}
	if m.h > room+8 {
		m.prompting = true
		lines := strings.Split(m.render(), "\n")
		if strings.TrimSpace(ansi.Strip(strings.Join(lines[m.h-room:], ""))) != "" {
			m.h -= room
			lines = append(strings.Split(m.render(), "\n"), make([]string, room)...)
			m.h += room
		}
		s.frame, s.row = strings.Join(lines[:m.h-room], "\n"), m.h-room+1
	}
	return tea.Exec(s, func(err error) tea.Msg { return sudoDone{err} })
}

// password says what the coming prompt is for.
func (m model) password(head []string, h int) []string {
	out := []string{bold(fg(bright, "Your password, for a few steps")), ""}
	for _, l := range m.reasons {
		out = append(out, fg(brand, "· ")+fg(bright, l))
	}
	out = append(out, "", fg(muted, "sudo asks for it, Lerd never sees it."), "")
	last := bold(fg(gold, "⚿ ")) + fg(bright, "enter for sudo password prompt")
	if m.refused {
		last = fg(gold, "✗ no password yet, enter to try again")
	}
	out = append(out, last)
	return fitting(h, join(head, out), out, []string{last})
}
