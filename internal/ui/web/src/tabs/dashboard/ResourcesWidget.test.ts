import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import ResourcesWidget from './ResourcesWidget.svelte';
import { disk, type DiskSnapshot } from '$stores/disk';
import { stats, statsLoaded, type StatsResponse, type ContainerStat } from '$stores/stats';
import { tick } from 'svelte';

// The widget polls both endpoints on mount; a failed fetch would reset the very
// stores the test just seeded, so only the pollers are stubbed out.
vi.mock('$stores/stats', async (orig) => ({
  ...(await orig<typeof import('$stores/stats')>()),
  startStatsPolling: () => () => {}
}));
const { runCleanup, refreshDisk } = vi.hoisted(() => ({ runCleanup: vi.fn(), refreshDisk: vi.fn() }));
vi.mock('$stores/disk', async (orig) => ({
  ...(await orig<typeof import('$stores/disk')>()),
  startDiskPolling: () => () => {},
  runCleanup,
  refreshDisk
}));

function snap(over: Partial<DiskSnapshot> = {}): DiskSnapshot {
  return {
    available: true,
    used_by_lerd_bytes: 0,
    used_images: [],
    reclaimable_bytes: 0,
    lerd_bytes: 0,
    other_bytes: 0,
    images: [],
    held_bytes: 0,
    held_count: 0,
    podman_vm_bytes: 0,
    ...over
  };
}

