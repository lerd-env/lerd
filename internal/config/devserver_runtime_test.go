package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDevServerRuntime_parsesAndValidates(t *testing.T) {
	var ds FrameworkDevServer
	if err := yaml.Unmarshal([]byte("command: cargo run\nruntime: {name: rust, label: Rust, binary: [cargo]}\n"), &ds); err != nil {
		t.Fatal(err)
	}
	rt, err := ds.RuntimeSpec()
	if err != nil || rt == nil || rt.Name != "rust" || rt.Label != "Rust" || rt.Tool() != "rust@latest" {
		t.Fatalf("got %+v %v", rt, err)
	}
	ds.Runtime.Version = "1.27"
	if rt, _ := ds.RuntimeSpec(); rt.Tool() != "rust@1.27" {
		t.Fatalf("tool = %q", rt.Tool())
	}
}

func TestDevServerRuntime_refusesWhatMiseCouldMisread(t *testing.T) {
	for _, rt := range []DevServerRuntime{
		{Name: "", Binary: []string{"cargo"}},
		{Name: "rust", Binary: nil},
		{Name: "--yes", Binary: []string{"x"}},
		{Name: "rust;rm", Binary: []string{"x"}},
		{Name: "rust", Version: "1 2", Binary: []string{"x"}},
		{Name: "rust", Binary: []string{"../cargo"}},
	} {
		ds := FrameworkDevServer{Runtime: &rt}
		if _, err := ds.RuntimeSpec(); err == nil {
			t.Errorf("%+v must be refused", rt)
		}
	}
	if rt, err := (&FrameworkDevServer{}).RuntimeSpec(); rt != nil || err != nil {
		t.Fatalf("no runtime is no error: %+v %v", rt, err)
	}
}
