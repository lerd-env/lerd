package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

// hostToolOnPath returns the copy of a tool the user installed themselves, or "".
// Not exec.LookPath: lerd's bin dir goes first on PATH, so that answers with
// lerd's own shim.
func hostToolOnPath(name string) string {
	binDir := config.BinDir()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || dir == binDir {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode().Perm()&0111 != 0 {
			return candidate
		}
	}
	return ""
}

// noteShadowedComposer says out loud that the PATH shim now sits in front of a
// composer the user already had. lerd runs its own pinned phar inside the
// container, so nothing about the host copy changes, but a silent takeover
// reads as lerd having installed a second composer for no reason.
func noteShadowedComposer() {
	if pathShimDisabled() {
		return
	}
	if host := hostToolOnPath("composer"); host != "" {
		feedback.Note(fmt.Sprintf("your composer at %s is untouched; lerd's own comes first on PATH and runs inside the project's container (lerd path:disable puts yours back in front)", host))
	}
}

// noteUnusedPHP explains, before a PHP image is downloaded, why the PHP the user
// already has does not spare them the download.
func noteUnusedPHP() {
	if host := hostToolOnPath("php"); host != "" {
		feedback.Note(fmt.Sprintf("lerd runs sites on its own PHP, so it downloads one; yours at %s stays as it is", host))
	}
}
