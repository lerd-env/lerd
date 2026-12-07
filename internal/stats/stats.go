// Package stats reads cheap per-container resource usage via `podman stats`
// and exposes a structured view both lerd-ui (for the dashboard widget) and
// the TUI (for its Dashboard pane) can share. Lives outside internal/ui so
// the TUI can call it in-process without pulling in the HTTP server stack.
package stats

import (
	"bufio"
	"context"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/podman"
)

// ContainerStat is one row of resource usage for a single lerd-prefixed
// container. Mirrors the JSON the web UI consumes so callers can serialize
// directly without an adapter struct.
type ContainerStat struct {
	Name       string  `json:"name"`
	CPUPercent float64 `json:"cpu_percent"`
	MemBytes   int64   `json:"mem_bytes"`
	MemLimit   int64   `json:"mem_limit_bytes"`
	MemPercent float64 `json:"mem_percent"`
	// Orphaned marks a service container with no installed service behind it.
	Orphaned bool `json:"orphaned,omitempty"`
	// Kind is what the row is (KindService, KindWorker…) and Site the site it
	// belongs to, empty for one shared by every site.
	Kind string `json:"kind,omitempty"`
	Site string `json:"site,omitempty"`
	// Worker and Worktree name a worker row's worker and the worktree it runs
	// for, empty on the site's own checkout, and Instance the instance it runs as.
	Worker   string `json:"worker,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Instance string `json:"instance,omitempty"`
	// InVM marks a container running in the Podman VM, measured against the VM,
	// so the dashboard can split the VM's memory apart from the host's.
	InVM bool `json:"in_vm,omitempty"`
}

// Snapshot is the aggregated view returned by Read. Totals are summed
// server-side so multiple subscribers don't each re-aggregate.
type Snapshot struct {
	Containers      []ContainerStat `json:"containers"`
	TotalCPUPercent float64         `json:"total_cpu_percent"`
	TotalMemBytes   int64           `json:"total_mem_bytes"`
	HostMemBytes    int64           `json:"host_mem_bytes"`
	// Where containers run in a VM (macOS), what they hold of its memory, which
	// is their limit rather than HostMemBytes. Both are zero elsewhere.
	VMUsedBytes int64 `json:"vm_used_bytes,omitempty"`
	VMMemBytes  int64 `json:"vm_mem_bytes,omitempty"`
	// HostUsedBytes is what lerd holds of the host once the VM's own footprint
	// is known: its processes plus the VM, which already holds the containers.
	HostUsedBytes int64 `json:"host_used_bytes,omitempty"`
	// VM is what the Podman machine was given, on macOS.
	VM        *VMInfo   `json:"vm,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	Available bool      `json:"available"`
}

// readerFn (containers, via podman) and hostReaderFn (lerd's own host-side
// processes, via systemd accounting) are swappable for tests so callers don't
// need a live podman or systemd.
var readerFn = readPodmanStats
var hostReaderFn = readHostProcesses

// hostOnlyReaderFn is the host reader without its podman read, for ReadHost.
var hostOnlyReaderFn = readHostOnly

// hostReadMu keeps Read and ReadHost from reading the host at once: on Linux each
// read measures CPU against the counters the previous one left behind.
var hostReadMu sync.Mutex

func readHostLocked(fn func() ([]ContainerStat, error)) []ContainerStat {
	hostReadMu.Lock()
	defer hostReadMu.Unlock()
	rows, _ := fn()
	return rows
}

// numCPU reports the host core count used to normalize the per-core CPU sum into a
// host fraction. A function var so tests can pin it and assert deterministically
// regardless of the machine they run on.
var numCPU = runtime.NumCPU

const readTimeout = 6 * time.Second

// CacheTTL is how often Cached pays for a refresh and the window CPU is averaged
// over. On macOS each refresh streams podman stats in the VM for ~2s, so every
// poller must tick faster than the TTL or it misses the cache every time.
const CacheTTL = 30 * time.Second

// Read returns a fresh snapshot. Callers that need caching go through Cached,
// which shares one refresh between lerd-ui and the TUI.
func Read() Snapshot {
	at := time.Now()
	// The host reader measures containers and lerd's own processes in one cheap
	// pass. Streaming `podman stats` per refresh cost more CPU than it measured,
	// so it is only the fallback, and on macOS the source for container rows.
	rows := readHostLocked(hostReaderFn)
	if len(rows) == 0 {
		rows, _ = readerFn()
	}
	return summarise(at, rows, vmReaderFn())
}

// ReadHost is Read limited to the host reader's own pass and the VM's own row,
// with no podman stats stream, for a caller that reads on a timer with nobody
// watching. On macOS that leaves out the containers, which the VM's row holds.
func ReadHost() Snapshot {
	at := time.Now()
	return summarise(at, readHostLocked(hostOnlyReaderFn), vmTrackedReaderFn())
}

