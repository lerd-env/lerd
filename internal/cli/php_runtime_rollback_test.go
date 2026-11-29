package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// fakeSwitch stands in for the real switch, failing the modes listed in fail
// either before or after the new runtime was saved.
func fakeSwitch(t *testing.T, savedBeforeFail bool, fail ...string) *[]string {
	t.Helper()
	var calls []string
	origSwitch, origCurrent := switchPHPRuntimeFn, currentPHPRuntimeFn
	switchPHPRuntimeFn = func(mode string) (bool, error) {
		calls = append(calls, mode)
		if slices.Contains(fail, mode) {
			return savedBeforeFail, errors.New("starting " + mode + " failed")
		}
		return true, nil
	}
	currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeContainer, nil }
	t.Cleanup(func() { switchPHPRuntimeFn, currentPHPRuntimeFn = origSwitch, origCurrent })
	return &calls
}

func TestApplyPHPRuntimeSwitchesBackAfterAFailedSwitch(t *testing.T) {
	calls := fakeSwitch(t, true, config.PHPRuntimeNative)
	err := ApplyPHPRuntime(config.PHPRuntimeNative)
	if err == nil || !strings.Contains(err.Error(), "switched back to container") {
		t.Fatalf("want an error saying it switched back, got %v", err)
	}
	if want := []string{"native", "container"}; !slices.Equal(*calls, want) {
		t.Fatalf("calls %v, want %v", *calls, want)
	}
}

func TestApplyPHPRuntimeLeavesAnUnsavedFailureAlone(t *testing.T) {
	calls := fakeSwitch(t, false, config.PHPRuntimeNative)
	if err := ApplyPHPRuntime(config.PHPRuntimeNative); err == nil {
		t.Fatal("want the preflight error")
	}
	if want := []string{"native"}; !slices.Equal(*calls, want) {
		t.Fatalf("calls %v, want %v", *calls, want)
	}
}

func TestApplyPHPRuntimeSaysWhenSwitchingBackFailsToo(t *testing.T) {
	fakeSwitch(t, true, config.PHPRuntimeNative, config.PHPRuntimeContainer)
	err := ApplyPHPRuntime(config.PHPRuntimeNative)
	if err == nil || !strings.Contains(err.Error(), "switching back to container also failed") {
		t.Fatalf("want an error naming the failed switch back, got %v", err)
	}
}

func TestApplyPHPRuntimeSwitchesOnce(t *testing.T) {
	calls := fakeSwitch(t, true)
	if err := ApplyPHPRuntime(config.PHPRuntimeNative); err != nil {
		t.Fatal(err)
	}
	if want := []string{"native"}; !slices.Equal(*calls, want) {
		t.Fatalf("calls %v, want %v", *calls, want)
	}
}
