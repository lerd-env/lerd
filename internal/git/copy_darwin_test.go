package git

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func stubClonefile(t *testing.T, fn func(src, dst string, flags int) error) {
	t.Helper()
	prev := clonefile
	clonefile = fn
	t.Cleanup(func() { clonefile = prev })
}

func seedTree(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "pkg", "index.js"), "x")
	if err := os.MkdirAll(filepath.Join(src, ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../pkg/index.js", filepath.Join(src, ".bin", "pkg")); err != nil {
		t.Fatal(err)
	}
	return src
}

func assertSeeded(t *testing.T, dst string) {
	t.Helper()
	if got, err := os.ReadFile(filepath.Join(dst, "pkg", "index.js")); err != nil || string(got) != "x" {
		t.Fatalf("pkg/index.js: got %q err %v", got, err)
	}
	if target, err := os.Readlink(filepath.Join(dst, ".bin", "pkg")); err != nil || target != "../pkg/index.js" {
		t.Errorf(".bin/pkg: got %q err %v, want a symlink to ../pkg/index.js", target, err)
	}
}

func TestCopyTree_clonesTheWholeTreeInOneCall(t *testing.T) {
	calls := 0
	var cloneErr error
	stubClonefile(t, func(src, dst string, flags int) error {
		calls++
		cloneErr = unix.Clonefile(src, dst, flags)
		return cloneErr
	})
	dst := filepath.Join(t.TempDir(), "out")

	if err := CopyTree(seedTree(t), dst); err != nil {
		t.Fatalf("CopyTree: %v", err)
	}

	if errors.Is(cloneErr, unix.ENOTSUP) || errors.Is(cloneErr, unix.EXDEV) {
		t.Skipf("temp dir cannot clone: %v", cloneErr)
	}
	if calls != 1 || cloneErr != nil {
		t.Errorf("clonefile called %d times, last error %v, want one successful clone", calls, cloneErr)
	}
	assertSeeded(t, dst)
}

// Another volume (EXDEV) or a filesystem without clones (ENOTSUP) must still
// get its copy, without the clone's leftovers in the way of cp.
func TestCopyTree_fallsBackToCPWhenCloneFails(t *testing.T) {
	stubClonefile(t, func(_, dst string, _ int) error {
		_ = os.Mkdir(dst, 0o755)
		return unix.ENOTSUP
	})
	dst := filepath.Join(t.TempDir(), "out")

	if err := CopyTree(seedTree(t), dst); err != nil {
		t.Fatalf("CopyTree: %v", err)
	}

	assertSeeded(t, dst)
}

func TestCloneTree_leavesAnExistingDstAlone(t *testing.T) {
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "keep"), "mine")

	if err := cloneTree(seedTree(t), dst); err == nil {
		t.Fatal("cloning onto an existing dst must fail")
	}

	if got, _ := os.ReadFile(filepath.Join(dst, "keep")); string(got) != "mine" {
		t.Error("a failed clone removed a dst it did not create")
	}
}

// cp -R copies a symlink named on its command line as a symlink, and so must
// the clone.
func TestCopyTree_symlinkSrcStaysASymlink(t *testing.T) {
	link := filepath.Join(t.TempDir(), "vendor")
	if err := os.Symlink(seedTree(t), link); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "vendor")

	if err := CopyTree(link, dst); err != nil {
		t.Fatalf("CopyTree: %v", err)
	}

	if info, err := os.Lstat(dst); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("dst is not a symlink: %v %v", info, err)
	}
}

// The seeded markers keep main's mtimes under either copier, so a worktree
// asks for the same installs as it did when cp -Rc seeded it.
func TestCloneTree_seedsTheSameInstallStateAsCP(t *testing.T) {
	old := time.Now().Add(-24 * time.Hour)
	main := t.TempDir()
	touchAt(t, filepath.Join(main, "vendor", "composer", "installed.json"), old)
	touchAt(t, filepath.Join(main, "node_modules", ".package-lock.json"), old)

	seed := func(copier func(src, dst string) error) (composer, js bool) {
		wt := t.TempDir()
		touch(t, filepath.Join(wt, "composer.json"))
		touchAt(t, filepath.Join(wt, "composer.lock"), old.Add(-time.Hour))
		writeFile(t, filepath.Join(wt, "package.json"), `{"dependencies":{"left-pad":"1.3.0"}}`)
		touch(t, filepath.Join(wt, "package-lock.json"))
		for _, dir := range []string{"vendor", "node_modules"} {
			if err := copier(filepath.Join(main, dir), filepath.Join(wt, dir)); err != nil {
				t.Fatal(err)
			}
		}
		return composerNeedsInstall(wt), jsNeedsInstall(wt)
	}

	cpComposer, cpJS := seed(copyTreeCP)
	cloneComposer, cloneJS := seed(cloneTree)

	if cloneComposer != cpComposer || cloneJS != cpJS {
		t.Errorf("after clone composer=%v js=%v, after cp composer=%v js=%v", cloneComposer, cloneJS, cpComposer, cpJS)
	}
	if cloneComposer || !cloneJS {
		t.Errorf("composer=%v js=%v, want an untouched lock trusted and a newer lock reinstalled", cloneComposer, cloneJS)
	}
}
