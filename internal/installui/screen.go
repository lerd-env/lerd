// Package installui is the full-screen progress view of `lerd install`. It
// captures what the install prints, shows how far along it is, and hands the
// terminal back whenever the install needs a password or an answer.
package installui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/geodro/lerd/internal/feedback"
)

type Options struct {
	Phases  []Phase
	LogFile string
	// Dashboard is its address, OpenLabel what opening it does here.
	Dashboard func() string // asked once the install is over
	OpenLabel func() string
	// Welcome greets a first install before anything else.
	Welcome bool
	// Command runs the install again, as typed in this shell.
	Command string
	// Questions works out what to ask, while the welcome shows. May be nil.
	Questions func() []Page
	// Password lists what root is needed for with these answers. None means the
	// install starts without asking for one.
	Password func(Answers) []string
	// Wait keeps the finish screen up until a button is pressed.
	Wait bool
	// Wording is Installing unless set.
	Wording *Wording
	// Leaving is set by a run that takes Lerd away: the logo goes dark instead of
	// lighting up, and there is no dashboard to open at the end.
	Leaving bool
	// Closing is what the user should still know after a run that worked.
	Closing func() []string
}

// Outcome is what the user chose on the last screen.
type Outcome struct{ OpenDashboard bool }

var active atomic.Pointer[Screen]

// Enter moves the progress list on to the named phase.
func Enter(phase string) {
	if s := active.Load(); s != nil {
		s.p.enter(phase)
	}
}

// Skip takes a phase that does not apply off the list.
func Skip(phase string) {
	if s := active.Load(); s != nil {
		s.p.skip(phase)
	}
}

// Active returns the screen that is up, or nil.
func Active() *Screen { return active.Load() }

// Screen owns the terminal while the install runs.
type Screen struct {
	opts     Options
	p        *progress
	tty      *os.File // the terminal, which os.Stdout stops being
	out      *os.File // the write end everything prints to
	in       *os.File // the end the screen reads it from
	log      *os.File
	synced   chan struct{}
	choices  chan choice
	begin    chan Answers // the questions are done
	prog     *tea.Program
	stopped  chan struct{} // the program has ended and the terminal is as it was
	runErr   error         // why, once stopped is closed
	exiting  atomic.Bool   // the user ended it, and Lerd with it
	readAll  chan struct{} // the reader is done with the log
	freeing  sync.Once
	handover sync.Mutex
	away     *loan
	passing  atomic.Bool // output goes to the terminal as well
}

type choice int

const (
	closeIt choice = iota
	openIt
	retry
	abort
)

// syncMark in the output tells the reader to report everything before it is in.
// It is a control byte nothing install runs prints.
const syncMark = 0x1c

// Run asks the questions and shows install's progress full screen until it is
// done. install gets nil answers when there was no screen to ask on.
func Run(opts Options, install func(Answers) error) (out Outcome, err error) {
	s, err := open(opts)
	if err != nil {
		// No screen is no reason not to install.
		return Outcome{}, install(nil)
	}
	defer func() {
		// Also on a panic, or its trace would be drawn on the other screen.
		s.close()
	}()
	var pages []Page
	if opts.Questions != nil {
		pages = opts.Questions()
	}
	s.prog.Send(pagesReady(pages))
	var answers Answers
	select {
	case answers = <-s.begin:
	case <-s.stopped:
		return Outcome{}, s.gone()
	}
	s.p.start()
	for {
		err = install(answers)
		s.Resume()
		if err != nil {
			fmt.Fprintf(s.out, "\n %s %v\n", feedback.Red("✗"), err)
		}
		s.sync()
		s.p.finish(err)
		if err == nil && !opts.Wait {
			break
		}
		c := closeIt
		select {
		case c = <-s.choices:
		case <-s.stopped:
			_ = s.gone() // the install has its result either way
		}
		if c == retry && err != nil {
			s.p.restart()
			continue
		}
		out.OpenDashboard = c == openIt && err == nil
		break
	}
	s.close()
	fmt.Fprint(s.tty, s.goodbye(err))
	return out, err
}

