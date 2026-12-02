//go:build darwin

package runner

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serveSocket runs a runner behind a socket in a short dir: macOS caps unix
// socket paths at 104 bytes, which t.TempDir() overshoots.
func serveSocket(t *testing.T, resolve Resolver) (string, *Runner) {
	t.Helper()
	dir, err := os.MkdirTemp("", "lr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "r.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	r := startRunner(t)
	go Serve(l, r, resolve)
	return path, r
}

func sleepUnit(log string) Resolver {
	return func(name string) (Command, error) {
		if name != "w" {
			return Command{}, errors.New("no unit " + name)
		}
		return Command{Argv: []string{"sleep", "60"}, Log: log}, nil
	}
}

func TestSocketStartStatusStop(t *testing.T) {
	path, r := serveSocket(t, sleepUnit(filepath.Join(t.TempDir(), "w.log")))
	if err := Ask(path, "start", "w"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	st, err := Status(path)
	if err != nil {
		t.Fatal(err)
	}
	if st["w"] != r.PID("w") {
		t.Fatalf("Status = %v, want w=%d", st, r.PID("w"))
	}
	if err := Ask(path, "stop", "w"); err != nil {
		t.Fatal(err)
	}
	if st, _ := Status(path); len(st) != 0 {
		t.Fatalf("Status after stop = %v, want empty", st)
	}
}

func TestSocketReportsResolveError(t *testing.T) {
	path, _ := serveSocket(t, sleepUnit("unused"))
	err := Ask(path, "start", "other")
	if err == nil || !strings.Contains(err.Error(), "no unit other") {
		t.Fatalf("err = %v, want the resolver's reason", err)
	}
}

func TestSocketStopOfUnknownNameIsNotAnError(t *testing.T) {
	path, _ := serveSocket(t, sleepUnit("unused"))
	if err := Ask(path, "stop", "never-started"); err != nil {
		t.Fatalf("stop of a stopped unit = %v, want nil", err)
	}
}

func TestSocketRefusesBadRequests(t *testing.T) {
	path, _ := serveSocket(t, sleepUnit("unused"))
	for _, tc := range []struct{ verb, name string }{
		{"start", "a b"},
		{"start", "../x"},
		{"launch", "w"},
	} {
		if err := Ask(path, tc.verb, tc.name); err == nil {
			t.Errorf("Ask(%q, %q) = nil, want refusal", tc.verb, tc.name)
		}
	}
}

// The runner lives in lerd-supervisor, so that is the job the error names.
func TestAskWithoutSupervisorSaysSo(t *testing.T) {
	err := Ask(filepath.Join(t.TempDir(), "none.sock"), "start", "w")
	if !errors.Is(err, ErrNoRunner) || !strings.Contains(err.Error(), "lerd-supervisor") {
		t.Fatalf("err = %v, want ErrNoRunner naming lerd-supervisor", err)
	}
	if _, err := Status(filepath.Join(t.TempDir(), "none.sock")); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("Status err = %v, want ErrNoRunner", err)
	}
}
