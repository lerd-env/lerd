package mcp

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestNodeInstall_RefusesWhenNodeIsNotManaged(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, _ := config.LoadGlobal()
	cfg.SetNodeManaged(false)
	cfg.SetNodeManager("nvm")
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}

	res, _ := execNodeInstall(map[string]any{"version": "16"})
	m := res.(map[string]any)
	text := m["content"].([]map[string]any)[0]["text"].(string)
	if m["isError"] != true || !strings.Contains(text, "not managing Node.js") {
		t.Fatalf("got %v", m)
	}
}
