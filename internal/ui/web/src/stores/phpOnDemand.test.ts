import { describe, it, expect, vi } from 'vitest';
import { get } from 'svelte/store';

describe('php ondemand store', () => {
  it('keeps the old value and returns the host reason when the switch is refused', async () => {
    globalThis.fetch = vi.fn(
      async () => new Response('{"ok":false,"error":"already ondemand"}', { status: 200 })
    ) as unknown as typeof fetch;
    const { saveFpmOnDemand, fpmOnDemand } = await import('./phpOnDemand');
    fpmOnDemand.set(false);
    expect(await saveFpmOnDemand(true)).toBe('already ondemand');
    expect(get(fpmOnDemand)).toBe(false);
  });

  it('applies the value once the host saved it', async () => {
    const bodies: string[] = [];
    globalThis.fetch = vi.fn(async (_url: unknown, init?: RequestInit) => {
      bodies.push(String(init?.body));
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    const { saveFpmOnDemand, fpmOnDemand } = await import('./phpOnDemand');
    fpmOnDemand.set(false);
    expect(await saveFpmOnDemand(true)).toBeNull();
    expect(bodies).toEqual(['{"enabled":true}']);
    expect(get(fpmOnDemand)).toBe(true);
  });

  it('reports a failed request instead of claiming it saved', async () => {
    globalThis.fetch = vi.fn(async () => new Response('nope', { status: 500 })) as unknown as typeof fetch;
    const { saveFpmOnDemand, fpmOnDemand } = await import('./phpOnDemand');
    fpmOnDemand.set(false);
    expect(await saveFpmOnDemand(true)).toBe('HTTP 500');
    expect(get(fpmOnDemand)).toBe(false);
  });
});
