package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeOrigin(t *testing.T) {
	valid := map[string]string{
		"https://lerd.dev.example.com":       "https://lerd.dev.example.com",
		" HTTPS://Lerd.Dev.Example.com/ ":    "https://lerd.dev.example.com",
		"https://lerd.dev.example.com:443":   "https://lerd.dev.example.com",
		"http://lerd.dev.example.com:80":     "http://lerd.dev.example.com",
		"https://lerd.dev.example.com:8443":  "https://lerd.dev.example.com:8443",
		"http://lerd.dev.example.com:443":    "http://lerd.dev.example.com:443",
		"https://[2001:DB8::1]:443":          "https://[2001:db8::1]",
		"https://[2001:0db8:0:0:0:0:0:1]":    "https://[2001:db8::1]",
		"https://xn--bcher-kva.example.com/": "https://xn--bcher-kva.example.com",
	}
	for in, want := range valid {
		if got, err := NormalizeOrigin(in); err != nil || got != want {
			t.Errorf("NormalizeOrigin(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "*", "null", "lerd.dev.example.com", "lerd.dev.example.com:8443",
		"https://", "https://*.example.com", "https://:8443", "ftp://lerd.dev.example.com",
		"https://lerd.dev.example.com/dashboard", "https://lerd.dev.example.com?a=1",
		"https://lerd.dev.example.com#top", "https://user@lerd.dev.example.com",
		"https://bücher.example.com", "https://lerd.dev.example.com:",
	} {
		if got, err := NormalizeOrigin(in); err == nil {
			t.Errorf("NormalizeOrigin(%q) = %q, want an error", in, got)
		}
	}
}

func TestLoadGlobal_ReadsTrustedOriginsAndNeverSharesThem(t *testing.T) {
	setConfigDir(t)
	if err := os.MkdirAll(filepath.Dir(GlobalConfigFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GlobalConfigFile(), []byte("ui:\n  trusted_origins:\n    - https://lerd.dev.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		cfg, err := LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.UI.TrustedOrigins) != 1 || cfg.UI.TrustedOrigins[0] != "https://lerd.dev.example.com" {
			t.Fatalf("TrustedOrigins = %v", cfg.UI.TrustedOrigins)
		}
		cfg.UI.TrustedOrigins[0] = "https://evil.example"
	}
}
