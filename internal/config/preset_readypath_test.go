package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPresetResolve_CarriesReadyPath(t *testing.T) {
	var p Preset
	if err := yaml.Unmarshal([]byte("name: engine\nimage: example/engine:1\nready_path: /health\n"), &p); err != nil {
		t.Fatal(err)
	}
	svc, err := p.Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if svc.ReadyPath != "/health" {
		t.Errorf("resolved ready path = %q, want /health", svc.ReadyPath)
	}
}

func TestValidateCustomService_refusesAReadyPathThatIsNotAPath(t *testing.T) {
	for _, bad := range []string{"health", "http://example.com/health", "@example.com/", "//example.com/", "/a\nb"} {
		err := ValidateCustomService(&CustomService{Name: "engine", Image: "x", Ports: []string{"1:1"}, ReadyPath: bad})
		if err == nil || !strings.Contains(err.Error(), "ready_path") {
			t.Errorf("%q: %v, want it refused by name", bad, err)
		}
	}
	for _, ok := range []string{"", "/health", "/minio/health/ready"} {
		if err := ValidateCustomService(&CustomService{Name: "engine", Image: "x", Ports: []string{"1:1"}, ReadyPath: ok}); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	if err := ValidateCustomService(&CustomService{Name: "engine", Image: "x", ReadyPath: "/health"}); err == nil {
		t.Error("a ready_path with no published port to ask was accepted")
	}
}
