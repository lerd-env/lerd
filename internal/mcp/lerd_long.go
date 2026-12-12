package mcp

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// longOutputLines is how much of a long command's output a reply keeps: the
// end, where the result and any error are.
const longOutputLines = 40

// runLerdLongFn runs a lerd subcommand that can take minutes, under the call's
// context when cancellable. A var so tests need no lerd binary.
var runLerdLongFn = func(cancellable bool, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.Command(lerdLongBinary(), args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	var err error
	if cancellable {
		err = runCall(cmd, "")
	} else {
		err = cmd.Run()
	}
	return out.String(), err
}

// lerdLongBinary is the binary runLerdLongFn runs, a seam for its own test.
var lerdLongBinary = lerdSelf

// runLerdLong runs a command to its end even when the session closes: a
// rebuild stopped halfway leaves PHP and its workers down. Output is cut to
// its last lines.
func runLerdLong(args ...string) (string, error) {
	out, err := runLerdLongFn(false, args...)
	return tailLines(stripANSI(strings.TrimSpace(out)), longOutputLines), err
}

// runLerdCancellable is runLerdLong for a command that is safe to stop halfway,
// such as a download, so a cancelled call or a closed session stops it.
func runLerdCancellable(args ...string) (string, error) {
	out, err := runLerdLongFn(true, args...)
	return tailLines(stripANSI(strings.TrimSpace(out)), longOutputLines), err
}

// tailLines keeps the last n lines of s and says how many it dropped.
func tailLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return fmt.Sprintf("(%d earlier lines left out)\n", len(lines)-n) + strings.Join(lines[len(lines)-n:], "\n")
}
