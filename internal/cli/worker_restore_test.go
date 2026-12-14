package cli

import (
	"slices"
	"testing"
)

func stubWorkerUnits(t *testing.T, candidates []string, active map[string]bool) *[]string {
	t.Helper()
	oldC, oldA, oldS := workerUnitCandidates, workerUnitActive, workerUnitStart
	var started []string
	workerUnitCandidates = func() []string { return candidates }
	workerUnitActive = func(u string) bool { return active[u] }
	workerUnitStart = func(u string) error { started = append(started, u); return nil }
	t.Cleanup(func() { workerUnitCandidates, workerUnitActive, workerUnitStart = oldC, oldA, oldS })
	return &started
}

// A framework worker such as Horizon is listed both by its queue glob and by
// the site's declared workers; it is snapshotted once.
func TestRunningInContainerWorkersListsEachActiveUnitOnce(t *testing.T) {
	stubWorkerUnits(t,
		[]string{"lerd-queue-shop", "lerd-horizon-shop", "lerd-queue-shop", "lerd-schedule-blog"},
		map[string]bool{"lerd-queue-shop": true, "lerd-horizon-shop": true})

	got := runningInContainerWorkers()
	if !slices.Equal(got, []string{"lerd-horizon-shop", "lerd-queue-shop"}) {
		t.Errorf("snapshot = %v, want the two active units once each", got)
	}
}

// BindsTo stops the in-container workers with FPM; a worker that kept running,
// a host dev server for instance, is left alone rather than restarted.
func TestRestoreInContainerWorkersStartsOnlyWhatTheRestartStopped(t *testing.T) {
	started := stubWorkerUnits(t, nil, map[string]bool{"lerd-vite-shop": true})

	restoreInContainerWorkers([]string{"lerd-horizon-shop", "lerd-vite-shop"})
	if !slices.Equal(*started, []string{"lerd-horizon-shop"}) {
		t.Errorf("started %v, want only the stopped lerd-horizon-shop", *started)
	}
}
