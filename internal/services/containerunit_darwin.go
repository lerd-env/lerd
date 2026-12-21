package services

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// A container unit on macOS is the `podman run -d` argv for one container,
// run directly. podman restarts the container inside the VM, so launchd never
// supervised it and only added its bootstrap and bootout races.

// runPodmanFn is a seam for tests.
var runPodmanFn = runPodmanWithError

func containerUnitPath(name string) string {
	return filepath.Join(config.ContainerUnitDir(), name+".json")
}

// IsContainerUnitFile reports whether name is a container run straight through
// podman. The file is the route, as a runner unit's is.
func IsContainerUnitFile(name string) bool {
	_, err := os.Stat(containerUnitPath(name))
	return err == nil
}

func writeContainerArgs(name string, args []string) error {
	if err := os.MkdirAll(config.ContainerUnitDir(), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	config.GuardRealWrite(containerUnitPath(name))
	return os.WriteFile(containerUnitPath(name), b, 0o644)
}

func containerArgs(name string) ([]string, error) {
	b, err := os.ReadFile(containerUnitPath(name))
	if err != nil {
		return nil, err
	}
	var args []string
	if err := json.Unmarshal(b, &args); err != nil || len(args) == 0 {
		return nil, fmt.Errorf("container unit %s: unreadable", name)
	}
	return args, nil
}

// startContainerUnit runs the container, replacing one already there, behind
// podmanStartSem so a parallel start doesn't flood the machine's SSH socket.
func startContainerUnit(name string) error {
	args, err := containerArgs(name)
	if err != nil {
		return err
	}
	if filepath.Base(args[0]) == "container" {
		return startAppleUnit(name, args)
	}
	if podman.MachineWake != nil {
		release, err := podman.MachineWake(name)
		if err != nil {
			return err
		}
		defer release()
	}
	podmanStartSem <- struct{}{}
	defer func() { <-podmanStartSem }()
	if err := runPodmanFn(args); err != nil {
		return fmt.Errorf("podman run %s: %w", name, err)
	}
	return nil
}

// stopContainerUnit removes the container, running or left in Created by a
// stop that beat its start, so a stopped unit has no container at all.
func stopContainerUnit(name string) {
	if isAppleUnit(name) {
		stopAppleUnit(name)
		return
	}
	if exists, _ := containerExistsFn(name); exists {
		removeContainerFn(name)
	}
}

// containerUnitState reads podman: running is active, a container that exists
// but isn't running died after starting, and none at all is a stopped unit.
func containerUnitState(name string, snapshot map[string]bool) string {
	if isAppleUnit(name) {
		return appleUnitState(name)
	}
	if snapshot == nil {
		if containerRunningFn(name) {
			return "active"
		}
		if exists, _ := containerExistsFn(name); exists {
			return "failed"
		}
		return "inactive"
	}
	running, exists := snapshot[name]
	switch {
	case running:
		return "active"
	case exists:
		return "failed"
	}
	return "inactive"
}

func containerUnitNames(nameGlob string) []string {
	matches, _ := filepath.Glob(filepath.Join(config.ContainerUnitDir(), nameGlob+".json"))
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, strings.TrimSuffix(filepath.Base(m), ".json"))
	}
	return names
}

// retirePlist takes a job an older lerd left in launchd out of it, by the label
// in its plist: native pools went without the com.lerd. prefix. A container it
// launched is not launchd's, so it keeps running.
func retirePlist(name string) error {
	data, err := os.ReadFile(plistPath(name))
	if err != nil {
		return nil
	}
	label := plistLabel(name)
	if m := plistLabelRe.FindStringSubmatch(string(data)); m != nil {
		label = m[1]
	}
	bootout(name, uidDomain(), label) //nolint:errcheck
	return removePlist(name)
}

var plistLabelRe = regexp.MustCompile(`<key>Label</key>\s*<string>([^<]+)</string>`)

// isDetachedPodmanRun reports whether argv is a `podman run -d`, a container
// podman keeps running on its own, unlike an attached run (the Stripe listener).
func isDetachedPodmanRun(argv []string) bool {
	return len(argv) > 2 && filepath.Base(argv[0]) == "podman" && argv[1] == "run" && slices.Contains(argv, "-d")
}
