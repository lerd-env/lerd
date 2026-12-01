//go:build darwin

// Package runner supervises lerd's long-running host processes (workers) in
// process, replacing one launchd job per worker on macOS.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/thejerf/suture/v4"
)

// Runner keeps a named set of processes running, restarting them with backoff
// when they exit, until they are stopped or the runner shuts down.
type Runner struct {
	sup         *suture.Supervisor
	stopTimeout time.Duration
	reg         registry

	mu    sync.Mutex
	procs map[string]*proc
	open  chan struct{} // closed while workers may (re)start; see Hold
}

// New returns a runner that records each running worker in stateDir, so a
// watcher restarted after a crash adopts them instead of starting duplicates.
func New(stateDir string) *Runner {
	r := &Runner{stopTimeout: 10 * time.Second, procs: map[string]*proc{}, reg: registry{dir: stateDir}, open: make(chan struct{})}
	close(r.open)
	// The root only holds one supervisor per worker, so its own stop must outlast theirs.
	r.sup = suture.New("lerd-runner", suture.Spec{Timeout: r.stopTimeout + 10*time.Second})
	return r
}

// ServeBackground runs the supervisor until ctx is cancelled. The returned
// channel closes once every process has been stopped.
func (r *Runner) ServeBackground(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	errs := r.sup.ServeBackground(ctx)
	go func() {
		<-errs
		close(done)
	}()
	return done
}

// Restart is a unit's Restart= policy, the same three launchd's KeepAlive knew.
type Restart int

const (
	RestartAlways    Restart = iota // any exit restarts
	RestartOnFailure                // a clean exit is left alone
	RestartNever                    // runs once
)

// ParseRestart reads a unit's Restart= value, refusing one it doesn't know.
func ParseRestart(v string) (Restart, error) {
	switch v {
	case "always":
		return RestartAlways, nil
	case "on-failure":
		return RestartOnFailure, nil
	case "", "no":
		return RestartNever, nil
	}
	return 0, fmt.Errorf("unsupported Restart=%q", v)
}

// Command is what a worker runs: argv, the log its stdout and stderr are
// appended to, and when to bring it back after it exits.
type Command struct {
	Argv    []string
	Log     string
	Restart Restart
}

// Start runs c under name, replacing any process already running under it.
func (r *Runner) Start(name string, c Command) error {
	return r.add(name, c, 0)
}

// Adopt is Start for a watcher coming back up: a worker the registry shows still
// running under name, left by a crash, is supervised as it is rather than started again.
func (r *Runner) Adopt(name string, c Command) error {
	pid, _ := r.reg.live(name)
	return r.add(name, c, pid)
}

func (r *Runner) add(name string, c Command, adopt int) error {
	if len(c.Argv) == 0 {
		return fmt.Errorf("runner: empty command for %s", name)
	}
	if err := r.Stop(name); err != nil && !errors.Is(err, errUnknown) {
		return err
	}
	p := &proc{name: name, cmd: c, stopTimeout: r.stopTimeout, reg: r.reg, adopt: adopt, gate: r.gate}
	p.finished = func() {
		r.mu.Lock()
		if r.procs[name] == p {
			delete(r.procs, name)
		}
		token := p.token
		r.mu.Unlock()
		// Called from inside the worker's own supervisor, which can't wait on itself.
		go func() { _ = r.sup.Remove(token) }()
	}
	// A supervisor per worker keeps backoff per worker: suture counts failures
	// per supervisor, so one crash loop would otherwise stall every restart.
	sup := suture.New(name, suture.Spec{
		FailureThreshold: 5,
		FailureBackoff:   15 * time.Second,
		// Must outlive a process's own TERM→KILL window, or suture abandons it mid-stop.
		Timeout: r.stopTimeout + 5*time.Second,
	})
	sup.Add(p)
	// Under the lock, so a worker that exits at once finds itself registered.
	r.mu.Lock()
	r.procs[name] = p
	p.token = r.sup.Add(sup)
	r.mu.Unlock()
	return nil
}

