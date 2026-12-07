package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// An unregistered site has nothing to sweep, and asking podman about it would
// only be noise on a path that is already tearing a worker down.
func TestKillWorkerInContainer_UnknownSiteIsQuiet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	calls := 0
	orig := containerKillFn
	t.Cleanup(func() { containerKillFn = orig })
	containerKillFn = func(string, string) { calls++ }

	killWorkerInContainer("nosuchsite", t.TempDir(), "vite")
	if calls != 0 {
		t.Errorf("sweeps = %d, want none for a site that is not registered", calls)
	}
}

// Two workers can run one command in one directory, and a command wrapped in
// sh -c is not its own argv once the shell execs, so only the tag tells them
// apart. The worker's child carries the tag too and goes with it.
func TestInContainerReapSnippet_ReapsOnlyTheTaggedWorker(t *testing.T) {
	site := reapSite(t)
	own := startWorker(t, site, "lerd-a-demo", "sleep 3011 & exec sleep 3010")
	// A worktree's unit extends its site's name, so a substring match takes it.
	sibling := startWorker(t, site, "lerd-a-demo-feat", "exec sleep 3010")
	child := waitForPID(t, "sleep", "3011")

	runReap(t, inContainerReapSnippet("lerd-a-demo", `sh -c "FOO=bar sleep 3010"`, site))

	if alive(own) || alive(child) {
		t.Errorf("worker %d or its child %d survived its reap", own, child)
	}
	if !alive(sibling) {
		t.Errorf("the reap took worker %d, which another unit tags", sibling)
	}
}

// A worker an older lerd started carries no tag, and is still found by its
// command in its own directory, its group with it; a tagged one never is.
func TestInContainerReapSnippet_ReapsAnUntaggedWorkerByCommand(t *testing.T) {
	site, elsewhere := reapSite(t), t.TempDir()
	legacy := startWorker(t, site, "", "sleep 3021 & exec sleep 3020")
	child := waitForPID(t, "sleep", "3021")
	otherSite := startWorker(t, elsewhere, "", "exec sleep 3020")
	tagged := startWorker(t, site, "lerd-b-demo", "exec sleep 3020")

	runReap(t, inContainerReapSnippet("lerd-a-demo", "sleep '3020'", site))

	if alive(legacy) || alive(child) {
		t.Errorf("untagged worker %d or its child %d survived its reap", legacy, child)
	}
	if !alive(otherSite) || !alive(tagged) {
		t.Errorf("the reap took %d in another directory or %d under another tag", otherSite, tagged)
	}
}

// A command quoting part of a word, as php -r 'error_log("hi");' does, is a
// process without those quotes, and an untagged one is still found by it.
func TestInContainerReapSnippet_ReapsAnUntaggedWorkerWithQuotesInAWord(t *testing.T) {
	site := reapSite(t)
	legacy := startWorker(t, site, "", `sleep 3040; : say="hello world"`)

	runReap(t, inContainerReapSnippet("lerd-a-demo", `sh -c 'sleep 3040; : say="hello world"'`, site))

	if alive(legacy) {
		t.Errorf("untagged worker %d survived its reap", legacy)
	}
}

// reapSite is a directory whose name carries a quote, so a path that ends the
// string it is embedded in fails the reap rather than passing unnoticed.
func reapSite(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("needs /proc, which the container has and this host does not")
	}
	dir := filepath.Join(t.TempDir(), "it's here")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startWorker(t *testing.T, dir, unit, script string) int {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	// Every podman exec leads a group of its own, and a reap signals one.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, workerTagEnv+"=") })
	if unit != "" {
		cmd.Env = append(cmd.Env, workerTagEnv+"="+unit)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	time.Sleep(100 * time.Millisecond) // the shell's exec has replaced it
	return cmd.Process.Pid
}

// waitForPID finds a process by its argv, for one the test did not start itself.
func waitForPID(t *testing.T, argv ...string) int {
	t.Helper()
	want := strings.Join(argv, "\x00") + "\x00"
	for range 50 {
		dirs, _ := filepath.Glob("/proc/[0-9]*")
		for _, d := range dirs {
			if b, _ := os.ReadFile(d + "/cmdline"); string(b) == want {
				pid, _ := strconv.Atoi(filepath.Base(d))
				t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no process %q", argv)
	return 0
}

func runReap(t *testing.T, snippet string) {
	t.Helper()
	if out, err := exec.Command("sh", "-c", snippet).CombinedOutput(); err != nil {
		t.Fatalf("reap failed: %v\n%s", err, out)
	}
}

// alive counts a zombie as gone: it has exited and only waits to be collected.
func alive(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, rest, _ := strings.Cut(string(b), ") ")
	return !strings.HasPrefix(rest, "Z")
}
