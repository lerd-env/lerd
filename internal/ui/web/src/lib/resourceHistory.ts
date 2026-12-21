import type { ContainerStat } from '$stores/stats';
import type { HistoryPoint, StatsHistory } from '$stores/statsHistory';
import type { TimeRange } from '$stores/analytics';
import { KIND_GROUPS, kindTotals, type KindGroup } from '$lib/resourceKinds';

export type HistoryMetric = 'memory' | 'cpu';

export const RANGE_MILLIS: Record<TimeRange, number> = {
  '15m': 15 * 60_000,
  '1h': 60 * 60_000,
  '24h': 24 * 60 * 60_000,
  '7d': 7 * 24 * 60 * 60_000
};

// pointRows turns a bucket back into the rows the live list shows. A container whose
// kind or site changed in the bucket is two series; their averages add up to its own,
// listed once under the newer one, as series come oldest first.
export function pointRows(h: StatsHistory, p: HistoryPoint): ContainerStat[] {
  const byName = new Map<string, ContainerStat>();
  for (const r of p.rows) {
    const s = h.series[r.s];
    const prev = byName.get(s.name);
    byName.set(s.name, {
      name: s.name,
      kind: s.kind as ContainerStat['kind'],
      site: s.site,
      worker: s.worker,
      worktree: s.worktree,
      instance: s.instance,
      in_vm: s.in_vm,
      orphaned: s.kind === 'orphaned' || undefined,
      mem_bytes: r.mem_bytes + (prev?.mem_bytes ?? 0),
      cpu_percent: r.cpu_percent + (prev?.cpu_percent ?? 0),
      mem_limit_bytes: 0,
      mem_percent: 0
    });
  }
  return [...byName.values()];
}

export interface StackPoint {
  at: number;
  totals: Record<KindGroup, number>;
}

// stackPoints totals each bucket by kind the way the card's bars do, so the VM
// counts only what it holds beyond the containers running in it.
export function stackPoints(h: StatsHistory, metric: HistoryMetric): StackPoint[] {
  return h.points.map((p) => {
    const totals = Object.fromEntries(KIND_GROUPS.map((g) => [g, 0])) as Record<KindGroup, number>;
    for (const t of kindTotals(pointRows(h, p))) totals[t.group] = metric === 'memory' ? t.bytes : t.cpu;
    return { at: p.at, totals };
  });
}

export function stackTotal(p: StackPoint): number {
  return KIND_GROUPS.reduce((sum, g) => sum + p.totals[g], 0);
}

// The kinds that held anything over the range, in the order they stack.
export function shownKinds(points: StackPoint[]): KindGroup[] {
  return KIND_GROUPS.filter((g) => points.some((p) => p.totals[g] > 0));
}

// runs splits the points where buckets are missing, the time lerd was not
// running. One missing bucket is sampling jitter, not a stop.
export function runs<T extends { at: number }>(points: T[], step: number): T[][] {
  const out: T[][] = [];
  for (const p of points) {
    const run = out[out.length - 1];
    if (run && p.at - run[run.length - 1].at <= 2 * step) run.push(p);
    else out.push([p]);
  }
  return out;
}

// The bucket holding a moment, so a pin survives a change of range.
export function pointAt(h: StatsHistory, at: number): HistoryPoint | undefined {
  return h.points.find((p) => p.at <= at && at < p.at + h.step_ms);
}

function stepDecimals(step: number): number {
  if (!(step > 0)) return 2;
  let d = 0;
  while (d < 6 && Math.abs(step * 10 ** d - Math.round(step * 10 ** d)) > 1e-6) d++;
  return d;
}

// niceTicks picks round gridlines from 0 to at least max, about three of them.
export function niceTicks(max: number, metric: HistoryMetric): number[] {
  if (!(max > 0)) return [0];
  const unit = metric === 'memory' ? 1024 ** Math.max(0, Math.floor(Math.log(max) / Math.log(1024))) : 1;
  const raw = max / unit / 3;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = ([1, 2, 2.5, 5, 10].find((f) => f * mag >= raw) ?? 10) * mag * unit;
  const ticks = [0];
  while (ticks[ticks.length - 1] < max) ticks.push(ticks.length * step);
  return ticks;
}

// A CPU label carries the decimals its gridline step needs, so a quiet machine's
// steps of thousandths of a percent don't all round to 0%.
export function axisLabel(v: number, metric: HistoryMetric, step = 0): string {
  if (metric === 'cpu') return `${+v.toFixed(stepDecimals(step))}%`;
  if (v === 0) return '0';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${+v.toFixed(1)} ${units[i]}`;
}