var errUnknown = errors.New("not running")

// Hold stops workers from starting or restarting until Release, leaving the
// running ones alone. Waking from sleep, a worker that died with the VM would
// otherwise burn its restarts before the VM and its databases are back.
func (r *Runner) Hold() {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.open:
		r.open = make(chan struct{})
	default:
	}
}

// Release lets held workers start again.
func (r *Runner) Release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.open:
	default:
		close(r.open)
	}
}

func (r *Runner) gate() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open
}

// Stop terminates the process group under name and waits for it to exit.
func (r *Runner) Stop(name string) error {
	r.mu.Lock()
	p, ok := r.procs[name]
	delete(r.procs, name)
	r.mu.Unlock()
	if !ok {
		return fmt.Errorf("runner: %s: %w", name, errUnknown)
	}
	return r.sup.RemoveAndWait(p.token, r.stopTimeout+10*time.Second)
}

// PID returns the running process's pid, or 0 when it is not running.
func (r *Runner) PID(name string) int {
	r.mu.Lock()
	p, ok := r.procs[name]
	r.mu.Unlock()
	if !ok {
		return 0
	}
	return p.currentPID()
}

// Names returns the started process names, sorted.
func (r *Runner) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.procs))
	for n := range r.procs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

type proc struct {
	name        string
	cmd         Command
	stopTimeout time.Duration
	finished    func() // drops the proc once its policy says it stays down
	gate        func() <-chan struct{}
	token       suture.ServiceToken
	reg         registry

	mu    sync.Mutex
	pid   int
	adopt int // pid to take over on the first Serve instead of spawning
}

func (p *proc) String() string { return p.name }

func (p *proc) currentPID() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pid
}

func (p *proc) setPID(pid int) {
	p.mu.Lock()
	p.pid = pid
	p.mu.Unlock()
}

// Serve runs one lifetime of the process. Any return makes suture restart it,
// so an exit, clean or not, is reported as an error to count toward backoff.
func (p *proc) Serve(ctx context.Context) error {
	select {
	case <-p.gate():
	case <-ctx.Done():
		return suture.ErrDoNotRestart
	}
	pid, exited, err := p.launch()
	if err != nil {
		return err
	}
	p.setPID(pid)
	defer p.setPID(0)
	defer p.reg.forget(p.name)

	select {
	case err := <-exited:
		// The leader is gone but its children may not be, and they would hold
		// the port or queue the restart needs. They lost their supervisor, so kill.
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		if p.cmd.Restart == RestartNever || (p.cmd.Restart == RestartOnFailure && err == nil) {
			p.finished()
			return suture.ErrDoNotRestart
		}
		return fmt.Errorf("%s exited: %v", p.name, err)
	case <-ctx.Done():
		return p.stop(pid, exited)
	}
}

// launch takes over the process to adopt, once, or spawns a fresh one in its
// own process group so a stop takes the worker's children (php, node) with it.
func (p *proc) launch() (int, <-chan error, error) {
	p.mu.Lock()
	pid := p.adopt
	p.adopt = 0
	p.mu.Unlock()
	if pid > 0 {
		if start, err := processStart(pid); err == nil {
			return pid, watchExit(pid, start), nil
		}
	}

	logf, err := os.OpenFile(p.cmd.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, nil, err
	}
	cmd := exec.Command(p.cmd.Argv[0], p.cmd.Argv[1:]...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return 0, nil, err
	}
	// Best effort: without the entry a crash costs a duplicate, not the worker.
	_ = p.reg.record(p.name, cmd.Process.Pid)
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
		logf.Close()
	}()
	return cmd.Process.Pid, exited, nil
}

func (p *proc) stop(pid int, exited <-chan error) error {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(p.stopTimeout):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-exited
	}
	return suture.ErrDoNotRestart
}
