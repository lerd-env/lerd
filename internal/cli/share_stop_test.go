package cli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A plugin tool runs in its own process group, out of Ctrl+C's reach, so the
// stop has to end the whole group, including a child that outlives a wrapper
// which exits on SIGTERM.
func TestRunUntilStopped_StopsTheWholeGroup(t *testing.T) {
	scripts := map[string]string{
		"tool ignores SIGTERM":                 `trap "" TERM; sleep 30 & wait`,
		"wrapper exits, child ignores SIGTERM": `(trap "" TERM; sleep 30 > /dev/null 2>&1) & wait`,
	}
	for name, script := range scripts {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", script)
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
				t.Fatal("share tool still running 10s after the stop")
			}
			if syscall.Kill(-cmd.Process.Pid, 0) == nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				t.Error("a process of the tool's group outlived the stop")
			}
		})
	}
}

// A tool that exits on its own reports how it ended.
func TestRunUntilStopped_ReturnsTheToolsOwnFailure(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 3")
	if err := runUntilStopped(cmd, false, make(chan os.Signal)); err == nil {
		t.Fatal("want the tool's exit status as an error")
	}
}
