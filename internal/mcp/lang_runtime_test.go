package mcp

import (
	"errors"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// stubLerd records the lerd subcommand a runtime action runs.
func stubLerd(t *testing.T, out string, err error) *[]string {
	t.Helper()
	var got []string
	prev := runIn
	t.Cleanup(func() { runIn = prev })
	runIn = func(_, _ string, args ...string) (string, error) {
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
	if text, isErr := callRuntime(t, map[string]any{"action": "lang_install", "name": "go"}); isErr {
		t.Fatalf("error: %s", text)
	}
	if strings.Join(*got, " ") != "runtime:install go" {
		t.Fatalf("ran %v", *got)
	}
	got = stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_install", "name": "go", "version": "1.22"})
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
	text, isErr := callRuntime(t, map[string]any{"action": "lang_install", "name": "zig"})
	if !isErr || !strings.Contains(text, "zig is not a runtime") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

func TestLangUse_setsTheDefaultOrASitePin(t *testing.T) {
	got := stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "1.22.0"})
	if strings.Join(*got, " ") != "runtime:use go 1.22.0" {
		t.Fatalf("ran %v", *got)
	}
}

// The dispatcher hands handlers a site's name, while runtime:use --site wants
// a domain.
func TestLangUse_pinsBySiteDomain(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "api", Domains: []string{"api.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	got := stubLerd(t, "", nil)
	callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "default", "site": "api"})
	if strings.Join(*got, " ") != "runtime:use go default --site api.test" {
		t.Fatalf("ran %v", *got)
	}
	got = stubLerd(t, "", nil)
	if text, isErr := callRuntime(t, map[string]any{"action": "lang_use", "name": "go", "version": "1.22.0", "site": "nosuch"}); !isErr || !strings.Contains(text, "nosuch") || *got != nil {
		t.Fatalf("isErr=%v text=%q ran %v", isErr, text, *got)
	}
}

func TestLangUse_needsNameAndVersion(t *testing.T) {
	stubLerd(t, "", nil)
	if text, isErr := callRuntime(t, map[string]any{"action": "lang_use", "name": "go"}); !isErr || !strings.Contains(text, "version") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}
