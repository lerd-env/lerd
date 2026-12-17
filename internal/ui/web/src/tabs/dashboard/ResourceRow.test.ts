import { render } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import { tick } from 'svelte';
import ResourceRow from './ResourceRow.svelte';
import type { ContainerStat } from '$stores/stats';
import { serviceIcons } from '$stores/serviceIcons';
import { workerMarks } from '$stores/workerMarks';
import { sites, type Site } from '$stores/sites';

describe('ResourceRow', () => {
  const row = (name: string, over: Partial<ContainerStat> = {}): ContainerStat => ({
    name,
    cpu_percent: 0,
    mem_bytes: 0,
    mem_limit_bytes: 0,
    mem_percent: 0,
    ...over
  });

  beforeEach(() => {
    serviceIcons.set({ mysql: '<svg data-mark="mysql"></svg>', 'stripe-mock': '<svg data-mark="stripe"></svg>' });
    workerMarks.set({ workers: { 'laravel/vite': { icon: 'vite' } }, marks: { vite: '<svg data-mark="vite"></svg>' } });
    sites.set([{ name: 'shop', framework: 'laravel', domain: 'shop.test' } as Site]);
  });

  const ROWS = [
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
  ];
  // Each row on its own, the way the card and the full list draw them.
  function renderAll() {
    for (const c of ROWS) render(ResourceRow, { c });
    return { container: document.body };
  }

  const iconOf = (container: HTMLElement, label: string) =>
    container.querySelector(`[data-resource-row="${label}"] [data-resource-icon]`);

  it('draws a service with its preset mark', () => {
    const { container } = renderAll();
    expect(iconOf(container, 'mysql')?.querySelector('[data-mark="mysql"]')).toBeTruthy();
  });

  // A worktree's unit carries the worktree after the site, so the worker is
  // what comes before the site, not what comes before the last hyphen.
  it('draws a worker with its mark', () => {
    const { container } = renderAll();
    expect(iconOf(container, 'vite-shop')?.querySelector('[data-mark="vite"]')).toBeTruthy();
    expect(iconOf(container, 'stripe-shop')?.querySelector('[data-mark="stripe"]')).toBeTruthy();
  });

  // The worktree is the one thing that tells two vite rows apart at a glance.
  it("adds a branch glyph beside a worktree worker's own mark", () => {
    const { container } = renderAll();
    const icon = iconOf(container, 'vite-shop-feature-x');
    expect(icon?.querySelector('[data-mark="vite"]')).toBeTruthy();
    expect(icon?.querySelector('[data-worktree]')).toBeTruthy();
    expect(iconOf(container, 'vite-shop')?.querySelector('[data-worktree]')).toBeNull();
  });

  // The icon says which worker it is, so the row names only the site it runs for.
  it('drops the worker prefix from a worker row', () => {
    const { container } = renderAll();
    const label = (n: string) => container.querySelector(`[data-resource-row="${n}"]`)?.textContent;
    expect(label('vite-shop')).toContain('shop');
    expect(label('vite-shop')).not.toContain('vite');
    expect(label('vite-shop-feature-x')).toContain('shop-feature-x');
    expect(label('send-mail-shop')).not.toContain('mail');
    expect(label('mysql')).toContain('mysql');
  });

  // An instance runs the same workers as its app, so its rows name the instance too.
  it("names an instance's worker apart from the app's own", () => {
    const label = (c: ContainerStat) => render(ResourceRow, { c }).container.querySelector('[data-resource-row]')?.textContent?.trim();
    expect(label(row('lerd-queue-shop-staging', { kind: 'worker', site: 'shop', worker: 'queue', instance: 'staging' }))).toMatch(/^shop-staging /);
  });

  // Under its site's header the site is already named, so a worker row names the worker.
  it('names the worker when listed under its site', () => {
    const label = (c: ContainerStat) => render(ResourceRow, { c, underSite: true }).container.querySelector('[data-resource-row]')?.textContent?.trim();
    expect(label(row('lerd-vite-shop', { kind: 'worker', site: 'shop', worker: 'vite' }))).toBe('vite 0 B 0.00%');
    expect(label(row('lerd-vite-shop-feature-x', { kind: 'worker', site: 'shop', worker: 'vite', worktree: 'feature-x' }))).toMatch(/^vite \(feature-x\) /);
    expect(label(row('lerd-queue-shop-staging', { kind: 'worker', site: 'shop', worker: 'queue', instance: 'staging' }))).toMatch(/^queue \(staging\) /);
    expect(label(row('lerd-fp-shop', { kind: 'site_runtime', site: 'shop' }))).toMatch(/^fp-shop /);
  });

  // A screen reader hears the figures too, not only the unit's name.
  it('names a row with its memory and CPU', () => {
    const { container } = renderAll();
    const name = container.querySelector('[data-resource-row="mysql"]')?.getAttribute('aria-label');
    expect(name).toBe('mysql, Memory 0 B, CPU 0.00%');
  });

  // Each row opens the page that manages what it is.
  it('opens the page of what a row is on click', async () => {
    const { container } = renderAll();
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
    const { container } = renderAll();
    const vm = iconOf(container, 'podman-machine-default')?.querySelector('svg')?.innerHTML;
    const cube = iconOf(container, 'mystery')?.querySelector('svg')?.innerHTML;
    expect(vm).toBeTruthy();
    expect(vm).not.toBe(cube);
  });

  it('gives rows with no mark of their own a plain plate', () => {
    const { container } = renderAll();
    for (const label of ['ui', 'php85-fpm', 'mystery']) {
      expect(iconOf(container, label)?.querySelector('svg')).toBeTruthy();
    }
  });

  // An orphan is listed but has no page to open; its trash button is the only action.
  it('stays a plain row when not linked', () => {
    const { container } = render(ResourceRow, { c: row('lerd-phpmyadmin', { kind: 'orphaned' }), linked: false });
    expect(container.querySelector('[data-resource-row="phpmyadmin"]')?.tagName).not.toBe('BUTTON');
  });
});
