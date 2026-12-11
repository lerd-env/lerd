package stats

import (
	"errors"
	"testing"
)

// Under applehv the guest runs in the Virtualization framework's own process,
// under libkrun in krunkit; vfkit itself holds next to nothing.
func TestVMCandidates(t *testing.T) {
	ps := ` 2242  0.0 /opt/homebrew/Cellar/podman/6.1.4/libexec/podman/vfkit
 2248 10.9 /System/Library/Frameworks/Virtualization.framework/Versions/A/XPCServices/com.apple.Virtualization.VirtualMachine.xpc/Contents/MacOS/com.apple.Virtualization.VirtualMachine
 3001  2.5 /opt/homebrew/bin/krunkit
 3002  1.0 /usr/bin/ssh
`
	got := vmCandidates(ps)
	if len(got) != 2 || got[0] != (vmProc{pid: 2248, cpu: 10.9}) || got[1] != (vmProc{pid: 3001, cpu: 2.5}) {
		t.Fatalf("got %+v, want the Virtualization process and krunkit", got)
	}
}

// Every Virtualization framework VM on the Mac runs the same process, so lerd's
// is the one holding its machine's disk image open.
func TestHoldsFile(t *testing.T) {
	lsof := "p2248\nfcwd\nn/\nf5\nn/Users/me/.local/share/containers/podman/machine/applehv/podman-machine-default-arm64.raw\n"
	if !holdsFile(lsof, "/Users/me/.local/share/containers/podman/machine/applehv/podman-machine-default-arm64.raw") {
		t.Error("missed the machine's own disk image")
	}
	if holdsFile(lsof, "/Users/me/.local/share/containers/podman/machine/applehv/podman-machine-default-2-arm64.raw") {
		t.Error("matched another machine's disk image")
	}
	if holdsFile(lsof, "") {
		t.Error("matched with no image path to look for")
	}
}

func TestParseFootprint(t *testing.T) {
	out := "======\ncom.apple.Virtualization.VirtualMachine [2248]: 64-bit    Footprint: 4936031624 B (16384 bytes per page)\n======\n"
	if got := parseFootprint(out); got != 4936031624 {
		t.Errorf("got %d, want 4936031624", got)
	}
	if got := parseFootprint("footprint: no process"); got != 0 {
		t.Errorf("got %d from no figure, want 0", got)
	}
}

// The VM's footprint and CPU already hold the containers', so once it is found
// what lerd costs the Mac is its own processes plus the VM, not the containers again.
func TestReadCountsTheVMOnceOnTheMac(t *testing.T) {
	pinNumCPU(t, 1)
	vm, mac := int64(12_000_000_000), int64(48_000_000_000)
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: vm, CPUPercent: 5, InVM: true},
			{Name: "lerd-ui", MemBytes: 50_000_000, MemLimit: mac, CPUPercent: 1},
		}, nil
	}))
	pinVM(t, &vmReading{
		info: VMInfo{Name: "podman-machine-default", CPUs: 7, MemoryBytes: 12288 << 20, DiskBytes: 100 << 30},
		row:  &ContainerStat{Name: "podman-machine-default", MemBytes: 4_000_000_000, MemLimit: mac, CPUPercent: 8},
	})

	resp := Read()
	if resp.VM == nil || resp.VM.CPUs != 7 || resp.VM.DiskBytes != 100<<30 {
		t.Fatalf("vm = %+v, want what the machine was given", resp.VM)
	}
	if resp.HostUsedBytes != 4_050_000_000 || resp.TotalMemBytes != 4_050_000_000 {
		t.Errorf("host used = %d, total = %d, want lerd-ui plus the VM, 4050000000", resp.HostUsedBytes, resp.TotalMemBytes)
	}
	if resp.TotalCPUPercent != 9 {
		t.Errorf("total cpu = %v, want lerd-ui plus the VM, 9, without the containers again", resp.TotalCPUPercent)
	}
	if resp.VMUsedBytes != 900_000_000 {
		t.Errorf("vm used = %d, want the containers' 900000000", resp.VMUsedBytes)
	}
	if c := resp.Containers[0]; c.Name != "podman-machine-default" || c.Kind != KindVM {
		t.Errorf("first row = %q of kind %q, want the VM as the heaviest, of kind vm", c.Name, c.Kind)
	}
}

