package stats

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain keeps Read off the developer's own Podman machine, sites and
// services: a test that cares pins its own with pinVM or pinRowContext.
func TestMain(m *testing.M) {
	vmReaderFn = func() *vmReading { return nil }
	vmTrackedReaderFn = func() *vmReading { return nil }
	rowContextFn = func() rowContext { return rowContext{} }
	os.Exit(m.Run())
}

func mb(n float64) int64 { return int64(n * 1048576) }
func gb(n float64) int64 { return int64(n * 1073741824) }

func TestParseSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		// podman prints decimal units, the way `podman machine inspect`'s
		// 12288 MiB VM shows as 12.5GB of limit.
		{"45.32MB", 45_320_000},
		{"539.3MB", 539_300_000},
		{"33.23GB", 33_230_000_000},
		{"7.369MB", 7_369_000},
		{"  191.3 MB  ", 191_300_000},
		{"12.5GB", 12_500_000_000},
		{"2.048kB", 2_048},
		{"1.5TB", 1_500_000_000_000},
		{"45.32MiB", 47_521_464},
		{"33.23GiB", 35_680_440_812},
		{"2KiB", 2048},
		{"1024", 1024},
		{"", 0},
		{"garbage", 0},
	}
	for _, c := range cases {
		if got := parseSize(c.in); got != c.want {
			t.Errorf("parseSize(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestParseMemUsage(t *testing.T) {
	used, limit := parseMemUsage("45.32MB / 33.23GB")
	if used != 45_320_000 {
		t.Errorf("used = %d", used)
	}
	if limit != 33_230_000_000 {
		t.Errorf("limit = %d", limit)
	}

	if u, l := parseMemUsage("malformed"); u != 0 || l != 0 {
		t.Errorf("malformed = %d %d", u, l)
	}
}

func TestParseRows_FiltersToLerdContainers(t *testing.T) {
	in := `lerd-mysql|0.115|75.53MB / 33.23GB|0.23%
some-other-container|0.5|10MB / 33GB|0.03%
lerd-redis|0.001|5.2MB / 33.23GB|0.02%
`
	rows := ParseRows(in)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].Name != "lerd-mysql" || rows[1].Name != "lerd-redis" {
		t.Errorf("names: %v", []string{rows[0].Name, rows[1].Name})
	}
	if rows[0].CPUPercent != 0.115 {
		t.Errorf("cpu = %v", rows[0].CPUPercent)
	}
	if rows[0].MemBytes != 75_530_000 {
		t.Errorf("mem = %d", rows[0].MemBytes)
	}
	if rows[0].MemPercent != 0.23 {
		t.Errorf("mem percent = %v", rows[0].MemPercent)
	}
}

func TestParseRows_SkipsMalformedLines(t *testing.T) {
	in := `lerd-mysql|0.115|75.53MB / 33.23GB|0.23%

lerd-redis|incomplete
lerd-postgres|0.5|10MB / 33GB|0.03%
`
	rows := ParseRows(in)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2 (skipping blank + malformed)", len(rows))
	}
}

// noHostProcesses stubs the host-process reader so Read tests stay hermetic and
// fast (no systemctl, no CPU-sample sleep).
func noHostProcesses(t *testing.T) {
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) { return nil, nil }))
}

// pinNumCPU pins the host core count Read uses to normalize the CPU total, so the
// per-core-sum assertions below stay deterministic regardless of the test machine.
func pinNumCPU(t *testing.T, n int) {
	t.Helper()
	prev := numCPU
	numCPU = func() int { return n }
	t.Cleanup(func() { numCPU = prev })
}

