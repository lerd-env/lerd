import { describe, it, expect } from 'vitest';
import { kindGroup, memorySegments, kindTotals, sortRows } from './resourceKinds';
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

describe('memorySegments', () => {
  it('sizes each kind by its share of the pool, in a fixed order', () => {
    const rows = [
      row('lerd-ui', { kind: 'lerd', mem_bytes: 100 }),
      row('lerd-mysql', { kind: 'service', mem_bytes: 300 }),
      row('lerd-php85-fpm', { kind: 'site_runtime', mem_bytes: 50 }),
      row('lerd-vite-shop', { kind: 'worker', mem_bytes: 50 })
    ];
    expect(memorySegments(rows, 1000)).toEqual([
      { group: 'services', bytes: 300, pct: 30 },
      { group: 'sites', bytes: 100, pct: 10 },
      { group: 'lerd', bytes: 100, pct: 10 }
    ]);
  });

  it('draws nothing against an unknown pool size', () => {
    expect(memorySegments([row('lerd-mysql', { kind: 'service', mem_bytes: 300 })], 0)).toEqual([]);
  });
});

// The legend names each kind once across both bars, so a native pool on the Mac
// and a php-fpm container in the VM add up under sites.
describe('kindTotals', () => {
  it('adds each kind up across every row and skips the empty ones', () => {
    const rows = [
      row('lerd-php85-fpm', { kind: 'site_runtime', mem_bytes: 50, in_vm: true }),
      row('lerd-native-php85', { kind: 'native_php', mem_bytes: 70 }),
      row('podman-machine-default', { kind: 'vm', mem_bytes: 900 })
    ];
    expect(kindTotals(rows)).toEqual([
      { group: 'sites', bytes: 120 },
      { group: 'vm', bytes: 900 }
    ]);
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
