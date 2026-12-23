//go:build darwin

package stats

import (
	"context"
	"encoding/json"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// On Apple's runtime each container is its own VM on the Mac, so its rows are
// host rows and there is no Podman VM to account for.
func init() {
	podmanReader, vmReader, vmTracked, hostOnly := readerFn, vmReaderFn, vmTrackedReaderFn, hostOnlyReaderFn
	// The history graph reads this one; with no VM row to hold the containers,
	// Apple's own rows go in beside lerd's host processes.
	hostOnlyReaderFn = func() ([]ContainerStat, error) {
		rows, err := hostOnly()
		if !config.AppleContainers() {
			return rows, err
		}
		apple, _ := readAppleStats()
		return append(rows, apple...), err
	}
	readerFn = func() ([]ContainerStat, error) {
		if config.AppleContainers() {
			return readAppleStats()
		}
		return podmanReader()
	}
	vmReaderFn = func() *vmReading {
		if config.AppleContainers() {
			return nil
		}
		return vmReader()
	}
	vmTrackedReaderFn = func() *vmReading {
		if config.AppleContainers() {
			return nil
		}
		return vmTracked()
	}
}

// appleStat is the part of `container stats --format json` lerd reads.
type appleStat struct {
	ID             string  `json:"id"`
	CPUUtilization float64 `json:"cpuUtilization"`
	MemoryUsage    int64   `json:"memoryUsageBytes"`
}

func readAppleStats() ([]ContainerStat, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	out, err := podman.AppleCmdContext(ctx, "stats", "--no-stream", "--format", "json").Output()
	if err != nil {
		return nil, err
	}
	return parseAppleStats(out, hostTotalRAM())
}

// parseAppleStats measures each container against the Mac, since each one is a
// VM of its own rather than a slice of a shared one.
func parseAppleStats(out []byte, hostRAM int64) ([]ContainerStat, error) {
	var list []appleStat
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	rows := make([]ContainerStat, 0, len(list))
	for _, s := range list {
		r := ContainerStat{Name: s.ID, CPUPercent: s.CPUUtilization * 100, MemBytes: s.MemoryUsage, MemLimit: hostRAM}
		if hostRAM > 0 {
			r.MemPercent = float64(s.MemoryUsage) / float64(hostRAM) * 100
		}
		rows = append(rows, r)
	}
	return rows, nil
}
