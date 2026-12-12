import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { get } from 'svelte/store';

describe('services store', () => {
  const realFetch = globalThis.fetch;

  beforeEach(() => {
    vi.resetModules();
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  // update, migrate, rollback and reinstall all funnel through
  // streamServiceAction, so declining the download has to stop every one of
  // them before the request goes out.
  it('streamServiceAction does not run the action when the download is declined', async () => {
    const urls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      urls.push(String(url));
      return new Response(JSON.stringify({ image: 'mysql:8.4', bytes: 4096, local: false }), {
        status: 200
      });
    }) as unknown as typeof fetch;
    const { streamServiceAction } = await import('./services');
    const { downloadConfirm, answerDownloadConfirm } = await import('./downloadConfirm');

    const pending = streamServiceAction('mysql', 'update');
    await vi.waitFor(() => expect(get(downloadConfirm).open).toBe(true));
    answerDownloadConfirm(false);

    expect((await pending).ok).toBe(false);
    expect(urls).toHaveLength(1);
    expect(urls[0]).toContain('/api/image-estimate');
  });

  // The bulk update is confirmed once up front, so it must not stop on a
  // download prompt per service, and one failure must not abort the rest.
  it('updateServices updates each service in turn and reports every result', async () => {
    const urls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      const u = String(url);
      urls.push(u);
      if (u.includes('/api/services/mysql/update')) {
        return new Response('{"phase":"error","error":"pull failed"}\n', { status: 200 });
      }
      if (u.includes('/update')) return new Response('{"phase":"done"}\n', { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { updateServices } = await import('./services');

    const seen: string[] = [];
    const results = await updateServices(['mysql', 'mailpit'], (r) => seen.push(r.name));

    expect(results).toEqual([
      { name: 'mysql', ok: false, error: 'pull failed' },
      { name: 'mailpit', ok: true }
    ]);
    expect(seen).toEqual(['mysql', 'mailpit']);
    expect(urls.some((u) => u.includes('/api/image-estimate'))).toBe(false);
    const updates = urls.filter((u) => u.endsWith('/update'));
    expect(updates).toEqual(['/api/services/mysql/update', '/api/services/mailpit/update']);
  });

  it('splits services into core and worker groups', async () => {
    const { services, coreServices, workerGroups } = await import('./services');
    services.set([
      { name: 'mysql', status: 'active', site_count: 1 },
      { name: 'queue-foo', status: 'active', site_count: 0, queue_site: 'foo' },
      { name: 'horizon-bar', status: 'active', site_count: 0, horizon_site: 'bar' },
      { name: 'redis', status: 'inactive', site_count: 2 }
    ]);
    const core = get(coreServices);
    expect(core.map((s) => s.name)).toEqual(['mysql', 'redis']);

    const groups = get(workerGroups);
    expect(groups.find((g) => g.key === 'queue')?.items[0].name).toBe('queue-foo');
    expect(groups.find((g) => g.key === 'horizon')?.items[0].name).toBe('horizon-bar');
    expect(groups.find((g) => g.key === 'schedule')).toBeUndefined();
  });

  // A plugin process is neither a core service nor a site worker: its start
  // and stop belong to the plugin, so only the dashboard's Workers card lists it.
  it('keeps plugin processes out of the core services and the worker groups', async () => {
    const { services, coreServices, workerGroups, pluginProcesses } = await import('./services');
    services.set([
      { name: 'mysql', status: 'active', site_count: 1 },
      { name: 'plugin-relay-server', status: 'active', site_count: 0, plugin_process: 'relay/server' }
    ]);
    expect(get(coreServices).map((s) => s.name)).toEqual(['mysql']);
    expect(get(workerGroups)).toEqual([]);
    expect(get(pluginProcesses).map((s) => s.name)).toEqual(['plugin-relay-server']);
  });

  it('groups core services by category in CATEGORY_ORDER, sorted by name', async () => {
    const { services, coreServiceGroups } = await import('./services');
    services.set([
      { name: 'valkey', status: 'active', site_count: 0, category: 'cache' },
      { name: 'mariadb', status: 'active', site_count: 0, category: 'databases' },
      { name: 'memcached', status: 'active', site_count: 0, category: 'cache' },
      { name: 'mailpit', status: 'active', site_count: 0, category: 'mail' }
    ]);
    const groups = get(coreServiceGroups);
    expect(groups.map((g) => g.key)).toEqual(['databases', 'cache', 'mail']);
    expect(groups[1].items.map((s) => s.name)).toEqual(['memcached', 'valkey']);
  });

  it('excludes worker-lens services from the category groups', async () => {
    const { services, coreServiceGroups } = await import('./services');
    services.set([
      { name: 'mariadb', status: 'active', site_count: 0, category: 'databases' },
      { name: 'queue-blog', status: 'active', site_count: 0, category: 'other', queue_site: 'blog' }
    ]);
    const groups = get(coreServiceGroups);
    expect(groups.map((g) => g.key)).toEqual(['databases']);
    expect(groups.flatMap((g) => g.items.map((s) => s.name))).toEqual(['mariadb']);
  });

  it('buckets a service with no category into other', async () => {
    const { services, coreServiceGroups } = await import('./services');
    services.set([{ name: 'mystery', status: 'active', site_count: 0 }]);
    expect(get(coreServiceGroups).map((g) => g.key)).toEqual(['other']);
  });

  it('applies ws service frames', async () => {
    const { wsMessage } = await import('$lib/ws');
    const { services, servicesLoaded } = await import('./services');
    wsMessage.set({ type: 'services', services: [{ name: 'x', status: 'active', site_count: 0 }] });
    expect(get(services)[0].name).toBe('x');
    expect(get(servicesLoaded)).toBe(true);
  });

  it('serviceAction POSTs to the correct URL and reloads', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      if (String(url).endsWith('/mysql/stop')) return new Response('{}', { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { serviceAction } = await import('./services');
    const ok = await serviceAction('mysql', 'stop');
    expect(ok).toBe(true);
    expect(calls[0][0]).toBe('/api/services/mysql/stop');
    expect(calls[0][1]?.method).toBe('POST');
    // Second call should be the reload
    expect(calls.some((c) => c[0] === '/api/services')).toBe(true);
  });

  // A first start of a built-in fetches its image, so it asks like every other
  // path that downloads, and a decline sends no start at all.
  it('serviceAction start asks before downloading and stops on a decline', async () => {
    const urls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      urls.push(String(url));
      return new Response(JSON.stringify({ image: 'axllent/mailpit:latest', bytes: 4096, local: false }), {
        status: 200
      });
    }) as unknown as typeof fetch;
    const { serviceAction } = await import('./services');
    const { downloadConfirm, answerDownloadConfirm } = await import('./downloadConfirm');

    const pending = serviceAction('mailpit', 'start');
    await vi.waitFor(() => expect(get(downloadConfirm).open).toBe(true));
    answerDownloadConfirm(false);

    expect(await pending).toBe(false);
    expect(urls).toEqual(['/api/image-estimate?service=mailpit&action=start']);
  });

  it('setServiceShim POSTs the tool decision and reloads', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      if (String(url).endsWith('/mysql/shims'))
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { setServiceShim } = await import('./services');
    const res = await setServiceShim('mysql', { tool: 'mysqldump', enabled: true });
    expect(res.ok).toBe(true);
    expect(calls[0][0]).toBe('/api/services/mysql/shims');
    expect(calls[0][1]?.method).toBe('POST');
    expect(JSON.parse(String(calls[0][1]?.body))).toEqual({ tool: 'mysqldump', enabled: true });
    expect(calls.some((c) => c[0] === '/api/services')).toBe(true);
  });

  // A shim toggle typically fails because the shim dir no longer matches what
  // the dashboard is showing, so the failure refreshes too: the control then
  // sits where the server says it does, next to the reason it did not move.
  it('setServiceShim surfaces a server error and refreshes', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      if (String(url).endsWith('/mysql/shims'))
        return new Response(JSON.stringify({ ok: false, error: 'boom' }), { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { setServiceShim } = await import('./services');
    const res = await setServiceShim('mysql', { tool: 'mysqldump', enabled: true });
    expect(res.ok).toBe(false);
    expect(res.error).toBe('boom');
    expect(calls.includes('/api/services')).toBe(true);
  });

  it('setServicePorts POSTs the published port and extra ports as JSON', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      if (String(url).endsWith('/mysql/ports'))
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { setServicePorts } = await import('./services');
    const res = await setServicePorts('mysql', { published_port: 3307, extra_ports: ['8080:80'] });
    expect(res.ok).toBe(true);
    expect(calls[0][0]).toBe('/api/services/mysql/ports');
    expect(calls[0][1]?.method).toBe('POST');
    expect(JSON.parse(String(calls[0][1]?.body))).toEqual({
      published_port: 3307,
      extra_ports: ['8080:80']
    });
    expect(calls.some((c) => c[0] === '/api/services')).toBe(true);
  });

  it('setServicePorts POSTs secondary published_ports keyed by container port', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      if (String(url).endsWith('/mailpit/ports'))
        return new Response(JSON.stringify({ ok: true }), { status: 200 });
      return new Response('[]', { status: 200 });
    }) as unknown as typeof fetch;
    const { setServicePorts } = await import('./services');
    const res = await setServicePorts('mailpit', {
      published_port: null,
      published_ports: { '8025': 8026 },
      extra_ports: []
    });
    expect(res.ok).toBe(true);
    expect(JSON.parse(String(calls[0][1]?.body))).toEqual({
      published_port: null,
      published_ports: { '8025': 8026 },
      extra_ports: []
    });
  });

  it('setServicePorts surfaces a server error without reloading', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      return new Response(JSON.stringify({ ok: false, error: 'port already in use: 3307' }), {
        status: 200
      });
    }) as unknown as typeof fetch;
    const { setServicePorts } = await import('./services');
    const res = await setServicePorts('mysql', { published_port: 3307, extra_ports: [] });
    expect(res.ok).toBe(false);
    expect(res.error).toContain('already in use');
    expect(calls.some((c) => c === '/api/services')).toBe(false);
  });

  it('getServiceConfig GETs the tuning override with exists flag', async () => {
    globalThis.fetch = vi.fn(
      async () =>
        new Response(
          JSON.stringify({
            supported: true,
            target: '/etc/mysql/conf.d/zz-lerd-user.cnf',
            content: '[mysqld]\n',
            exists: true
          }),
          { status: 200 }
        )
    ) as unknown as typeof fetch;
    const { getServiceConfig } = await import('./services');
    const cfg = await getServiceConfig('mariadb-10-11');
    expect(cfg.supported).toBe(true);
    expect(cfg.target).toBe('/etc/mysql/conf.d/zz-lerd-user.cnf');
    expect(cfg.content).toContain('[mysqld]');
    expect(cfg.exists).toBe(true);
  });

  it('saveServiceConfig POSTs the content + backup flag without an extra /api/services round-trip', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      return new Response(
        JSON.stringify({ ok: true, content: '[mysqld]\nmax_allowed_packet = 1G\n', exists: true }),
        { status: 200 }
      );
    }) as unknown as typeof fetch;
    const { saveServiceConfig } = await import('./services');
    const res = await saveServiceConfig('mariadb-10-11', '[mysqld]\nmax_allowed_packet = 1G\n', true);
    expect(res.ok).toBe(true);
    expect(res.content).toContain('max_allowed_packet');
    expect(res.exists).toBe(true);
    expect(calls[0][0]).toBe('/api/services/mariadb-10-11/config');
    expect(calls[0][1]?.method).toBe('POST');
    expect(JSON.parse(String(calls[0][1]?.body))).toEqual({
      content: '[mysqld]\nmax_allowed_packet = 1G\n',
      backup: true
    });
    // The handler's publishAfter middleware already broadcasts a
    // KindServices WS frame that drives the same refresh; the store
    // no longer also issues GET /api/services in a finally block.
    expect(calls.some((c) => c[0] === '/api/services')).toBe(false);
  });

  it('saveServiceConfig surfaces 404 not-installed text as error', async () => {
    globalThis.fetch = vi.fn(
      async () =>
        new Response('service "mysql" is not installed — run `lerd service preset install mysql` first\n', {
          status: 404,
          statusText: 'Not Found'
        })
    ) as unknown as typeof fetch;
    const { saveServiceConfig } = await import('./services');
    const res = await saveServiceConfig('mysql', 'x = 1');
    expect(res.ok).toBe(false);
    expect(res.error).toContain('is not installed');
  });

  it('saveServiceConfig surfaces rolled_back content for the auto-rollback path', async () => {
    globalThis.fetch = vi.fn(
      async () =>
        new Response(
          JSON.stringify({
            ok: false,
            error: 'service mysql did not become ready',
            rolled_back: true,
            content: '[mysqld]\n# previous good content\n',
            exists: true
          }),
          { status: 200 }
        )
    ) as unknown as typeof fetch;
    const { saveServiceConfig } = await import('./services');
    const res = await saveServiceConfig('mysql', 'oops', false);
    expect(res.ok).toBe(false);
    expect(res.rolledBack).toBe(true);
    expect(res.content).toContain('previous good content');
  });

  it('loadServiceTuningBackups returns ok=true with the list', async () => {
    globalThis.fetch = vi.fn(
      async () =>
        new Response('[{"name":"mysql.conf.bkp.20260528-101010","mtime_unix":1}]', { status: 200 })
    ) as unknown as typeof fetch;
    const { loadServiceTuningBackups } = await import('./services');
    const r = await loadServiceTuningBackups('mysql');
    expect(r.ok).toBe(true);
    expect(r.list[0].name).toContain('bkp');
  });

  it('loadServiceTuningBackups returns ok=false with error on 500', async () => {
    globalThis.fetch = vi.fn(
      async () => new Response('internal error', { status: 500 })
    ) as unknown as typeof fetch;
    const { loadServiceTuningBackups } = await import('./services');
    const r = await loadServiceTuningBackups('mysql');
    expect(r.ok).toBe(false);
    expect(r.error).toMatch(/500/);
  });

  it('restoreServiceTuning POSTs the named backup to /config/restore', async () => {
    const calls: Array<[string, RequestInit | undefined]> = [];
    globalThis.fetch = vi.fn(async (url: unknown, init?: RequestInit) => {
      calls.push([String(url), init]);
      return new Response(
        JSON.stringify({ ok: true, restored: 'mysql.conf.bkp.20260528-101010', content: '# old\n' }),
        { status: 200 }
      );
    }) as unknown as typeof fetch;
    const { restoreServiceTuning } = await import('./services');
    const r = await restoreServiceTuning('mysql', 'mysql.conf.bkp.20260528-101010');
    expect(calls[0][0]).toBe('/api/services/mysql/config/restore');
    expect(JSON.parse(String(calls[0][1]?.body))).toEqual({ name: 'mysql.conf.bkp.20260528-101010' });
    expect(r.ok).toBe(true);
    expect(r.restored).toContain('bkp');
  });

  it('resetServiceTuning POSTs to /config/reset', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    const { resetServiceTuning } = await import('./services');
    const r = await resetServiceTuning('mysql');
    expect(calls[0]).toBe('/api/services/mysql/config/reset');
    expect(r.ok).toBe(true);
  });

  it('serviceLabel takes the label a definition carries, else capitalizes', async () => {
    const { serviceLabel, services } = await import('./services');
    const { definitionLabels } = await import('$lib/serviceLabels.svelte');
    services.set([{ name: 'mysql-5-7', label: 'MySQL', status: 'active', site_count: 0 }]);
    definitionLabels.presets = { rabbitmq: 'RabbitMQ' };
    expect(serviceLabel('mysql-5-7')).toBe('MySQL');
    expect(serviceLabel('rabbitmq')).toBe('RabbitMQ');
    expect(serviceLabel('mariadb-11-8')).toBe('Mariadb');
    expect(serviceLabel('custom-thing')).toBe('Custom Thing');
    services.set([]);
    definitionLabels.presets = {};
  });

  it('serviceLabel falls back to the known names when a definition carries no label', async () => {
    const { serviceLabel, services } = await import('./services');
    services.set([{ name: 'mysql', status: 'active', site_count: 0 }]);
    expect(serviceLabel('mysql')).toBe('MySQL');
    expect(serviceLabel('postgres-16')).toBe('PostgreSQL');
    expect(serviceLabel('rustfs')).toBe('RustFS');
    services.set([]);
  });

  it('detailLabel names worker roles', async () => {
    const { detailLabel } = await import('./services');
    expect(detailLabel({ name: 'queue-a', status: 'active', site_count: 0, queue_site: 'a' })).toBe(
      'Queue worker'
    );
    expect(detailLabel({ name: 'horizon-b', status: 'active', site_count: 0, horizon_site: 'b' })).toBe(
      'Horizon'
    );
    expect(detailLabel({ name: 'mysql', status: 'active', site_count: 0 })).toBe('MySQL');
  });

  it('parentSiteDomain resolves to the registered site domain', async () => {
    const { sites } = await import('./sites');
    const { parentSiteDomain } = await import('./services');
    sites.set([{ name: 'foo', domain: 'foo.test' }]);
    expect(parentSiteDomain({ name: 'queue-foo', status: 'active', site_count: 0, queue_site: 'foo' })).toBe(
      'foo.test'
    );
    expect(parentSiteDomain({ name: 'mysql', status: 'active', site_count: 0 })).toBeNull();
  });
});
