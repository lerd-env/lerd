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
vi.mock('$stores/disk', async (orig) => ({
  ...(await orig<typeof import('$stores/disk')>()),
  startDiskPolling: () => () => {}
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
    const { getByText, queryByText } = render(ResourcesWidget);
    expect(getByText('Disk')).toBeTruthy();
    expect(queryByText('Clean up')).toBeNull();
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
    const { queryByText } = render(ResourcesWidget);
    expect(queryByText('Reclaimable disk')).toBeNull();
    expect(queryByText('Clean up')).toBeNull();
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

  it('offers the button and the owner split once both sides have something', () => {
    disk.set(
      snap({
        used_by_lerd_bytes: 5 * 1024 ** 3,
        reclaimable_bytes: 3 * 1024 ** 3,
        lerd_bytes: 1 * 1024 ** 3,
        other_bytes: 2 * 1024 ** 3
      })
    );
    const { getByText } = render(ResourcesWidget);
    expect(getByText('Clean up')).toBeTruthy();
    expect(getByText('1.00 GB lerd, 2.00 GB other')).toBeTruthy();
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
      vm_mem_bytes: 12 * GB,
      host_mem_bytes: 48 * GB,
      vm: { name: 'podman-machine-default', cpus: 7, memory_bytes: 12 * GB, disk_bytes: 100 * GB }
    });
    const { getByText } = render(ResourcesWidget);
    expect(getByText('Host 5.00 GB, 10.4% of 48.00 GB')).toBeTruthy();
    expect(getByText('Podman VM given 7 CPUs, 12.00 GB memory, 100.00 GB disk')).toBeTruthy();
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
    const legend = container.querySelector('[data-memory-legend]')?.textContent?.replace(/\s+/g, ' ');
    expect(legend).toContain('Services 2.00 GB');
    expect(legend).toContain('Sites 1.00 GB');
    expect(legend).toContain('lerd 1.00 GB');
  });

  // The containers fill the VM, and the Mac holds the VM itself plus lerd's own processes.
  it('splits the VM bar by its containers and the host bar by what runs on the Mac', () => {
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
    const [vm, host] = container.querySelectorAll('[data-memory-bar]');
    expect(segments(vm)).toEqual([
      ['services', '20%'],
      ['lerd', '10%']
    ]);
    expect(segments(host)).toEqual([
      ['sites', '10%'],
      ['vm', '10%']
    ]);
  });
});

describe('ResourcesWidget top list', () => {
  const row = (name: string, mem: number, cpu: number): ContainerStat => ({
    name,
    cpu_percent: cpu,
    mem_bytes: mem,
    mem_limit_bytes: 0,
    mem_percent: 0,
    kind: 'service'
  });
  const listed = (root: ParentNode) =>
    [...root.querySelectorAll('[data-resources-list] [data-resource-row]')].map((r) => r.getAttribute('data-resource-row'));

  function seed(containers: ContainerStat[]) {
    statsLoaded.set(true);
    disk.set(snap());
    stats.set({ containers, total_cpu_percent: 0, total_mem_bytes: 0, host_mem_bytes: 0, updated_at: '', available: true });
  }

  const seven = [
    row('lerd-a', 700, 1),
    row('lerd-b', 600, 2),
    row('lerd-c', 500, 3),
    row('lerd-d', 400, 4),
    row('lerd-e', 300, 5),
    row('lerd-f', 200, 6),
    row('lerd-g', 100, 7)
  ];

  // The card never scrolls: it shows the heaviest five and leaves the rest to the full list.
  it('shows the five heaviest by memory', () => {
    seed(seven);
    const { container } = render(ResourcesWidget);
    expect(listed(container)).toEqual(['a', 'b', 'c', 'd', 'e']);
  });

  it('ranks by CPU instead when asked', async () => {
    seed(seven);
    const { container } = render(ResourcesWidget);
    const cpu = container.querySelector('[data-resources-sort="cpu"]') as HTMLElement;
    expect(cpu.getAttribute('aria-pressed')).toBe('false');
    await fireEvent.click(cpu);
    expect(cpu.getAttribute('aria-pressed')).toBe('true');
    expect(listed(container)).toEqual(['g', 'f', 'e', 'd', 'c']);
  });

  it('opens every row from show all, in the same order', async () => {
    seed(seven);
    const { container, getByText } = render(ResourcesWidget);
    await fireEvent.click(getByText('Show all 7'));
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(listed(dialog)).toEqual(['a', 'b', 'c', 'd', 'e', 'f', 'g']);
    expect(container.querySelector('[data-resources-all]')).toBeTruthy();
  });

  // Picking a row in the full list goes to its page, so the list gets out of the way.
  it('closes the full list once a row is picked', async () => {
    seed(seven);
    const { getByText } = render(ResourcesWidget);
    await fireEvent.click(getByText('Show all 7'));
    const dialog = document.querySelector('[role="dialog"]')!;
    await fireEvent.click(dialog.querySelector('[data-resource-row="g"]')!);
    expect(location.hash).toBe('#services/g');
    await tick();
    expect(document.querySelector('[role="dialog"] [data-resource-row="g"]')).toBeNull();
  });

  it('labels the memory and CPU columns', () => {
    seed(seven);
    const { container } = render(ResourcesWidget);
    const head = container.querySelector('[data-resources-head]')?.textContent ?? '';
    expect(head).toContain('Memory');
    expect(head).toContain('CPU');
  });

  it('offers no full list when everything already fits', () => {
    seed(seven.slice(0, 5));
    const { container } = render(ResourcesWidget);
    expect(container.querySelector('[data-resources-all]')).toBeNull();
  });
});

