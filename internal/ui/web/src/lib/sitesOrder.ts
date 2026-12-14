import type { Site } from '$stores/sites';
import type { SitesSort } from '$stores/sitesSort';
import { UNGROUPED } from '$stores/workspaces';

// Orders the sites list for a display sort mode. 'recent' and 'used' read the
// request store's traffic figures, which cover the store's retention window and
// count only the requests the app actually served. A site with no traffic in the
// window sorts below every site that has some, and alphabetically among the
// others, so the untrafficked tail is stable rather than arbitrary.
export function sortSites(list: Site[], mode: SitesSort): Site[] {
  const out = [...list];
  switch (mode) {
    case 'alpha':
      return out.sort(byDomain);
    case 'recent':
      return out.sort(byTraffic((s) => s.last_request_at ?? 0));
    case 'used':
      return out.sort(byTraffic((s) => s.request_count ?? 0));
    case 'newest':
      return out.reverse();
    case 'manual':
    default:
      return out;
  }
}

function byDomain(a: Site, b: Site): number {
  return a.domain.localeCompare(b.domain);
}

function byTraffic(measure: (s: Site) => number) {
  return (a: Site, b: Site) => {
    const av = measure(a);
    const bv = measure(b);
    return av === bv ? byDomain(a, b) : bv - av;
  };
}

export interface SiteGroup {
  main: Site;
  secondaries: Site[];
}

export interface SiteSection {
  workspace: string; // UNGROUPED for the trailing unlabelled section
  groups: SiteGroup[];
}

// The active subdomain sites pinned under a main, drawn from the given list.
export function secondariesOf(list: Site[], main: Site): Site[] {
  if (!main.group) return [];
  return list.filter((x) => !x.paused && x.group === main.group && x.group_subdomain);
}

export function sectionOf(s: Site, workspaces: string[]): string {
  return s.workspace && workspaces.includes(s.workspace) ? s.workspace : UNGROUPED;
}

// The Sites tab layout, shared so the dashboard never contradicts it: only mains
// are sorted, each carries its secondaries, and sections follow the workspace
// order with ungrouped last. Orphans are secondaries whose main is not listed.
export function groupSites(
  active: Site[],
  workspaces: string[],
  mode: SitesSort
): { sections: SiteSection[]; orphans: Site[] } {
  const sections = [...workspaces, UNGROUPED].map((workspace) => ({ workspace, groups: [] as SiteGroup[] }));
  const byKey = new Map(sections.map((x) => [x.workspace, x]));
  const covered = new Set<string>();
  for (const main of sortSites(active.filter((s) => !s.group_subdomain), mode)) {
    const secondaries = secondariesOf(active, main);
    for (const sec of secondaries) covered.add(sec.domain);
    byKey.get(sectionOf(main, workspaces))!.groups.push({ main, secondaries });
  }
  const orphans = active.filter((s) => s.group_subdomain && !covered.has(s.domain));
  return { sections, orphans };
}
