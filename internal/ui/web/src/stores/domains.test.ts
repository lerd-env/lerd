import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

describe('domains store', () => {
  const realFetch = globalThis.fetch;

  beforeEach(() => {
    vi.resetModules();
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  // The add runs setup and migrations, so its lines stream in before the answer.
  it('addInstance streams the add and answers with its done payload', async () => {
    const urls: string[] = [];
    const stream = (body: string) =>
      new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
    globalThis.fetch = vi.fn(async (url: unknown) => {
      urls.push(String(url));
      return String(url).includes('name=zz')
        ? stream('data: migrating zz\n\nevent: done\ndata: {"ok":false,"error":"migrate: failed"}\n\n')
        : stream('data: migrating eu\n\ndata: added instance eu\n\nevent: done\ndata: {"ok":true}\n\n');
    }) as unknown as typeof fetch;
    const { addInstance } = await import('./domains');
    const site = { domain: 'acme.test' } as unknown as import('./sites').Site;

    const lines: string[] = [];
    expect(await addInstance(site, 'eu', 'acme_europe', (l) => lines.push(l))).toEqual({ ok: true, error: undefined, warnings: undefined });
    expect(lines).toEqual(['migrating eu', 'added instance eu']);
    expect(urls[0]).toMatch(/\/api\/sites\/acme\.test\/instance:add\?name=eu&database=acme_europe$/);
    expect(await addInstance(site, 'zz')).toEqual({ ok: false, error: 'migrate: failed', warnings: undefined });
  });

  it('addDomain posts to /domain:add with name', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    const { addDomain } = await import('./domains');
    const r = await addDomain({ domain: 'a.test' } as never, 'www');
    expect(r.ok).toBe(true);
    expect(calls[0]).toBe('/api/sites/a.test/domain:add?name=www');
  });

  it('editDomain passes old and new', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    const { editDomain } = await import('./domains');
    await editDomain({ domain: 'a.test' } as never, 'old', 'new');
    expect(calls[0]).toBe('/api/sites/a.test/domain:edit?old=old&new=new');
  });

  it('removeDomain passes name', async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(async (url: unknown) => {
      calls.push(String(url));
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    const { removeDomain } = await import('./domains');
    await removeDomain({ domain: 'a.test' } as never, 'foo');
    expect(calls[0]).toBe('/api/sites/a.test/domain:remove?name=foo');
  });

  it('returns error on non-ok', async () => {
    globalThis.fetch = vi.fn(async () => new Response('{"ok":false,"error":"taken"}', { status: 200 })) as unknown as typeof fetch;
    const { addDomain } = await import('./domains');
    const r = await addDomain({ domain: 'a.test' } as never, 'x');
    expect(r.ok).toBe(false);
    expect(r.error).toBe('taken');
  });
});
