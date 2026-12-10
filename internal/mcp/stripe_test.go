package mcp

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The MCP start path must reject an injectable webhook_path the same way the
// CLI does; otherwise whitespace/newlines flow straight into the listener
// unit's ExecStart line. The happy path writes a systemd unit, so only the
// rejection (which returns before any side effect) is exercised here.
func TestExecStripeListen_rejectsInjectableWebhookPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	res, _ := execStripeListen(map[string]any{
		"site":         "acme",
		"api_key":      "sk_test_x",
		"webhook_path": "/x --skip-verify --forward-to https://evil",
	})
	if !mcpIsError(res) {
		t.Fatalf("expected an error for a webhook_path with whitespace, got: %s", mcpText(t, res))
	}
}

func TestExecStripeListen_rejectsInjectableApiKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	res, _ := execStripeListen(map[string]any{
		"site":    "acme",
		"api_key": "sk_x\nExecStartPost=/bin/sh -c evil",
	})
	if !mcpIsError(res) {
		t.Fatalf("expected an error for an api_key with a newline, got: %s", mcpText(t, res))
	}
}

// project_name is matched on presence: a value pins the CLI login, an empty
// string clears it, so an assistant can switch a site back to its .env key.
func TestExecStripeConfig_setsAndClearsProjectName(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "project_name": "acme"}); mcpIsError(res) {
		t.Fatalf("set: %s", mcpText(t, res))
	}
	if got := config.StripeProjectName(dir); got != "acme" {
		t.Fatalf("StripeProjectName = %q, want acme", got)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "project_name": ""}); mcpIsError(res) {
		t.Fatalf("clear: %s", mcpText(t, res))
	}
	if got := config.StripeProjectName(dir); got != "" {
		t.Errorf("StripeProjectName after clear = %q, want empty", got)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "project_name": "a b"}); !mcpIsError(res) {
		t.Errorf("expected an error for a project name with a space, got: %s", mcpText(t, res))
	}
}

// A bad field refuses the whole save, so the project can't change on its own.
func TestExecStripeConfig_badPathLeavesProjectAlone(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	res, _ := execStripeConfig(map[string]any{"site": "acme", "project_name": "acme", "webhook_path": "/bad path"})
	if !mcpIsError(res) {
		t.Fatalf("expected an error for a webhook_path with a space, got: %s", mcpText(t, res))
	}
	if got := config.StripeProjectName(dir); got != "" {
		t.Errorf("StripeProjectName = %q after a refused save, want empty", got)
	}
}

func TestExecStripeConfig_thinEvents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "webhook_path": "/webhook", "thin_events": []any{"v2.core.account.updated"}, "thin_path": "/thin"}); mcpIsError(res) {
		t.Fatalf("set: %s", mcpText(t, res))
	}
	res, _ := execStripeConfig(map[string]any{"site": "acme"})
	if text := mcpText(t, res); !strings.Contains(text, "v2.core.account.updated") || !strings.Contains(text, "/thin") {
		t.Errorf("report misses the thin settings: %s", text)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "thin_path": "/webhook", "project_name": "acme"}); !mcpIsError(res) {
		t.Errorf("accepted one route for both kinds of event: %s", mcpText(t, res))
	}
	if got := config.StripeProjectName(dir); got != "" {
		t.Errorf("a refused save still set the project to %q", got)
	}
	// A one-off webhook_path may not land on the saved thin route either.
	if res, _ := execStripeListen(map[string]any{"site": "acme", "api_key": "sk_test_x", "webhook_path": "/thin"}); !mcpIsError(res) {
		t.Errorf("stripe_start accepted the thin route as webhook_path: %s", mcpText(t, res))
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "thin_events": []any{}}); mcpIsError(res) {
		t.Fatalf("clear: %s", mcpText(t, res))
	}
	if f, err := config.ResolveStripeForward(dir, "https://acme.test", ""); err != nil || len(f.ThinEvents) != 0 || f.ThinURL != "" {
		t.Errorf("after clearing = %+v, %v", f, err)
	}
}

// An empty value clears the setting, so input of the wrong type must be refused
// rather than read as empty.
func TestExecStripeConfig_wrongTypesDoNotClearThinSettings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	if res, _ := execStripeConfig(map[string]any{"site": "acme", "thin_events": []any{"v2.core.account.updated"}, "thin_path": "/thin"}); mcpIsError(res) {
		t.Fatalf("set: %s", mcpText(t, res))
	}
	for name, args := range map[string]map[string]any{
		"number in the list":  {"thin_events": []any{float64(123)}},
		"mixed list":          {"thin_events": []any{"v2.core.account.created", nil}},
		"string for a list":   {"thin_events": "v2.core.account.created"},
		"number for the path": {"thin_path": float64(1)},
	} {
		args["site"] = "acme"
		if res, _ := execStripeConfig(args); !mcpIsError(res) {
			t.Errorf("%s: accepted: %s", name, mcpText(t, res))
		}
		if events, path := config.StripeThinSettings(dir); len(events) != 1 || events[0] != "v2.core.account.updated" || path != "/thin" {
			t.Errorf("%s: settings became %v, %q", name, events, path)
		}
	}
}
