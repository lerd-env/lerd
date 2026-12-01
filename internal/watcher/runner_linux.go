package watcher

import "context"

// StartRunner is a no-op on Linux: systemd already supervises workers.
func StartRunner(_ context.Context) <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// KeepWorkers is a no-op on Linux, where systemd owns the workers.
func KeepWorkers() {}
