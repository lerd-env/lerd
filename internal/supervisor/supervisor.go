// Package supervisor runs lerd-supervisor, the macOS job that keeps lerd's
// workers running in place of one launchd job each.
package supervisor

import (
	"context"
	"log/slog"
	"os"

	"github.com/geodro/lerd/internal/config"
)

var logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

// startFn and keepFn are seams for tests.
var (
	startFn = start
	keepFn  = KeepWorkers
)

// Run supervises every worker until a signal arrives. A restart (install,
// update) leaves them running for the next supervisor to adopt; a stop or a
// logout takes them down first.
func Run(sigs <-chan os.Signal) {
	ctx, cancel := context.WithCancel(context.Background())
	done := startFn(ctx)
	sig := <-sigs
	if config.ConsumeSupervisorRestart() {
		logger.Info("restarting, leaving workers to the next supervisor", "signal", sig)
		// The watcher restarts with it; a plain SIGTERM would read as a logout.
		_ = config.MarkWatcherManagedStop()
		// Handed on, so the next supervisor's boot is not taken for a login.
		_ = config.MarkSupervisorRestart()
		keepFn()
	} else {
		logger.Info("stopping workers", "signal", sig)
	}
	cancel()
	<-done
}
