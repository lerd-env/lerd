//go:build darwin

package stats

import (
	"context"
	"os/exec"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/runner"
)

// containersInVM: on macOS podman runs its containers in the Podman machine.
const containersInVM = true

// readHostProcesses reports lerd's launchd jobs plus the containers. With no jobs
// it returns nothing so Read's own podman fallback is the only podman read.
func readHostProcesses() ([]ContainerStat, error) {
	jobs, _ := readHostOnly()
	if len(jobs) == 0 {
		return nil, nil
	}
	containers, _ := readerFn()
	return mergeJobs(containers, jobs), nil
}

// readHostOnly reports lerd's launchd jobs alone, measured from `ps` since
// launchd keeps no per-job accounting. The containers are in the VM, out of reach.
func readHostOnly() ([]ContainerStat, error) {
	list, err := hostOutput("launchctl", "list")
	if err != nil {
		return nil, nil
	}
	if pids, err := runner.Status(config.RunnerSocketPath()); err == nil {
		list += runnerListLines(pids)
	}
	procs, err := hostOutput("ps", "-axo", "pid=,ppid=,rss=,%cpu=")
	if err != nil {
		return nil, nil
	}
	return launchdRows(list, procs, hostTotalRAM()), nil
}

func hostOutput(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// hostTotalRAM is the Mac's physical memory, the denominator for host-job rows.
func hostTotalRAM() int64 {
	out, err := hostOutput("sysctl", "-n", "hw.memsize")
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return n
}

// readVM reports the Podman machine lerd uses: what it was given, read from its
// config file, and what it holds of the Mac, from the process running the guest.
func readVM() *vmReading {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	list, err := podman.CmdContext(ctx, "machine", "list", "--format", "{{.Name}}").Output()
	if err != nil {
		return nil
	}
	cfg, err := podman.ReadMachineConfig(podman.PickMachine(string(list)))
	if err != nil {
		return nil
	}
	v := &vmReading{info: VMInfo{Name: cfg.Name, CPUs: cfg.CPUs, MemoryBytes: cfg.MemoryBytes, DiskBytes: cfg.DiskBytes}}
	ps, _ := hostOutput("ps", "-axo", "pid=,%cpu=,comm=")
	for _, p := range vmCandidates(ps) {
		pid := strconv.Itoa(p.pid)
		if open, _ := hostOutput("lsof", "-Fn", "-p", pid); !holdsFile(open, cfg.ImagePath) {
			continue
		}
		fp, _ := hostOutput("footprint", "-p", pid, "-f", "bytes")
		if mem, ram := parseFootprint(fp), hostTotalRAM(); mem > 0 && ram > 0 {
			v.row = &ContainerStat{Name: cfg.Name, CPUPercent: p.cpu, MemBytes: mem, MemLimit: ram, MemPercent: float64(mem) / float64(ram) * 100}
		}
		break
	}
	return v
}
