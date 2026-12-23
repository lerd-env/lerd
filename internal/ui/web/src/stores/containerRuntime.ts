import { writable } from 'svelte/store';
import { apiFetch, sharedJson } from '$lib/api';
import { readSSE } from '$lib/sse';

export type ContainerRuntime = 'podman' | 'apple';

export const containerRuntime = writable<ContainerRuntime>('podman');
export const containerRuntimeApplies = writable<boolean>(false);
export const containerRuntimeLoading = writable<boolean>(false);

interface SettingsResponse {
  container_runtime?: string;
  container_runtime_applies?: boolean;
}

// Anything unrecognised is podman, matching the daemon.
function normalize(v: string | undefined): ContainerRuntime {
  return v === 'apple' ? 'apple' : 'podman';
}

export async function loadContainerRuntime() {
  try {
    const res = await sharedJson<SettingsResponse>('/api/settings');
    containerRuntime.set(normalize(res.container_runtime));
    containerRuntimeApplies.set(Boolean(res.container_runtime_applies));
  } catch {
    containerRuntimeApplies.set(false);
  }
}

// Streamed: the switch starts each running service on the new runtime and
// waits for it, which takes long enough that the progress is worth showing.
export async function setContainerRuntime(mode: ContainerRuntime, onLine?: (line: string) => void) {
  containerRuntimeLoading.set(true);
  try {
    const res = await apiFetch('/api/settings/container-runtime', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode })
    });
    let result: { ok?: boolean; error?: string } = {};
    await readSSE(res, (event, data) => {
      if (event === 'done') {
        try {
          result = JSON.parse(data);
        } catch {
          result = { ok: false, error: 'bad done payload' };
        }
        return;
      }
      onLine?.(data);
    });
    if (result.ok) containerRuntime.set(mode);
    return { ok: Boolean(result.ok), error: result.error };
  } finally {
    containerRuntimeLoading.set(false);
  }
}
