import { apiJson } from '$lib/api';
import type { TimeRange } from '$stores/analytics';

// One row of the Resources card over time, tagged the way /api/stats tags it.
export interface HistorySeries {
  name: string;
  kind?: string;
  site?: string;
  worker?: string;
  worktree?: string;
  instance?: string;
  in_vm?: boolean;
}

// A series' average over one bucket; s indexes StatsHistory.series.
export interface HistoryRow {
  s: number;
  mem_bytes: number;
  cpu_percent: number;
}

export interface HistoryPoint {
  at: number;
  host_mem_bytes: number;
  rows: HistoryRow[];
}

// A bucket nothing was sampled in is left out, so a longer gap than step_ms
// between points is time lerd was not running.
export interface StatsHistory {
  range: TimeRange;
  /** The server's time when it answered, in unix milliseconds. */
  now?: number;
  step_ms: number;
  series: HistorySeries[];
  points: HistoryPoint[];
}

export function loadStatsHistory(range: TimeRange): Promise<StatsHistory> {
  return apiJson<StatsHistory>(`/api/stats/history?range=${range}`);
}