// With the VM's process not found, what it was given still shows and the
// totals stay as they were.
func TestReadKeepsTotalsWithoutTheVMProcess(t *testing.T) {
	pinNumCPU(t, 1)
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: 12_000_000_000, InVM: true},
			{Name: "lerd-ui", MemBytes: 50_000_000, MemLimit: 48_000_000_000},
		}, nil
	}))
	pinVM(t, &vmReading{info: VMInfo{Name: "podman-machine-default", CPUs: 7}})

	resp := Read()
	if resp.VM == nil || resp.HostUsedBytes != 0 || resp.TotalMemBytes != 950_000_000 {
		t.Errorf("vm = %+v, host used = %d, total = %d, want the allocation with the totals unchanged", resp.VM, resp.HostUsedBytes, resp.TotalMemBytes)
	}
}

func pinVM(t *testing.T, v *vmReading) {
	t.Helper()
	prev := vmReaderFn
	vmReaderFn = func() *vmReading { return v }
	t.Cleanup(func() { vmReaderFn = prev })
}

// fakeVMHost is a Mac with VM processes running, each holding the disk image in opens.
type fakeVMHost struct {
	running   []vmProc
	opens     map[int]string
	image     string
	noMachine bool
	failing   map[int]bool
	machines  int
	looked    []int
}

func (h *fakeVMHost) procs(pid int) []vmProc {
	if pid == 0 {
		return h.running
	}
	for _, p := range h.running {
		if p.pid == pid {
			return []vmProc{p}
		}
	}
	return nil
}

func (h *fakeVMHost) machine() (VMInfo, string, bool) {
	h.machines++
	return VMInfo{Name: "podman-machine-default", CPUs: 4}, h.image, !h.noMachine
}

func (h *fakeVMHost) holds(pid int, image string) (bool, error) {
	h.looked = append(h.looked, pid)
	if h.failing[pid] {
		return false, errors.New("lsof timed out")
	}
	return h.opens[pid] == image, nil
}

func (h *fakeVMHost) row(name string, p vmProc) *ContainerStat {
	return &ContainerStat{Name: name, MemBytes: int64(p.pid) * 1000, CPUPercent: p.cpu}
}

// The history samples every minute, so the machine list and lsof are paid once
// and each later sample only measures the process already found.
func TestVMTracker_FindsTheVMOnceThenMeasuresOnlyIt(t *testing.T) {
	h := &fakeVMHost{
		running: []vmProc{{pid: 100, cpu: 1}, {pid: 200, cpu: 8}},
		opens:   map[int]string{100: "docker.raw", 200: "lerd.raw"},
		image:   "lerd.raw",
	}
	var tr vmTracker
	for i := 0; i < 2; i++ {
		v := tr.read(h)
		if v == nil || v.row == nil || v.row.Name != "podman-machine-default" || v.row.MemBytes != 200_000 || v.info.CPUs != 4 {
			t.Fatalf("read %d = %+v, want lerd's VM, pid 200", i+1, v)
		}
	}
	if h.machines != 1 || len(h.looked) != 2 {
		t.Errorf("listed machines %d times and opened files of %v, want once for each VM process", h.machines, h.looked)
	}
}

// A restarted VM is a new process, so it is looked up again, while a VM process
// already found to be someone else's is not opened again.
func TestVMTracker_LooksAgainOnceTheVMRestarts(t *testing.T) {
	h := &fakeVMHost{
		running: []vmProc{{pid: 100, cpu: 1}, {pid: 200, cpu: 8}},
		opens:   map[int]string{100: "docker.raw", 200: "lerd.raw"},
		image:   "lerd.raw",
	}
	var tr vmTracker
	tr.read(h)
	h.running = []vmProc{{pid: 100, cpu: 1}, {pid: 300, cpu: 2}}
	h.opens[300] = "lerd.raw"
	h.looked = nil
	v := tr.read(h)
	if v == nil || v.row == nil || v.row.MemBytes != 300_000 {
		t.Fatalf("got %+v, want the restarted VM, pid 300", v)
	}
	if h.machines != 2 || len(h.looked) != 1 || h.looked[0] != 300 {
		t.Errorf("listed machines %d times and opened files of %v, want twice and only pid 300", h.machines, h.looked)
	}
}

