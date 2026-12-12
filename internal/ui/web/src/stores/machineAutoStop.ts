import { writable } from 'svelte/store';
import { apiFetch, sharedJson } from '$lib/api';

// Whether the Podman Machine may stay stopped while nothing needs it. Applies
// only on macOS with native PHP, where the VM runs nothing else.
export const machineAutoStop = writable<boolean>(false);
export const machineAutoStopApplies = writable<boolean>(false);

interface SettingsResponse {
  machine_auto_stop?: boolean;
  machine_auto_stop_applies?: boolean;
}

export async function loadMachineAutoStop() {
  try {
    const res = await sharedJson<SettingsResponse>('/api/settings');
    machineAutoStop.set(Boolean(res.machine_auto_stop));
    machineAutoStopApplies.set(Boolean(res.machine_auto_stop_applies));
  } catch {
    /* keep previous */
  }
}

// Turning it on can stop the VM, and a refusal comes back as ok: false.
export async function toggleMachineAutoStop(enable: boolean): Promise<boolean> {
  try {
    const res = await apiFetch('/api/settings/machine-auto-stop', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled: enable })
    });
    const saved = res.ok && Boolean((await res.json()).ok);
    if (saved) machineAutoStop.set(enable);
    return saved;
  } catch {
    return false;
  }
}
