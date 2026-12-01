package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func runOnce(t *testing.T) (kept, stopped bool) {
	t.Helper()
	prevStart, prevKeep := startFn, keepFn
	t.Cleanup(func() { startFn, keepFn = prevStart, prevKeep })
	keepFn = func() { kept = true }
	startFn = func(ctx context.Context) <-chan struct{} {
		done := make(chan struct{})
		go func() { <-ctx.Done(); stopped = true; close(done) }()
		return done
	}
	sigs := make(chan os.Signal, 1)
	sigs <- syscall.SIGTERM
	Run(sigs)
	return kept, stopped
}

func TestRunStopsWorkersOnAPlainSignal(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "share"))
	if kept, stopped := runOnce(t); kept || !stopped {
		t.Fatalf("kept=%v stopped=%v, a stop or logout must take workers down", kept, stopped)
	}
}

func TestRunKeepsWorkersOnARestart(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "share"))
	if err := config.MarkSupervisorRestart(); err != nil {
		t.Fatal(err)
	}
	if kept, stopped := runOnce(t); !kept || !stopped {
		t.Fatalf("kept=%v stopped=%v, a restart must leave workers for the next supervisor", kept, stopped)
	}
	if !config.ConsumeSupervisorRestart() {
		t.Fatal("a restart must hand the next supervisor its marker, so its boot skips autostart")
	}
}
