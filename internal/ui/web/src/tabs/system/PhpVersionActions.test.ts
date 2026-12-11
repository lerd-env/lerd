import { render, screen } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import { readable, writable } from 'svelte/store';
import { tick } from 'svelte';
import { vi } from 'vitest';

const phpRuntimeStore = vi.hoisted(() => {
  // Plain store object for the same reason statusStore is one: the import
  // cannot be awaited inside a hoisted factory.
  let value = 'container';
  const subs = new Set<(v: string) => void>();
  return {
    subscribe(fn: (v: string) => void) {
      fn(value);
      subs.add(fn);
      return () => subs.delete(fn);
    },
    set(v: string) {
      value = v;
      subs.forEach((fn) => fn(value));
    }
  };
});
const statusStore = vi.hoisted(() => {
  // Plain store object rather than svelte/store: the import cannot be awaited
  // in a hoisted block, and PhpDetail only ever subscribes.
  let value: Record<string, unknown> = {};
  const subs = new Set<(v: Record<string, unknown>) => void>();
  return {
    set(next: Record<string, unknown>) {
      value = next;
      subs.forEach((fn) => fn(value));
    },
    subscribe(fn: (v: Record<string, unknown>) => void) {
      subs.add(fn);
      fn(value);
      return () => subs.delete(fn);
    }
  };
});

vi.mock('$stores/status', async (orig) => {
  const actual = (await orig()) as object;
  return { ...actual, status: statusStore, loadStatus: vi.fn() };
});
vi.mock('$stores/phpRuntime', async (orig) => {
  const actual = (await orig()) as object;
  return { ...actual, phpRuntime: phpRuntimeStore, loadPHPRuntime: vi.fn() };
});
vi.mock('$stores/sites', async (orig) => {
  const actual = (await orig()) as object;
  return { ...actual, sites: writable([]), sitesByPhp: readable(new Map()) };
});

import PhpVersionActions from './PhpVersionActions.svelte';
import { sites } from '$stores/sites';

function setStatus(fpm: Record<string, unknown> = {}) {
  statusStore.set({
    php_default: '8.4',
    php_fpms: [
      { version: '8.4', patch: '8.4.12', running: false, xdebug_enabled: false, ...fpm }
    ]
  });
}

function openMenu(container: HTMLElement) {
  const toggle = container.querySelector<HTMLButtonElement>('[data-testid="button-menu-toggle"]');
  expect(toggle).not.toBeNull();
  toggle!.click();
  return tick();
}

describe('PhpVersionActions', () => {
  beforeEach(() => {
    setStatus();
    sites.set([]);
  });

  it('toggles Xdebug for the version', () => {
    render(PhpVersionActions, { props: { version: '8.4' } });
    expect(screen.getByText('Xdebug').closest('button')).toHaveAttribute('aria-pressed', 'false');
  });

  it('opens the Xdebug mode menu as a fixed layer and closes it on scroll', async () => {
    setStatus({ xdebug_enabled: true });
    render(PhpVersionActions, { props: { version: '8.4' } });
    screen.getByTitle('Xdebug mode').click();
    await tick();
    const menu = screen.getByRole('menu');
    expect(menu.className).toContain('fixed');
    expect(menu.style.top).not.toBe('');
    document.body.dispatchEvent(new Event('scroll'));
    await tick();
    expect(screen.queryByRole('menu')).toBeNull();
  });

  // A rebuild with nothing to pick up is a slow no-op, so it waits in the menu
  // rather than sitting in the button next to Xdebug inviting a click.
  it('keeps rebuild in the menu until the base has moved', async () => {
    const { container } = render(PhpVersionActions, { props: { version: '8.4' } });
    expect(screen.queryByText('Rebuild image')).not.toBeInTheDocument();

    await openMenu(container);
    expect(screen.getByText('Rebuild image')).toBeInTheDocument();
  });

  it('promotes rebuild to the button once the base is republished', () => {
    setStatus({ update_available: true });
    render(PhpVersionActions, { props: { version: '8.4' } });
    expect(screen.getByText('Rebuild on the new base')).toBeInTheDocument();
  });

  // The shell is the one action worth a click on a version that is just sitting
  // there, so it leads the group rather than waiting in the menu.
  it('offers a shell in the container, and only while it is running', async () => {
    render(PhpVersionActions, { props: { version: '8.4' } });
    expect(screen.getByText('Terminal').closest('button')).toBeDisabled();

    setStatus({ running: true });
    await tick();
    expect(screen.getByText('Terminal').closest('button')).not.toBeDisabled();
  });

  // The page header's check reads the pins past their cache, so the native
  // update only shows once there is a newer build to take.
  it('offers the native update only once a newer build is published', async () => {
    phpRuntimeStore.set('native');
    render(PhpVersionActions, { props: { version: '8.4' } });
    await tick();
    expect(screen.queryByText('Update build')).toBeNull();

    setStatus({ update_available: true });
    await tick();
    expect(screen.getByText('Update build')).toBeInTheDocument();
    phpRuntimeStore.set('container');
  });

  // A build from before lerd stamped its patch cannot be compared with the pins,
  // so its update stays offered rather than becoming unreachable.
  it('offers the native update on a build with no recorded patch', async () => {
    phpRuntimeStore.set('native');
    setStatus({ patch: '' });
    render(PhpVersionActions, { props: { version: '8.4' } });
    await tick();
    expect(screen.getByText('Update build')).toBeInTheDocument();
    phpRuntimeStore.set('container');
  });
});