describe('ResourcesWidget disk block', () => {
  beforeEach(() => {
    statsLoaded.set(true);
    stats.set({
      containers: [],
      total_cpu_percent: 0,
      total_mem_bytes: 0,
      host_mem_bytes: 0,
      updated_at: '',
      available: true
    } satisfies StatsResponse);
    disk.set(snap());
  });

  // What lerd occupies is worth showing on its own: a user with nothing to
  // reclaim still wants to know the cost of the install.
  it('shows what lerd uses even when there is nothing to reclaim', () => {
    disk.set(snap({ used_by_lerd_bytes: 5 * 1024 ** 3 }));
    const { getByText, queryByRole } = render(ResourcesWidget);
    expect(getByText('Disk')).toBeTruthy();
    expect(queryByRole('button', { name: /^Clean up/ })).toBeNull();
  });

  // Memory runs two bars deep on macOS, so disk fills the space under CPU
  // instead of taking a half-empty row of its own.
  it('places disk in the CPU column', () => {
    disk.set(snap({ used_by_lerd_bytes: 5 * 1024 ** 3 }));
    const { getByText } = render(ResourcesWidget);
    const column = getByText('CPU').closest('[data-resources-col]');
    expect(column?.contains(getByText('Disk'))).toBe(true);
  });

  // Nothing to reclaim is the healthy state, and a zero next to a real number
  // reads as a problem, so the whole column goes rather than showing 0 B.
  it('hides the reclaimable figure and the button when there is nothing to reclaim', () => {
    disk.set(snap({ used_by_lerd_bytes: 5 * 1024 ** 3 }));
    const { queryByText, queryByRole } = render(ResourcesWidget);
    expect(queryByText('Reclaimable disk')).toBeNull();
    expect(queryByRole('button', { name: /^Clean up/ })).toBeNull();
  });

  it('opens the usage breakdown from the used figure', async () => {
    disk.set(
      snap({
        used_by_lerd_bytes: 900,
        used_images: [{ ref: 'lerd-php84-fpm:local', in_use: true, bytes: 900 }]
      })
    );
    const { getByText, queryByText } = render(ResourcesWidget);
    expect(queryByText('lerd-php84-fpm:local')).toBeNull();
    getByText('900 B').click();
    await tick();
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
  });

  // The held figure explains the gap between the two numbers, which only
  // matters to someone looking at the breakdown, so it lives in the dialog.
  it('keeps the held-by-running-containers line in the dialog, off the card', async () => {
    disk.set(snap({ used_by_lerd_bytes: 900, held_bytes: 215 * 1024 ** 2, held_count: 1 }));
    const { getByText, queryByText } = render(ResourcesWidget);
    expect(queryByText(/held by running containers/)).toBeNull();
    getByText('900 B').click();
    await tick();
    expect(getByText(/215 MB more held by running containers/)).toBeTruthy();
  });

  // The label sits outside the button, so the button has to say it as well.
  it('names the disk button by its label and size', () => {
    disk.set(snap({ used_by_lerd_bytes: 5 * 1024 ** 3 }));
    const { getByRole } = render(ResourcesWidget);
    expect(getByRole('button', { name: 'Disk 5.00 GB' })).toBeTruthy();
  });

  it('keeps the owner split off the card and shows it on the reclaim tab', async () => {
    disk.set(
      snap({
        used_by_lerd_bytes: 5 * 1024 ** 3,
        reclaimable_bytes: 3 * 1024 ** 3,
        lerd_bytes: 1 * 1024 ** 3,
        other_bytes: 2 * 1024 ** 3
      })
    );
    const { getByText, getByRole, queryByText } = render(ResourcesWidget);
    expect(queryByText('1.00 GB Lerd, 2.00 GB other')).toBeNull();
    getByRole('button', { name: 'Clean up 3.00 GB' }).click();
    await tick();
    expect(getByText('1.00 GB Lerd, 2.00 GB other')).toBeTruthy();
  });

  // Clean up and the disk figure open the one dialog, so what lerd holds is
  // there beside what the cleanup would take.
  it('opens the same dialog from Clean up, on the reclaim tab', async () => {
    disk.set(
      snap({
        used_by_lerd_bytes: 900,
        used_images: [{ ref: 'lerd-php84-fpm:local', in_use: true, bytes: 900 }],
        reclaimable_bytes: 300,
        lerd_bytes: 300,
        images: [{ id: 'docker.io/library/redis:7.0', desc: 'unused service image', owner: 'lerd', bytes: 300 }]
      })
    );
    const { getByText, getAllByRole, getByRole } = render(ResourcesWidget);
    getByRole('button', { name: /^Clean up/ }).click();
    await tick();
    expect(getAllByRole('dialog')).toHaveLength(1);
    expect(getByRole('tab', { name: 'Reclaim disk' }).getAttribute('aria-selected')).toBe('true');
    expect(getByText('docker.io/library/redis:7.0')).toBeTruthy();
  });

  // A reclaim refreshes the snapshot, so the dialog stays to show what is left
  // rather than closing on the user.
  it('keeps the dialog open after a reclaim, showing what is left', async () => {
    const before = snap({
      used_by_lerd_bytes: 1200,
      used_images: [
        { ref: 'lerd-php84-fpm:local', in_use: true, bytes: 900 },
        { ref: 'docker.io/library/redis:7.0', in_use: false, bytes: 300 }
      ],
      reclaimable_bytes: 300,
      lerd_bytes: 300,
      images: [{ id: 'docker.io/library/redis:7.0', desc: 'unused service image', owner: 'lerd', bytes: 300 }]
    });
    disk.set(before);
    runCleanup.mockImplementation(async () => {
      disk.set(snap({ used_by_lerd_bytes: 900, used_images: [before.used_images[0]] }));
      return { ok: true, removed: 1, reclaimedBytes: 300, refreshed: true };
    });
    const { getByText, queryByText, getAllByRole, getByRole } = render(ResourcesWidget);
    getByRole('button', { name: /^Clean up/ }).click();
    await tick();
    await fireEvent.click(getByText('Reclaim'));
    await tick();
    expect(runCleanup).toHaveBeenCalledTimes(1);
    expect(getAllByRole('dialog')).toHaveLength(1);
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
    expect(queryByText('docker.io/library/redis:7.0')).toBeNull();
    expect(queryByText('Reclaim disk')).toBeNull();
  });

  // A refresh that never landed would leave the removed images on screen as if
  // current, so the dialog says so and offers to read again instead.
  it('says the list could not be refreshed after a reclaim, and retries', async () => {
    const before = snap({
      used_by_lerd_bytes: 1200,
      used_images: [{ ref: 'lerd-php84-fpm:local', in_use: true, bytes: 900 }],
      reclaimable_bytes: 300,
      lerd_bytes: 300,
      images: [{ id: 'docker.io/library/redis:7.0', desc: 'unused service image', owner: 'lerd', bytes: 300 }]
    });
    disk.set(before);
    runCleanup.mockResolvedValue({ ok: true, removed: 1, reclaimedBytes: 300, refreshed: false });
    refreshDisk.mockImplementation(async () => {
      disk.set(snap({ used_by_lerd_bytes: 900, used_images: before.used_images }));
      return true;
    });
    const { getByText, queryByText, getByRole } = render(ResourcesWidget);
    getByRole('button', { name: /^Clean up/ }).click();
    await tick();
    await fireEvent.click(getByText('Reclaim'));
    await tick();
    expect(getByText(/could not be refreshed/)).toBeTruthy();
    expect(queryByText('docker.io/library/redis:7.0')).toBeNull();
    expect(queryByText('Reclaim')).toBeNull();
    await fireEvent.click(getByText('Retry'));
    await tick();
    expect(refreshDisk).toHaveBeenCalledTimes(1);
    expect(queryByText(/could not be refreshed/)).toBeNull();
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
  });

  it('stays hidden while the scan is unavailable', () => {
    disk.set(snap({ available: false, used_by_lerd_bytes: 5 * 1024 ** 3 }));
    const { queryByText } = render(ResourcesWidget);
    expect(queryByText('Disk')).toBeNull();
  });
});

