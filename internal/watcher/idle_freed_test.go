package watcher

import (
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/stats"
)

// fakeReadings stands in for the stats reader, counting how often it is read.
type fakeReadings struct {
	mu    sync.Mutex
	rows  []stats.ContainerStat
	reads int
}

func installFakeReadings(t *testing.T, rows ...stats.ContainerStat) *fakeReadings {
	t.Helper()
	f := &fakeReadings{rows: rows}
	prev := readStats
	readStats = func() stats.Snapshot {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reads++
		return stats.Snapshot{Containers: f.rows}
	}
	t.Cleanup(func() { readStats = prev })
	return f
}

func (f *fakeReadings) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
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

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspendServicesAsync([]string{"mysql"})
	e.wait()
	if n := readings.readCount(); n != 1 {
		t.Errorf("read the stats %d times, want once", n)
	}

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
		workerRow("lerd-vite-shop", "shop", "vite", 70),
		stats.ContainerStat{Name: "lerd-mysql", Kind: stats.KindService, MemBytes: 900},
	)
	prevSuspend, prevResume := suspendWorkers, resumeWorkers
	suspendWorkers = func(*config.Site) []string { return []string{"queue"} }
	resumeWorkers = func(*config.Site, []string) {}
	t.Cleanup(func() { suspendWorkers, resumeWorkers = prevSuspend, prevResume })

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspend("shop")
	e.wait()

	got := config.LoadIdleFreed()
	if g := got[config.IdleFreedSite("shop")]; g != (config.IdleFreedTotal{Bytes: 60}) {
		t.Errorf("shop = %+v, want its queue and its instance's, not vite, the worktree's or another site's", g)
	}
	if n := readings.readCount(); n != 1 {
		t.Errorf("read the stats %d times, want once", n)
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
	installFakeReadings(t, workerRow("lerd-queue-shop", "shop", "queue", 40), wt)
	prevSuspend, prevResume := suspendWorktreeWorkers, resumeWorktreeWorkers
	suspendWorktreeWorkers = func(*config.Site, string) []string { return []string{"queue"} }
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

// A wake landing while a suspend reads what the service holds waits for that
// suspend, then starts the service again, rather than being overtaken by it.
func TestSuspendServices_aWakeDuringTheReadingIsNotOvertaken(t *testing.T) {
	f := installFakeServices(t)
	f.running["mysql"] = true
	reading, release := make(chan struct{}), make(chan struct{})
	prev := readStats
	readStats = func() stats.Snapshot {
		close(reading)
		<-release
		return stats.Snapshot{}
	}
	t.Cleanup(func() { readStats = prev })

	e := newIdleEngine(idleTracker(time.Now(), nil))
	e.suspendServicesAsync([]string{"mysql"})
	<-reading
	woke := make(chan struct{})
	go func() {
		_ = e.wakeServicesNow([]string{"mysql"})
		close(woke)
	}()
	select {
	case <-woke:
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-woke
	e.wait()

	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.running["mysql"] {
		t.Errorf("mysql is down after a wake asked for it: %v", f.calls)
	}
}
