package cli

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/geodro/lerd/internal/config"
)

// lockSitePause takes the site's pause lock, shared across processes by pause,
// unpause and the paused-site sweep; ok is false when it was not taken, at once
// with wait=false if another holder has it. Pause and unpause go on either way.
func lockSitePause(name string, wait bool) (unlock func(), ok bool) {
	if err := os.MkdirAll(config.RunDir(), 0o755); err != nil {
		return func() {}, false
	}
	f, err := os.OpenFile(filepath.Join(config.RunDir(), "pause-"+name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, false
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		_ = f.Close()
		return func() {}, false
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true
}
