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

import PhpDetail from './PhpDetail.svelte';
import { sites } from '$stores/sites';

function setStatus(fpm: Record<string, unknown> = {}) {
  statusStore.set({
    php_default: '8.4',
    php_fpms: [
      { version: '8.4', patch: '8.4.12', running: false, xdebug_enabled: false, ...fpm }
    ]
  });
}

describe('PhpDetail', () => {
  beforeEach(() => {
    setStatus();
    sites.set([]);
  });

  // The selected version's row already lists its sites, so the strip does not repeat them.
  it('leaves the sites to the version row', () => {
    sites.set([{ domain: 'acme.test', php_version: '8.4' }]);
    render(PhpDetail, { props: { version: '8.4' } });
    expect(screen.queryByLabelText(/sites?$/)).not.toBeInTheDocument();
  });

  it('leaves the version, default star and status pill to the card', () => {
    render(PhpDetail, { props: { version: '8.4' } });
    expect(screen.queryByText(/PHP 8\.4\.12/)).not.toBeInTheDocument();
    expect(screen.queryByText('Stopped')).not.toBeInTheDocument();
  });

  // Xdebug and the version menu sit on the selected version's row instead.
  it('leaves Xdebug and the version menu to the version row', () => {
    const { container } = render(PhpDetail, { props: { version: '8.4' } });
    expect(screen.queryByText('Xdebug')).not.toBeInTheDocument();
    expect(container.querySelector('[data-testid="button-menu-toggle"]')).toBeNull();
  });

  // Those ports are published on the FPM container's quadlet. A host pool
  // listens on the port its version owns and there is nothing to map, so the
  // tab would offer a setting that changes nothing.
  it('hides the ports tab on the native runtime', async () => {
    phpRuntimeStore.set('native');
    render(PhpDetail, { props: { version: '8.4' } });
    await tick();
    expect(screen.queryByText('Ports')).toBeNull();
    phpRuntimeStore.set('container');
  });

  it('keeps the ports tab on the container runtime', async () => {
    phpRuntimeStore.set('container');
    render(PhpDetail, { props: { version: '8.4' } });
    await tick();
    expect(screen.queryByText('Ports')).not.toBeNull();
  });

});