describe('ResourcesWidget memory', () => {
  const GB = 1024 ** 3;
  function seed(over: Partial<StatsResponse>) {
    statsLoaded.set(true);
    stats.set({
      containers: [],
      total_cpu_percent: 0,
      total_mem_bytes: 0,
      host_mem_bytes: 0,
      updated_at: '',
      available: true,
      ...over
    } satisfies StatsResponse);
    disk.set(snap());
  }

  it('measures everything against the host where containers run on it', () => {
    seed({ total_mem_bytes: GB, host_mem_bytes: 32 * GB });
    const { getByText, queryByText } = render(ResourcesWidget);
    expect(getByText('3.1% of 32.00 GB')).toBeTruthy();
    expect(queryByText(/^VM /)).toBeNull();
  });

  // On macOS the containers fill the Podman VM, not the Mac, so a VM running
  // out of memory shows on its own bar instead of vanishing into the Mac's RAM.
  it('gives the VM and the host a bar each when containers run in a VM', () => {
    seed({ total_mem_bytes: 10 * GB, vm_used_bytes: 9 * GB, vm_mem_bytes: 12 * GB, host_mem_bytes: 48 * GB });
    const { getByText } = render(ResourcesWidget);
    expect(getByText('VM 9.00 GB, 75.0% of 12.00 GB')).toBeTruthy();
    expect(getByText('Host 1.00 GB, 2.1% of 48.00 GB')).toBeTruthy();
  });

  // Once the VM's own footprint is known it holds the containers, so the host
  // bar is lerd's processes plus the VM, and the card says what the VM was given.
  it('measures the host by what the VM and lerd hold of it, and names the VM', () => {
    seed({
      total_mem_bytes: 5 * GB,
      host_used_bytes: 5 * GB,
      vm_used_bytes: 2 * GB,
      vm_mem_bytes: 11 * GB,
      host_mem_bytes: 48 * GB,
      vm: { name: 'podman-machine-default', cpus: 7, memory_bytes: 12 * GB, disk_bytes: 100 * GB }
    });
    const { getByText } = render(ResourcesWidget);
    expect(getByText('Host 5.00 GB, 10.4% of 48.00 GB')).toBeTruthy();
    expect(getByText('VM 2.00 GB, 16.7% of 12.00 GB')).toBeTruthy();
    expect(getByText('Podman VM given 7 CPUs, 12.00 GB memory, 100.00 GB disk')).toBeTruthy();
  });

  // With every service asleep no container reports the VM's size, but the VM
  // still runs and still holds the Mac's memory, so its bar stays.
  it('keeps the VM bar when nothing runs in the VM', () => {
    seed({
      total_mem_bytes: 2 * GB,
      host_used_bytes: 2 * GB,
      host_mem_bytes: 48 * GB,
      vm: { name: 'podman-machine-default', cpus: 8, memory_bytes: 2 * GB, disk_bytes: 100 * GB }
    });
    const { getByText } = render(ResourcesWidget);
    expect(getByText('Host 2.00 GB, 4.2% of 48.00 GB')).toBeTruthy();
    expect(getByText('VM 0 B, 0.0% of 2.00 GB')).toBeTruthy();
  });

  // The VM's size is set on System > Runtime, so its bar is the way there.
  it('links the VM bar to where the VM is sized', async () => {
    seed({ total_mem_bytes: 10 * GB, vm_used_bytes: 9 * GB, vm_mem_bytes: 12 * GB, host_mem_bytes: 48 * GB });
    const { getByRole } = render(ResourcesWidget);
    await fireEvent.click(getByRole('button', { name: 'VM 9.00 GB, 75.0% of 12.00 GB' }));
    expect(location.hash).toBe('#system/runtime');
  });

  const row = (name: string, over: Partial<ContainerStat> = {}): ContainerStat => ({
    name,
    cpu_percent: 0,
    mem_bytes: 0,
    mem_limit_bytes: 0,
    mem_percent: 0,
    ...over
  });
  const segments = (bar: Element) =>
    [...bar.querySelectorAll('[data-memory-segment]')].map((s) => [s.getAttribute('data-memory-segment'), (s as HTMLElement).style.width]);

  // One bar says how full memory is; its segments say what fills it.
  it('splits the host bar by the kinds that fill it', () => {
    seed({
      host_mem_bytes: 10 * GB,
      total_mem_bytes: 4 * GB,
      containers: [
        row('lerd-mysql', { kind: 'service', mem_bytes: 2 * GB }),
        row('lerd-php85-fpm', { kind: 'site_runtime', mem_bytes: GB }),
        row('lerd-ui', { kind: 'lerd', mem_bytes: GB })
      ]
    });
    const { container } = render(ResourcesWidget);
    const bars = container.querySelectorAll('[data-memory-bar]');
    expect(bars.length).toBe(1);
    expect(segments(bars[0])).toEqual([
      ['services', '20%'],
      ['sites', '10%'],
      ['lerd', '10%']
    ]);
  });

  // A nearly full pool fills the track exactly: space added between segments
  // would push the last one past the edge and hide it, tooltip and all.
  it('draws the separators inside the segments rather than between them', () => {
    seed({
      host_mem_bytes: 10 * GB,
      total_mem_bytes: 10 * GB,
      containers: [
        row('lerd-mysql', { kind: 'service', mem_bytes: 9 * GB }),
        row('lerd-ui', { kind: 'lerd', mem_bytes: GB / 2 }),
        row('lerd-mystery', { mem_bytes: GB / 2 })
      ]
    });
    const { container } = render(ResourcesWidget);
    const bar = container.querySelector('[data-memory-bar]')!;
    expect(bar.className).not.toMatch(/\bgap-/);
    const segs = [...bar.querySelectorAll<HTMLElement>('[data-memory-segment]')];
    expect(segs.map((s) => s.className.includes('shrink-0'))).toEqual([false, false, false]);
    expect(segs.map((s) => s.className.includes('border-l-2'))).toEqual([false, true, true]);
    expect(segs.reduce((sum, s) => sum + parseFloat(s.style.width), 0)).toBe(100);
  });

  // The caption counts an orphan, so the bar has to as well, or a large orphan
  // leaves it near empty beside a caption reporting real use.
  it('fills the bar with orphaned memory too, in grey', () => {
    seed({
      host_mem_bytes: 10 * GB,
      total_mem_bytes: 3 * GB,
      containers: [
        row('lerd-mysql', { kind: 'service', mem_bytes: GB }),
        row('lerd-ghost', { kind: 'orphaned', orphaned: true, mem_bytes: 2 * GB })
      ]
    });
    const { container } = render(ResourcesWidget);
    expect(segments(container.querySelector('[data-memory-bar]')!)).toEqual([
      ['services', '10%'],
      ['other', '20%']
    ]);
    expect(container.querySelector('[data-resource-kind="other"]')).toBeNull();
  });

  // A kind far smaller than the bar would be all separator and read as a gap,
  // so every segment keeps room for its colour beyond the separator.
  it('keeps a sliver wide enough to show its colour', () => {
    seed({
      host_mem_bytes: 48 * GB,
      total_mem_bytes: 2 * GB,
      containers: [
        row('lerd-mysql', { kind: 'service', mem_bytes: 2 * GB }),
        row('lerd-ui', { kind: 'lerd', mem_bytes: GB / 100 })
      ]
    });
    const { container } = render(ResourcesWidget);
    const segs = [...container.querySelectorAll<HTMLElement>('[data-memory-segment]')];
    expect(segs.map((s) => s.className.match(/\bmin-w-\S+/)?.[0])).toEqual(['min-w-1', 'min-w-1.5']);
  });

  // The containers fill the VM. The Mac holds the VM, whose footprint holds
  // those containers, so its bar splits the same way as the kinds below it.
  it('splits the VM bar by its containers and the host bar the way the kinds add up', () => {
    seed({
      vm_mem_bytes: 10 * GB,
      vm_used_bytes: 3 * GB,
      host_mem_bytes: 40 * GB,
      host_used_bytes: 8 * GB,
      containers: [
        row('lerd-mysql', { kind: 'service', mem_bytes: 2 * GB, in_vm: true }),
        row('lerd-nginx', { kind: 'lerd', mem_bytes: GB, in_vm: true }),
        row('podman-machine-default', { kind: 'vm', mem_bytes: 4 * GB }),
        row('lerd-native-php85', { kind: 'native_php', mem_bytes: 4 * GB })
      ]
    });
    const { container } = render(ResourcesWidget);
    const [host, vm] = container.querySelectorAll('[data-memory-bar]');
    expect(segments(vm)).toEqual([
      ['services', '20%'],
      ['lerd', '10%']
    ]);
    expect(segments(host)).toEqual([
      ['services', '5%'],
      ['sites', '10%'],
      ['lerd', '2.5%'],
      ['vm', '2.5%']
    ]);
  });
});

