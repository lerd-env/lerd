package watcher

import (
	"os"
	"testing"

	"github.com/geodro/lerd/internal/stats"
)

// No test here should measure the real podman or systemd, so idle-suspend's
// reading is empty unless a test stands one in.
func TestMain(m *testing.M) {
	readStats = func() stats.Snapshot { return stats.Snapshot{} }
	os.Exit(m.Run())
}
