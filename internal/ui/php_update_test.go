package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func stubPHPState(t *testing.T, update bool) *int {
	t.Helper()
	calls := 0
	prevState, prevRefresh := phpStateFn, refreshPHPBaseFn
	phpStateFn = func(string, bool) phpImageState { calls++; return phpImageState{Patch: "8.4.1", Update: update} }
	refreshPHPBaseFn = func(string) any { return nil }
	t.Cleanup(func() {
		phpStateFn, refreshPHPBaseFn = prevState, prevRefresh
		updates.dropFor("")
	})
	updates.dropFor("")
	return &calls
}

func TestPHPState_ReadOncePerStatusWindow(t *testing.T) {
	calls := stubPHPState(t, false)
	phpState("8.4", false)
	phpState("8.4", false)
	if *calls != 1 {
		t.Errorf("read PHP 8.4 %d times across two rebuilds, want 1", *calls)
	}
}

func TestPHPState_ManualCheckReplacesTheAnswer(t *testing.T) {
	stubPHPState(t, false)
	phpState("8.4", false)
	phpStateFn = func(string, bool) phpImageState { return phpImageState{Patch: "8.4.1", Update: true} }

	req := httptest.NewRequest(http.MethodPost, "/api/php-versions/8.4/updates", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	handlePHPVersionAction(httptest.NewRecorder(), req)

	if !phpState("8.4", false).Update {
		t.Error("PHP 8.4 still shows the answer from before the manual check")
	}
}

func TestCheckAllPHPUpdates_NativeRefreshesThePinsOnce(t *testing.T) {
	stubPHPState(t, false)
	refreshes := 0
	prev := refreshNativePinsFn
	refreshNativePinsFn = func() bool { refreshes++; return true }
	t.Cleanup(func() { refreshNativePinsFn = prev })
	phpState("8.4", true)
	phpStateFn = func(string, bool) phpImageState { return phpImageState{Patch: "8.4.2", Update: true} }

	checkAllPHPUpdates([]string{"8.3", "8.4"}, true)

	if refreshes != 1 {
		t.Errorf("refreshed the pins %d times, want 1", refreshes)
	}
	if !phpState("8.4", true).Update {
		t.Error("PHP 8.4 still shows the answer from before the check")
	}
}

func TestCheckAllPHPUpdates_ContainerReadsEveryBase(t *testing.T) {
	stubPHPState(t, false)
	var read []string
	refreshPHPBaseFn = func(v string) any { read = append(read, v); return nil }

	checkAllPHPUpdates([]string{"8.3", "8.4"}, false)

	if len(read) != 2 || read[0] != "8.3" || read[1] != "8.4" {
		t.Errorf("read bases %v, want [8.3 8.4]", read)
	}
}

func TestCheckAllPHPUpdates_NativeFetchFailureIsReported(t *testing.T) {
	stubPHPState(t, false)
	prev := refreshNativePinsFn
	refreshNativePinsFn = func() bool { return false }
	t.Cleanup(func() { refreshNativePinsFn = prev })

	if checkAllPHPUpdates([]string{"8.4"}, true) {
		t.Error("a check that could not fetch the published builds reported success")
	}
}
