package supervisor

import (
	"context"
	"path/filepath"
	"time"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/runner"
	"github.com/geodro/lerd/internal/services"
)

const (
	wakeTick = 2 * time.Second
	// A tick this much later than due means the Mac slept; load alone doesn't
	// delay a 2s ticker by this much.
	wakeGap = 10 * time.Second
	// The longest workers wait for the VM and services before they go anyway.
	wakeSettle = 3 * time.Minute
)

// slept reports whether the wall clock jumped between two ticks. The clocks
// are stripped of their monotonic reading, which stands still during sleep.
func slept(prev, now time.Time) bool {
	return now.Round(0).Sub(prev.Round(0)) > wakeTick+wakeGap
}

type wakeSteps struct {
	hold, release, heal func()
	ensure              func(ctx context.Context) error
}

// recoverFromWake holds worker restarts while the VM is healed and the
// services workers need come back, so they don't crash-loop through their
// backoff meanwhile. It releases after timeout and calls ensure off with ctx.
func recoverFromWake(ctx context.Context, s wakeSteps, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	s.hold()
	defer s.release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.heal()
		if ctx.Err() != nil {
			return
		}
		if err := s.ensure(ctx); err != nil {
			logger.Warn("services after wake", "err", err)
		}
	}()
	select {
	case <-done:
	case <-ctx.Done():
		logger.Warn("services not ready after wake, releasing workers anyway", "waited", timeout)
	}
}

// watchWake runs recoverFromWake each time the Mac wakes from sleep.
func watchWake(ctx context.Context, r *runner.Runner) {
	t := time.NewTicker(wakeTick)
	defer t.Stop()
	prev := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if slept(prev, now) && !config.IsStopped() {
				logger.Info("woke from sleep, holding workers until services are back")
				recoverFromWake(ctx, wakeSteps{
					hold:    r.Hold,
					release: r.Release,
					heal:    func() { _ = podman.EnsureMachineResponsive() },
					ensure:  ensureWorkerSiteServices,
				}, wakeSettle)
			}
			prev = time.Now()
		}
	}
}

// ensureSiteServices is a seam for tests.
var ensureSiteServices = cli.EnsureSiteServices

// ensureWorkerSiteServices brings up the services of every checkout a runner
// unit's worker runs in, read from its guard script rather than guessed from
// the unit's name, which can't tell site shop from my-shop.
func ensureWorkerSiteServices(ctx context.Context) error {
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	skip := map[string]bool{}
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused {
			skip[s.Path] = true
		}
	}
	dirs := services.WorkerWorkingDirs()
	units, _ := filepath.Glob(filepath.Join(config.RunnerUnitDir(), "*.service"))
	for _, u := range units {
		dir := dirs[filepath.Base(u)]
		if dir == "" || skip[dir] {
			continue
		}
		skip[dir] = true
		ensureSiteServices(ctx, dir)
	}
	return nil
}