describe('ResourcesWidget kinds', () => {
  const row = (name: string, over: Partial<ContainerStat>): ContainerStat => ({
    name,
    cpu_percent: 0,
    mem_bytes: 0,
    mem_limit_bytes: 0,
    mem_percent: 0,
    ...over
  });
  const listed = (root: ParentNode) =>
    [...root.querySelectorAll('[data-resources-list] [data-resource-row]')].map((r) => r.getAttribute('data-resource-row'));
  const kindRow = (root: ParentNode, kind: string) => root.querySelector(`[data-resource-kind="${kind}"]`)?.textContent?.replace(/\s+/g, ' ').trim();

  const containers = [
    row('lerd-mysql', { kind: 'service', mem_bytes: 300, cpu_percent: 1 }),
    row('lerd-redis', { kind: 'service', mem_bytes: 100, cpu_percent: 3 }),
    row('lerd-php85-fpm', { kind: 'site_runtime', mem_bytes: 200, cpu_percent: 2 }),
    row('lerd-ui', { kind: 'lerd', mem_bytes: 50, cpu_percent: 0.5 }),
    row('lerd-ghost', { kind: 'orphaned', orphaned: true, mem_bytes: 900 })
  ];
  function seed(rows = containers) {
    statsLoaded.set(true);
    disk.set(snap());
    stats.set({ containers: rows, total_cpu_percent: 0, total_mem_bytes: 0, host_mem_bytes: 0, updated_at: '', available: true });
  }

  // The card lists kinds rather than containers, so it stays the same size however many run.
  it('lists each kind with its memory, CPU and how many it holds', () => {
    seed();
    const { container } = render(ResourcesWidget);
    expect([...container.querySelectorAll('[data-resource-kind]')].map((k) => k.getAttribute('data-resource-kind'))).toEqual(['services', 'sites', 'lerd']);
    expect(kindRow(container, 'services')).toBe('Services 2 400 B 4.00%');
    expect(kindRow(container, 'sites')).toBe('Sites 1 200 B 2.00%');
    expect(container.querySelector('[data-resource-row="mysql"]')).toBeNull();
  });

  it('labels the memory and CPU columns', () => {
    seed();
    const { container } = render(ResourcesWidget);
    const head = container.querySelector('[data-resources-head]')?.textContent ?? '';
    expect(head).toContain('Memory');
    expect(head).toContain('CPU');
  });

  it('opens every container from show all, heaviest first', async () => {
    seed();
    const { getByText } = render(ResourcesWidget);
    await fireEvent.click(getByText('Show all 4'));
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(listed(dialog)).toEqual(['mysql', 'php85-fpm', 'redis', 'ui']);
  });

  it('ranks the full list by CPU instead when asked', async () => {
    seed();
    const { getByText } = render(ResourcesWidget);
    await fireEvent.click(getByText('Show all 4'));
    const dialog = document.querySelector('[role="dialog"]')!;
    const cpu = dialog.querySelector('[data-resources-sort="cpu"]') as HTMLElement;
    await fireEvent.click(cpu);
    expect(cpu.getAttribute('aria-pressed')).toBe('true');
    expect(listed(dialog)).toEqual(['redis', 'php85-fpm', 'mysql', 'ui']);
  });

  // A kind's row is the way to the containers it adds up, the heavy one included.
  it('opens the full list on a kind, and its filter widens it again', async () => {
    seed();
    const { container, getByRole } = render(ResourcesWidget);
    await fireEvent.click(container.querySelector('[data-resource-kind="services"]')!);
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(listed(dialog)).toEqual(['mysql', 'redis']);
    await fireEvent.click(getByRole('button', { name: 'All' }));
    expect(listed(dialog)).toEqual(['mysql', 'php85-fpm', 'redis', 'ui']);
  });

  // Picking a row in the full list goes to its page, so the list gets out of the way.
  it('closes the full list once a row is picked', async () => {
    seed();
    const { getByText } = render(ResourcesWidget);
    await fireEvent.click(getByText('Show all 4'));
    await fireEvent.click(document.querySelector('[role="dialog"] [data-resource-row="redis"]')!);
    expect(location.hash).toBe('#services/redis');
    await tick();
    expect(document.querySelector('[role="dialog"] [data-resource-row="redis"]')).toBeNull();
  });

  it('explains that the VM counts only what it holds beyond its containers', () => {
    seed([row('lerd-mysql', { kind: 'service', mem_bytes: 300, in_vm: true }), row('podman-machine-default', { kind: 'vm', mem_bytes: 1000 })]);
    const { container } = render(ResourcesWidget);
    expect(kindRow(container, 'vm')).toBe('VM overhead 1 700 B 0.00%');
  });
});
