package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	lerdNode "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/tools"
)

func stubUpdateChecks(t *testing.T, nginxBehind bool, nginxErr error) {
	t.Helper()
	prevNode, prevTools, prevNginx := nodeStatusesFn, toolStatusesFn, nginxCheckFn
	t.Cleanup(func() { nodeStatusesFn, toolStatusesFn, nginxCheckFn = prevNode, prevTools, prevNginx })
	nodeStatusesFn = func(context.Context) []lerdNode.VersionStatus {
		return []lerdNode.VersionStatus{{Major: "22", Installed: "22.1.0", Latest: "22.4.0", UpdateAvailable: true}}
	}
	toolStatusesFn = func(context.Context) []tools.ToolStatus {
		return []tools.ToolStatus{{Name: "composer", Installed: "2.8.0", Pinned: "2.8.4", Present: true, UpdateAvailable: true}}
	}
	nginxCheckFn = func() (bool, error) { return nginxBehind, nginxErr }
	prevV, prevR, prevP := installedPHPFn, runtimePHPFn, phpStatusFn
	t.Cleanup(func() { installedPHPFn, runtimePHPFn, phpStatusFn = prevV, prevR, prevP })
	// The native runtime's builds, not the container units left from before it.
	installedPHPFn = func() ([]string, error) { return []string{"7.4"}, nil }
	runtimePHPFn = func() ([]string, error) { return []string{"8.4"}, nil }
	phpStatusFn = func(v string) phpUpdateStatus { return phpUpdateStatus{Version: v, Patch: "8.4.1", Update: true} }
}

