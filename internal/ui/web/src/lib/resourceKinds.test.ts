import { describe, it, expect } from 'vitest';
import { kindGroup, memorySegments, kindTotals, sortRows, siteGroups } from './resourceKinds';
import type { ContainerStat } from '$stores/stats';

const row = (name: string, over: Partial<ContainerStat> = {}): ContainerStat => ({
  name,
  cpu_percent: 0,
  mem_bytes: 0,
  mem_limit_bytes: 0,
  mem_percent: 0,
  ...over
});

describe('kindGroup', () => {
  it('folds a site runtime, a worker and a native pool into sites', () => {
    expect(kindGroup(row('a', { kind: 'site_runtime' }))).toBe('sites');
    expect(kindGroup(row('a', { kind: 'worker' }))).toBe('sites');
    expect(kindGroup(row('a', { kind: 'native_php' }))).toBe('sites');
    expect(kindGroup(row('a', { kind: 'service' }))).toBe('services');
    expect(kindGroup(row('a', { kind: 'lerd' }))).toBe('lerd');
    expect(kindGroup(row('a', { kind: 'vm' }))).toBe('vm');
  });

  // An orphan is no service of the user's, and a row lerd cannot place is nothing it can name.
  it('puts orphans and unplaced rows under other', () => {
    expect(kindGroup(row('a', { kind: 'orphaned' }))).toBe('other');
    expect(kindGroup(row('a'))).toBe('other');
  });
});

describe('kindTotals', () => {
  it('adds up memory, CPU and members per kind, in a fixed order', () => {
    const rows = [
      row('lerd-ui', { kind: 'lerd', mem_bytes: 100, cpu_percent: 1 }),
      row('lerd-mysql', { kind: 'service', mem_bytes: 300, cpu_percent: 2 }),
      row('lerd-php85-fpm', { kind: 'site_runtime', mem_bytes: 50, cpu_percent: 0.5 }),
      row('lerd-vite-shop', { kind: 'worker', mem_bytes: 50, cpu_percent: 0.5 })
    ];
    expect(kindTotals(rows)).toEqual([
      { group: 'services', bytes: 300, cpu: 2, count: 1 },
      { group: 'sites', bytes: 100, cpu: 1, count: 2 },
      { group: 'lerd', bytes: 100, cpu: 1, count: 1 }
    ]);
  });

  // The VM's footprint already holds its containers, so listed beside them it
  // counts only its own share, and the kinds add up to the headline.
  it("counts only the VM's own share beyond the containers in it", () => {
    const rows = [
      row('lerd-mysql', { kind: 'service', mem_bytes: 2000, cpu_percent: 3, in_vm: true }),
      row('lerd-nginx', { kind: 'lerd', mem_bytes: 500, cpu_percent: 1, in_vm: true }),
      row('lerd-native-php85', { kind: 'native_php', mem_bytes: 70, cpu_percent: 1 }),
      row('podman-machine-default', { kind: 'vm', mem_bytes: 4000, cpu_percent: 5 })
    ];
    expect(kindTotals(rows).find((t) => t.group === 'vm')).toEqual({ group: 'vm', bytes: 1500, cpu: 1, count: 1 });
    expect(kindTotals(rows).reduce((sum, t) => sum + t.bytes, 0)).toBe(4070);
  });

  // An orphan in the VM is still held by its footprint, so a list that leaves
  // the orphan out must not hand its memory to the VM instead.
  it('takes every container in the VM out of its share, even one left off the list', () => {
    const ghost = row('lerd-ghost', { kind: 'orphaned', orphaned: true, mem_bytes: 600, in_vm: true });
    const listed = [row('lerd-mysql', { kind: 'service', mem_bytes: 400, in_vm: true }), row('podman-machine-default', { kind: 'vm', mem_bytes: 1500 })];
    expect(kindTotals(listed, [...listed, ghost]).find((t) => t.group === 'vm')?.bytes).toBe(500);
  });

  it('never takes the VM below nothing', () => {
    const rows = [row('lerd-mysql', { kind: 'service', mem_bytes: 900, in_vm: true }), row('podman-machine-default', { kind: 'vm', mem_bytes: 800 })];
    expect(kindTotals(rows).find((t) => t.group === 'vm')?.bytes).toBe(0);
  });
});

