import { writable } from 'svelte/store';
import { apiJson, apiFetch } from '$lib/api';
import { pollWhileVisible } from '$lib/pollWhileVisible';

// A language runtime a framework definition declares, which lerd installs with mise.
export interface RuntimeInfo {
  tool: string;
  name: string;
  label: string;
  installed: boolean;
  frameworks: string[];
  // Domains of the linked sites whose framework runs on it.
  sites?: string[] | null;
  // What lerd's mise installed; empty when the runtime came some other way.
  version?: string;
  latest?: string;
  update_available?: boolean;
  // The other versions mise holds, kept for projects' own configs.
  other_versions?: string[] | null;
}

export const runtimes = writable<RuntimeInfo[]>([]);

export async function loadRuntimes() {
  try {
    const list = await apiJson<RuntimeInfo[]>('/api/runtimes');
    runtimes.set(Array.isArray(list) ? list : []);
  } catch {
    /* keep previous */
  }
}

// checkRuntimes asks mise past the day-long saved answer, so a new release
// shows up without waiting it out.
export async function checkRuntimes(): Promise<{ ok: boolean; runtimes?: RuntimeInfo[] }> {
  try {
    const res = await apiFetch('/api/runtimes/check', { method: 'POST' });
    const out = (await res.json()) as { ok?: boolean; runtimes?: RuntimeInfo[] };
    if (out.runtimes) runtimes.set(out.runtimes);
    return { ok: out.ok === true, runtimes: out.runtimes };
  } catch {
    return { ok: false };
  }
}

// setRuntimeDefault makes a version mise holds its global default.
export async function setRuntimeDefault(tool: string, version: string): Promise<boolean> {
  try {
    const q = `name=${encodeURIComponent(tool)}&version=${encodeURIComponent(version)}`;
    const res = await apiFetch(`/api/runtimes/default?${q}`, { method: 'POST' });
    const out = (await res.json().catch(() => ({}))) as { ok?: boolean };
    return out.ok === true;
  } catch {
    return false;
  }
}

// watchRuntimes keeps an open dashboard current the way Node's list is kept;
// the server answers from its saved copy, so the poll stays cheap.
export function watchRuntimes(): () => void {
  return pollWhileVisible(() => void loadRuntimes(), 5 * 60_000);
}