func runtimeCall(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["runtime"][args["action"].(string)]
	if !ok {
		t.Fatalf("runtime has no action %v", args["action"])
	}
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestUpdates_reportsPHPNodeToolsAndNginx(t *testing.T) {
	stubUpdateChecks(t, true, nil)
	text, isErr := runtimeCall(t, map[string]any{"action": "updates"})
	if isErr {
		t.Fatalf("error: %s", text)
	}
	for _, want := range []string{`"latest": "22.4.0"`, `"pinned": "2.8.4"`, `"nginx": {`, `"patch": "8.4.1"`, `"update_available": true`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"7.4"`) {
		t.Errorf("listed a container version the runtime does not use:\n%s", text)
	}
}

func TestUpdates_anUnreachableRegistryIsNotUpToDate(t *testing.T) {
	stubUpdateChecks(t, false, errors.New("registry unreachable"))
	text, _ := runtimeCall(t, map[string]any{"action": "updates"})
	if !strings.Contains(text, "registry unreachable") {
		t.Fatalf("the nginx check's error was dropped:\n%s", text)
	}
}

// stubImages makes every PHP base image local except those in missing, and
// nginx behind when nginxBehind, its new image 40 MiB.
func stubImages(t *testing.T, missing map[string]bool, nginxBehind bool) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prevV, prevP, prevF, prevC, prevN := installedPHPFn, phpDownloadFn, frankenDownloadFn, nginxCheckFn, nginxDownloadFn
	t.Cleanup(func() {
		installedPHPFn, phpDownloadFn, frankenDownloadFn, nginxCheckFn, nginxDownloadFn = prevV, prevP, prevF, prevC, prevN
	})
	installedPHPFn = func() ([]string, error) { return []string{"8.4", "8.5"}, nil }
	phpDownloadFn = func(v string) podman.PendingDownload {
		return podman.PendingDownload{Image: "php-base:" + v, Bytes: 300 << 20, Local: !missing["php-base:"+v]}
	}
	frankenDownloadFn = func(v string) podman.PendingDownload {
		return podman.PendingDownload{Image: "franken-base:" + v, Local: true}
	}
	nginxCheckFn = func() (bool, error) { return nginxBehind, nil }
	nginxDownloadFn = func() podman.PendingDownload { return podman.PendingDownload{Image: "nginx:alpine", Bytes: 40 << 20} }
	prevS := phpBaseStaleFn
	t.Cleanup(func() { phpBaseStaleFn = prevS })
	phpBaseStaleFn = func(string) bool { return false }
}

func TestUpdate_disclosesImagesBeforeDownloading(t *testing.T) {
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"target": "php"}, "php-base:8.5"},
		{map[string]any{"target": "php", "version": "8.5"}, "php-base:8.5"},
		{map[string]any{"target": "nginx"}, "nginx:alpine"},
	} {
		stubImages(t, map[string]bool{"php-base:8.5": true}, true)
		ran := false
		prev := runLerdLongFn
		runLerdLongFn = func(bool, ...string) (string, error) { ran = true; return "ok", nil }
		tc.args["action"] = "update"
		text, isErr := runtimeCall(t, tc.args)
		if !isErr || !strings.Contains(text, tc.want) || !strings.Contains(text, "confirm: true") || ran {
			t.Errorf("%v: isErr=%v ran=%v text=%q", tc.args, isErr, ran, text)
		}
		tc.args["confirm"] = true
		if _, isErr := runtimeCall(t, tc.args); isErr || !ran {
			t.Errorf("%v with confirm: isErr=%v ran=%v", tc.args, isErr, ran)
		}
		runLerdLongFn = prev
	}
}

func TestUpdate_localImagesNeedNoConfirm(t *testing.T) {
	stubImages(t, map[string]bool{"php-base:8.5": true}, false)
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(bool, ...string) (string, error) { return "ok", nil }
	for _, args := range []map[string]any{
		{"action": "update", "target": "php", "version": "8.4"},
		{"action": "update", "target": "nginx"},
	} {
		if text, isErr := runtimeCall(t, args); isErr {
			t.Errorf("%v: %s", args, text)
		}
	}
}

func TestUpdate_runsTheTargetsCommand(t *testing.T) {
	stubImages(t, nil, false)
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"target": "php"}, "php:update"},
		{map[string]any{"target": "php", "version": "8.4"}, "php:update 8.4"},
		{map[string]any{"target": "node", "version": "22"}, "node:update 22"},
		{map[string]any{"target": "nginx"}, "nginx update"},
		{map[string]any{"target": "tools"}, "tools:update"},
	} {
		var got []string
		prev := runLerdLongFn
		runLerdLongFn = func(_ bool, args ...string) (string, error) { got = args; return "ok", nil }
		tc.args["action"] = "update"
		text, isErr := runtimeCall(t, tc.args)
		runLerdLongFn = prev
		if isErr || strings.Join(got, " ") != tc.want {
			t.Errorf("%v ran %v (isErr=%v %s), want %s", tc.args, got, isErr, text, tc.want)
		}
	}
}

func TestUpdate_refusesWhatItCannotUpdate(t *testing.T) {
	ran := false
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(bool, ...string) (string, error) { ran = true; return "", nil }
	for _, args := range []map[string]any{
		{"action": "update"},
		{"action": "update", "target": "python"},
		{"action": "update", "target": "nginx", "version": "1.27"},
	} {
		if text, isErr := runtimeCall(t, args); !isErr || text == "" {
			t.Errorf("%v: isErr=%v text=%q", args, isErr, text)
		}
	}
	if ran {
		t.Fatal("a refused update still ran a command")
	}
}

func TestUpdate_reportsAFailure(t *testing.T) {
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(bool, ...string) (string, error) {
		return "Node 18 is not installed", errors.New("exit 1")
	}
	text, isErr := runtimeCall(t, map[string]any{"action": "update", "target": "node", "version": "18"})
	if !isErr || !strings.Contains(text, "Node 18 is not installed") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

// A check that could not answer is not "nothing to download".
func TestUpdate_nginxAsksWhenTheCheckFails(t *testing.T) {
	stubImages(t, nil, false)
	nginxCheckFn = func() (bool, error) { return false, errors.New("registry unreachable") }
	ran := false
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(bool, ...string) (string, error) { ran = true; return "ok", nil }
	text, isErr := runtimeCall(t, map[string]any{"action": "update", "target": "nginx"})
	if !isErr || !strings.Contains(text, "nginx:alpine") || ran {
		t.Fatalf("isErr=%v ran=%v text=%q", isErr, ran, text)
	}
}

// An update is the case where the base tag is already local and the pull
// fetches a newer digest of it, which costs the same download.
func TestUpdate_disclosesANewerBaseOfALocalImage(t *testing.T) {
	stubImages(t, nil, false)
	phpBaseStaleFn = func(v string) bool { return v == "8.5" }
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	ran := false
	runLerdLongFn = func(bool, ...string) (string, error) { ran = true; return "ok", nil }
	text, isErr := runtimeCall(t, map[string]any{"action": "update", "target": "php"})
	if !isErr || !strings.Contains(text, "php-base:8.5") || strings.Contains(text, "php-base:8.4") || !strings.Contains(text, "confirm: true") || ran {
		t.Fatalf("isErr=%v ran=%v text=%q", isErr, ran, text)
	}
	if text, isErr := runtimeCall(t, map[string]any{"action": "update", "target": "php", "version": "8.4"}); isErr || !ran {
		t.Fatalf("8.4 has no newer base: isErr=%v ran=%v text=%q", isErr, ran, text)
	}
}
