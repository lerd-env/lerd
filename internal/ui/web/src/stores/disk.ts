import { m } from '../paraglide/messages.js';
import { writable } from 'svelte/store';
import { apiJson, apiFetch } from '$lib/api';
import { pollWhileVisible } from '$lib/pollWhileVisible';

export interface DiskImage {
  id: string;
  desc: string;
  owner: string;
  bytes: number;
}

export interface UsedImage {
  ref: string;
  in_use: boolean;
  bytes: number;
}

export interface DiskSnapshot {
  available: boolean;
  used_by_lerd_bytes: number;
  used_images: UsedImage[];
  reclaimable_bytes: number;
  lerd_bytes: number;
  other_bytes: number;
  images: DiskImage[];
  held_bytes: number;
  held_count: number;
  /** The Podman Machine's disk left behind while services run on Apple. */
  podman_vm_bytes: number;
}

const empty: DiskSnapshot = {
  available: false,
  used_by_lerd_bytes: 0,
  used_images: [],
  reclaimable_bytes: 0,
  lerd_bytes: 0,
  other_bytes: 0,
  images: [],
  held_bytes: 0,
  held_count: 0,
  podman_vm_bytes: 0
};

export const disk = writable<DiskSnapshot>(empty);
export const diskLoaded = writable<boolean>(false);

// Reclaimable disk comes from a full podman image scan, far heavier than the
// stats poll and slow to change, so it refreshes every few minutes. A reclaim
// reloads it at once through runCleanup.
const POLL_INTERVAL_MS = 300_000;

let inflight: Promise<boolean> | null = null;

// loadDisk joins a read already under way rather than starting another, and
// reports whether one landed; a failed read keeps the previous snapshot.
export function loadDisk(): Promise<boolean> {
  inflight ??= (async () => {
    try {
      const res = await apiJson<DiskSnapshot>('/api/disk');
      disk.set({ ...empty, ...res });
      diskLoaded.set(true);
      return true;
    } catch {
      return false;
    } finally {
      inflight = null;
    }
  })();
  return inflight;
}

// refreshDisk waits out a read that may predate a change, then reads afresh.
export async function refreshDisk(): Promise<boolean> {
  if (inflight) await inflight;
  return loadDisk();
}

// startDiskPolling mirrors the stats loop: an immediate fetch, then a slow poll
// gated by the Page Visibility API so a backgrounded tab stops scanning images.
export function startDiskPolling(): () => void {
  return pollWhileVisible(() => void loadDisk(), POLL_INTERVAL_MS);
}

export interface CleanupResult {
  ok: boolean;
  removed: number;
  reclaimedBytes: number;
  /** Whether the snapshot was read again after the reclaim. */
  refreshed: boolean;
  error?: string;
}

// runCleanup reclaims the reclaimable disk. The daemon re-inspects and applies
// its own fresh plan, so the client never sends a target list. A successful run
// reads the snapshot again and reports whether that landed.
export async function runCleanup(): Promise<CleanupResult> {
  try {
    const res = await apiFetch('/api/disk', { method: 'POST' });
    const data = (await res.json()) as {
      ok?: boolean;
      removed?: number;
      reclaimed_bytes?: number;
      error?: string;
    };
    const refreshed = data.ok ? await refreshDisk() : false;
    return {
      ok: Boolean(data.ok),
      removed: data.removed ?? 0,
      reclaimedBytes: data.reclaimed_bytes ?? 0,
      refreshed,
      error: data.error
    };
  } catch (e) {
    return {
      ok: false,
      removed: 0,
      reclaimedBytes: 0,
      refreshed: false,
      error: e instanceof Error ? e.message : m.common_requestFailed()
    };
  }
}

// removePodmanVM deletes the Podman Machine left behind on Apple's runtime, then
// reads the snapshot again so the dialog drops it.
export async function removePodmanVM(): Promise<{ ok: boolean; error?: string }> {
  try {
    const res = await apiFetch('/api/disk/podman-vm', { method: 'POST' });
    const data = (await res.json()) as { ok?: boolean; error?: string };
    if (data.ok) await refreshDisk();
    return { ok: Boolean(data.ok), error: data.error };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}
