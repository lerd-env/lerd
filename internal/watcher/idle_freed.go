package watcher

import (
	"fmt"
	"slices"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/stats"
)

// readStats is the reading idle-suspend takes the memory it frees from: the
// shared cached one, so a batch of suspends costs one podman stats stream at
// most. A var so tests can stand one in without podman or systemd.
var readStats = func() stats.Snapshot { return stats.Cached(stats.CacheTTL) }

// recordFreed saves what each owner's units held in reading, counting the rows
// its suspend stopped.
func recordFreed(reading stats.Snapshot, owners map[string]func(stats.ContainerStat) bool) {
	for owner, stopped := range owners {
		units := map[string]config.IdleFreedUnit{}
		for _, c := range reading.Containers {
			if stopped(c) {
				units[c.Name] = config.IdleFreedUnit{Bytes: c.MemBytes, InVM: c.InVM, Worker: c.Worker}
			}
		}
		if err := config.SetIdleFreed(owner, units); err != nil {
			fmt.Printf("[WARN] idle-suspend record freed memory %s: %v\n", owner, err)
		}
	}
}

func clearFreed(owner string) {
	if err := config.SetIdleFreed(owner, nil); err != nil {
		fmt.Printf("[WARN] idle-resume clear freed memory %s: %v\n", owner, err)
	}
}

// The rows each owner idle-suspend puts to sleep holds.
func ownsService(name string) func(stats.ContainerStat) bool {
	return func(c stats.ContainerStat) bool { return c.Kind == stats.KindService && c.Name == "lerd-"+name }
}

func ownsSiteWorkers(site, worktree string, workers []string) func(stats.ContainerStat) bool {
	return func(c stats.ContainerStat) bool {
		return c.Site == site && c.Worktree == worktree && c.Kind != stats.KindService && slices.Contains(workers, c.Worker)
	}
}
