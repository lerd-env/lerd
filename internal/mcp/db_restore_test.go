package mcp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/serviceops"
)

func restoreText(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	res, rpcErr := execDBRestore(args)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	m := res.(map[string]any)
	isErr, _ := m["isError"].(bool)
	return m["content"].([]map[string]any)[0]["text"].(string), isErr
}

func stubRestore(t *testing.T, script string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	command, wait := restoreCommand, restoreWait
	t.Cleanup(func() { restoreCommand, restoreWait = command, wait })
	restoreCommand = func(args ...string) []string {
		return append([]string{"sh", "-c", script, "sh"}, args...)
	}
}

func TestDBRestoreHandsTheResolvedTargetToTheJob(t *testing.T) {
	stubRestore(t, `echo "$@"; exit 1`)
	got, isErr := restoreText(t, map[string]any{"service": "mysql", "database": "shop", "name": "big"})
	if !isErr || !strings.Contains(got, "db:restore --force --service mysql --database shop -- big") {
		t.Errorf("got %q (error %v)", got, isErr)
	}
	got, _ = restoreText(t, map[string]any{"service": "mysql", "all_databases": true, "name": "big"})
	if !strings.Contains(got, "db:restore --force --service mysql --all-databases -- big") {
		t.Errorf("got %q", got)
	}
}

func TestDBRestoreAnswersBeforeASlowRestoreEnds(t *testing.T) {
	stubRestore(t, "sleep 5")
	restoreWait = 50 * time.Millisecond
	start := time.Now()
	got, isErr := restoreText(t, map[string]any{"service": "mysql", "database": "shop", "name": "big"})
	if isErr || !strings.Contains(got, "still running") || !strings.Contains(got, "restore_status") {
		t.Errorf("got %q (error %v)", got, isErr)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("the call waited for the restore to end")
	}
}

func TestDBRestoreStatusWithNoRestore(t *testing.T) {
	stubRestore(t, "true")
	res, _ := execDBRestoreStatus(map[string]any{"service": "mysql"})
	text := res.(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(text, "no restore") {
		t.Errorf("got %q", text)
	}
}

func TestRestoreStatusTextSaysWhetherTheDataIsWhole(t *testing.T) {
	now := time.Now()
	rec := serviceops.RestoreRecord{Snapshot: "big", Database: "shop", Started: now.Add(-time.Hour), Finished: now.Add(-time.Minute)}
	cases := map[serviceops.RestoreState]string{
		serviceops.RestoreRunning:     "incomplete until it is done",
		serviceops.RestoreDone:        "ended 1m0s ago after 59m0s",
		serviceops.RestoreInterrupted: "restore it again",
	}
	for state, want := range cases {
		got, err := restoreStatusText("mysql", serviceops.RestoreStatus{RestoreRecord: rec, State: state}, now)
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("%s: got %q, %v", state, got, err)
		}
	}
	if _, err := restoreStatusText("mysql", serviceops.RestoreStatus{State: "odd"}, now); err == nil {
		t.Error("an unknown state was described as if it were known")
	}
}

// serveSlowRestore is the server half of the kill test, run in a process of its
// own: an MCP server whose restore takes a moment.
func serveSlowRestore(dir string) {
	restoreCommand = func(...string) []string {
		return []string{"sh", "-c", `touch "$0/started"; sleep 1; touch "$0/finished"`, dir}
	}
	if err := Serve(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func waitForFile(path string) bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func descendants(pid int) []int {
	out, _ := exec.Command("pgrep", "-P", strconv.Itoa(pid)).Output()
	var all []int
	for _, field := range strings.Fields(string(out)) {
		child, _ := strconv.Atoi(field)
		all = append(append(all, child), descendants(child)...)
	}
	return all
}

// Clients end a server by its process group or by walking its children, and
// the restore has to outlive both.
func TestDBRestoreOutlivesAKilledServer(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep is not installed")
	}
	dir := t.TempDir()
	server := exec.Command(os.Args[0])
	server.Env = append(os.Environ(), "LERD_RESTORE_SERVER_DIR="+dir, "XDG_DATA_HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir())
	server.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"db","arguments":{"action":"restore","service":"mysql","database":"shop","name":"big"}}}`)
	started := waitForFile(filepath.Join(dir, "started"))

	for _, pid := range descendants(server.Process.Pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(-server.Process.Pid, syscall.SIGKILL)
	_ = server.Wait()

	if !started {
		t.Fatal("the restore never started")
	}
	if !waitForFile(filepath.Join(dir, "finished")) {
		t.Error("killing the server cut the restore off")
	}
}
