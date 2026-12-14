package mcp

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/plugins"
)

func TestPluginFailures_listsTheNewestFirst(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	plugins.Record(plugins.Failure{Plugin: "notes", Surface: "command", What: "sync", Error: "first: exit 1"})
	plugins.Record(plugins.Failure{Plugin: "notes", Surface: "process", What: "server", Error: "second: address in use"})
	text, isErr := callPlugin(t, map[string]any{"action": "failures", "name": "notes"})
	first, second := strings.Index(text, "second: address in use"), strings.Index(text, "first: exit 1")
	if isErr || first < 0 || second < 0 || first > second || !strings.Contains(text, `"surface": "process"`) {
		t.Fatalf("isErr=%v text=%s", isErr, text)
	}
}

func TestPluginFailures_keepsTheLatestFew(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, e := range []string{"e1", "e2", "e3", "e4", "e5", "e6", "e7"} {
		plugins.Record(plugins.Failure{Plugin: "notes", Surface: "hook", What: "linked", Error: "failure " + e})
	}
	text, _ := callPlugin(t, map[string]any{"action": "failures", "name": "notes"})
	if !strings.Contains(text, "failure e7") || strings.Contains(text, "failure e2") || !strings.Contains(text, `"older": 2`) {
		t.Fatalf("text=%s", text)
	}
}

func TestPluginFailures_refusesAnythingButAPluginName(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, name := range []string{"", "../config", "a/b"} {
		if text, isErr := callPlugin(t, map[string]any{"action": "failures", "name": name}); !isErr {
			t.Errorf("name %q: text=%q, want a refusal", name, text)
		}
	}
}

func TestPluginFailures_saysWhenThereAreNone(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	text, isErr := callPlugin(t, map[string]any{"action": "failures", "name": "notes"})
	if isErr || !strings.Contains(text, "no failures") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}
