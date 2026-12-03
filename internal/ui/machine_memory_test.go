package ui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/cli"
)

func withMachineMemorySeams(t *testing.T, st cli.MachineMemory, resize func(int64, func(cli.StartEvent), ...string) error) {
	t.Helper()
	oldStatus, oldResize := machineMemoryStatusFn, resizeMachineMemoryFn
	machineMemoryStatusFn = func() (cli.MachineMemory, error) { return st, nil }
	resizeMachineMemoryFn = resize
	t.Cleanup(func() { machineMemoryStatusFn, resizeMachineMemoryFn = oldStatus, oldResize })
}

func TestMachineMemoryReportsKills(t *testing.T) {
	withMachineMemorySeams(t, cli.MachineMemory{Kills: []string{"mysqld"}, CurrentMiB: 4096, SuggestedMiB: 6144}, nil)

	rec := httptest.NewRecorder()
	handleMachineMemory(rec, httptest.NewRequest(http.MethodGet, "/api/machine/memory", nil))

	var got cli.MachineMemory
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Kills) != 1 || got.SuggestedMiB != 6144 {
		t.Errorf("got %+v, want the kills and the suggested size", got)
	}
}

// The resize restarts every unit, so lerd-ui must be left out of the start the
// same way the dashboard's start button leaves it out.
func TestMachineMemoryResizeSkipsTheUIUnit(t *testing.T) {
	var gotMiB int64
	var gotSkip []string
	withMachineMemorySeams(t, cli.MachineMemory{}, func(mib int64, emit func(cli.StartEvent), skip ...string) error {
		gotMiB, gotSkip = mib, skip
		emit(cli.StartEvent{Phase: "done"})
		return nil
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/machine/memory", strings.NewReader(`{"mib":6144}`))
	req.RemoteAddr = "127.0.0.1:54321"
	handleMachineMemory(rec, req)

	if gotMiB != 6144 || len(gotSkip) != 1 || gotSkip[0] != uiUnit {
		t.Errorf("resize got (%d, %v), want (6144, [%s])", gotMiB, gotSkip, uiUnit)
	}
	if !strings.Contains(rec.Body.String(), `"phase":"done"`) {
		t.Errorf("stream = %q, want the start events", rec.Body.String())
	}
}

// The resize stops every container, so a remote session without full access
// may read the finding but not act on it.
func TestMachineMemoryResizeRefusesRemoteWithoutFullAccess(t *testing.T) {
	setupConfigDirFullAccess(t, "alice", "s3cret", false)
	called := false
	withMachineMemorySeams(t, cli.MachineMemory{}, func(int64, func(cli.StartEvent), ...string) error {
		called = true
		return nil
	})

	req := remoteRequest(http.MethodPost, "/api/machine/memory")
	req.Body = io.NopCloser(strings.NewReader(`{"mib":6144}`))
	rec := httptest.NewRecorder()
	withRemoteControlGate(http.HandlerFunc(handleMachineMemory)).ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden || called {
		t.Errorf("status = %d, resized = %v, want 403 and no resize", rec.Code, called)
	}
}

// A check that could not run answers an error, so the banner keeps what it had
// instead of reading the failure as a VM with no kills.
func TestMachineMemoryReportsAFailedCheck(t *testing.T) {
	old := machineMemoryStatusFn
	machineMemoryStatusFn = func() (cli.MachineMemory, error) { return cli.MachineMemory{}, errors.New("no console log") }
	t.Cleanup(func() { machineMemoryStatusFn = old })

	rec := httptest.NewRecorder()
	handleMachineMemory(rec, httptest.NewRequest(http.MethodGet, "/api/machine/memory", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestMachineSizeReportsTheSliderRange(t *testing.T) {
	old := machineSizeFn
	machineSizeFn = func() (cli.MachineSize, error) {
		return cli.MachineSize{CurrentMiB: 2048, MinMiB: 2048, MaxMiB: 8192, StepMiB: 512, ContainerMiB: 3072}, nil
	}
	t.Cleanup(func() { machineSizeFn = old })

	rec := httptest.NewRecorder()
	handleMachineSize(rec, httptest.NewRequest(http.MethodGet, "/api/machine/size", nil))

	var got cli.MachineSize
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.MaxMiB != 8192 || got.ContainerMiB != 3072 {
		t.Errorf("got %+v, want the range and the container size", got)
	}
}
