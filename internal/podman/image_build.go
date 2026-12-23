package podman

import (
	"fmt"
	"io"
	"strings"
)

// lostWriteMarker is printed by the flush when the disk had dropped a write.
const lostWriteMarker = "lerd-lost-write"

// runImageBuild runs a podman build, retrying once when a lost disk write is
// what stopped it.
func runImageBuild(args []string, stdout, stderr io.Writer) error {
	// Apple's build takes the same flags; its store has no lost-write case.
	if appleContainersFn() {
		return runAppleBuild(args, stdout, stderr)
	}
	build := func() error {
		cmd := execCommand(PodmanBin(), args...)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		return cmd.Run()
	}
	err := build()
	if err == nil || !flushLostWrite() {
		return err
	}
	fmt.Fprintln(stdout, "  A disk write had failed under the image store, retrying the build...")
	if err := build(); err != nil {
		return fmt.Errorf("%w (a disk write failed under the image store: %s, then try again)", err, lostWriteAdvice)
	}
	return nil
}

// flushLostWrite syncs the image store's disk and reports whether a write had
// been lost. Until a sync reports the loss, the kernel refuses the volatile
// mounts builds use, so the sync's own failure is the signal.
func flushLostWrite() bool {
	cmd := imageStoreShell(func(dir string) string {
		return "sync -f " + ShellQuote(dir) + " || echo " + lostWriteMarker
	})
	if cmd == nil {
		return false
	}
	out, _ := cmd.Output()
	return strings.Contains(string(out), lostWriteMarker)
}