// gone says why there is no screen to answer on any more. When the user ended it
// the process is on its way out, and must not say anything first.
func (s *Screen) gone() error {
	if s.exiting.Load() {
		select {}
	}
	if s.runErr == nil {
		return errors.New("the full screen closed early")
	}
	return fmt.Errorf("the full screen stopped working: %w", s.runErr)
}

func open(opts Options) (*Screen, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s := &Screen{opts: opts, p: newProgress(opts.Phases), tty: os.Stdout, out: w, in: r,
		synced: make(chan struct{}), choices: make(chan choice, 1), begin: make(chan Answers, 1), stopped: make(chan struct{}), readAll: make(chan struct{})}
	// Best effort: a log that cannot be written must not stop an install.
	if f, err := os.OpenFile(opts.LogFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		s.log = f
	}
	go func() {
		defer close(s.readAll)
		s.read(r)
	}()
	s.prog = tea.NewProgram(newModel(s), tea.WithInput(os.Stdin), tea.WithOutput(s.tty), tea.WithoutSignalHandler())

	realErr := os.Stderr
	os.Stdout, os.Stderr = w, w
	feedback.SetScreen(s)
	active.Store(s)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		defer close(s.stopped)
		_, s.runErr = s.prog.Run()
		signal.Stop(sigs)
		close(sigs)
		active.Store(nil)
		feedback.SetScreen(nil)
		os.Stdout, os.Stderr = s.tty, realErr
	}()
	go func() {
		if _, killed := <-sigs; killed {
			s.interrupt()
			os.Exit(143)
		}
	}()
	return s, nil
}

// close ends the view and gives the terminal back. Safe to call twice.
func (s *Screen) close() {
	s.Resume()
	s.sync()
	s.prog.Quit()
	<-s.stopped
	s.freeing.Do(func() {
		// The read end too: something started in the background may still hold
		// the other one, and then the reader never sees the end.
		_ = s.out.Close()
		_ = s.in.Close()
		<-s.readAll
		if s.log != nil {
			_ = s.log.Close()
		}
	})
}

// interrupt gives the terminal back in the middle of an install.
func (s *Screen) interrupt() {
	s.exiting.Store(true)
	s.prog.Quit()
	<-s.stopped
	fmt.Fprintf(s.tty, " %s %s %s\n", feedback.Red("✗"), s.words().Interrupted, s.opts.Command)
	s.printLogPath(s.tty)
}

// cancel is ctrl+c before the install has started.
func (s *Screen) cancel() {
	s.exiting.Store(true)
	s.prog.Quit()
	<-s.stopped
	if s.log != nil {
		_ = os.Remove(s.opts.LogFile) // nothing ran, so it is empty
	}
	fmt.Fprintf(s.tty, " %s %s %s\n", feedback.Red("✗"), s.words().Cancelled, s.opts.Command)
	os.Exit(130)
}

// stopInstall is ctrl+c while the install runs. The terminal is raw, so the key
// never became a signal, and what the install started has to get one too.
func (s *Screen) stopInstall() {
	s.interrupt()
	signal.Reset(os.Interrupt)
	_ = syscall.Kill(0, syscall.SIGINT)
	os.Exit(130)
}

func (s *Screen) read(r *os.File) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		for rest := buf[:n]; len(rest) > 0; {
			i := bytes.IndexByte(rest, syncMark)
			if i < 0 {
				s.take(rest)
				break
			}
			s.take(rest[:i])
			s.synced <- struct{}{}
			rest = rest[i+1:]
		}
		if err != nil {
			return
		}
	}
}

func (s *Screen) take(b []byte) {
	if len(b) == 0 {
		return
	}
	if s.passing.Load() {
		_, _ = s.tty.Write(b)
	}
	if s.log != nil {
		_, _ = io.WriteString(s.log, ansi.Strip(string(b)))
	}
	s.p.write(b)
}

