//go:build linux

package systemd

import (
	"errors"
	"testing"
)

// systemd refuses a unit's sixth start within ten seconds unless its counter
// is reset first. Restarts lerd asks for must not add up to that.
func TestRestartsLerdAsksForNeverHitTheStartLimit(t *testing.T) {
	const burst = 5
	starts := map[string]int{}
	prevOp, prevReset := unitOp, resetFailed
	t.Cleanup(func() { unitOp, resetFailed = prevOp, prevReset })
	unitOp = func(op, verb, name string) error {
		if starts[name] >= burst {
			return errors.New("Start request repeated too quickly")
		}
		starts[name]++
		return nil
	}
	resetFailed = func(name string) error {
		starts[name] = 0
		return nil
	}

	for i := 1; i <= 2*burst; i++ {
		if err := DBusRestartUnit("lerd-vite-app"); err != nil {
			t.Fatalf("restart %d was refused: %v", i, err)
		}
	}
}