// With lerd's VM stopped a sample costs one ps, even beside another VM on the Mac.
func TestVMTracker_ListsNoMachineWhileLerdsVMIsStopped(t *testing.T) {
	h := &fakeVMHost{image: "lerd.raw"}
	var tr vmTracker
	if v := tr.read(h); v != nil || h.machines != 0 {
		t.Fatalf("got %+v after listing machines %d times, want nothing and no list", v, h.machines)
	}
	h.running = []vmProc{{pid: 100, cpu: 1}}
	h.opens = map[int]string{100: "docker.raw"}
	tr.read(h)
	if v := tr.read(h); v != nil || h.machines != 1 || len(h.looked) != 1 {
		t.Errorf("got %+v, listed machines %d times, opened %v, want nothing and someone else's VM checked once", v, h.machines, h.looked)
	}
}

// A failed machine list rules nothing out, so the next sample finds the VM.
func TestVMTracker_TriesAgainAfterTheMachineListFails(t *testing.T) {
	h := &fakeVMHost{
		running:   []vmProc{{pid: 200, cpu: 8}},
		opens:     map[int]string{200: "lerd.raw"},
		image:     "lerd.raw",
		noMachine: true,
	}
	var tr vmTracker
	if v := tr.read(h); v != nil {
		t.Fatalf("got %+v with no machine listed, want nothing", v)
	}
	h.noMachine = false
	if v := tr.read(h); v == nil || v.row == nil || v.row.MemBytes != 200_000 {
		t.Errorf("got %+v, want the VM once the machine lists", v)
	}
}

// A failed lsof says nothing about the process, so lerd's VM is not written off
// as someone else's and the next sample asks about it again.
func TestVMTracker_AsksAgainAfterLsofFails(t *testing.T) {
	h := &fakeVMHost{
		running: []vmProc{{pid: 200, cpu: 8}},
		opens:   map[int]string{200: "lerd.raw"},
		image:   "lerd.raw",
		failing: map[int]bool{200: true},
	}
	var tr vmTracker
	if v := tr.read(h); v != nil {
		t.Fatalf("got %+v with lsof failing, want nothing", v)
	}
	h.failing = nil
	if v := tr.read(h); v == nil || v.row == nil || v.row.MemBytes != 200_000 {
		t.Fatalf("got %+v, want the VM once lsof answers", v)
	}
	if len(h.looked) != 2 {
		t.Errorf("opened files of %v, want pid 200 asked about twice", h.looked)
	}
}

// The minute sample counts the VM the way the card does, its footprint standing in
// for the containers in it, which the history does not read on the Mac.
func TestReadHost_CountsTheTrackedVM(t *testing.T) {
	pinNumCPU(t, 1)
	prevHost := hostOnlyReaderFn
	hostOnlyReaderFn = func() ([]ContainerStat, error) {
		return []ContainerStat{{Name: "lerd-ui", MemBytes: 50_000_000, MemLimit: 48_000_000_000, CPUPercent: 1}}, nil
	}
	t.Cleanup(func() { hostOnlyReaderFn = prevHost })
	prev := vmTrackedReaderFn
	vmTrackedReaderFn = func() *vmReading {
		return &vmReading{
			info: VMInfo{Name: "podman-machine-default"},
			row:  &ContainerStat{Name: "podman-machine-default", MemBytes: 4_000_000_000, MemLimit: 48_000_000_000, CPUPercent: 8},
		}
	}
	t.Cleanup(func() { vmTrackedReaderFn = prev })

	resp := ReadHost()
	if len(resp.Containers) != 2 || resp.Containers[0].Kind != KindVM {
		t.Fatalf("rows = %+v, want lerd-ui and the VM first, of kind vm", resp.Containers)
	}
	if resp.TotalMemBytes != 4_050_000_000 || resp.HostUsedBytes != 4_050_000_000 || resp.TotalCPUPercent != 9 {
		t.Errorf("total = %d, host used = %d, cpu = %v, want lerd-ui plus the VM", resp.TotalMemBytes, resp.HostUsedBytes, resp.TotalCPUPercent)
	}
}
