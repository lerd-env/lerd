import { apiJson } from '$lib/api';

/** What /api/sites/{domain}/build reports for a site's checkout. */
export interface SiteBuild {
  enabled: boolean;
  state: string;
  built: boolean;
  lines: string[];
}

/** A build in progress or a failed one: the states the badge and tab call out. */
export function buildActive(b: SiteBuild | null): boolean {
  return !!b && (b.state === 'building' || b.state === 'failed');
}

// There is no event for a build's progress, so the site page asks every two
// seconds, and stops at once for a site whose framework does not build.
export function watchSiteBuild(domain: string, branch: string, onUpdate: (b: SiteBuild | null) => void): () => void {
  const query = branch ? `?branch=${encodeURIComponent(branch)}` : '';
  const url = `/api/sites/${encodeURIComponent(domain)}/build${query}`;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let live = true;
  const load = async () => {
    let b: SiteBuild | null = null;
    try {
      b = await apiJson<SiteBuild>(url);
    } catch {
      b = null;
    }
    if (!live) return;
    onUpdate(b);
    if (b?.enabled !== false) timer = setTimeout(load, 2000);
  };
  void load();
  return () => {
    live = false;
    clearTimeout(timer);
  };
}
