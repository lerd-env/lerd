package mcp

import (
	"strings"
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
