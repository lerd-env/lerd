package mcp

import (
	"strings"
	"testing"
	"time"
)

func TestTailLines_keepsTheEndAndCountsTheRest(t *testing.T) {
	var in []string
	for i := range 100 {
		in = append(in, "step "+string(rune('a'+i%26)))
	}
	in[99] = "✓ rebuilt"
	got := tailLines(strings.Join(in, "\n"), 40)
	lines := strings.Split(got, "\n")
	if len(lines) != 41 || lines[0] != "(60 earlier lines left out)" || lines[40] != "✓ rebuilt" {
		t.Fatalf("got %d lines, first %q, last %q", len(lines), lines[0], lines[len(lines)-1])
	}
	if short := "one\ntwo"; tailLines(short, 40) != short {
		t.Fatal("short output was changed")
	}
}

// sleepAbortedAfter runs run("1") as lerd with the call cancelled 100ms in.
func sleepAbortedAfter(t *testing.T, run func(...string) (string, error)) (time.Duration, error) {
	t.Helper()
	prev := lerdLongBinary
	t.Cleanup(func() { lerdLongBinary = prev })
	lerdLongBinary = func() string { return "sleep" }
	calls.begin("t1")
	defer calls.end("t1")
	go func() { time.Sleep(100 * time.Millisecond); calls.abort("t1") }()
	start := time.Now()
	_, err := run("1")
	return time.Since(start), err
}

func TestRunLerdCancellable_stopsWhenTheCallIsCancelled(t *testing.T) {
	took, err := sleepAbortedAfter(t, runLerdCancellable)
	if err != errCancelled || took >= time.Second {
		t.Fatalf("err = %v after %s, want the call's cancellation before the command ends", err, took)
	}
}

// A rebuild stopped halfway leaves PHP and its workers down.
func TestRunLerdLong_finishesWhenTheCallIsCancelled(t *testing.T) {
	took, err := sleepAbortedAfter(t, runLerdLong)
	if err != nil || took < time.Second {
		t.Fatalf("err = %v after %s, want the command to run to its end", err, took)
	}
}

func TestRunLerdLong_returnsTheCommandsOutput(t *testing.T) {
	prev := lerdLongBinary
	t.Cleanup(func() { lerdLongBinary = prev })
	lerdLongBinary = func() string { return "echo" }
	for name, run := range map[string]func(...string) (string, error){"long": runLerdLong, "cancellable": runLerdCancellable} {
		if out, err := run("rebuilt"); err != nil || out != "rebuilt" {
			t.Errorf("%s: out = %q, err = %v", name, out, err)
		}
	}
}