// The API ranks rows by combined load, so a CPU-heavy container holding little
// memory outranks a memory-heavy idle one.
func TestRead_SortsByCombinedLoad(t *testing.T) {
	pinNumCPU(t, 1)
	noHostProcesses(t)
	restore := SetReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-memhog", CPUPercent: 0.1, MemBytes: 500_000_000, MemLimit: 33_000_000_000, MemPercent: 1.5},
			{Name: "lerd-cpuhog", CPUPercent: 5.0, MemBytes: 10_000_000, MemLimit: 33_000_000_000, MemPercent: 0.03},
			{Name: "lerd-small", CPUPercent: 0.1, MemBytes: 20_000_000, MemLimit: 33_000_000_000, MemPercent: 0.06},
		}, nil
	})
	t.Cleanup(restore)

	resp := Read()
	if !resp.Available {
		t.Fatal("expected Available=true with non-empty data")
	}
	if len(resp.Containers) != 3 {
		t.Fatalf("got %d containers", len(resp.Containers))
	}
	if resp.Containers[0].Name != "lerd-cpuhog" {
		t.Errorf("CPU-heavy low-memory container should rank first by combined load; got %q", resp.Containers[0].Name)
	}
	if resp.Containers[1].Name != "lerd-memhog" {
		t.Errorf("memory-heavy container should rank second; got %q", resp.Containers[1].Name)
	}
	if resp.Containers[2].Name != "lerd-small" {
		t.Errorf("the small container should rank last; got %q", resp.Containers[2].Name)
	}
	if resp.TotalCPUPercent < 5.19 || resp.TotalCPUPercent > 5.21 {
		t.Errorf("total cpu = %v, want ~5.2", resp.TotalCPUPercent)
	}
	if resp.TotalMemBytes != 530_000_000 {
		t.Errorf("total mem = %d", resp.TotalMemBytes)
	}
	if resp.HostMemBytes != 33_000_000_000 {
		t.Errorf("host mem = %d", resp.HostMemBytes)
	}
}

// secondCycleStats must take each container's second sample (the instantaneous
// CPU rate) and discard the first (podman's lifetime-average artifact), so the
// dashboard shows current load rather than a long-idle container reading busy.
func TestSecondCycleStats_PrefersSecondSample(t *testing.T) {
	lines := []string{
		// cycle 1: cumulative/lifetime CPU (the misleading first sample)
		"lerd-php84-fpm|0.80|62MB / 33GB|0.18%",
		"lerd-mysql|0.09|468MB / 33GB|1.40%",
		// cycle 2: instantaneous rate
		"lerd-php84-fpm|0.00|62MB / 33GB|0.18%",
		"lerd-mysql|0.05|468MB / 33GB|1.40%",
		// cycle 3 (partial): ignored, second sample already captured
		"lerd-php84-fpm|0.99|62MB / 33GB|0.18%",
	}
	rows := secondCycleStats(lines)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].Name != "lerd-php84-fpm" || rows[1].Name != "lerd-mysql" {
		t.Fatalf("order not preserved: %v", []string{rows[0].Name, rows[1].Name})
	}
	if rows[0].CPUPercent != 0.00 {
		t.Errorf("php84-fpm cpu = %v, want 0.00 (second sample, not the 0.80 lifetime average)", rows[0].CPUPercent)
	}
	if rows[1].CPUPercent != 0.05 {
		t.Errorf("mysql cpu = %v, want 0.05 (second sample)", rows[1].CPUPercent)
	}
}

// When the stream is cut short before a second sample arrives, fall back to the
// first so the container is still reported rather than vanishing.
func TestSecondCycleStats_FallsBackToFirstWhenStreamCutShort(t *testing.T) {
	rows := secondCycleStats([]string{"lerd-redis|0.20|17MB / 33GB|0.05%"})
	if len(rows) != 1 || rows[0].Name != "lerd-redis" {
		t.Fatalf("rows = %v", rows)
	}
	if rows[0].CPUPercent != 0.20 {
		t.Errorf("cpu = %v, want 0.20 fallback", rows[0].CPUPercent)
	}
}

func TestRead_HandlesNoContainers(t *testing.T) {
	noHostProcesses(t)
	restore := SetReader(func() ([]ContainerStat, error) { return nil, nil })
	t.Cleanup(restore)

	resp := Read()
	if resp.Available {
		t.Errorf("expected Available=false for empty container list")
	}
	if len(resp.Containers) != 0 {
		t.Errorf("expected empty containers, got %d", len(resp.Containers))
	}
}

