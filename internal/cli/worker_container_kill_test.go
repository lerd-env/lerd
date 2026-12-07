package cli

import (
	"bufio"
	"io"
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
	site, unit := reapSite(t), reapUnit("a")
	own, child := startWorker(t, site, unit, "sleep 3011 & echo $!; exec sleep 3010")
	// A worktree's unit extends its site's name, so a substring match takes it.
	sibling, _ := startWorker(t, site, unit+"-feat", "exec sleep 3010")

	runReap(t, inContainerReapSnippet(unit, `sh -c "FOO=bar sleep 3010"`, site))

	if survives(own) || survives(child) {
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
	legacy, child := startWorker(t, site, "", "sleep 3021 & echo $!; exec sleep 3020")
	otherSite, _ := startWorker(t, elsewhere, "", "exec sleep 3020")
	tagged, _ := startWorker(t, site, reapUnit("b"), "exec sleep 3020")

	runReap(t, inContainerReapSnippet(reapUnit("a"), "sleep '3020'", site))

	if survives(legacy) || survives(child) {
		t.Errorf("untagged worker %d or its child %d survived its reap", legacy, child)
	}
	if !alive(otherSite) || !alive(tagged) {
		t.Errorf("the reap took %d in another directory or %d under another tag", otherSite, tagged)
	}
}

// Once an untagged worker exits on SIGTERM nothing matches its command, so a
// child in its group that ignores the signal still has to get the SIGKILL.
func TestInContainerReapSnippet_KillsWhatOutlivesAnUntaggedWorker(t *testing.T) {
	site := reapSite(t)
	legacy, child := startWorker(t, site, "", `(trap "" TERM; exec sleep 3051) & echo $!; exec sleep 3050`)

	runReap(t, inContainerReapSnippet(reapUnit("a"), "sleep 3050", site))

	if survives(legacy) || survives(child) {
		t.Errorf("untagged worker %d or its child %d, which ignores SIGTERM, survived its reap", legacy, child)
	}
}

// A command quoting part of a word, as php -r 'error_log("hi");' does, is a
// process without those quotes, and an untagged one is still found by it.
func TestInContainerReapSnippet_ReapsAnUntaggedWorkerWithQuotesInAWord(t *testing.T) {
	site := reapSite(t)
	legacy, _ := startWorker(t, site, "", `sleep 3040; : say="hello world"`)

	runReap(t, inContainerReapSnippet(reapUnit("a"), `sh -c 'sleep 3040; : say="hello world"'`, site))

	if survives(legacy) {
		t.Errorf("untagged worker %d survived its reap", legacy)
	}
}

// reapUnit names a unit no other test run on this host uses, since the tagged
// path scans every process the reap can see.
func reapUnit(name string) string {
	return "lerd-" + name + "-test" + strconv.Itoa(os.Getpid())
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

// startWorker runs script as a group leader, as podman exec does. A script that
// forks a child prints its pid first, which is returned with the leader's.
func startWorker(t *testing.T, dir, unit, script string) (pid, child int) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, workerTagEnv+"=") })
	if unit != "" {
		cmd.Env = append(cmd.Env, workerTagEnv+"="+unit)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	if strings.Contains(script, "echo $!") {
		line, _ := bufio.NewReader(out).ReadString('\n')
		if child, err = strconv.Atoi(strings.TrimSpace(line)); err != nil {
			t.Fatalf("no child pid from %q: %q", script, line)
		}
	}
	go func() { _, _ = io.Copy(io.Discard, out); _ = cmd.Wait() }()
	time.Sleep(100 * time.Millisecond) // the shell's exec has replaced it
	return cmd.Process.Pid, child
}

func runReap(t *testing.T, snippet string) {
	t.Helper()
	if out, err := exec.Command("sh", "-c", snippet).CombinedOutput(); err != nil {
		t.Fatalf("reap failed: %v\n%s", err, out)
	}
}

// survives allows a killed process the moment the kernel takes to end it, which
// a loaded host stretches past the reap's return.
func survives(pid int) bool {
	for range 50 {
		if !alive(pid) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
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
