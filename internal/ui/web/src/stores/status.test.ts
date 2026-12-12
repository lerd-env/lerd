import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { get } from 'svelte/store';

describe('status store', () => {
  const realFetch = globalThis.fetch;

  beforeEach(() => {
    vi.resetModules();
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  it('loads status from /api/status', async () => {
    globalThis.fetch = vi.fn(async () =>
      new Response(
        JSON.stringify({
          dns: { ok: true, enabled: true, tld: 'test' },
          nginx: { running: true },
          php_fpms: [{ version: '8.5', running: true, xdebug_enabled: false }],
          php_default: '8.5',
          node_default: '22',
          node_managed_by_lerd: true,
          watcher_running: true
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      )
    ) as unknown as typeof fetch;

    const { status, loadStatus, statusLoaded } = await import('./status');
    await loadStatus();
    expect(get(statusLoaded)).toBe(true);
    expect(get(status).dns.ok).toBe(true);
    expect(get(status).php_default).toBe('8.5');
  });

  // A VPN-degraded resolver is not an outage, so it never names DNS as down.
  it('coreDown names only the components that are really down', async () => {
    const { status, statusLoaded, coreDown } = await import('./status');
    expect(get(coreDown)).toEqual([]);
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: false, status: 'degraded', enabled: true, tld: 'test' },
      nginx: { running: false },
      watcher_running: true
    }));
    expect(get(coreDown)).toEqual(['Nginx']);
    status.update((s) => ({ ...s, dns: { ...s.dns, status: 'down' }, watcher_running: false }));
    expect(get(coreDown)).toEqual(['DNS', 'Nginx', 'Watcher']);
  });

  // lerd stops a PHP version no site uses, so that one being down is not lerd
  // being down: counting it made the dashboard start lerd on every page load.
  it('allCoreRunning ignores a PHP version lerd stopped as unused', async () => {
    const { status, allCoreRunning } = await import('./status');
    status.update((s) => ({
      ...s,
      dns: { ok: true, status: 'ok', enabled: true, tld: 'test' },
      nginx: { running: true },
      php_fpms: [
        { version: '8.5', running: true, xdebug_enabled: false },
        { version: '8.6', running: false, xdebug_enabled: false }
      ],
      watcher_running: true
    }));
    expect(get(allCoreRunning)).toBe(true);
    status.update((s) => ({ ...s, nginx: { running: false } }));
    expect(get(allCoreRunning)).toBe(false);
  });

  it('lerdStatusColor is gray before load', async () => {
    const { lerdStatusColor } = await import('./status');
    expect(get(lerdStatusColor)).toBe('gray');
  });

  it('lerdStatusColor is red when core is broken', async () => {
    const { status, statusLoaded, lerdStatusColor } = await import('./status');
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: false, enabled: true, tld: 'test' },
      nginx: { running: true },
      watcher_running: true
    }));
    expect(get(lerdStatusColor)).toBe('red');
  });

  it('lerdStatusColor stays green when an update is available', async () => {
    const { status, statusLoaded, lerdStatusColor } = await import('./status');
    const { version } = await import('./version');
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: true, enabled: true, tld: 'test' },
      nginx: { running: true },
      watcher_running: true
    }));
    version.update((v) => ({ ...v, hasUpdate: true }));
    expect(get(lerdStatusColor)).toBe('green');
  });

  it('lerdStatusColor is green when healthy', async () => {
    const { status, statusLoaded, lerdStatusColor } = await import('./status');
    const { version } = await import('./version');
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: true, enabled: true, tld: 'test' },
      nginx: { running: true },
      watcher_running: true
    }));
    version.update((v) => ({ ...v, hasUpdate: false }));
    expect(get(lerdStatusColor)).toBe('green');
  });

  it('lerdStatusColor is yellow when DNS is degraded, not red', async () => {
    const { status, statusLoaded, lerdStatusColor } = await import('./status');
    const { version } = await import('./version');
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: false, status: 'degraded', vpn: true, enabled: true, tld: 'test' },
      nginx: { running: true },
      watcher_running: true
    }));
    version.update((v) => ({ ...v, hasUpdate: false }));
    expect(get(lerdStatusColor)).toBe('yellow');
  });

  it('lerdStatusColor is red when DNS is down', async () => {
    const { status, statusLoaded, lerdStatusColor } = await import('./status');
    statusLoaded.set(true);
    status.update((s) => ({
      ...s,
      dns: { ok: false, status: 'down', vpn: false, enabled: true, tld: 'test' },
      nginx: { running: true },
      watcher_running: true
    }));
    expect(get(lerdStatusColor)).toBe('red');
  });

  it('dnsState reads the status field and falls back to ok for old payloads', async () => {
    const { dnsState } = await import('./status');
    const base = { nginx: { running: true }, php_fpms: [], php_default: '', node_default: '', node_managed_by_lerd: true, node_manager: 'fnm' as const, nvm_available: false, bun_available: false, bun_version: '', using_system_bun: false, watcher_running: true, frankenphp_php_versions: [], home: '' };
    expect(dnsState({ ...base, dns: { ok: false, status: 'degraded', enabled: true, tld: 'test' } })).toBe('degraded');
    expect(dnsState({ ...base, dns: { ok: false, status: 'down', enabled: true, tld: 'test' } })).toBe('down');
    expect(dnsState({ ...base, dns: { ok: true, enabled: true, tld: 'test' } })).toBe('ok');
    expect(dnsState({ ...base, dns: { ok: false, enabled: true, tld: 'test' } })).toBe('down');
    expect(dnsState({ ...base, dns: { ok: false, enabled: false, tld: 'test' } })).toBe('ok');
  });
});