// Every lerd container runs as a quadlet unit, so the cgroup read covers the
// whole list and podman never has to be spawned. Its cost landed on lerd-ui,
// which spawns it, and dwarfed everything it was measuring.
func TestRead_UsesTheCgroupReadAndLeavesPodmanAlone(t *testing.T) {
	pinNumCPU(t, 1)
	podmanCalls := 0
	t.Cleanup(SetReader(func() ([]ContainerStat, error) {
		podmanCalls++
		return []ContainerStat{{Name: "lerd-mysql", CPUPercent: 5, MemBytes: 1}}, nil
	}))
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-mysql", CPUPercent: 0.1, MemBytes: 400_000_000, MemLimit: 33_000_000_000},
			{Name: "lerd-ui", CPUPercent: 0.2, MemBytes: 66_000_000, MemLimit: 33_000_000_000},
			{Name: "lerd-vite-app", CPUPercent: 3.0, MemBytes: 180_000_000, MemLimit: 33_000_000_000},
		}, nil
	}))

	resp := Read()
	if podmanCalls != 0 {
		t.Errorf("podman was spawned %d times, want 0 when the units answer", podmanCalls)
	}
	if !resp.Available || len(resp.Containers) != 3 {
		t.Fatalf("got %d rows, want 3", len(resp.Containers))
	}
	// The host-side Vite dev server (highest combined load) should rank first.
	if resp.Containers[0].Name != "lerd-vite-app" {
		t.Errorf("first by combined load = %q, want lerd-vite-app", resp.Containers[0].Name)
	}
	if resp.TotalMemBytes != 646_000_000 {
		t.Errorf("total mem = %d, want 646000000 (400+66+180)", resp.TotalMemBytes)
	}
	// Both headlines have to be what the listed rows add up to, since the list
	// shows every row: a total that does not match its own rows reads as a lie.
	var sumCPU float64
	var sumMem int64
	for _, r := range resp.Containers {
		sumCPU += r.CPUPercent
		sumMem += r.MemBytes
	}
	if diff := resp.TotalCPUPercent - sumCPU; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("total cpu = %v, want the sum of the rows %v", resp.TotalCPUPercent, sumCPU)
	}
	if resp.TotalMemBytes != sumMem {
		t.Errorf("total mem = %d, want the sum of the rows %d", resp.TotalMemBytes, sumMem)
	}
}

// macOS has no user units to read, so podman stays the source there and nothing
// disappears from the list.
func TestRead_FallsBackToPodmanWithoutUnits(t *testing.T) {
	pinNumCPU(t, 1)
	noHostProcesses(t)
	t.Cleanup(SetReader(func() ([]ContainerStat, error) {
		return []ContainerStat{{Name: "lerd-mysql", CPUPercent: 2, MemBytes: 400_000_000, MemLimit: 8_000_000_000}}, nil
	}))

	resp := Read()
	if !resp.Available || len(resp.Containers) != 1 || resp.Containers[0].Name != "lerd-mysql" {
		t.Fatalf("rows = %+v, want the single podman row", resp.Containers)
	}
	if resp.TotalCPUPercent != 2 {
		t.Errorf("total cpu = %v, want 2", resp.TotalCPUPercent)
	}
}

