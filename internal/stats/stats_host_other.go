//go:build !linux && !darwin

package stats

// containersInVM: no platform here runs lerd's containers in a VM.
const containersInVM = false

// readHostProcesses is a no-op where lerd has neither systemd nor launchd units,
// so the dashboard there shows containers only.
func readHostProcesses() ([]ContainerStat, error) {
	return nil, nil
}

func readHostOnly() ([]ContainerStat, error) { return nil, nil }

// readVM has no VM to report where lerd has no Podman machine.
func readVM() *vmReading { return nil }

func readTrackedVM() *vmReading { return nil }
