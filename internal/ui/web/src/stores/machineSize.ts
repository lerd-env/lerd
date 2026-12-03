import { writable } from 'svelte/store';
import { apiJson } from '$lib/api';

// MachineSize mirrors cli.MachineSize: the Podman Machine's memory and the
// range the slider offers. max_mib 0 means there is nothing to offer (not macOS,
// or the host's memory is unknown).
export interface MachineSize {
  current_mib: number;
  min_mib: number;
  max_mib: number;
  step_mib: number;
  container_mib: number;
}

export const machineSize = writable<MachineSize | null>(null);

export async function loadMachineSize() {
  try {
    machineSize.set(await apiJson<MachineSize>('/api/machine/size'));
  } catch {
    /* keep previous */
  }
}
