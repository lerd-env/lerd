import { describe, it, expect, afterEach, vi } from 'vitest';
import { scheduleFor, nextSnapshotAt, toggleSchedule, type AutoSnapshotPolicy } from './autoSnapshot';

const policy: AutoSnapshotPolicy = {
  enabled: true,
  every: '24h0m0s',
  keep: 7,
  keep_for: '',
  selection: 'opt_in',
  sites: [{ site: 'shop', service: 'mysql', database: 'shop', mode: 'on', covered: true, next: '2030-01-02T00:00:00Z' }],
  databases: [{ service: 'postgres', database: 'legacy', covered: true, next: '2030-01-01T00:00:00Z' }]
};

describe('scheduleFor', () => {
  it('resolves a site database through its site', () => {
    expect(scheduleFor(policy, 'mysql', 'shop')).toMatchObject({ site: 'shop', covered: true });
  });

  it('resolves a database opted in by itself', () => {
    expect(scheduleFor(policy, 'postgres', 'legacy')).toMatchObject({ site: undefined, covered: true });
  });

  it('offers any other database as not covered, so it can be opted in', () => {
    expect(scheduleFor(policy, 'postgres', 'other')).toEqual({ covered: false });
  });
});

describe('nextSnapshotAt', () => {
  it('counts databases opted in by themselves', () => {
    expect(nextSnapshotAt(policy)?.toISOString()).toBe('2030-01-01T00:00:00.000Z');
  });
});

describe('toggleSchedule', () => {
  const realFetch = globalThis.fetch;
  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  it('opts a database with no site in through the database route', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(policy), { status: 200 }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    await toggleSchedule(policy, 'postgres', 'other');
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('/api/auto-snapshot/database');
    expect(JSON.parse(init.body as string)).toEqual({ service: 'postgres', database: 'other', on: true });
  });

  // With the schedule paused nothing reads as covered, but the saved choice is
  // still there, and the switch has to be able to take it back.
  it('opts a listed database out while the schedule is paused', async () => {
    const paused: AutoSnapshotPolicy = {
      ...policy,
      enabled: false,
      databases: [{ service: 'postgres', database: 'legacy', covered: false }]
    };
    expect(scheduleFor(paused, 'postgres', 'legacy').covered).toBe(true);
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(paused), { status: 200 }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    await toggleSchedule(paused, 'postgres', 'legacy');
    const [, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(JSON.parse(init.body as string)).toEqual({ service: 'postgres', database: 'legacy', on: false });
  });

  it('keeps a site database on the site route', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(policy), { status: 200 }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    await toggleSchedule(policy, 'mysql', 'shop');
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('/api/auto-snapshot/site');
    expect(JSON.parse(init.body as string)).toEqual({ site: 'shop', mode: 'off' });
  });
});
