package config

import "testing"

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
