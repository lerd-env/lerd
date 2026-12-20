package ui

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A service idle-suspend holds asleep carries what it held when it went to sleep.
func TestBuildServiceResponse_carriesWhatASleepingServiceFreed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.SetIdleFreed(config.IdleFreedService("mysql"), map[string]config.IdleFreedUnit{"lerd-mysql": {Bytes: 900, InVM: true}}); err != nil {
		t.Fatal(err)
	}
	if got := buildServiceResponse("mysql").IdleFreed; got != nil {
		t.Errorf("awake mysql carries %+v, want nothing from an old record", got)
	}
	if err := config.SetServiceIdleSuspended("mysql", true); err != nil {
		t.Fatal(err)
	}
	got := buildServiceResponse("mysql").IdleFreed
	if got == nil || *got != (config.IdleFreedTotal{Bytes: 900, InVMBytes: 900}) {
		t.Errorf("sleeping mysql carries %+v, want 900 bytes in the VM", got)
	}
}

func TestIdleFreedFor(t *testing.T) {
	all := map[string]config.IdleFreedTotal{"site/shop": {Bytes: 60}, "site/empty": {}}
	if got := idleFreedFor(true, all, "site/shop"); got == nil || got.Bytes != 60 {
		t.Errorf("sleeping shop = %+v, want 60", got)
	}
	for _, tc := range []struct {
		asleep bool
		owner  string
	}{{false, "site/shop"}, {true, "site/empty"}, {true, "site/none"}} {
		if got := idleFreedFor(tc.asleep, all, tc.owner); got != nil {
			t.Errorf("idleFreedFor(%v, %q) = %+v, want nothing", tc.asleep, tc.owner, got)
		}
	}
}
