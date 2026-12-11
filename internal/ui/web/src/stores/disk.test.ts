import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';

describe('disk store', () => {
  const realFetch = globalThis.fetch;
  let calls: { url: string; method: string }[];

  beforeEach(() => {
    vi.resetModules();
    calls = [];
    globalThis.fetch = vi.fn(async (url: string, init?: RequestInit) => {
      calls.push({ url, method: (init?.method ?? 'GET').toUpperCase() });
      const body =
        (init?.method ?? 'GET').toUpperCase() === 'POST'
          ? { ok: true, removed: 3, reclaimed_bytes: 4096 }
          : { available: true, reclaimable_bytes: 512, images: [], held_bytes: 0, held_count: 0 };
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { 'Content-Type': 'application/json' }
      });
    }) as unknown as typeof fetch;
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  it('loadDisk fetches the preview and marks it loaded', async () => {
    const { loadDisk, disk, diskLoaded, get } = await importDisk();
    await loadDisk();
    expect(calls[0].url).toContain('/api/disk');
    expect(calls[0].method).toBe('GET');
    expect(get(disk).reclaimable_bytes).toBe(512);
    expect(get(diskLoaded)).toBe(true);
  });

  it('runCleanup POSTs, reports freed space, then refreshes the preview', async () => {
    const { runCleanup } = await importDisk();
    const res = await runCleanup();
    expect(res.ok).toBe(true);
    expect(res.removed).toBe(3);
    expect(res.reclaimedBytes).toBe(4096);
    // A POST to reclaim, then a follow-up GET to refresh the snapshot.
    expect(calls[0].method).toBe('POST');
    expect(calls[1].method).toBe('GET');
  });

  // A read already under way may have started before the reclaim, so the
  // refresh waits it out and reads again rather than taking its answer.
  it('runCleanup reads afresh after a read already under way', async () => {
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    const base = globalThis.fetch;
    let first = true;
    globalThis.fetch = vi.fn(async (url: string, init?: RequestInit) => {
      if (first && (init?.method ?? 'GET').toUpperCase() === 'GET') {
        first = false;
        await held;
      }
      return base(url, init);
    }) as unknown as typeof fetch;
    const { loadDisk, runCleanup } = await importDisk();
    const early = loadDisk();
    const cleanup = runCleanup();
    await Promise.resolve();
    release();
    await early;
    const res = await cleanup;
    expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2);
    expect(calls.at(-1)?.method).toBe('GET');
    expect(res.refreshed).toBe(true);
  });

  // The dialog stays open after a reclaim, so a refresh that never landed must
  // say so rather than leave the removed images on screen as if current.
  it('runCleanup reports a refresh that failed', async () => {
    const base = globalThis.fetch;
    globalThis.fetch = vi.fn(async (url: string, init?: RequestInit) => {
      const res = await base(url, init);
      if ((init?.method ?? 'GET').toUpperCase() === 'GET') throw new Error('network down');
      return res;
    }) as unknown as typeof fetch;
    const { runCleanup } = await importDisk();
    const res = await runCleanup();
    expect(res.ok).toBe(true);
    expect(res.refreshed).toBe(false);
  });

  // Each scan is a podman system df plus image inspects inside the VM, and
  // disk usage barely moves, so an open dashboard rescans every few minutes.
  it('startDiskPolling rescans every five minutes, not every few seconds', async () => {
    vi.useFakeTimers();
    try {
      const { startDiskPolling } = await importDisk();
      const stop = startDiskPolling();
      expect(calls.length).toBe(1);
      await vi.advanceTimersByTimeAsync(60_000);
      expect(calls.length).toBe(1);
      await vi.advanceTimersByTimeAsync(240_000);
      expect(calls.length).toBe(2);
      stop();
    } finally {
      vi.useRealTimers();
    }
  });
});

async function importDisk() {
  const mod = await import('./disk');
  const { get } = await import('svelte/store');
  return { ...mod, get };
}
