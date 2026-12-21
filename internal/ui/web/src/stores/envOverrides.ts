import { apiJson } from '$lib/api';
import { streamSteps } from '$lib/streamSteps';
import type { Site } from './sites';
import { m } from '../paraglide/messages.js';

// The env_overrides of a site's own .lerd.yaml; values come only with full access.
export async function loadSiteEnvOverrides(site: Site): Promise<Record<string, string>> {
  const res = await apiJson<{ values: Record<string, string> }>(`/api/sites/${encodeURIComponent(site.domain)}/env-overrides`);
  return res.values ?? {};
}

// Replaces them whole, then streams lerd env, which writes them into the site's .env.
export async function saveSiteEnvOverrides(site: Site, values: Record<string, string>): Promise<{ ok: boolean; error?: string }> {
  let result: { ok: boolean; error?: string } = { ok: false, error: m.common_requestFailed() };
  try {
    await streamSteps(
      `/api/sites/${encodeURIComponent(site.domain)}/env-overrides`,
      (ev) => {
        if (ev.done) result = { ok: Boolean(ev.ok), error: ev.error };
      },
      { values }
    );
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
  return result;
}
