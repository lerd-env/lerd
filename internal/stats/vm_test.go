package stats

import "testing"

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
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: vm, CPUPercent: 5, inVM: true},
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
			{Name: "lerd-mysql", MemBytes: 900_000_000, MemLimit: 12_000_000_000, inVM: true},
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
