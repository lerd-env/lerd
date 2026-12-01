package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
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

func steps(l *wakeLog, ensure func(ctx context.Context) error) wakeSteps {
	return wakeSteps{
		hold:    func() { l.add("hold") },
		release: func() { l.add("release") },
		heal:    func() { l.add("heal") },
		ensure: func(ctx context.Context) error {
			l.add("ensure")
			return ensure(ctx)
		},
	}
}

func TestRecoverFromWakeHoldsUntilServicesAreReady(t *testing.T) {
	l := &wakeLog{}
	recoverFromWake(context.Background(), steps(l, func(context.Context) error { return nil }), time.Second)
	if want := []string{"hold", "heal", "ensure", "release"}; !reflect.DeepEqual(l.got(), want) {
		t.Fatalf("steps = %v, want %v", l.got(), want)
	}
}

func TestRecoverFromWakeReleasesWhenServicesFail(t *testing.T) {
	l := &wakeLog{}
	recoverFromWake(context.Background(), steps(l, func(context.Context) error { return errors.New("mysql would not start") }), time.Second)
	if got := l.got(); got[len(got)-1] != "release" {
		t.Fatalf("steps = %v, workers must be released anyway", got)
	}
}

// A service that never comes up must not keep every worker down for good.
func TestRecoverFromWakeReleasesAfterTimeout(t *testing.T) {
	l := &wakeLog{}
	calledOff := make(chan struct{})
	start := time.Now()
	recoverFromWake(context.Background(), steps(l, func(ctx context.Context) error {
		<-ctx.Done()
		close(calledOff)
		return nil
	}), 200*time.Millisecond)
	if time.Since(start) > 2*time.Second {
		t.Fatal("recovery did not give up at the timeout")
	}
	if got := l.got(); got[len(got)-1] != "release" {
		t.Fatalf("steps = %v, want release after the timeout", got)
	}
	select {
	case <-calledOff:
	case <-time.After(time.Second):
		t.Fatal("the services still starting must be called off at the timeout")
	}
}

// Units are matched to checkouts by the directory their guard runs in, so a
// site named shop doesn't pick up the worker of my-shop.
func TestEnsureWorkerSiteServicesUsesEachUnitsCheckout(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	units, workers := config.RunnerUnitDir(), filepath.Join(config.RunDir(), "workers")
	for _, d := range []string{units, workers} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{"lerd-vite-my-shop", "lerd-queue-my-shop"} {
		_ = os.WriteFile(filepath.Join(units, u+".service"), nil, 0o644)
		_ = os.WriteFile(filepath.Join(workers, u+".sh"), []byte("cd '/p/my-shop' || exit 1\n"), 0o755)
	}
	var got []string
	prev := ensureSiteServices
	ensureSiteServices = func(_ context.Context, dir string) { got = append(got, dir) }
	t.Cleanup(func() { ensureSiteServices = prev })

	if err := ensureWorkerSiteServices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/p/my-shop"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ensured %v, want %v once", got, want)
	}
}
