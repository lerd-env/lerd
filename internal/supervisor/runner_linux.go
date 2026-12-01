package supervisor

import "context"

// start is a no-op on Linux: systemd supervises workers, and lerd-supervisor
// is never installed there.
func start(_ context.Context) <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// KeepWorkers is a no-op on Linux, where systemd owns the workers.
func KeepWorkers() {}
