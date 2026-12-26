package cli

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// The Podman VM is only offered for removal while it holds nothing but lerd's.
func TestNotLerdsNamesForeignContainersAndVolumes(t *testing.T) {
	got := notLerds([]string{"lerd-mysql", "my-app"}, []string{"lerd-ssh-agent", "pgdata"})
	want := []string{"container my-app", "volume pgdata"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("notLerds = %v, want %v", got, want)
	}
	if got := notLerds([]string{"lerd-redis"}, []string{"lerd-ssh-agent"}); len(got) != 0 {
		t.Errorf("only lerd's: got %v", got)
	}
}

// Removal goes ahead only on a listing that shows lerd's alone; a failed one
// refuses, since it cannot show the VM holds nothing else.
func TestHoldsOnlyLerdsRefusesWhenItCannotLook(t *testing.T) {
	lerdOnly := func(args ...string) (string, error) {
		if args[0] == "ps" {
			return "lerd-mysql\n", nil
		}
		return "lerd-ssh-agent\n", nil
	}
	if err := holdsOnlyLerds(lerdOnly); err != nil {
		t.Errorf("lerd's alone: %v", err)
	}
	failing := func(...string) (string, error) { return "", errors.New("machine unreachable") }
	if err := holdsOnlyLerds(failing); err == nil {
		t.Error("a failed listing must refuse the removal")
	}
	foreign := func(args ...string) (string, error) {
		if args[0] == "ps" {
			return "my-app\n", nil
		}
		return "", nil
	}
	if err := holdsOnlyLerds(foreign); err == nil || !strings.Contains(err.Error(), "container my-app") {
		t.Errorf("err = %v, want the foreign container named", err)
	}
}

// Unused anonymous volumes are an image's leftovers, so they do not block the
// removal; an unused named volume still does, since it may hold someone's data.
func TestHoldsOnlyLerdsIgnoresUnusedAnonymousVolumes(t *testing.T) {
	run := func(args ...string) (string, error) {
		switch {
		case args[0] == "ps":
			return "lerd-mysql\n", nil
		case strings.Contains(strings.Join(args, " "), "dangling=true"):
			return "a8474f true\npgdata false\n", nil
		}
		return "a8474f\nlerd-ssh-agent\npgdata\n", nil
	}
	err := holdsOnlyLerds(run)
	if err == nil || !strings.Contains(err.Error(), "volume pgdata") || strings.Contains(err.Error(), "a8474f") {
		t.Errorf("err = %v, want only pgdata named", err)
	}
}

// Checking what a VM holds must not repair it first, which can recreate it.
func TestTheVMIsCheckedAsItIs(t *testing.T) {
	was := machineCmdContext
	t.Cleanup(func() { machineCmdContext = was })
	for state, want := range map[string][]string{
		"running": {"inspect"},
		"stopped": {"inspect", "start"},
	} {
		var did []string
		machineCmdContext = func(ctx context.Context, args ...string) *exec.Cmd {
			did = append(did, args[1])
			return exec.CommandContext(ctx, "echo", state)
		}
		started, err := startMachineAsIs("theirs")
		if err != nil || started != (state == "stopped") || !reflect.DeepEqual(did, want) {
			t.Errorf("%s: did %v, started %v, %v", state, did, started, err)
		}
	}
}