// ReadHost runs on a timer with nobody watching, so it must not pay for the
// podman stats stream or the VM lookup, and it reads its rows the way Read does.
func TestReadHost_ReadsOnlyTheHostAndLeavesPodmanAndTheVMAlone(t *testing.T) {
	pinNumCPU(t, 2)
	pinRowContext(t, rowContext{lerd: map[string]bool{"lerd-ui": true}})
	t.Cleanup(SetReader(func() ([]ContainerStat, error) {
		t.Error("ReadHost streamed podman stats")
		return nil, nil
	}))
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		t.Error("ReadHost took the host read that also reads the containers")
		return nil, nil
	}))
	prev := vmReaderFn
	vmReaderFn = func() *vmReading {
		t.Error("ReadHost looked up the VM")
		return nil
	}
	t.Cleanup(func() { vmReaderFn = prev })
	prevHost := hostOnlyReaderFn
	hostOnlyReaderFn = func() ([]ContainerStat, error) {
		return []ContainerStat{{Name: "lerd-ui", CPUPercent: 4, MemBytes: 66_000_000, MemLimit: 16_000_000_000}}, nil
	}
	t.Cleanup(func() { hostOnlyReaderFn = prevHost })

	resp := ReadHost()
	if !resp.Available || len(resp.Containers) != 1 || resp.UpdatedAt.IsZero() {
		t.Fatalf("snapshot = %+v", resp)
	}
	if c := resp.Containers[0]; c.Kind != KindLerd || c.CPUPercent != 2 || resp.HostMemBytes != 16_000_000_000 {
		t.Errorf("row = %+v, host %d, want a lerd row at 2%% of two cores against 16GB", c, resp.HostMemBytes)
	}
}

// The history ticks on its own clock, so a ReadHost can land mid-refresh, and two
// host reads at once would each measure CPU against the other's counters.
func TestReadHost_WaitsForARefreshAlreadyReadingTheHost(t *testing.T) {
	pinNumCPU(t, 1)
	inRead, release := make(chan struct{}), make(chan struct{})
	var readFinished, overlapped atomic.Bool
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		close(inRead)
		<-release
		readFinished.Store(true)
		return []ContainerStat{{Name: "lerd-ui", MemBytes: 1}}, nil
	}))
	readDone := make(chan struct{})
	prev := hostOnlyReaderFn
	hostOnlyReaderFn = func() ([]ContainerStat, error) {
		overlapped.Store(!readFinished.Load())
		return []ContainerStat{{Name: "lerd-ui", MemBytes: 1}}, nil
	}
	t.Cleanup(func() { hostOnlyReaderFn = prev })

	go func() { Read(); close(readDone) }()
	<-inRead
	hostDone := make(chan struct{})
	go func() { ReadHost(); close(hostDone) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-hostDone
	<-readDone
	if overlapped.Load() {
		t.Error("ReadHost read the host while a refresh was still reading it")
	}
}

// Both sources report CPU per core, and a row that reads 100% on a 32-thread box
// is using three percent of the machine, not all of it. Rows and the headline
// have to say the same thing, so the rows are shares of the host and the headline
// is their sum.
func TestRead_CPUIsAShareOfTheWholeHost(t *testing.T) {
	pinNumCPU(t, 4)
	noHostProcesses(t)
	t.Cleanup(SetReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-a", CPUPercent: 100, MemBytes: 1, MemLimit: 8_000_000_000},
			{Name: "lerd-b", CPUPercent: 100, MemBytes: 1, MemLimit: 8_000_000_000},
		}, nil
	}))

	resp := Read()
	if got := resp.Containers[0].CPUPercent; got != 25 {
		t.Errorf("per-row cpu = %v, want 25 (one pegged core of four)", got)
	}
	if resp.TotalCPUPercent < 49.99 || resp.TotalCPUPercent > 50.01 {
		t.Errorf("total cpu = %v, want ~50, the sum of the rows", resp.TotalCPUPercent)
	}
}