describe('memorySegments', () => {
  it('sizes each kind by its share of the pool and skips the empty ones', () => {
    const totals = kindTotals([
      row('lerd-mysql', { kind: 'service', mem_bytes: 300 }),
      row('lerd-ui', { kind: 'lerd', mem_bytes: 0 })
    ]);
    expect(memorySegments(totals, 1000)).toEqual([{ group: 'services', bytes: 300, pct: 30 }]);
  });

  it('draws nothing against an unknown pool size', () => {
    expect(memorySegments(kindTotals([row('lerd-mysql', { kind: 'service', mem_bytes: 300 })]), 0)).toEqual([]);
  });
});

describe('sortRows', () => {
  const rows = [
    row('a', { mem_bytes: 10, cpu_percent: 9 }),
    row('b', { mem_bytes: 30, cpu_percent: 1 }),
    row('c', { mem_bytes: 20, cpu_percent: 5 })
  ];

  it('ranks by memory or by CPU, highest first', () => {
    expect(sortRows(rows, 'memory').map((r) => r.name)).toEqual(['b', 'c', 'a']);
    expect(sortRows(rows, 'cpu').map((r) => r.name)).toEqual(['a', 'c', 'b']);
  });

  it('leaves the rows it was given in their order', () => {
    sortRows(rows, 'memory');
    expect(rows.map((r) => r.name)).toEqual(['a', 'b', 'c']);
  });
});

describe('siteGroups', () => {
  const rows = [
    row('lerd-queue-acme', { kind: 'worker', site: 'acme', worker: 'queue', mem_bytes: 40, cpu_percent: 1 }),
    row('lerd-fp-blog', { kind: 'site_runtime', site: 'blog', mem_bytes: 60, cpu_percent: 0.5 }),
    row('lerd-horizon-acme', { kind: 'worker', site: 'acme', worker: 'horizon', mem_bytes: 50, cpu_percent: 2 }),
    row('lerd-native-php85', { kind: 'native_php', mem_bytes: 500, cpu_percent: 9 })
  ];
  const summary = (groups: ReturnType<typeof siteGroups>) => groups.map((g) => [g.site, g.bytes, g.cpu, g.rows.map((r) => r.name)]);

  it('totals each site and ranks the sites and their rows by memory', () => {
    expect(summary(siteGroups(rows, 'memory'))).toEqual([
      ['acme', 90, 3, ['lerd-horizon-acme', 'lerd-queue-acme']],
      ['blog', 60, 0.5, ['lerd-fp-blog']],
      ['', 500, 9, ['lerd-native-php85']]
    ]);
  });

  it('ranks by CPU instead when asked', () => {
    const quiet = rows.map((r) => (r.site === 'blog' ? { ...r, cpu_percent: 5 } : r));
    expect(siteGroups(quiet, 'cpu').map((g) => g.site)).toEqual(['blog', 'acme', '']);
    expect(siteGroups(quiet, 'cpu')[1].rows.map((r) => r.name)).toEqual(['lerd-horizon-acme', 'lerd-queue-acme']);
  });

  // A worktree's workers run for the site it belongs to.
  it("counts a worktree's workers toward its site", () => {
    const wt = row('lerd-queue-acme-fix', { kind: 'worker', site: 'acme', worker: 'queue', worktree: 'fix', mem_bytes: 10 });
    expect(siteGroups([...rows, wt], 'memory')[0]).toMatchObject({ site: 'acme', bytes: 100 });
  });

  it('leaves out the shared group when every row has a site', () => {
    expect(siteGroups(rows.slice(0, 3), 'memory').map((g) => g.site)).toEqual(['acme', 'blog']);
  });
});