// sync waits until everything printed so far has been read.
func (s *Screen) sync() {
	if _, err := s.out.Write([]byte{syncMark}); err == nil {
		<-s.synced
	}
}

// loan holds the program still while the install has the terminal: bubbletea
// runs it like a child process it has made room for.
type loan struct{ begun, over, back chan struct{} }

func (l *loan) Run() error          { close(l.begun); <-l.over; return nil }
func (l *loan) SetStdin(io.Reader)  {}
func (l *loan) SetStdout(io.Writer) {}
func (l *loan) SetStderr(io.Writer) {}

type lend struct{ l *loan }
type lent struct{}

// Yield gives the terminal to the install, for a password or a question.
func (s *Screen) Yield() {
	s.handover.Lock()
	defer s.handover.Unlock()
	if s.away != nil {
		return
	}
	s.sync()
	l := &loan{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	s.prog.Send(lend{l})
	select {
	case <-l.begun:
	case <-s.stopped:
		return
	}
	s.away = l
	fmt.Fprint(s.tty, s.p.leadUp())
	s.passing.Store(true)
}

// Resume takes the terminal back once the install moves on.
func (s *Screen) Resume() {
	s.handover.Lock()
	defer s.handover.Unlock()
	if s.away == nil {
		return
	}
	s.sync()
	s.passing.Store(false)
	close(s.away.over)
	select {
	case <-s.away.back:
	case <-s.stopped:
	}
	s.away = nil
}

// Job is one parallel build on the screen.
type Job struct {
	s   *Screen
	j   *job
	out bytes.Buffer
}

func (s *Screen) StartJob(label string) *Job { return &Job{s: s, j: s.p.startJob(label)} }

// Write keeps the build's output for the log and shows it under its row.
func (j *Job) Write(b []byte) (int, error) {
	j.s.p.jobSays(j.j, b)
	return j.out.Write(b)
}

// Done ends the row and files the output under its label in the log.
func (j *Job) Done(err error) {
	j.s.p.endJob(j.j, err)
	if j.s.log != nil {
		// One write, so two builds that end together do not mix.
		_, _ = fmt.Fprintf(j.s.log, "\n--- %s ---\n%s\n", j.j.label, strings.TrimRight(ansi.Strip(j.out.String()), "\n"))
	}
}

// goodbye stays in the terminal after the screen, and any error on it, is gone.
// The error itself is printed by whoever Run returns it to.
func (s *Screen) goodbye(err error) string {
	var b strings.Builder
	switch {
	case err != nil:
	case s.opts.Leaving:
		fmt.Fprintf(&b, "\n %s %s\n", feedback.Green("✓"), s.words().Done)
		for _, l := range s.closing() {
			fmt.Fprintf(&b, "   %s\n", l)
		}
	default:
		fmt.Fprintf(&b, "\n %s %s: %s\n", feedback.Green("✓"), s.words().Done, s.opts.Dashboard())
		if s.opts.Welcome {
			fmt.Fprintf(&b, "   Open a new terminal to use lerd, php and composer.\n")
		}
	}
	for _, w := range s.p.snap(false).warnings {
		fmt.Fprintf(&b, " %s\n", feedback.Amber("⚠ "+w))
	}
	s.printLogPath(&b)
	return b.String()
}

func (s *Screen) words() *Wording {
	if s.opts.Wording == nil {
		return &Installing
	}
	return s.opts.Wording
}

func (s *Screen) closing() []string {
	if s.opts.Closing == nil {
		return nil
	}
	return s.opts.Closing()
}

func (s *Screen) printLogPath(w io.Writer) {
	if s.log != nil {
		fmt.Fprintf(w, "   %s\n", feedback.Dim("Full log: "+s.opts.LogFile))
	}
}
