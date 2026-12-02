package cli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A plugin tool runs in its own process group, out of Ctrl+C's reach, so one
// that ignores SIGTERM must still be stopped, as the dashboard stops it.
func TestRunUntilStopped_StopsAGroupThatIgnoresSIGTERM(t *testing.T) {
	cmd := exec.Command("sh", "-c", `trap "" TERM; sleep 30 & wait`)
	cmd.SysProcAttr = tunnelSysProcAttr()
	sigs := make(chan os.Signal, 1)
	result := make(chan error, 1)
	go func() { result <- runUntilStopped(cmd, true, sigs) }()
	time.Sleep(200 * time.Millisecond)
	sigs <- syscall.SIGINT
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("err = %v, want nil after a requested stop", err)
		}
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatal("share tool still running 10s after the stop")
	}
	if err := syscall.Kill(-cmd.Process.Pid, 0); err == nil {
		t.Error("a process of the tool's group outlived the stop")
	}
}

// A tool that exits on its own reports how it ended.
func TestRunUntilStopped_ReturnsTheToolsOwnFailure(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 3")
	if err := runUntilStopped(cmd, false, make(chan os.Signal)); err == nil {
		t.Fatal("want the tool's exit status as an error")
	}
}
