package cli

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/logsource"
)

// buildOutputWatcher follows a dev command that rebuilds by itself: the lines
// the definition marks as a build's start and end move the build state, and
// what is printed in between goes to the build log.
type buildOutputWatcher struct {
	path string
	spec *config.DevServerBuild
	log  *os.File
	// failed keeps the log open past the failure line, which only opens the
	// compiler's error, until the next build starts.
	failed bool
}

func newBuildOutputWatcher(path string, spec *config.DevServerBuild) *buildOutputWatcher {
	return &buildOutputWatcher{path: path, spec: spec}
}

func (w *buildOutputWatcher) line(raw string) {
	o := w.spec.Output
	text := logsource.StripANSI(raw)
	if (w.log == nil || w.failed) && o.StartRe.MatchString(text) {
		w.close()
		st := config.ReadBuildState(w.path)
		_ = config.WriteBuildState(w.path, config.BuildState{State: config.BuildStateBuilding, Built: st.Built, Fingerprint: st.Fingerprint, Started: time.Now()})
		w.log, _ = os.Create(config.BuildLogPath(w.path))
	}
	if w.log == nil {
		return
	}
	_, _ = io.WriteString(w.log, raw+"\n")
	switch {
	case w.failed:
	case o.DoneRe.MatchString(text):
		w.finish(config.BuildStateBuilt)
	case o.FailedRe != nil && o.FailedRe.MatchString(text):
		w.finish(config.BuildStateFailed)
	}
}

// finish records the build against the sources it saw, so a wake after it
// does not build the same sources again.
func (w *buildOutputWatcher) finish(state string) {
	st := config.ReadBuildState(w.path)
	st.State, st.Finished = state, time.Now()
	st.Fingerprint = config.BuildFingerprint(w.path, w.spec)
	if state == config.BuildStateBuilt {
		st.Built = true
	}
	_ = config.WriteBuildState(w.path, st)
	if state == config.BuildStateFailed {
		w.failed = true
		return
	}
	w.close()
}

// end closes the watcher when the child exits. A build still open then was cut
// off, so it is recorded as none, and the next start builds again.
func (w *buildOutputWatcher) end() {
	if w.log != nil && !w.failed {
		st := config.ReadBuildState(w.path)
		st.State, st.Fingerprint, st.Finished = "", "", time.Now()
		_ = config.WriteBuildState(w.path, st)
	}
	w.close()
}

func (w *buildOutputWatcher) close() {
	if w.log != nil {
		_ = w.log.Close()
		w.log = nil
	}
	w.failed = false
}

// runDevServerWatched runs the dev command as a child rather than becoming it,
// copying every line to out and following its builds. Signals the unit gets
// are passed on, and the child's exit code is returned as the unit's.
func runDevServerWatched(path, command string, spec *config.DevServerBuild, ln *os.File, out io.Writer) int {
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = os.Environ()
	if ln != nil {
		cmd.ExtraFiles = []*os.File{ln}
		cmd.Env = listenEnv(cmd.Env)
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		_, _ = io.WriteString(out, "lerd: "+err.Error()+"\n")
		return 1
	}
	if ln != nil {
		_ = ln.Close()
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(sigs)
	go func() {
		for s := range sigs {
			_ = cmd.Process.Signal(s)
		}
	}()
	done := make(chan struct{})
	go func() {
		w := newBuildOutputWatcher(path, spec)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			_, _ = io.WriteString(out, sc.Text()+"\n")
			w.line(sc.Text())
		}
		_, _ = io.Copy(out, pr)
		// Recorded before done, so the caller's exit cannot cut the write off.
		w.end()
		close(done)
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// A signalled child reports -1; exit as a shell would, 128 plus the
		// signal, so a SIGTERM stop is the clean 143 the unit expects.
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exit.ExitCode()
	}
	if err != nil {
		return 1
	}
	return 0
}
