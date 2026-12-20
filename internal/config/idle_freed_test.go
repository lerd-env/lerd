package config

import (
	"testing"
	"time"
)

func TestIdleFreed_TotalsEachOwnerAndSplitsTheVM(t *testing.T) {
	setDataDir(t)
	if got := LoadIdleFreed(); len(got) != 0 {
		t.Fatalf("with nothing recorded = %+v, want none", got)
	}
	if err := SetIdleFreed(IdleFreedService("mysql"), map[string]IdleFreedUnit{"lerd-mysql": {Bytes: 900, InVM: true}}); err != nil {
		t.Fatal(err)
	}
	site := map[string]IdleFreedUnit{"lerd-queue-acme": {Bytes: 40}, "lerd-horizon-acme": {Bytes: 60, InVM: true}}
	if err := SetIdleFreed(IdleFreedSite("acme"), site); err != nil {
		t.Fatal(err)
	}
	if err := SetIdleFreed(IdleFreedWorktree("acme", "fix-x"), map[string]IdleFreedUnit{"lerd-queue-acme-fix-x": {Bytes: 30}}); err != nil {
		t.Fatal(err)
	}

	got := LoadIdleFreed()
	if g := got[IdleFreedService("mysql")]; g != (IdleFreedTotal{Bytes: 900, InVMBytes: 900}) {
		t.Errorf("mysql = %+v", g)
	}
	if g := got[IdleFreedSite("acme")]; g != (IdleFreedTotal{Bytes: 100, InVMBytes: 60}) {
		t.Errorf("acme = %+v", g)
	}
	if g := got[IdleFreedWorktree("acme", "fix-x")]; g != (IdleFreedTotal{Bytes: 30}) {
		t.Errorf("acme worktree = %+v", g)
	}
}

// A wake clears what its owner freed and leaves every other owner's figure alone.
func TestIdleFreed_ClearingOneOwnerKeepsTheRest(t *testing.T) {
	setDataDir(t)
	if err := SetIdleFreed(IdleFreedService("mysql"), map[string]IdleFreedUnit{"lerd-mysql": {Bytes: 900}}); err != nil {
		t.Fatal(err)
	}
	if err := SetIdleFreed(IdleFreedService("redis"), map[string]IdleFreedUnit{"lerd-redis": {Bytes: 5}}); err != nil {
		t.Fatal(err)
	}
	if err := SetIdleFreed(IdleFreedService("mysql"), nil); err != nil {
		t.Fatal(err)
	}
	got := LoadIdleFreed()
	if _, ok := got[IdleFreedService("mysql")]; ok {
		t.Errorf("mysql still recorded after clearing: %+v", got)
	}
	if got[IdleFreedService("redis")].Bytes != 5 {
		t.Errorf("redis = %+v, want kept", got[IdleFreedService("redis")])
	}
}

// Starting one sleeping worker by hand drops its figure, its instances' with it,
// and leaves the workers still asleep counted.
func TestForgetIdleFreedWorker_dropsOneWorkerAndItsInstances(t *testing.T) {
	setDataDir(t)
	site := map[string]IdleFreedUnit{
		"lerd-queue-acme":    {Bytes: 40, Worker: "queue"},
		"lerd-queue-acme-eu": {Bytes: 20, Worker: "queue"},
		"lerd-reverb-acme":   {Bytes: 60, Worker: "reverb"},
	}
	if err := SetIdleFreed(IdleFreedSite("acme"), site); err != nil {
		t.Fatal(err)
	}
	if err := ForgetIdleFreedWorker(IdleFreedSite("acme"), "queue"); err != nil {
		t.Fatal(err)
	}
	if g := LoadIdleFreed()[IdleFreedSite("acme")]; g != (IdleFreedTotal{Bytes: 60}) {
		t.Errorf("acme = %+v, want reverb's 60 alone", g)
	}
	if err := ForgetIdleFreedWorker(IdleFreedSite("acme"), "reverb"); err != nil {
		t.Fatal(err)
	}
	if got := LoadIdleFreed(); len(got) != 0 {
		t.Errorf("with every worker started = %+v, want none", got)
	}
}

// The watcher records and the CLI forgets from separate processes, so both hold
// the shared file lock, not just this process's mutex, across their rewrite.
func TestIdleFreed_writesWaitForTheSharedFileLock(t *testing.T) {
	setDataDir(t)
	release, err := flockFile(idleFreedLock)
	if err != nil {
		t.Fatal(err)
	}
	for name, write := range map[string]func() error{
		"set": func() error {
			return SetIdleFreed(IdleFreedSite("acme"), map[string]IdleFreedUnit{"lerd-queue-acme": {Bytes: 1, Worker: "queue"}})
		},
		"forget": func() error { return ForgetIdleFreedWorker(IdleFreedSite("acme"), "queue") },
	} {
		done := make(chan error, 1)
		go func() { done <- write() }()
		select {
		case <-done:
			t.Fatalf("%s wrote while another process held the lock", name)
		case <-time.After(100 * time.Millisecond):
		}
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if release, err = flockFile(idleFreedLock); err != nil {
			t.Fatal(err)
		}
	}
	release()
}
