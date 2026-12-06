import type { ContainerStat } from '$stores/stats';

// What the Resources card splits memory by, in the order the bar draws them.
export type KindGroup = 'services' | 'sites' | 'lerd' | 'vm' | 'other';
export const KIND_GROUPS: KindGroup[] = ['services', 'sites', 'lerd', 'vm', 'other'];

// Fixed per kind, never per rank, and validated for colourblind separation on both surfaces.
export const KIND_COLORS: Record<KindGroup, string> = {
  services: 'bg-sky-600',
  sites: 'bg-fuchsia-500',
  lerd: 'bg-teal-600',
  vm: 'bg-orange-600',
  other: 'bg-gray-400 dark:bg-gray-500'
};

export function kindGroup(c: ContainerStat): KindGroup {
  switch (c.kind) {
    case 'service':
      return 'services';
    case 'site_runtime':
    case 'worker':
    case 'native_php':
      return 'sites';
    case 'lerd':
      return 'lerd';
    case 'vm':
      return 'vm';
    default:
      return 'other';
  }
}

export function kindTotals(rows: ContainerStat[]): { group: KindGroup; bytes: number }[] {
  const sums = new Map<KindGroup, number>();
  for (const r of rows) sums.set(kindGroup(r), (sums.get(kindGroup(r)) ?? 0) + r.mem_bytes);
  return KIND_GROUPS.filter((g) => (sums.get(g) ?? 0) > 0).map((group) => ({ group, bytes: sums.get(group)! }));
}

export function memorySegments(rows: ContainerStat[], total: number): { group: KindGroup; bytes: number; pct: number }[] {
  if (total <= 0) return [];
  return kindTotals(rows).map((t) => ({ ...t, pct: (t.bytes / total) * 100 }));
}

export type ResourceSort = 'memory' | 'cpu';

export function sortRows(rows: ContainerStat[], by: ResourceSort): ContainerStat[] {
  const key = (c: ContainerStat) => (by === 'memory' ? [c.mem_bytes, c.cpu_percent] : [c.cpu_percent, c.mem_bytes]);
  return [...rows].sort((a, b) => {
    const [a1, a2] = key(a);
    const [b1, b2] = key(b);
    return b1 - a1 || b2 - a2 || a.name.localeCompare(b.name);
  });
}
