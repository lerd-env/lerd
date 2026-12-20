package watcher

import (
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/stats"
)

// fakeReadings stands in for the stats reader: every row reads as running until
// stop names it, so a reading after a suspend leaves out what it stopped.
type fakeReadings struct {
	mu      sync.Mutex
	rows    []stats.ContainerStat
	stopped map[string]bool
}

func installFakeReadings(t *testing.T, rows ...stats.ContainerStat) *fakeReadings {
	t.Helper()
	f := &fakeReadings{rows: rows, stopped: map[string]bool{}}
	prev := readStats
	readStats = func() stats.Snapshot {
		f.mu.Lock()
		defer f.mu.Unlock()
		var up []stats.ContainerStat
		for _, r := range f.rows {
			if !f.stopped[r.Name] {
				up = append(up, r)
			}
		}
		return stats.Snapshot{Containers: up}
	}
	t.Cleanup(func() { readStats = prev })
	return f
}

func (f *fakeReadings) stop(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range names {
		f.stopped[n] = true
	}
}

func workerRow(name, site, worker string, mem int64) stats.ContainerStat {
	return stats.ContainerStat{Name: name, Kind: stats.KindWorker, Site: site, Worker: worker, MemBytes: mem}
}

func TestSuspendServices_recordsWhatEachStoppedServiceHeld(t *testing.T) {
	f := installFakeServices(t)
	f.running["mysql"], f.running["redis"] = true, true
	f.deps["mysql"] = []string{"phpmyadmin"}
	readings := installFakeReadings(t,
		stats.ContainerStat{Name: "lerd-mysql", Kind: stats.KindService, MemBytes: 900, InVM: true},
		stats.ContainerStat{Name: "lerd-phpmyadmin", Kind: stats.KindService, MemBytes: 50, InVM: true},
		stats.ContainerStat{Name: "lerd-redis", Kind: stats.KindService, MemBytes: 5, InVM: true},
	)
	prev := suspendServices
	suspendServices = func(names []string) ([]string, error) {
		stopped, err := prev(names)
		readings.stop("lerd-mysql", "lerd-phpmyadmin")
		return stopped, err
	}

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspendServicesAsync([]string{"mysql"})
	e.wait()

	got := config.LoadIdleFreed()
	if g := got[config.IdleFreedService("mysql")]; g != (config.IdleFreedTotal{Bytes: 900, InVMBytes: 900}) {
		t.Errorf("mysql = %+v", g)
	}
	if g := got[config.IdleFreedService("phpmyadmin")]; g.Bytes != 50 {
		t.Errorf("phpmyadmin, stopped with mysql = %+v", g)
	}
	if _, ok := got[config.IdleFreedService("redis")]; ok {
		t.Errorf("redis kept running but has a figure: %+v", got)
	}

	if err := e.wakeServicesNow([]string{"mysql", "phpmyadmin"}); err != nil {
		t.Fatal(err)
	}
	if got := config.LoadIdleFreed(); len(got) != 0 {
		t.Errorf("after the wake = %+v, want nothing freed", got)
	}
}

func TestSuspend_recordsWhatTheSitesOwnWorkersHeld(t *testing.T) {
	installFakeServices(t)
	if err := config.AddSite(config.Site{Name: "shop", Path: "/srv/shop", Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	inst := workerRow("lerd-queue-shop-eu", "shop", "queue", 20)
	inst.Instance = "eu"
	wt := workerRow("lerd-queue-shop-fix", "shop", "queue", 30)
	wt.Worktree = "fix"
	readings := installFakeReadings(t,
		workerRow("lerd-queue-shop", "shop", "queue", 40),
		inst,
		wt,
		workerRow("lerd-queue-blog", "blog", "queue", 99),
		stats.ContainerStat{Name: "lerd-mysql", Kind: stats.KindService, MemBytes: 900},
	)
	prevSuspend, prevResume := suspendWorkers, resumeWorkers
	suspendWorkers = func(*config.Site) []string {
		readings.stop("lerd-queue-shop", "lerd-queue-shop-eu")
		return []string{"queue"}
	}
	resumeWorkers = func(*config.Site, []string) {}
	t.Cleanup(func() { suspendWorkers, resumeWorkers = prevSuspend, prevResume })

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspend("shop")
	e.wait()

	got := config.LoadIdleFreed()
	if g := got[config.IdleFreedSite("shop")]; g != (config.IdleFreedTotal{Bytes: 60}) {
		t.Errorf("shop = %+v, want its queue and its instance's, not the worktree's or another site's", g)
	}
	if len(got) != 1 {
		t.Errorf("owners = %+v, want shop alone", got)
	}

	e.resume("shop")
	e.wait()
	if got := config.LoadIdleFreed(); len(got) != 0 {
		t.Errorf("after the resume = %+v, want nothing freed", got)
	}
}

func TestSuspendWorktree_recordsWhatItsOwnWorkersHeld(t *testing.T) {
	installFakeServices(t)
	if err := config.AddSite(config.Site{Name: "shop", Path: "/srv/shop", Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Branch: "fix", Path: "/srv/shop/fix", Domain: "fix.shop.test"}}, nil
	}
	wt := workerRow("lerd-queue-shop-fix", "shop", "queue", 30)
	wt.Worktree = "fix"
	readings := installFakeReadings(t, workerRow("lerd-queue-shop", "shop", "queue", 40), wt)
	prevSuspend, prevResume := suspendWorktreeWorkers, resumeWorktreeWorkers
	suspendWorktreeWorkers = func(*config.Site, string) []string {
		readings.stop("lerd-queue-shop-fix")
		return []string{"queue"}
	}
	resumeWorktreeWorkers = func(*config.Site, string, []string) {}
	t.Cleanup(func() { suspendWorktreeWorkers, resumeWorktreeWorkers = prevSuspend, prevResume })

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspendWorktree("shop", "fix", "/srv/shop/fix")
	e.wait()

	got := config.LoadIdleFreed()
	if g := got[config.IdleFreedWorktree("shop", "fix")]; g.Bytes != 30 || len(got) != 1 {
		t.Errorf("freed = %+v, want the worktree's 30 alone", got)
	}

	e.resumeWorktree("shop", "fix", "/srv/shop/fix")
	e.wait()
	if got := config.LoadIdleFreed(); len(got) != 0 {
		t.Errorf("after the resume = %+v, want nothing freed", got)
	}
}
