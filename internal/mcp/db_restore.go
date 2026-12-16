package mcp

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/serviceops"
)

// restoreWait is how long a restore may hold its call. Common MCP clients give
// up on a call after 60 seconds.
var restoreWait = 45 * time.Second

// restoreCommand is the lerd command a restore runs; a var so tests need no
// lerd binary.
var restoreCommand = func(args ...string) []string {
	return append([]string{lerdSelf()}, args...)
}

// startDBRestore runs the restore as a job of its own and waits only so long. A
// client that gives up may kill this server and everything under it, and a load
// cut off there leaves half a database. A cancelled call only ends the wait.
func startDBRestore(target serviceops.SnapshotTarget, name string) any {
	args := []string{"db:restore", "--force", "--service", target.Service}
	if target.AllDatabases {
		args = append(args, "--all-databases")
	} else {
		args = append(args, "--database", target.Database)
	}
	job, err := startJob(restoreCommand(append(args, "--", name)...))
	if err != nil {
		return toolErr("starting the restore: " + err.Error())
	}
	defer job.out.Close()

	select {
	case ok := <-job.done:
		if !ok {
			return toolErr(job.output())
		}
		return restoreFinished(target.Service, name)
	case <-calls.context().Done():
	case <-time.After(restoreWait):
	}
	return toolOK(fmt.Sprintf("Restore of snapshot %q is still running in the background, so the database is incomplete for now. Check it with db restore_status (service %s) and leave the database alone until it says done.", name, target.Service))
}

func restoreFinished(service, name string) any {
	st, err := serviceops.LastRestore(service)
	if err == nil && st.Warning != "" {
		return toolOK(fmt.Sprintf("Restored snapshot %q, but %s", name, st.Warning))
	}
	return toolOK(fmt.Sprintf("Restored snapshot %q", name))
}

// detachedJob is a command that outlives this server.
type detachedJob struct {
	out  *os.File
	done <-chan bool // true when the command succeeded
}

// startJob starts argv in a session of its own, behind a shell that exits at
// once: the job is then no child of this server, so a client killing the
// server's process tree does not reach it either.
func startJob(argv []string) (*detachedJob, error) {
	out, err := os.CreateTemp("", "lerd-job-")
	if err != nil {
		return nil, err
	}
	// Unlinked now, the output goes away with the last process holding it.
	_ = os.Remove(out.Name())
	exitR, exitW, err := os.Pipe()
	if err != nil {
		out.Close()
		return nil, err
	}
	cmd := exec.Command("sh", append([]string{"-c", `("$@" 3>&-; echo $? >&3) &`, "sh"}, argv...)...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.ExtraFiles = []*os.File{exitW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Run()
	exitW.Close()
	if err != nil {
		out.Close()
		exitR.Close()
		return nil, err
	}
	done := make(chan bool, 1)
	go func() {
		defer exitR.Close()
		code, _ := io.ReadAll(exitR)
		done <- strings.TrimSpace(string(code)) == "0"
	}()
	return &detachedJob{out: out, done: done}, nil
}

func (j *detachedJob) output() string {
	data, err := io.ReadAll(io.NewSectionReader(j.out, 0, 1<<20))
	if err != nil {
		return "the command failed and its output could not be read: " + err.Error()
	}
	if text := strings.TrimSpace(string(data)); text != "" {
		return text
	}
	return "the command failed without saying why"
}

func execDBRestoreStatus(args map[string]any) (any, *rpcError) {
	target, err := mcpSnapshotTarget(args)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	st, err := serviceops.LastRestore(target.Service)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	text, err := restoreStatusText(target.Service, st, time.Now())
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(text), nil
}

func restoreStatusText(service string, st serviceops.RestoreStatus, now time.Time) (string, error) {
	scope := st.Database
	if st.AllDatabases {
		scope = "all databases"
	}
	what := fmt.Sprintf("restore of snapshot %q into %s on %s", st.Snapshot, scope, service)
	switch st.State {
	case serviceops.RestoreNone:
		return "no restore has run on " + service, nil
	case serviceops.RestoreRunning:
		if st.Snapshot == "" {
			return "running: a restore on " + service + " is starting", nil
		}
		return fmt.Sprintf("running: %s, started %s ago. The data is incomplete until it is done.", what, now.Sub(st.Started).Round(time.Second)), nil
	case serviceops.RestoreDone:
		text := fmt.Sprintf("done: %s, ended %s ago after %s", what, now.Sub(st.Finished).Round(time.Second), st.Finished.Sub(st.Started).Round(time.Second))
		if st.Warning != "" {
			text += ", but " + st.Warning
		}
		return text, nil
	case serviceops.RestoreFailed:
		return fmt.Sprintf("failed: %s. %s", what, st.Error), nil
	case serviceops.RestoreInterrupted:
		return fmt.Sprintf("interrupted: %s was cut off before it ended. The data is incomplete, restore it again.", what), nil
	}
	return "", errors.New("unknown restore state " + string(st.State))
}
