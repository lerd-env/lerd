package watcher

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestSlept(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if slept(base, base.Add(wakeTick)) {
		t.Error("an on-time tick is not a wake")
	}
	if slept(base, base.Add(wakeTick+5*time.Second)) {
		t.Error("a tick a few seconds late under load is not a wake")
	}
	if !slept(base, base.Add(10*time.Minute)) {
		t.Error("a ten minute gap between 2s ticks is a wake")
	}
}

type wakeLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *wakeLog) add(s string) {
	l.mu.Lock()
	l.steps = append(l.steps, s)
	l.mu.Unlock()
}

func (l *wakeLog) got() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.steps...)
}

func steps(l *wakeLog, ensure func() error) wakeSteps {
	return wakeSteps{
		hold:    func() { l.add("hold") },
		release: func() { l.add("release") },
		heal:    func() { l.add("heal") },
		ensure: func() error {
			l.add("ensure")
			return ensure()
		},
	}
}

func TestRecoverFromWakeHoldsUntilServicesAreReady(t *testing.T) {
	l := &wakeLog{}
	recoverFromWake(steps(l, func() error { return nil }), time.Second)
	if want := []string{"hold", "heal", "ensure", "release"}; !reflect.DeepEqual(l.got(), want) {
		t.Fatalf("steps = %v, want %v", l.got(), want)
	}
}

func TestRecoverFromWakeReleasesWhenServicesFail(t *testing.T) {
	l := &wakeLog{}
	recoverFromWake(steps(l, func() error { return errors.New("mysql would not start") }), time.Second)
	if got := l.got(); got[len(got)-1] != "release" {
		t.Fatalf("steps = %v, workers must be released anyway", got)
	}
}

// A service that never comes up must not keep every worker down for good.
func TestRecoverFromWakeReleasesAfterTimeout(t *testing.T) {
	l := &wakeLog{}
	block := make(chan struct{})
	defer close(block)
	start := time.Now()
	recoverFromWake(steps(l, func() error { <-block; return nil }), 200*time.Millisecond)
	if time.Since(start) > 2*time.Second {
		t.Fatal("recovery did not give up at the timeout")
	}
	if got := l.got(); got[len(got)-1] != "release" {
		t.Fatalf("steps = %v, want release after the timeout", got)
	}
}
