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

// runLerdLongFn runs a lerd subcommand that can take minutes (a rebuild, a mise
// install, an image pull) under the call's context, so a cancelled call or a
// closed session stops it. A var so tests need no lerd binary.
var runLerdLongFn = func(args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.Command(lerdLongBinary(), args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := runCall(cmd, "")
	return out.String(), err
}

// lerdLongBinary is the binary runLerdLongFn runs, a seam for its own test.
var lerdLongBinary = lerdSelf

// runLerdLong is runLerdLongFn with the output cut to its last lines.
func runLerdLong(args ...string) (string, error) {
	out, err := runLerdLongFn(args...)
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
