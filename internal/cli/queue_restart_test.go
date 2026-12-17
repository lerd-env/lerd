package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// queueRestartCalls restarts the acme site's queue with a podman that answers
// the signal with signalled, and returns what ran in the container.
func queueRestartCalls(t *testing.T, signalled string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, ".lerd.yaml"), "workers: [queue]\n")
	if err := config.SaveStoreFramework(&config.Framework{
		Name:    "acme",
		Detect:  []config.FrameworkRule{{File: "acme.lock"}},
		Workers: map[string]config.FrameworkWorker{"queue": {Command: "php artisan queue:work", RestartCommand: "php artisan queue:restart"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(dir, "acme.lock"), "")
	writeFixture(t, filepath.Join(config.SystemdUserDir(), "lerd-queue-acme.service"), "[Service]\nRestart=always\n")
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "podman.log")
	script := "#!/bin/sh\ncase \"$1\" in\n  ps) printf 'lerd-php84-fpm\\tid\\n' ;;\n  inspect) echo true ;;\n  exec) echo \"$*\" >> " + log + "\n    case \"$*\" in *LERD_WORKER=*) printf '" + signalled + "' ;; esac ;;\nesac\n"
	writeFixture(t, filepath.Join(bin, "podman"), script)
	if err := os.Chmod(filepath.Join(bin, "podman"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := QueueRestartForSite("acme", dir, "8.4"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	return string(got)
}

// queue:restart leaves its note in the cache the new .env names, so a switch of
// cache never reaches a worker that still reads the old one. It is signalled.
func TestQueueRestartForSite_signalsTheWorkerItself(t *testing.T) {
	got := queueRestartCalls(t, `42\n`)
	if !strings.Contains(got, "LERD_WORKER=lerd-queue-acme") {
		t.Errorf("podman ran %q, want the worker's own process signalled", got)
	}
	if strings.Contains(got, "queue:restart") {
		t.Errorf("podman ran %q, want no queue:restart once the worker was signalled", got)
	}
}

// A worker that does not handle the signal would die mid-job, so it gets the
// framework's own restart command as before.
func TestQueueRestartForSite_fallsBackToTheRestartCommand(t *testing.T) {
	if got := queueRestartCalls(t, ""); !strings.Contains(got, "queue:restart") {
		t.Errorf("podman ran %q, want queue:restart", got)
	}
}

// Only the worker that handles SIGTERM gets it: not one that would die mid-job,
// not the shell around it, not a process a job started, not another unit's worker.
func TestGracefulStopSnippet_signalsOnlyAWorkerThatHandlesIt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc, as it does in the container")
	}
	dir := t.TempDir()
	const unit = "lerd-queue-graceful-test"
	const loop = "touch $0.ready; while :; do sleep 0.05; done\n"
	const handles = "trap 'touch $0.got; exit 0' TERM\n"
	// A worker is told from a shell around it by its name, so one needs its own.
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	php := filepath.Join(dir, "php8")
	if err := os.Symlink(sh, php); err != nil {
		t.Fatal(err)
	}
	start := func(tag, interpreter, name, body string) {
		t.Helper()
		script := filepath.Join(dir, name)
		writeFixture(t, script, body)
		cmd := exec.Command(interpreter, script)
		cmd.Env = append(os.Environ(), workerTagEnv+"="+tag)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	}
	signalled := func(module string) []string {
		t.Helper()
		bin := filepath.Join(dir, "bin-"+module)
		writeFixture(t, filepath.Join(bin, "php"), "#!/bin/sh\necho "+module+"\n")
		if err := os.Chmod(filepath.Join(bin, "php"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", gracefulStopSnippet(unit))
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(out))
	}

	writeFixture(t, filepath.Join(dir, "tool"), handles+loop)
	start(unit+"-eu", php, "other", handles+loop)
	start(unit, php, "deaf", "sh -c '"+php+" "+filepath.Join(dir, "tool")+"; :' &\n"+loop)
	for _, name := range []string{"other", "deaf", "tool"} {
		waitForFile(t, filepath.Join(dir, name+".ready"))
	}
	if got := signalled("pcntl"); len(got) != 0 {
		t.Fatalf("signalled %v, want neither the deaf worker nor the tool its job runs", got)
	}

	writeFixture(t, filepath.Join(dir, "child"), handles+loop)
	writeFixture(t, filepath.Join(dir, "worker"), handles+php+" "+filepath.Join(dir, "child")+" &\n"+loop)
	start(unit, "sh", "wrapper", php+" "+filepath.Join(dir, "worker")+"\n:\n")
	waitForFile(t, filepath.Join(dir, "worker.ready"))
	waitForFile(t, filepath.Join(dir, "child.ready"))
	// Without pcntl PHP still shows SIGTERM as handled, but dies of it.
	if got := signalled("mbstring"); len(got) != 0 {
		t.Fatalf("signalled %v, want nothing where PHP has no pcntl", got)
	}
	if got := signalled("pcntl"); len(got) != 1 {
		t.Fatalf("signalled %v, want the one worker", got)
	}
	waitForFile(t, filepath.Join(dir, "worker.got"))
	for _, name := range []string{"other", "tool", "child"} {
		if _, err := os.Stat(filepath.Join(dir, name+".got")); err == nil {
			t.Errorf("%s was signalled too", name)
		}
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for range 100 {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}
