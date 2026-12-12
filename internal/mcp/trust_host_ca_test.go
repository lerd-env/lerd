package mcp

import (
	"errors"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// recordLerd stubs runIn, failing the call whose first argument is failOn.
func recordLerd(t *testing.T, failOn string) *[]string {
	t.Helper()
	var ran []string
	prev := runIn
	t.Cleanup(func() { runIn = prev })
	runIn = func(_, _ string, args ...string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		if args[0] == failOn {
			return "php:trust-host-ca needs the container runtime", errors.New("exit 1")
		}
		return "ok", nil
	}
	return &ran
}

func trustCall(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["runtime"]["trust_host_ca"]
	if !ok {
		t.Fatal("runtime has no action trust_host_ca")
	}
	args["action"] = "trust_host_ca"
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestTrustHostCA_turnsItOnAndRebuilds(t *testing.T) {
	ran := recordLerd(t, "")
	if text, isErr := trustCall(t, map[string]any{"mode": "on"}); isErr {
		t.Fatalf("error: %s", text)
	}
	if strings.Join(*ran, "; ") != "php:trust-host-ca on; php:rebuild" {
		t.Fatalf("ran %v", *ran)
	}
}

func TestTrustHostCA_aRefusalRebuildsNothing(t *testing.T) {
	ran := recordLerd(t, "php:trust-host-ca")
	text, isErr := trustCall(t, map[string]any{"mode": "off"})
	if !isErr || !strings.Contains(text, "container runtime") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if len(*ran) != 1 {
		t.Fatalf("ran %v after the refusal", *ran)
	}
}

func TestTrustHostCA_refusesAnUnknownMode(t *testing.T) {
	ran := recordLerd(t, "")
	if text, isErr := trustCall(t, map[string]any{"mode": "yes"}); !isErr || !strings.Contains(text, "on or off") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if len(*ran) != 0 {
		t.Fatalf("ran %v", *ran)
	}
}

func TestTrustHostCA_withoutAModeReportsTheSetting(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ran := recordLerd(t, "")
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.TrustHostCA = true }); err != nil {
		t.Fatal(err)
	}
	text, isErr := trustCall(t, map[string]any{})
	if isErr || !strings.HasPrefix(text, "on:") || len(*ran) != 0 {
		t.Fatalf("isErr=%v text=%q ran %v", isErr, text, *ran)
	}
}
