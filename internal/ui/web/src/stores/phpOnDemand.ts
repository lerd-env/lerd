import { writable } from 'svelte/store';
import { apiFetch, decodeJSONResult, sharedJson } from '$lib/api';

// Global PHP-FPM pool mode (lerd php:ondemand): every FPM container at once.
export const fpmOnDemand = writable<boolean>(false);

export async function loadFpmOnDemand() {
  try {
    const res = await sharedJson<{ php_fpm_ondemand?: boolean }>('/api/settings');
    fpmOnDemand.set(Boolean(res.php_fpm_ondemand));
  } catch {
    /* keep previous */
  }
}

// Resolves to the host's error, or null once saved, so the page can show why a
// switch was refused (the native runtime, a failed restart).
export async function saveFpmOnDemand(enabled: boolean): Promise<string | null> {
  try {
    const res = await apiFetch('/api/settings/php-ondemand', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled })
    });
    const body = res.ok ? await decodeJSONResult<{ ok?: boolean; error?: string }>(res) : {};
    if (body.ok !== true) return body.error || `HTTP ${res.status}`;
    fpmOnDemand.set(enabled);
    return null;
  } catch (e) {
    return e instanceof Error ? e.message : String(e);
  }
}
