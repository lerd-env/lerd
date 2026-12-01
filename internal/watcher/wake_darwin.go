package watcher

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/runner"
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
	ensure              func() error
}

// recoverFromWake holds worker restarts while the VM is healed and the
// services workers need come back, so they don't crash-loop through their
// backoff meanwhile. It releases after timeout whatever happened.
func recoverFromWake(s wakeSteps, timeout time.Duration) {
	s.hold()
	defer s.release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.heal()
		if err := s.ensure(); err != nil {
			logger.Warn("services after wake", "err", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(timeout):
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
				recoverFromWake(wakeSteps{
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

// ensureWorkerSiteServices brings up the services of every site that has a
// worker under the runner, waiting until each is ready.
func ensureWorkerSiteServices() error {
	units, _ := filepath.Glob(filepath.Join(config.RunnerUnitDir(), "*.service"))
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused {
			continue
		}
		for _, u := range units {
			name := strings.TrimSuffix(filepath.Base(u), ".service")
			if strings.HasSuffix(name, "-"+s.Name) || strings.Contains(name, "-"+s.Name+"-") {
				cli.EnsureSiteServices(s.Path)
				break
			}
		}
	}
	return nil
}
