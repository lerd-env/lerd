package watcher

import (
	"fmt"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/stats"
)

// readStats is the reading idle-suspend takes the memory it frees from, a var so
// tests can stand one in without podman or systemd.
var readStats = stats.Read

// recordFreed saves what each owner's units held in before, counting only the
// units the suspend stopped: those a reading taken now no longer lists.
func recordFreed(before stats.Snapshot, owners map[string]func(stats.ContainerStat) bool) {
	after := map[string]bool{}
	for _, c := range readStats().Containers {
		after[c.Name] = true
	}
	for owner, owns := range owners {
		units := map[string]config.IdleFreedUnit{}
		for _, c := range before.Containers {
			if owns(c) && !after[c.Name] {
				units[c.Name] = config.IdleFreedUnit{Bytes: c.MemBytes, InVM: c.InVM}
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

func ownsSiteWorkers(site, worktree string) func(stats.ContainerStat) bool {
	return func(c stats.ContainerStat) bool {
		return c.Site == site && c.Worktree == worktree && c.Kind != stats.KindService
	}
}
