//go:build darwin

package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
	"github.com/geodro/lerd/internal/services"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
)

// start hosts the worker runner: it answers the runner socket and brings up
// every runner unit, adopting workers a previous supervisor left running. The
// channel closes once ctx is cancelled and every worker has stopped.
func start(ctx context.Context) <-chan struct{} {
	r := runner.New(config.RunnerStateDir())
	current.Store(r)
	done := r.ServeBackground(ctx)

	l, err := runner.Listen(config.RunnerSocketPath())
	if err != nil {
		logger.Error("runner socket", "err", err)
	} else {
		go runner.Serve(l, r, services.RunnerCommand)
		go func() {
			<-ctx.Done()
			l.Close()
		}()
	}

	go watchWake(ctx, r)

	services.MigrateLaunchdJobs()
	sweepOrphanWorkerArtifacts()
	handover := config.ConsumeSupervisorRestart()
	held := heldAtLogin(handover, lerdSystemd.IsAutostartEnabled())
	asleep := cli.IdleSuspendedWorkerUnits()
	with := func(adopt func(string, runner.Command) error) func(string) error {
		return func(name string) error {
			c, err := services.RunnerCommand(name)
			if err != nil {
				return err
			}
			switch bootActionFor(c, handover, asleep[name], held || services.IsRunnerUnitDisabled(name)) {
			case bootSkip:
				return nil
			case bootAdoptRunning:
				return r.AdoptRunning(name, c)
			}
			return adopt(name, c)
		}
	}
	// lerd's daemons start even while lerd is stopped, as launchd ran them at login.
	whileStopped := func(name string, c runner.Command) error {
		if c.Daemon {
			return r.Adopt(name, c)
		}
		return r.AdoptRunning(name, c)
	}
	bootRunnerUnits(config.RunnerUnitDir(), config.IsStopped(), with(r.Adopt), with(whileStopped))
	return done
}

var current atomic.Pointer[runner.Runner]

// KeepWorkers makes the supervisor's exit leave its workers running and
// recorded, for a restart whose next supervisor adopts them.
func KeepWorkers() {
	if r := current.Load(); r != nil {
		r.Detach()
	}
}

// heldAtLogin is whether a boot starts nothing of its own: a login, not a
// restart, with start at login turned off. lerd start brings lerd up then.
func heldAtLogin(handover, autostartOn bool) bool { return !handover && !autostartOn }

type bootAction int

const (
	bootStart bootAction = iota
	bootSkip
	bootAdoptRunning
)

// bootActionFor holds back lerd-autostart on a handed-over boot (it belongs to
// a login), and starts no unit the user disabled or idle engine put to sleep,
// only taking one over if it still runs.
func bootActionFor(c runner.Command, handover, asleep, disabled bool) bootAction {
	switch {
	case handover && c.Daemon && c.Restart == runner.RestartNever:
		return bootSkip
	case disabled, asleep && !c.Daemon:
		return bootAdoptRunning
	}
	return bootStart
}

// bootRunnerUnits starts every unit file in dir, the runner's equivalent of
// launchd loading each RunAtLoad plist at login. While lerd is stopped it only
// takes over what is still running (lerd stop leaves native PHP pools up).
func bootRunnerUnits(dir string, stopped bool, start, adoptRunning func(name string) error) {
	if stopped {
		start = adoptRunning
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.service"))
	sort.Strings(matches)
	for _, m := range matches {
		name := strings.TrimSuffix(filepath.Base(m), ".service")
		if err := start(name); err != nil {
			logger.Error("runner boot start", "unit", name, "err", err)
		}
	}
	_ = os.MkdirAll(dir, 0o755)
}

// sweepOrphanWorkerArtifacts deletes guard scripts, pid files and reap sidecars
// in run/workers that neither a runner unit nor a plist owns any more, left by
// a site renamed or unlinked, or a worker dropped from its framework.
func sweepOrphanWorkerArtifacts() {
	dir := filepath.Join(config.RunDir(), "workers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	home, _ := os.UserHomeDir()
	for _, e := range entries {
		name := e.Name()
		unit := strings.TrimSuffix(name, filepath.Ext(name))
		switch filepath.Ext(name) {
		case ".sh", ".pid", ".reap":
		default:
			continue
		}
		if services.IsRunnerUnit(unit) {
			continue
		}
		if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", unit+".plist")); err == nil {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}
