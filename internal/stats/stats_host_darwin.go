//go:build darwin

package stats

import (
	"context"
	"errors"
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
	var h macVMHost
	info, image, ok := h.machine()
	if !ok {
		return nil
	}
	v := &vmReading{info: info}
	for _, p := range h.procs(0) {
		if held, _ := h.holds(p.pid, image); held {
			v.row = h.row(info.Name, p)
			break
		}
	}
	return v
}

// vmTrack keeps the minute sample's VM lookup between samples.
var vmTrack vmTracker

// readTrackedVM is readVM paying for the machine list and lsof only for a new
// VM process, so a sample of a running VM costs one ps and one footprint.
func readTrackedVM() *vmReading { return vmTrack.read(macVMHost{}) }

type macVMHost struct{}

func (macVMHost) procs(pid int) []vmProc {
	args := []string{"-axo", "pid=,%cpu=,comm="}
	if pid != 0 {
		args = []string{"-o", "pid=,%cpu=,comm=", "-p", strconv.Itoa(pid)}
	}
	ps, _ := hostOutput("ps", args...)
	return vmCandidates(ps)
}

func (macVMHost) machine() (VMInfo, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	list, err := podman.CmdContext(ctx, "machine", "list", "--format", "{{.Name}}").Output()
	if err != nil {
		return VMInfo{}, "", false
	}
	cfg, err := podman.ReadMachineConfig(podman.PickMachine(string(list)))
	if err != nil {
		return VMInfo{}, "", false
	}
	return VMInfo{Name: cfg.Name, CPUs: cfg.CPUs, MemoryBytes: cfg.MemoryBytes, DiskBytes: cfg.DiskBytes}, cfg.ImagePath, true
}

func (macVMHost) holds(pid int, image string) (bool, error) {
	if image == "" {
		return false, errors.New("the machine names no disk image")
	}
	open, err := hostOutput("lsof", "-Fn", "-p", strconv.Itoa(pid))
	if err != nil {
		return false, err
	}
	return holdsFile(open, image), nil
}

func (macVMHost) row(name string, p vmProc) *ContainerStat {
	fp, _ := hostOutput("footprint", "-p", strconv.Itoa(p.pid), "-f", "bytes")
	mem, ram := parseFootprint(fp), hostTotalRAM()
	if mem <= 0 || ram <= 0 {
		return nil
	}
	return &ContainerStat{Name: name, CPUPercent: p.cpu, MemBytes: mem, MemLimit: ram, MemPercent: float64(mem) / float64(ram) * 100}
}
