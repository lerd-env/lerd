import { postAction } from '$lib/api';
import type { Site } from './sites';
import { streamSteps } from '$lib/streamSteps';
import { m } from '../paraglide/messages.js';

export function addDomain(site: Site, name: string) {
  return postAction(
    `/api/sites/${encodeURIComponent(site.domain)}/domain:add?name=${encodeURIComponent(name)}`
  );
}

export function editDomain(site: Site, oldName: string, newName: string) {
  return postAction(
    `/api/sites/${encodeURIComponent(site.domain)}/domain:edit?old=${encodeURIComponent(
      oldName
    )}&new=${encodeURIComponent(newName)}`
  );
}

export function removeDomain(site: Site, name: string) {
  return postAction(
    `/api/sites/${encodeURIComponent(site.domain)}/domain:remove?name=${encodeURIComponent(name)}`
  );
}

// Manage Domains adds and removes an instance through lerd instance add and
// remove. The add runs setup and migrations, so it streams their lines to onLine.
// db is empty, a new database the setup migrates, or clone-main, a copy of the main's.
export async function addInstance(
  site: Site,
  name: string,
  db: 'empty' | 'clone-main' = 'empty',
  onLine: (line: string) => void = () => {}
): Promise<{ ok: boolean; error?: string; warnings?: string[] }> {
  let result: { ok: boolean; error?: string; warnings?: string[] } = { ok: false, error: m.common_requestFailed() };
  try {
    await streamSteps(
      `/api/sites/${encodeURIComponent(site.domain)}/instance:add?name=${encodeURIComponent(name)}&db=${db}`,
      (ev) => {
        if (ev.done) result = { ok: Boolean(ev.ok), error: ev.error, warnings: ev.warnings };
        else if (ev.line) onLine(ev.line);
      }
    );
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
  return result;
}

export function removeInstance(site: Site, name: string) {
  return postAction(
    `/api/sites/${encodeURIComponent(site.domain)}/instance:remove?name=${encodeURIComponent(name)}`
  );
}