func TestCached_SingleflightUnderConcurrentLoad(t *testing.T) {
	// Three goroutines hit Cached at the same instant after the value is
	// stale. The reader should be invoked exactly once; the other two
	// goroutines should wait on the inflight signal and see the result.
	noHostProcesses(t)
	var calls int64
	restore := SetReader(func() ([]ContainerStat, error) {
		atomic.AddInt64(&calls, 1)
		// Slow enough that the racing goroutines all enter Cached
		// before this one returns, exercising the inflight path.
		time.Sleep(50 * time.Millisecond)
		return []ContainerStat{{Name: "lerd-x", CPUPercent: 1}}, nil
	})
	t.Cleanup(restore)

	// Force the cache to be stale on entry.
	defaultCache.mu.Lock()
	defaultCache.value = nil
	defaultCache.at = time.Time{}
	defaultCache.inflight = nil
	defaultCache.mu.Unlock()

	const concurrency = 5
	results := make(chan Snapshot, concurrency)
	for i := 0; i < concurrency; i++ {
		go func() { results <- Cached(time.Hour) }()
	}
	for i := 0; i < concurrency; i++ {
		snap := <-results
		if !snap.Available || len(snap.Containers) != 1 {
			t.Errorf("call %d returned empty snapshot", i)
		}
	}
	if got := atomic.LoadInt64(&calls); got != 1 {
		t.Errorf("expected exactly 1 Reader call under singleflight, got %d", got)
	}
}

func TestFormatBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{500, "500B"},
		{2048, "2KB"},
		{int64(5 * 1024 * 1024), "5MB"},
		{int64(2.5 * 1024 * 1024 * 1024), "2.5GB"},
	}
	for _, c := range cases {
		if got := FormatBytes(c.in); got != c.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

// On macOS the containers run in the Podman VM and lerd's own processes on the
// Mac, so each is measured against its own memory, not the larger of the two.
func TestRead_MeasuresVMContainersAgainstTheVM(t *testing.T) {
	pinNumCPU(t, 1)
	vm, mac := int64(12_000_000_000), int64(48_000_000_000)
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: vm, InVM: true},
			{Name: "lerd-nginx", MemBytes: 100_000_000, MemLimit: vm, InVM: true},
			{Name: "lerd-native-php84", MemBytes: 300_000_000, MemLimit: mac},
			{Name: "lerd-ui", MemBytes: 50_000_000, MemLimit: mac},
		}, nil
	}))

	resp := Read()
	if resp.VMMemBytes != vm || resp.VMUsedBytes != 1_000_000_000 {
		t.Errorf("vm = %d of %d, want 1000000000 of %d", resp.VMUsedBytes, resp.VMMemBytes, vm)
	}
	if resp.HostMemBytes != mac {
		t.Errorf("host mem = %d, want the Mac's %d", resp.HostMemBytes, mac)
	}
	if resp.TotalMemBytes != 1_350_000_000 {
		t.Errorf("total mem = %d, want every row", resp.TotalMemBytes)
	}
}

// The dashboard splits each memory bar by what fills it, so it has to know
// which rows sit in the VM and which on the host.
func TestContainerStatJSON_SaysWhichRowsRunInTheVM(t *testing.T) {
	vm, _ := json.Marshal(ContainerStat{Name: "lerd-mysql", InVM: true})
	host, _ := json.Marshal(ContainerStat{Name: "lerd-ui"})
	if !strings.Contains(string(vm), `"in_vm":true`) || strings.Contains(string(host), "in_vm") {
		t.Errorf("vm row = %s, host row = %s", vm, host)
	}
}

// Where containers run on the host there is no VM to report.
func TestRead_NoVMWhereContainersRunOnTheHost(t *testing.T) {
	pinNumCPU(t, 1)
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: 32_000_000_000},
			{Name: "lerd-ui", MemBytes: 50_000_000, MemLimit: 32_000_000_000},
		}, nil
	}))

	resp := Read()
	if resp.VMMemBytes != 0 || resp.VMUsedBytes != 0 {
		t.Errorf("vm = %d of %d, want none", resp.VMUsedBytes, resp.VMMemBytes)
	}
	if resp.HostMemBytes != 32_000_000_000 || resp.TotalMemBytes != 950_000_000 {
		t.Errorf("host = %d of %d, want 950000000 of 32000000000", resp.TotalMemBytes, resp.HostMemBytes)
	}
}

// pinRowContext stands in for the registry and service lookups Read tags rows with.
func pinRowContext(t *testing.T, rc rowContext) {
	t.Helper()
	prev := rowContextFn
	rowContextFn = func() rowContext { return rc }
	t.Cleanup(func() { rowContextFn = prev })
}
