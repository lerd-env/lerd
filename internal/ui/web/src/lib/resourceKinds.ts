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

// The same colours as text, for SVG marks drawn in currentColor.
export const KIND_INKS: Record<KindGroup, string> = {
  services: 'text-sky-600',
  sites: 'text-fuchsia-500',
  lerd: 'text-teal-600',
  vm: 'text-orange-600',
  other: 'text-gray-400 dark:text-gray-500'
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

export interface KindTotal {
  group: KindGroup;
  bytes: number;
  cpu: number;
  count: number;
}

// The VM's own row is its whole footprint, which already holds the containers
// running in it (all of them, `held`, orphans included), so the VM counts only
// what it holds beyond them instead of counting those containers twice.
export function kindTotals(rows: ContainerStat[], held: ContainerStat[] = rows): KindTotal[] {
  const sums = new Map<KindGroup, KindTotal>();
  let inVMBytes = 0;
  let inVMCPU = 0;
  for (const r of rows) {
    const group = kindGroup(r);
    const t = sums.get(group) ?? { group, bytes: 0, cpu: 0, count: 0 };
    t.bytes += r.mem_bytes;
    t.cpu += r.cpu_percent;
    t.count++;
    sums.set(group, t);
  }
  for (const r of held) {
    if (!r.in_vm) continue;
    inVMBytes += r.mem_bytes;
    inVMCPU += r.cpu_percent;
  }
  const vm = sums.get('vm');
  if (vm) {
    vm.bytes = Math.max(0, vm.bytes - inVMBytes);
    vm.cpu = Math.max(0, vm.cpu - inVMCPU);
  }
  return KIND_GROUPS.filter((g) => sums.has(g)).map((g) => sums.get(g)!);
}

export function memorySegments(totals: KindTotal[], total: number): { group: KindGroup; bytes: number; pct: number }[] {
  if (total <= 0) return [];
  return totals.filter((t) => t.bytes > 0).map((t) => ({ group: t.group, bytes: t.bytes, pct: (t.bytes / total) * 100 }));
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

export interface SiteGroup {
  /** Empty for the rows every site shares, such as a shared PHP pool. */
  site: string;
  bytes: number;
  cpu: number;
  rows: ContainerStat[];
}

// The rows a site runs on its own, heaviest site first, with the shared ones last.
export function siteGroups(rows: ContainerStat[], by: ResourceSort): SiteGroup[] {
  const groups = new Map<string, SiteGroup>();
  for (const r of sortRows(rows, by)) {
    const site = r.site ?? '';
    const g = groups.get(site) ?? { site, bytes: 0, cpu: 0, rows: [] };
    g.bytes += r.mem_bytes;
    g.cpu += r.cpu_percent;
    g.rows.push(r);
    groups.set(site, g);
  }
  const key = (g: SiteGroup) => (by === 'memory' ? [g.bytes, g.cpu] : [g.cpu, g.bytes]);
  return [...groups.values()].sort((a, b) => {
    if (!a.site !== !b.site) return a.site ? -1 : 1;
    const [a1, a2] = key(a);
    const [b1, b2] = key(b);
    return b1 - a1 || b2 - a2 || a.site.localeCompare(b.site);
  });
}
