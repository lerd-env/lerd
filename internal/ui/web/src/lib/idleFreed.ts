import { formatBytes } from '$stores/stats';
import { m } from '../paraglide/messages.js';

// What idle-suspend freed by putting something to sleep, and how much of it
// was inside the Podman VM rather than on the host.
export interface IdleFreed {
  bytes: number;
  in_vm_bytes?: number;
}

export function addFreed(list: (IdleFreed | undefined)[]): Required<IdleFreed> {
  const out = { bytes: 0, in_vm_bytes: 0 };
  for (const f of list) {
    out.bytes += f?.bytes ?? 0;
    out.in_vm_bytes += f?.in_vm_bytes ?? 0;
  }
  return out;
}

// The suspended count, with what it freed once that is known. Memory freed in
// the VM stays with the VM, so it is never worded as given back to the host.
export function asleepLabel(count: number, total: number, freed: Required<IdleFreed>): string {
  const size = formatBytes(freed.bytes);
  if (freed.bytes <= 0) return m.dashboard_services_asleep({ count, total });
  if (freed.in_vm_bytes <= 0) return m.dashboard_idle_freed({ count, total, size });
  if (freed.in_vm_bytes >= freed.bytes) return m.dashboard_idle_freedInVm({ count, total, size });
  return m.dashboard_idle_freedSplit({ count, total, size, vm: formatBytes(freed.in_vm_bytes) });
}
