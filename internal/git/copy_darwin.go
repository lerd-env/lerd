package git

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

// clonefile is unix.Clonefile, a var so tests can make the clone fail.
var clonefile = unix.Clonefile

// cloneTree clones src to dst in one clonefile call: on APFS that is several
// times faster than cp -Rc cloning a big node_modules file by file. A dst that
// already existed is not ours to remove.
func cloneTree(src, dst string) error {
	err := clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		_ = os.RemoveAll(dst)
	}
	return err
}

// reflinkCopyCmd copies src to dst with BSD cp's clonefile on APFS.
func reflinkCopyCmd(src, dst string) *exec.Cmd {
	return exec.Command("cp", "-Rc", src, dst)
}

// osToolDirs are Homebrew's two prefixes, Apple Silicon then Intel, which
// launchd leaves off a daemon's PATH.
func osToolDirs() []string { return []string{"/opt/homebrew/bin", "/usr/local/bin"} }
