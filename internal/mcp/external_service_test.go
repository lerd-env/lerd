package mcp

import (
	"strings"
	"testing"
)

func externalFixture(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
}

func callService(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["service"][args["action"].(string)]
	if !ok {
		t.Fatalf("service has no action %v", args["action"])
	}
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestServiceUse_runsServiceUseInTheProject(t *testing.T) {
	externalFixture(t)
	project := t.TempDir()
	var gotDir string
	var gotArgs []string
	prev := runIn
	t.Cleanup(func() { runIn = prev })
	runIn = func(dir, _ string, args ...string) (string, error) {
		gotDir, gotArgs = dir, args
		return "This project now uses cache", nil
	}
	text, isErr := callService(t, map[string]any{"action": "use", "name": "cache", "path": project})
	if isErr {
		t.Fatalf("error: %s", text)
	}
	if gotDir != project || strings.Join(gotArgs, " ") != "service use cache" {
		t.Fatalf("ran %v in %s", gotArgs, gotDir)
	}
}

func TestServiceUse_needsAProject(t *testing.T) {
	externalFixture(t)
	prev := defaultSitePath
	t.Cleanup(func() { defaultSitePath = prev })
	defaultSitePath = ""
	if text, isErr := callService(t, map[string]any{"action": "use", "name": "cache"}); !isErr || !strings.Contains(text, "path") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

// use acts on a project, so the schema has to let a caller name it.
func TestServiceTool_advertisesPathForUse(t *testing.T) {
	if _, ok := serviceTool().InputSchema.Properties["path"]; !ok {
		t.Fatal("service tool does not advertise path, so use can only act on the server's own directory")
	}
}

// Adding a server takes its password, which must not pass through the
// assistant, so the user adds it with lerd service external.
func TestServiceTool_doesNotAddExternalServers(t *testing.T) {
	if _, ok := groupDispatch["service"]["external"]; ok {
		t.Fatal("the service tool adds external servers, taking their password through the transcript")
	}
}
