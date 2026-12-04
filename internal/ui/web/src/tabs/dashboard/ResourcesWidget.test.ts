import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import ResourcesWidget from './ResourcesWidget.svelte';
import { disk, type DiskSnapshot } from '$stores/disk';
import { stats, statsLoaded, type StatsResponse, type ContainerStat } from '$stores/stats';
import { serviceIcons } from '$stores/serviceIcons';
import { workerMarks } from '$stores/workerMarks';
import { sites, type Site } from '$stores/sites';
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
});

describe('ResourcesWidget row icons', () => {
  const row = (name: string, over: Partial<ContainerStat> = {}): ContainerStat => ({
    name,
    cpu_percent: 0,
    mem_bytes: 0,
    mem_limit_bytes: 0,
    mem_percent: 0,
    ...over
  });

  beforeEach(() => {
    statsLoaded.set(true);
    disk.set(snap());
    serviceIcons.set({ mysql: '<svg data-mark="mysql"></svg>', 'stripe-mock': '<svg data-mark="stripe"></svg>' });
    workerMarks.set({ workers: { 'laravel/vite': { icon: 'vite' } }, marks: { vite: '<svg data-mark="vite"></svg>' } });
    sites.set([{ name: 'shop', framework: 'laravel', domain: 'shop.test' } as Site]);
    stats.set({
      containers: [
        row('lerd-mysql', { kind: 'service' }),
        row('lerd-vite-shop', { kind: 'worker', site: 'shop', worker: 'vite' }),
        row('lerd-vite-shop-feature-x', { kind: 'worker', site: 'shop', worker: 'vite', worktree: 'feature-x' }),
        row('lerd-stripe-shop', { kind: 'worker', site: 'shop', worker: 'stripe' }),
        row('lerd-send-mail-shop', { kind: 'worker', site: 'shop', worker: 'send-mail' }),
        row('lerd-ui', { kind: 'lerd' }),
        row('lerd-php85-fpm', { kind: 'site_runtime' }),
        row('lerd-nginx', { kind: 'lerd' }),
        row('lerd-native-php85', { kind: 'native_php' }),
        row('podman-machine-default', { kind: 'vm' }),
        row('lerd-mystery')
      ],
      total_cpu_percent: 0,
      total_mem_bytes: 0,
      host_mem_bytes: 0,
      updated_at: '',
      available: true
    } satisfies StatsResponse);
  });

  const iconOf = (container: HTMLElement, label: string) =>
    container.querySelector(`[data-resource-row="${label}"] [data-resource-icon]`);

  it('draws a service with its preset mark', () => {
    const { container } = render(ResourcesWidget);
    expect(iconOf(container, 'mysql')?.querySelector('[data-mark="mysql"]')).toBeTruthy();
  });

  // A worktree's unit carries the worktree after the site, so the worker is
  // what comes before the site, not what comes before the last hyphen.
  it('draws a worker with its mark', () => {
    const { container } = render(ResourcesWidget);
    expect(iconOf(container, 'vite-shop')?.querySelector('[data-mark="vite"]')).toBeTruthy();
    expect(iconOf(container, 'stripe-shop')?.querySelector('[data-mark="stripe"]')).toBeTruthy();
  });

  // The worktree is the one thing that tells two vite rows apart at a glance.
  it("adds a branch glyph beside a worktree worker's own mark", () => {
    const { container } = render(ResourcesWidget);
    const icon = iconOf(container, 'vite-shop-feature-x');
    expect(icon?.querySelector('[data-mark="vite"]')).toBeTruthy();
    expect(icon?.querySelector('[data-worktree]')).toBeTruthy();
    expect(iconOf(container, 'vite-shop')?.querySelector('[data-worktree]')).toBeNull();
  });

  // The icon says which worker it is, so the row names only the site it runs for.
  it('drops the worker prefix from a worker row', () => {
    const { container } = render(ResourcesWidget);
    const label = (n: string) => container.querySelector(`[data-resource-row="${n}"]`)?.textContent;
    expect(label('vite-shop')).toContain('shop');
    expect(label('vite-shop')).not.toContain('vite');
    expect(label('vite-shop-feature-x')).toContain('shop-feature-x');
    expect(label('send-mail-shop')).not.toContain('mail');
    expect(label('mysql')).toContain('mysql');
  });

  // A screen reader hears the figures too, not only the unit's name.
  it('names a row with its memory and CPU', () => {
    const { container } = render(ResourcesWidget);
    const name = container.querySelector('[data-resource-row="mysql"]')?.getAttribute('aria-label');
    expect(name).toBe('mysql, Memory 0 B, CPU 0.00%');
  });

  it('labels the memory and CPU columns', () => {
    const { container } = render(ResourcesWidget);
    const head = container.querySelector('[data-resources-head]')?.textContent ?? '';
    expect(head).toContain('Memory');
    expect(head).toContain('CPU');
  });

  // Each row opens the page that manages what it is.
  it('opens the page of what a row is on click', async () => {
    const { container } = render(ResourcesWidget);
    const click = async (n: string) => {
      (container.querySelector(`[data-resource-row="${n}"]`) as HTMLElement).click();
      await tick();
      return location.hash;
    };
    expect(await click('mysql')).toBe('#services/mysql');
    expect(await click('vite-shop-feature-x')).toBe('#sites/shop.test');
    expect(await click('php85-fpm')).toBe('#system/php-8.5');
    expect(await click('nginx')).toBe('#system/nginx');
    expect(await click('ui')).toBe('#system/lerd');
    expect(await click('native-php85')).toBe('#system/php-8.5');
    expect(await click('podman-machine-default')).toBe('#system/runtime');
    expect(container.querySelector('[data-resource-row="mystery"]')?.tagName).not.toBe('BUTTON');
  });

  // The VM is no unit of lerd's, so it gets the machine glyph rather than the cube.
  it('draws the Podman VM with its own glyph', () => {
    const { container } = render(ResourcesWidget);
    const vm = iconOf(container, 'podman-machine-default')?.querySelector('svg')?.innerHTML;
    const cube = iconOf(container, 'mystery')?.querySelector('svg')?.innerHTML;
    expect(vm).toBeTruthy();
    expect(vm).not.toBe(cube);
  });

  it('gives rows with no mark of their own a plain plate', () => {
    const { container } = render(ResourcesWidget);
    for (const label of ['ui', 'php85-fpm', 'mystery']) {
      expect(iconOf(container, label)?.querySelector('svg')).toBeTruthy();
    }
  });
});
