package mcp

import (
	"errors"
	"strings"
	"testing"
)

// stubLerd records the lerd subcommand a runtime action runs.
func stubLerd(t *testing.T, out string, err error) *[]string {
	t.Helper()
	var got []string
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	runLerdLongFn = func(_ bool, args ...string) (string, error) {
		got = args
		return out, err
	}
	return &got
}

func callRuntime(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["runtime"][args["action"].(string)]
	if !ok {
		t.Fatalf("runtime has no action %v", args["action"])
	}
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestLangList_runsRuntimeList(t *testing.T) {
	got := stubLerd(t, "go   installed   gin", nil)
	text, isErr := callRuntime(t, map[string]any{"action": "lang_list"})
	if isErr || strings.Join(*got, " ") != "runtime:list" || !strings.Contains(text, "gin") {
		t.Fatalf("ran %v, isErr=%v text=%q", *got, isErr, text)
	}
}

func TestLangInstall_installsTheNamedRuntime(t *testing.T) {
	got := stubLerd(t, "installed go", nil)
	if text, isErr := callRuntime(t, map[string]any{"action": "lang_install", "name": "go", "confirm": true}); isErr {
		t.Fatalf("error: %s", text)
	}
	if strings.Join(*got, " ") != "runtime:install go" {
		t.Fatalf("ran %v", *got)
	}
	got = stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_install", "name": "go", "version": "1.22", "confirm": true})
	if strings.Join(*got, " ") != "runtime:install go 1.22" {
		t.Fatalf("ran %v", *got)
	}
}

func TestLangInstall_needsAName(t *testing.T) {
	got := stubLerd(t, "", nil)
	text, isErr := callRuntime(t, map[string]any{"action": "lang_install"})
	if !isErr || !strings.Contains(text, "name") || *got != nil {
		t.Fatalf("isErr=%v text=%q ran %v", isErr, text, *got)
	}
}

func TestLangInstall_reportsAFailedInstall(t *testing.T) {
	stubLerd(t, "zig is not a runtime any installed framework declares", errors.New("exit status 1"))
	text, isErr := callRuntime(t, map[string]any{"action": "lang_install", "name": "zig", "confirm": true})
	if !isErr || !strings.Contains(text, "zig is not a runtime") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

func TestLangUse_setsTheDefaultOrASitePin(t *testing.T) {
	got := stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "1.22.0", "confirm": true})
	if strings.Join(*got, " ") != "runtime:use go 1.22.0" {
		t.Fatalf("ran %v", *got)
	}
	got = stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "default", "site": "api"})
	if strings.Join(*got, " ") != "runtime:use go default --site api" {
		t.Fatalf("ran %v", *got)
	}
}

// Installing a toolchain or moving the machine's default changes every
// project, so it waits for confirm: true; a site's own pin does not.
func TestLang_hostWideChangesWaitForConfirm(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "lang_install", "name": "go"},
		{"action": "lang_use", "name": "go", "version": "1.22.0"},
	} {
		got := stubLerd(t, "", nil)
		text, isErr := callRuntime(t, args)
		if !isErr || !strings.Contains(text, "confirm: true") || *got != nil {
			t.Errorf("%v: isErr=%v ran %v text=%q", args, isErr, *got, text)
		}
		args["confirm"] = true
		got = stubLerd(t, "", nil)
		if text, isErr := callRuntime(t, args); isErr || *got == nil {
			t.Errorf("%v with confirm: isErr=%v ran %v text=%q", args, isErr, *got, text)
		}
	}
	got := stubLerd(t, "", nil)
	if text, isErr := callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "1.22.0", "site": "api"}); isErr || *got == nil {
		t.Errorf("a site pin asked for confirm: %q", text)
	}
}

// An install stopped halfway is a download mise starts over, so it may stop
// with the session; use writes config and runs to its end.
func TestLangRuntime_onlyTheInstallStopsWithTheSession(t *testing.T) {
	prev := runLerdLongFn
	t.Cleanup(func() { runLerdLongFn = prev })
	stops := map[string]bool{}
	runLerdLongFn = func(cancellable bool, args ...string) (string, error) {
		stops[args[0]] = cancellable
		return "", nil
	}
	callRuntime(t, map[string]any{"action": "lang_install", "name": "go", "version": "1.24", "confirm": true})
	callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "1.24", "confirm": true})
	if !stops["runtime:install"] || stops["runtime:use"] {
		t.Fatalf("cancellable per command = %v", stops)
	}
}

// With a version, runtime:install puts it beside the default and leaves mise's
// global config alone, so the warning must not claim every project changes.
func TestLangInstall_aVersionedInstallLeavesTheDefaultAlone(t *testing.T) {
	stubLerd(t, "", nil)
	text, _ := callRuntime(t, map[string]any{"action": "lang_install", "name": "go", "version": "1.22"})
	if strings.Contains(text, "every project") || !strings.Contains(text, "beside") || !strings.Contains(text, "confirm: true") {
		t.Fatalf("text = %q", text)
	}
	text, _ = callRuntime(t, map[string]any{"action": "lang_install", "name": "go"})
	if !strings.Contains(text, "every project") {
		t.Fatalf("unversioned install: text = %q", text)
	}
}

// default only means "drop this site's pin"; asking to confirm it machine-wide
// leads to a call that fails.
func TestLangUse_defaultNeedsASite(t *testing.T) {
	got := stubLerd(t, "", nil)
	text, isErr := callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "default", "confirm": true})
	if !isErr || !strings.Contains(text, "site") || strings.Contains(text, "confirm") || len(*got) != 0 {
		t.Fatalf("isErr=%v ran=%v text=%q", isErr, *got, text)
	}
}