// summarise tags the rows, makes their CPU a share of the host and adds up the totals.
func summarise(at time.Time, rows []ContainerStat, vm *vmReading) Snapshot {
	out := Snapshot{
		Containers: []ContainerStat{},
		UpdatedAt:  at,
	}
	if vm != nil {
		out.VM = &vm.info
		if vm.row != nil {
			r := *vm.row
			r.Kind = KindVM
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return out
	}
	out.Available = true
	out.Containers = rows
	rc := rowContextFn()
	for i := range out.Containers {
		c := &out.Containers[i]
		if c.Kind != "" {
			continue
		}
		c.Kind, c.Site = classify(c.Name, rc)
		if c.Kind == KindWorker && c.Site != "" {
			c.Worker, c.Worktree, c.Instance = workerParts(c.Name, c.Site, rc)
		}
		c.Orphaned = c.Kind == KindOrphaned
	}
	// Both sources report CPU per core. The list reads as a share of the whole
	// host instead, so a row pegging one core of a 32-thread box is 3%, not 100%,
	// and the rows add up to the headline rather than to something larger than it.
	cores := float64(numCPU())
	var hostUsed int64
	var hostCPU float64
	for i := range out.Containers {
		if cores > 1 {
			out.Containers[i].CPUPercent /= cores
		}
		r := out.Containers[i]
		out.TotalCPUPercent += r.CPUPercent
		out.TotalMemBytes += r.MemBytes
		if r.InVM {
			out.VMUsedBytes += r.MemBytes
			out.VMMemBytes = max(out.VMMemBytes, r.MemLimit)
		} else {
			out.HostMemBytes = max(out.HostMemBytes, r.MemLimit)
			hostUsed += r.MemBytes
			hostCPU += r.CPUPercent
		}
	}
	// The VM's own row already carries what its containers use, of both memory
	// and CPU, so the totals count it in their place.
	if vm != nil && vm.row != nil {
		out.HostUsedBytes, out.TotalMemBytes = hostUsed, hostUsed
		out.TotalCPUPercent = hostCPU
	}
	// /api/stats hands plugins and widgets its rows by combined load, each row's
	// share of total CPU plus its share of total memory, so a busy php-fpm holding
	// little memory still ranks near the top. Memory breaks ties.
	score := func(c ContainerStat) float64 {
		var s float64
		if out.TotalCPUPercent > 0 {
			s += c.CPUPercent / out.TotalCPUPercent
		}
		if out.TotalMemBytes > 0 {
			s += float64(c.MemBytes) / float64(out.TotalMemBytes)
		}
		return s
	}
	sort.Slice(out.Containers, func(i, j int) bool {
		si, sj := score(out.Containers[i]), score(out.Containers[j])
		if si != sj {
			return si > sj
		}
		return out.Containers[i].MemBytes > out.Containers[j].MemBytes
	})
	return out
}

// cached wraps Read with a TTL cache so multiple callers in the same process
// (TUI: dashboard pane redraws every frame; lerd-ui: many open dashboards)
// don't each pay the podman cost. The `inflight` channel singleflights
// concurrent refreshes: the first caller after expiry takes the cost,
// every other caller waits on the same channel and reads the new value
// once it lands. Without this, N parallel callers all observe stale at
// the same instant and each spawn `podman stats`, multiplying the cost.
type cached struct {
	mu       sync.Mutex
	value    *Snapshot
	at       time.Time
	inflight chan struct{}
}

var defaultCache = &cached{}

// Cached returns Read's result, refreshing at most once per ttl across all
// concurrent callers. Safe for concurrent use: the first caller after the
// TTL expires runs Read; later callers wait for that single Read to finish
// (or read the now-fresh cached value on retry).
func Cached(ttl time.Duration) Snapshot {
	for {
		defaultCache.mu.Lock()
		// Fresh value wins — return a copy.
		if defaultCache.value != nil && time.Since(defaultCache.at) < ttl {
			v := *defaultCache.value
			defaultCache.mu.Unlock()
			return v
		}
		// Another goroutine is already refreshing — wait, then loop and
		// pick up the now-fresh value.
		if defaultCache.inflight != nil {
			ch := defaultCache.inflight
			defaultCache.mu.Unlock()
			<-ch
			continue
		}
		// We're the elected refresher; broadcast our intent by storing
		// the channel and releasing the lock for the duration of Read.
		done := make(chan struct{})
		defaultCache.inflight = done
		defaultCache.mu.Unlock()

		snap := Read()

		defaultCache.mu.Lock()
		defaultCache.value = &snap
		defaultCache.at = time.Now()
		defaultCache.inflight = nil
		defaultCache.mu.Unlock()
		close(done)
		return snap
	}
}

// SetReader swaps the underlying container reader for tests so callers can drive
// Read from a fixture without shelling out to podman.
func SetReader(fn func() ([]ContainerStat, error)) (restore func()) {
	prev := readerFn
	readerFn = fn
	return func() { readerFn = prev }
}

// SetHostReader swaps the host-process reader for tests so Read doesn't shell out
// to systemctl (which would also add the ~1s CPU-sample sleep).
func SetHostReader(fn func() ([]ContainerStat, error)) (restore func()) {
	prev := hostReaderFn
	hostReaderFn = fn
	return func() { hostReaderFn = prev }
}

// readPodmanStats streams `podman stats` with a pipe-delimited template and
// returns one row per `lerd-`-prefixed container using each container's SECOND
// sample. podman's first CPU sample is the average over the container's whole
// lifetime, not its current load, so a long-lived container that was busy at
// startup (FPM/opcache warmup) would read as permanently busy. The second
// sample is the real instantaneous rate (a delta over `--interval`). Streaming
// costs ~2s versus the old instant `--no-stream`, which the caller's TTL cache
// absorbs.
func readPodmanStats() ([]ContainerStat, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	cmd := podman.CmdContext(
		ctx,
		"stats", "--interval", "1",
		"--format", "{{.Name}}|{{.CPU}}|{{.MemUsage}}|{{.MemPerc}}",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	// podman prints every container once per interval in a stable order, so the
	// third sighting of any container means all of them now have at least two
	// samples — enough to stop and take the instantaneous values.
	counts := map[string]int{}
	var lines []string
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		stat, ok := parseStatLine(line)
		if !ok {
			continue
		}
		lines = append(lines, line)
		counts[stat.Name]++
		if counts[stat.Name] >= 3 {
			break
		}
	}
	return secondCycleStats(lines), nil
}

// secondCycleStats collapses streamed `podman stats` lines into one row per
// container, preferring each container's second sample (the instantaneous rate)
// and falling back to the first only when the stream was cut short before a
// second arrived, so a container is never dropped entirely. First-seen order is
// preserved; Read re-sorts for display.
func secondCycleStats(lines []string) []ContainerStat {
	type samples struct{ first, second *ContainerStat }
	seen := map[string]*samples{}
	var order []string
	for _, line := range lines {
		stat, ok := parseStatLine(line)
		if !ok {
			continue
		}
		s := stat
		a := seen[s.Name]
		if a == nil {
			a = &samples{}
			seen[s.Name] = a
			order = append(order, s.Name)
		}
		switch {
		case a.first == nil:
			a.first = &s
		case a.second == nil:
			a.second = &s
		}
	}
	rows := make([]ContainerStat, 0, len(order))
	for _, name := range order {
		a := seen[name]
		if a.second != nil {
			rows = append(rows, *a.second)
		} else if a.first != nil {
			rows = append(rows, *a.first)
		}
	}
	return rows
}

// ParseRows turns multi-line `podman stats --format …` output into a slice of
// ContainerStat. Exported so tests for either caller can build inputs without a
// real podman.
func ParseRows(text string) []ContainerStat {
	var rows []ContainerStat
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if stat, ok := parseStatLine(line); ok {
			rows = append(rows, stat)
		}
	}
	return rows
}

