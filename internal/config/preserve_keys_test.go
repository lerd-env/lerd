package config

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A binary that predates a key must not drop it when it saves, while a key it
// knows and cleared stays cleared.
func TestKeepUnknownKeysPreservesNewerSettings(t *testing.T) {
	old := []byte("container:\n    runtime: apple\nnode:\n    default_version: \"22\"\n    future_flag: true\nlan:\n    exposed: true\nservices:\n    mysql:\n        enabled: true\n        image: mysql:8.4\n        future_opt: x\n")
	cfg := &GlobalConfig{}
	if err := yaml.Unmarshal(old, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.LAN.Exposed = false
	type olderConfig struct {
		Node struct {
			DefaultVersion string `yaml:"default_version"`
		} `yaml:"node"`
		LAN struct {
			Exposed bool `yaml:"exposed,omitempty"`
		} `yaml:"lan,omitempty"`
		Services map[string]struct {
			Enabled bool   `yaml:"enabled"`
			Image   string `yaml:"image"`
		} `yaml:"services"`
	}
	var older olderConfig
	if err := yaml.Unmarshal(old, &older); err != nil {
		t.Fatal(err)
	}
	older.LAN.Exposed = false
	fresh, err := yaml.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	got, err := keepUnknownKeys(fresh, old, older)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{"runtime: apple", "future_flag: true", "future_opt: x", "default_version: \"22\""} {
		if !strings.Contains(s, want) {
			t.Errorf("lost %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "exposed: true") {
		t.Errorf("a known key the binary cleared came back:\n%s", s)
	}
}

func TestKeepUnknownKeysWritesFreshWhenOldIsUnreadable(t *testing.T) {
	fresh := []byte("node:\n    default_version: \"22\"\n")
	got, err := keepUnknownKeys(fresh, []byte(":\t:bad"), GlobalConfig{})
	if err != nil || string(got) != string(fresh) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestSaveGlobalKeepsKeysItDoesNotKnow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GlobalConfigFile(), []byte("from_a_newer_lerd:\n    on: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(GlobalConfigFile())
	if !strings.Contains(string(data), "from_a_newer_lerd:") {
		t.Errorf("unknown key dropped:\n%s", data)
	}
}

// A section the save leaves out as empty still carries the newer keys under it.
func TestKeepUnknownKeysUnderAnOmittedSection(t *testing.T) {
	old := []byte("lan:\n    exposed: true\n    from_newer: on\n")
	got, err := keepUnknownKeys([]byte("{}\n"), old, GlobalConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, "from_newer: on") || strings.Contains(s, "exposed") {
		t.Errorf("want only the unknown key kept under lan:\n%s", s)
	}
}

// A deleted map entry stays deleted even when it held a newer key.
func TestKeepUnknownKeysLeavesDeletedEntriesOut(t *testing.T) {
	old := []byte("services:\n    mysql:\n        image: mysql:8.4\n        from_newer: x\n    redis:\n        image: redis:7\n")
	fresh := []byte("services:\n    redis:\n        image: redis:7\n")
	got, err := keepUnknownKeys(fresh, old, GlobalConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "mysql") || strings.Contains(string(got), "from_newer") {
		t.Errorf("a deleted entry came back:\n%s", got)
	}
}
