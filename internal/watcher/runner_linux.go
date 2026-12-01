package watcher

import "context"

// StartRunner is a no-op on Linux: systemd already supervises workers.
func StartRunner(_ context.Context) <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}