// parseStatLine parses one `{{.Name}}|{{.CPU}}|{{.MemUsage}}|{{.MemPerc}}` line,
// returning ok=false for blanks, malformed rows, and non-`lerd-` containers (so
// unrelated host containers never surface).
func parseStatLine(line string) (ContainerStat, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return ContainerStat{}, false
	}
	parts := strings.Split(line, "|")
	if len(parts) != 4 {
		return ContainerStat{}, false
	}
	name := strings.TrimSpace(parts[0])
	if !strings.HasPrefix(name, "lerd-") {
		return ContainerStat{}, false
	}
	cpu, _ := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	used, limit := parseMemUsage(parts[2])
	memPerc, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(parts[3]), "%"), 64)
	return ContainerStat{
		Name:       name,
		CPUPercent: cpu,
		MemBytes:   used,
		MemLimit:   limit,
		MemPercent: memPerc,
		InVM:       containersInVM,
	}, true
}

func parseMemUsage(s string) (used, limit int64) {
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	return parseSize(parts[0]), parseSize(parts[1])
}

func parseSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	splitAt := len(s)
	for i, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != '-' && r != '+' && r != 'e' && r != 'E' {
			splitAt = i
			break
		}
	}
	num, err := strconv.ParseFloat(strings.TrimSpace(s[:splitAt]), 64)
	if err != nil {
		return 0
	}
	// podman prints decimal units (kB, MB, GB); the iB forms are binary.
	unit := strings.ToLower(strings.TrimSpace(s[splitAt:]))
	base, unit := 1000.0, strings.TrimSuffix(unit, "b")
	if strings.HasSuffix(unit, "i") {
		base, unit = 1024, strings.TrimSuffix(unit, "i")
	}
	exp, ok := map[string]float64{"": 0, "k": 1, "m": 2, "g": 3, "t": 4}[unit]
	if !ok {
		return 0
	}
	return int64(math.Round(num * math.Pow(base, exp)))
}

// FormatBytes turns a byte count into a short human string ("128MB",
// "2.4GB"). Used by both the TUI dashboard and lerd-ui's resources widget
// so the units they show match.
func FormatBytes(b int64) string {
	const k = 1024
	switch {
	case b < k:
		return strconv.FormatInt(b, 10) + "B"
	case b < k*k:
		return strconv.FormatFloat(float64(b)/k, 'f', 0, 64) + "KB"
	case b < k*k*k:
		return strconv.FormatFloat(float64(b)/(k*k), 'f', 0, 64) + "MB"
	default:
		return strconv.FormatFloat(float64(b)/(k*k*k), 'f', 1, 64) + "GB"
	}
}
