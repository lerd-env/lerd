package config

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

var (
	processStart = time.Now()
	executableFn = os.Executable
)

// errReplacedBinary refuses a save from a process older than the lerd on disk:
// its code may predate settings the newer install wrote.
var errReplacedBinary = errors.New("lerd was updated after this process started, so it may not know every setting: restart it before changing lerd's config")

// binaryReplaced reports whether the running binary was replaced or removed
// since this process started. A path lerd cannot resolve counts as current.
func binaryReplaced() bool {
	exe, err := executableFn()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	info, err := os.Stat(exe)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && info.ModTime().After(processStart)
}
