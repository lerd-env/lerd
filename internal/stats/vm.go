package stats

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// VMInfo is what the Podman machine the containers run in was given.
type VMInfo struct {
	Name        string `json:"name"`
	CPUs        int    `json:"cpus"`
	MemoryBytes int64  `json:"memory_bytes"`
	DiskBytes   int64  `json:"disk_bytes"`
}

// vmReading is the machine's allocation and, when its process was found, a row
// for what the VM itself holds of the host.
type vmReading struct {
	info VMInfo
	row  *ContainerStat
}

// vmReaderFn is a var so tests stand in for the machine lookup.
var vmReaderFn = readVM

// vmProcessNames are the processes that hold a guest's memory: the
// Virtualization framework's own under applehv, krunkit under libkrun.
var vmProcessNames = map[string]bool{"com.apple.Virtualization.VirtualMachine": true, "krunkit": true}

type vmProc struct {
	pid int
	cpu float64
}

// vmCandidates picks the VM processes from `ps -axo pid=,%cpu=,comm=` output.
func vmCandidates(ps string) []vmProc {
	var out []vmProc
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !vmProcessNames[filepath.Base(strings.Join(f[2:], " "))] {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		cpu, err2 := strconv.ParseFloat(f[1], 64)
		if err1 == nil && err2 == nil {
			out = append(out, vmProc{pid: pid, cpu: cpu})
		}
	}
	return out
}

// holdsFile reports whether `lsof -Fn` output lists path among the open files.
func holdsFile(lsof, path string) bool {
	if path == "" {
		return false
	}
	for _, line := range strings.Split(lsof, "\n") {
		if line == "n"+path {
			return true
		}
	}
	return false
}

var footprintRe = regexp.MustCompile(`Footprint: (\d+) B`)

// parseFootprint reads `footprint -p <pid> -f bytes`: the memory the process
// costs the host, compressed pages included, which is what Activity Monitor shows.
func parseFootprint(out string) int64 {
	m := footprintRe.FindStringSubmatch(out)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}