describe('server restart reload', () => {
  beforeEach(() => {
    vi.resetModules();
  });

  it('reloads once the server reports a different instance', async () => {
    const reload = vi.fn();
    const { applyStatus } = await import('./status');

    applyStatus({ instance: 'first' }, reload);
    expect(reload).not.toHaveBeenCalled();

    applyStatus({ instance: 'first' }, reload);
    expect(reload).not.toHaveBeenCalled();

    applyStatus({ instance: 'second' }, reload);
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('posts one tool update and carries the refusal back to the caller', async () => {
    const fetchMock = vi.fn(
      async (_input: RequestInfo | URL, _init?: RequestInit) =>
        new Response(JSON.stringify({ ok: false, error: 'checksum mismatch' }))
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    const { updateTool } = await import('./status');

    const res = await updateTool('composer');

    expect(String(fetchMock.mock.calls[0][0])).toContain('/api/tools/composer/update');
    expect(fetchMock.mock.calls[0][1]?.method).toBe('POST');
    expect(res).toEqual({ ok: false, error: 'checksum mismatch' });
  });

  // http.Error answers in plain text, so the envelope decode has to cope with a
  // body that is not JSON rather than surface a parse error as the tool's fault.
  it('reads a plain-text refusal as an error', async () => {
    globalThis.fetch = vi.fn(async () => new Response('method not allowed', { status: 405 })) as unknown as typeof fetch;
    const { updateTool } = await import('./status');

    expect(await updateTool('composer')).toEqual({ ok: false, error: 'method not allowed' });
  });

  it('ignores a payload with no instance, so an older server never loops', async () => {
    const reload = vi.fn();
    const { applyStatus } = await import('./status');

    applyStatus({ instance: 'first' }, reload);
    applyStatus({}, reload);
    expect(reload).not.toHaveBeenCalled();
  });

  // An older server encodes an empty version list as null. Every PHP view reads
  // it as an array, so one null took the whole System PHP section down.
  it('keeps php_fpms a list when the server sends null', async () => {
    const { applyStatus, status } = await import('./status');
    const { get } = await import('svelte/store');

    applyStatus({ php_fpms: null }, vi.fn());
    expect(get(status).php_fpms).toEqual([]);
  });
});
