package podman

import (
	"os"
	"path/filepath"
	"testing"
)

// The starred entry is the default connection; with none, the first listed.
func TestPickMachine(t *testing.T) {
	cases := map[string]string{
		"podman-machine-default\n":        "podman-machine-default",
		"work\npodman-machine-default*\n": "podman-machine-default",
		"work\nother\n":                   "work",
		"":                                "",
	}
	for in, want := range cases {
		if got := PickMachine(in); got != want {
			t.Errorf("PickMachine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadMachineConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "containers", "podman", "machine", "applehv")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"Name":"podman-machine-default","ImagePath":{"Path":"/m/podman-machine-default-arm64.raw"},"Resources":{"CPUs":7,"DiskSize":100,"Memory":12288}}`
	if err := os.WriteFile(filepath.Join(dir, "podman-machine-default.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := ReadMachineConfig("podman-machine-default")
	if err != nil {
		t.Fatal(err)
	}
	want := MachineConfig{Name: "podman-machine-default", ImagePath: "/m/podman-machine-default-arm64.raw", CPUs: 7, MemoryBytes: 12288 << 20, DiskBytes: 100 << 30}
	if cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
	if _, err := ReadMachineConfig("missing"); err == nil {
		t.Error("a machine with no config file read without an error")
	}
}
