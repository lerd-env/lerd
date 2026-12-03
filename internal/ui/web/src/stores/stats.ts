import { writable } from 'svelte/store';
import { apiJson } from '$lib/api';
import { pollWhileVisible } from '$lib/pollWhileVisible';

export interface ContainerStat {
  name: string;
  cpu_percent: number;
  mem_bytes: number;
  mem_limit_bytes: number;
  mem_percent: number;
  // A service container no installed service owns.
  orphaned?: boolean;
  // What the row is, and the site it belongs to when it belongs to one.
  kind?: 'service' | 'site_runtime' | 'worker' | 'native_php' | 'lerd' | 'orphaned' | 'vm';
  site?: string;
}

// The store name of the worker a row runs. A unit is lerd-<worker>-<site>, a
// worktree's adds -<worktree>, so the worker is what comes before the site.
export function workerOf(c: ContainerStat): string {
  const body = c.name.replace(/^lerd-/, '');
  const at = c.site ? body.indexOf('-' + c.site) : -1;
  return at > 0 ? body.slice(0, at) : body.split('-')[0];
}

// Whether a worker row runs for one of its site's worktrees rather than the site.
export function onWorktree(c: ContainerStat): boolean {
  return !!c.site && c.name.includes('-' + c.site + '-');
}

export interface StatsResponse {
  containers: ContainerStat[];
  total_cpu_percent: number;
  total_mem_bytes: number;
  host_mem_bytes: number;
  // Where containers run in a VM (macOS), what they hold of its memory.
  vm_used_bytes?: number;
  vm_mem_bytes?: number;
  // With the VM's own footprint known: lerd's processes plus the VM, on the host.
  host_used_bytes?: number;
  // What the Podman machine was given, on macOS.
  vm?: { name: string; cpus: number; memory_bytes: number; disk_bytes: number };
  updated_at: string;
  available: boolean;
}

const empty: StatsResponse = {
  containers: [],
  total_cpu_percent: 0,
  total_mem_bytes: 0,
  host_mem_bytes: 0,
  updated_at: '',
  available: false
};

export const stats = writable<StatsResponse>(empty);
export const statsLoaded = writable<boolean>(false);

// Must stay below CacheTTL in internal/stats/stats.go, and is mirrored by
// statsClientPollInterval in internal/ui/stats.go. The endpoint is backed by a
// ~2s streaming podman stats, so a slower poll misses the cache every time.
const POLL_INTERVAL_MS = 15000;

let inflight = false;

export async function loadStats(): Promise<void> {
  if (inflight) return;
  inflight = true;
  try {
    const res = await apiJson<StatsResponse>('/api/stats');
    stats.set({ ...empty, ...res });
    statsLoaded.set(true);
  } catch {
    // Keep whatever we had, but record that a fetch finished: otherwise the
    // widget sits on its loading message claiming to read stats it gave up on.
    statsLoaded.set(true);
  } finally {
    inflight = false;
  }
}

// startStatsPolling polls every 15s while the dashboard is visible, so a
// backgrounded tab stops shelling out to podman; the WS pipeline keeps the
// rest of the dashboard live meanwhile.
export function startStatsPolling(): () => void {
  return pollWhileVisible(() => void loadStats(), POLL_INTERVAL_MS);
}

export function formatBytes(b: number): string {
  if (b < 1024) return b + ' B';
  const kb = b / 1024;
  if (kb < 1024) return kb.toFixed(1) + ' KB';
  const mb = kb / 1024;
  if (mb < 1024) return mb.toFixed(0) + ' MB';
  const gb = mb / 1024;
  return gb.toFixed(2) + ' GB';
}
