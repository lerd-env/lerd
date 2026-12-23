//go:build linux

package services

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
)

func init() {
	Mgr = &linuxServiceManager{}
}

// ErrNoSupervisor never comes back on Linux, where systemd runs every unit.
var ErrNoSupervisor = errors.New("lerd-supervisor is not running")

// RunnerProcessRunning is false on Linux, which has no runner units.
func RunnerProcessRunning(string) bool { return false }

type linuxServiceManager struct{}

// --- Service unit files ---

func (m *linuxServiceManager) WriteServiceUnit(name, content string) error {
	return lerdSystemd.WriteService(name, content)
}

func (m *linuxServiceManager) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	return lerdSystemd.WriteServiceIfChanged(name, content)
}

func (m *linuxServiceManager) WriteTimerUnitIfChanged(name, content string) (bool, error) {
	return lerdSystemd.WriteTimerIfChanged(name, content)
}

func (m *linuxServiceManager) RemoveTimerUnit(name string) error {
	return lerdSystemd.RemoveTimer(name)
}

func (m *linuxServiceManager) ListTimerUnits(nameGlob string) []string {
	pattern := filepath.Join(config.SystemdUserDir(), nameGlob+".timer")
	entries, _ := filepath.Glob(pattern)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		// Skip orphan timers — without a sibling .service systemctl
		// can't fire them and start jobs fail with exit 1.
		base := strings.TrimSuffix(filepath.Base(e), ".timer")
		if _, err := os.Stat(filepath.Join(config.SystemdUserDir(), base+".service")); err != nil {
			continue
		}
		names = append(names, base+".timer")
	}
	return names
}

func (m *linuxServiceManager) RemoveServiceUnit(name string) error {
	path := filepath.Join(config.SystemdUserDir(), name+".service")
	config.GuardRealWrite(path)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m *linuxServiceManager) ListServiceUnits(nameGlob string) []string {
	pattern := filepath.Join(config.SystemdUserDir(), nameGlob+".service")
	entries, _ := filepath.Glob(pattern)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(filepath.Base(e), ".service"))
	}
	return names
}

// --- Container unit files ---

func (m *linuxServiceManager) WriteContainerUnit(name, content string) error {
	return podman.WriteQuadlet(name, content)
}

func (m *linuxServiceManager) ContainerUnitInstalled(name string) bool {
	return podman.QuadletInstalled(name)
}

func (m *linuxServiceManager) RemoveContainerUnit(name string) error {
	return podman.RemoveQuadlet(name)
}

func (m *linuxServiceManager) ListContainerUnits(nameGlob string) []string {
	pattern := filepath.Join(config.QuadletDir(), nameGlob+".container")
	entries, _ := filepath.Glob(pattern)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(filepath.Base(e), ".container"))
	}
	return names
}

// --- Service lifecycle ---

func (m *linuxServiceManager) DaemonReload() error {
	return podman.DaemonReload()
}

func (m *linuxServiceManager) Start(name string) error {
	return podman.StartUnit(name)
}

func (m *linuxServiceManager) Stop(name string) error {
	return podman.StopUnit(name)
}

func (m *linuxServiceManager) Restart(name string) error {
	return podman.RestartUnit(name)
}

func (m *linuxServiceManager) Enable(name string) error {
	return lerdSystemd.EnableService(name)
}

func (m *linuxServiceManager) Disable(name string) error {
	return lerdSystemd.DisableService(name)
}

func (m *linuxServiceManager) IsActive(name string) bool {
	return lerdSystemd.IsServiceActive(name)
}

func (m *linuxServiceManager) IsEnabled(name string) bool {
	return lerdSystemd.IsServiceEnabled(name)
}

func (m *linuxServiceManager) UnitStatus(name string) (string, error) {
	return podman.UnitStatus(name)
}

// UnitWrittenAt is when a service unit's file was last written, zero for none.
func UnitWrittenAt(name string) time.Time {
	info, err := os.Stat(filepath.Join(config.SystemdUserDir(), name+".service"))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
