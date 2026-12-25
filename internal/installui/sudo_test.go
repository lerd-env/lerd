package installui

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// ctrl+c at sudo's prompt reaches Lerd too, which has to outlive it to show the
// page again.
func TestInterruptingSudoLeavesLerdRunning(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte("#!/bin/sh\nkill -INT $PPID\nsleep 0.2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var out bytes.Buffer
	s := &sudoPrompt{row: 1, out: &out, e: &out}
	if err := s.Run(); err == nil {
		t.Error("an interrupted prompt counts as a password")
	}
}
