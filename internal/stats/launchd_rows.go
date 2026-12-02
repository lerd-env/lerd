package stats

import (
	"strconv"
	"strings"
)

// launchdRows turns `launchctl list` and `ps -axo pid=,ppid=,rss=,%cpu=` output
// into one row per running lerd launchd job, each charged with its whole process
// tree so an FPM master carries its pool.
func launchdRows(launchctlOut, psOut string, totalRAM int64) []ContainerStat {
	type proc struct {
		rss int64
		cpu float64
	}
	procs := map[int]proc{}
	children := map[int][]int{}
	for _, line := range strings.Split(psOut, "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		rss, err3 := strconv.ParseInt(f[2], 10, 64)
		cpu, err4 := strconv.ParseFloat(f[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		procs[pid] = proc{rss: rss * 1024, cpu: cpu}
		children[ppid] = append(children[ppid], pid)
	}

	type job struct {
		name string
		pid  int
	}
	var jobs []job
	roots := map[int]bool{}
	for _, line := range strings.Split(launchctlOut, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		name, ok := lerdJobName(f[2])
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		if _, ok := procs[pid]; !ok {
			continue
		}
		jobs = append(jobs, job{name, pid})
		roots[pid] = true
	}

	var rows []ContainerStat
	for _, j := range jobs {
		row := ContainerStat{Name: j.name, MemLimit: totalRAM}
		for stack := []int{j.pid}; len(stack) > 0; {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			row.MemBytes += procs[p].rss
			row.CPUPercent += procs[p].cpu
			for _, c := range children[p] {
				// A child that is a row of its own (a runner worker under the
				// watcher) is counted there, not here.
				if !roots[c] {
					stack = append(stack, c)
				}
			}
		}
		if totalRAM > 0 {
			row.MemPercent = float64(row.MemBytes) / float64(totalRAM) * 100
		}
		rows = append(rows, row)
	}
	return rows
}

// runnerListLines renders the runner's workers as `launchctl list` rows, so
// they are measured the same way. A worker between restarts has no pid to measure.
func runnerListLines(pids map[string]int) string {
	var b strings.Builder
	for name, pid := range pids {
		if pid > 0 {
			b.WriteString(strconv.Itoa(pid) + "\t0\tcom.lerd." + name + "\n")
		}
	}
	return b.String()
}

// lerdJobName maps a launchd label to the row name the dashboard shows: daemons
// are labelled com.lerd.lerd-ui, native FPM masters plain lerd-native-php84.
func lerdJobName(label string) (string, bool) {
	name := strings.TrimPrefix(label, "com.lerd.")
	return name, strings.HasPrefix(name, "lerd-")
}

// mergeJobs appends the launchd jobs to the container rows, dropping a job named
// like a container: its launchd job only wraps podman and would double count.
func mergeJobs(containers, jobs []ContainerStat) []ContainerStat {
	seen := map[string]bool{}
	for _, c := range containers {
		seen[c.Name] = true
	}
	for _, j := range jobs {
		if !seen[j.Name] {
			containers = append(containers, j)
		}
	}
	return containers
}
