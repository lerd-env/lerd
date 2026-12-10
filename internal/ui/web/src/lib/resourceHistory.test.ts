import { describe, it, expect } from 'vitest';
import { axisLabel, niceTicks, pointAt, pointRows, runs, shownKinds, stackPoints, stackTotal } from './resourceHistory';
import type { StatsHistory } from '$stores/statsHistory';

const MIN = 60_000;

function history(): StatsHistory {
  return {
    range: '1h',
    step_ms: MIN,
    series: [
      { name: 'lerd-mysql', kind: 'service', in_vm: true },
      { name: 'lerd-php85-fpm', kind: 'site_runtime', in_vm: true },
      { name: 'podman-machine-default', kind: 'vm' },
      { name: 'lerd-ghost', kind: 'orphaned', in_vm: true }
    ],
    points: [
      {
        at: 0,
        host_mem_bytes: 0,
        rows: [
          { s: 0, mem_bytes: 300, cpu_percent: 1 },
          { s: 1, mem_bytes: 200, cpu_percent: 2 },
          { s: 2, mem_bytes: 1000, cpu_percent: 4 },
          { s: 3, mem_bytes: 50, cpu_percent: 0 }
        ]
      },
      { at: MIN, host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 100, cpu_percent: 0.5 }] }
    ]
  };
}

describe('resource history', () => {
  // The chart must add up to the card's bar, so the VM counts only what it holds
  // beyond the containers in it, and an orphan fills Other as it does there.
  it('stacks each bucket by kind the way the card totals them', () => {
    const [first, second] = stackPoints(history(), 'memory');
    expect(first.totals).toEqual({ services: 300, sites: 200, lerd: 0, vm: 450, other: 50 });
    expect(stackTotal(first)).toBe(1000);
    expect(second.totals.services).toBe(100);
    expect(stackPoints(history(), 'cpu')[0].totals).toEqual({ services: 1, sites: 2, lerd: 0, vm: 1, other: 0 });
  });

  it('offers only the kinds that held anything, in stacking order', () => {
    expect(shownKinds(stackPoints(history(), 'memory'))).toEqual(['services', 'sites', 'vm', 'other']);
  });

  it('turns a bucket back into list rows, orphans marked', () => {
    const h = history();
    const rows = pointRows(h, h.points[0]);
    expect(rows.map((r) => [r.name, r.kind, r.mem_bytes])).toContainEqual(['lerd-mysql', 'service', 300]);
    expect(rows.find((r) => r.name === 'lerd-ghost')?.orphaned).toBe(true);
    expect(rows.find((r) => r.name === 'lerd-mysql')?.orphaned).toBeUndefined();
  });

  // A container whose kind or site changed is two series, and a bucket over the
  // change holds both, each averaged as zero for the samples the other covers.
  it('lists a container that changed series within a bucket once, as its newer self', () => {
    const h: StatsHistory = {
      range: '24h',
      step_ms: 12 * MIN,
      series: [
        { name: 'lerd-queue-acme', kind: 'worker', site: 'acme' },
        { name: 'lerd-queue-acme', kind: 'worker', site: 'acme-v2' }
      ],
      points: [{ at: 0, host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 40, cpu_percent: 1 }, { s: 1, mem_bytes: 60, cpu_percent: 2 }] }]
    };
    expect(pointRows(h, h.points[0]).map((r) => [r.name, r.site, r.mem_bytes, r.cpu_percent])).toEqual([['lerd-queue-acme', 'acme-v2', 100, 3]]);
  });

  // A tick landing on a bucket edge can skip one, which is not lerd stopping.
  it('splits runs only where more than one bucket is missing', () => {
    const at = (m: number) => ({ at: m * MIN });
    expect(runs([at(0), at(1), at(3), at(4)], MIN)).toHaveLength(1);
    expect(runs([at(0), at(1), at(4), at(5)], MIN).map((r) => r.map((p) => p.at / MIN))).toEqual([[0, 1], [4, 5]]);
    expect(runs([], MIN)).toEqual([]);
  });

  it('finds the bucket that holds a moment', () => {
    const h = history();
    expect(pointAt(h, MIN + 30_000)?.at).toBe(MIN);
    expect(pointAt(h, 5 * MIN)).toBeUndefined();
  });

  it('picks round gridlines that reach the top of the data', () => {
    expect(niceTicks(2.8 * 1024 ** 3, 'memory')).toEqual([0, 1, 2, 3].map((g) => g * 1024 ** 3));
    expect(niceTicks(700 * 1024 ** 2, 'memory')).toEqual([0, 250, 500, 750].map((m) => m * 1024 ** 2));
    expect(niceTicks(4.2, 'cpu')).toEqual([0, 2, 4, 6]);
    expect(niceTicks(0, 'cpu')).toEqual([0]);
  });

  it('labels the axis in whole units', () => {
    expect(axisLabel(3 * 1024 ** 3, 'memory')).toBe('3 GB');
    expect(axisLabel(250 * 1024 ** 2, 'memory')).toBe('250 MB');
    expect(axisLabel(0, 'memory')).toBe('0');
    expect(axisLabel(2.5, 'cpu')).toBe('2.5%');
  });

  // A quiet Mac charts mostly lerd's idle daemons, so the CPU steps can be
  // thousandths of a percent, and each gridline must still read differently.
  it('gives each CPU gridline the decimals its step needs', () => {
    const ticks = niceTicks(0.007, 'cpu');
    const labels = ticks.map((t) => axisLabel(t, 'cpu', ticks[1]));
    expect(labels).toEqual(['0%', '0.0025%', '0.005%', '0.0075%']);
    expect(axisLabel(4, 'cpu', 2)).toBe('4%');
  });
});
