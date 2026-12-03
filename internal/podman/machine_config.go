package podman

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PickMachine is the machine lerd uses from `podman machine list --format
// {{.Name}}` output: the default connection, starred, or else the first listed.
func PickMachine(list string) string {
	first := ""
	for _, line := range strings.Split(strings.TrimSpace(list), "\n") {
		raw := strings.TrimSpace(line)
		if raw == "" {
			continue
		}
		name := strings.TrimSuffix(raw, "*")
		if strings.HasSuffix(raw, "*") {
			return name
		}
		if first == "" {
			first = name
		}
	}
	return first
}

// MachineConfigPath locates the Podman Machine JSON configuration file
// (e.g. ~/.config/containers/podman/machine/applehv/podman-machine-default.json)
// for the given machine name. Returns an empty string if not found.
func MachineConfigPath(name string) string {
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, ".config", "containers", "podman", "machine", "*", name+".json"))
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

// MachineConfig is what a machine was given, read from its config file so no
// call reaches the VM.
type MachineConfig struct {
	Name        string
	ImagePath   string
	CPUs        int
	MemoryBytes int64
	DiskBytes   int64
}

// ReadMachineConfig reads the named machine's config file.
func ReadMachineConfig(name string) (MachineConfig, error) {
	path := MachineConfigPath(name)
	if path == "" {
		return MachineConfig{}, fmt.Errorf("no config file for Podman Machine %q", name)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return MachineConfig{}, err
	}
	var raw struct {
		ImagePath struct{ Path string }
		Resources struct {
			CPUs     int
			DiskSize int64 // GiB
			Memory   int64 // MiB
		}
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return MachineConfig{}, fmt.Errorf("reading %s: %w", path, err)
	}
	return MachineConfig{
		Name:        name,
		ImagePath:   raw.ImagePath.Path,
		CPUs:        raw.Resources.CPUs,
		MemoryBytes: raw.Resources.Memory << 20,
		DiskBytes:   raw.Resources.DiskSize << 30,
	}, nil
}
