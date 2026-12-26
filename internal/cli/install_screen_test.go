package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestInstallScreenIsForPeople(t *testing.T) {
	for name, c := range map[string]struct {
		fromUpdate, unattended bool
		width                  int
		term                   string
		want                   bool
	}{
		"a person at a terminal": {false, false, 80, "xterm-256color", true},
		"piped or redirected":    {false, false, 0, "xterm-256color", false},
		"lerd update":            {true, false, 80, "xterm-256color", false},
		"a package script":       {false, true, 80, "xterm-256color", false},
		"a dumb terminal":        {false, false, 80, "dumb", false},
		"no TERM":                {false, false, 80, "", false},
	} {
		if got := installScreenWanted(c.fromUpdate, c.unattended, c.width, c.term); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// install.sh switches a fresh Mac to native PHP after this command, so Lerd is
// not ready yet when it ends.
func TestTheFinishScreenWaitsForNoOneMidScript(t *testing.T) {
	for value, more := range map[string]bool{"": false, config.PHPRuntimeContainer: false, config.PHPRuntimeNative: true} {
		t.Setenv("LERD_PHP_RUNTIME", value)
		if scriptHasMoreToDo() != more {
			t.Errorf("LERD_PHP_RUNTIME=%q", value)
		}
	}
}

func TestOnlyMacsListThePodmanMachine(t *testing.T) {
	if installPhases("darwin")[0].Name != phaseMachine || installPhases("linux")[0].Name != phasePrepare {
		t.Fatal("wrong first phase")
	}
}
