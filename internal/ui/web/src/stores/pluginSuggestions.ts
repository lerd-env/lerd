import { get, writable } from 'svelte/store';
import { apiJson } from '$lib/api';
import { wsMessage } from '$lib/ws';
import type { CatalogEntry } from './plugins';

// Catalog plugins suggested for a site, keyed by site. The badge counts the ones
// not dismissed yet, so a plugin that starts matching later lights it again.
export const pluginSuggestions = writable<Record<string, CatalogEntry[]>>({});

const STORAGE_KEY = 'lerd-dismissed-plugin-suggestions';

function readDismissed(): Record<string, string[]> {
  try {
    const v = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}');
    return v && typeof v === 'object' && !Array.isArray(v) ? v : {};
  } catch {
    return {};
  }
}

export const dismissedPluginSuggestions = writable<Record<string, string[]>>(readDismissed());

dismissedPluginSuggestions.subscribe((v) => {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(v));
  } catch {
    /* no-op */
  }
});

export async function loadPluginSuggestions(site: string): Promise<CatalogEntry[]> {
  const list = await apiJson<CatalogEntry[]>('/api/plugin-suggestions?site=' + encodeURIComponent(site));
  const entries = Array.isArray(list) ? list : [];
  pluginSuggestions.update((all) => ({ ...all, [site]: entries }));
  return entries;
}

// The hourly catalog check can bring a plugin that fits a site already loaded.
wsMessage.subscribe((msg) => {
  if (msg?.type !== 'plugins') return;
  for (const site of Object.keys(get(pluginSuggestions))) loadPluginSuggestions(site).catch(() => {});
});

// The suggestions the user has not dismissed for this site.
export function unseenSuggestions(list: CatalogEntry[], dismissed: string[] = []): CatalogEntry[] {
  return list.filter((e) => !dismissed.includes(e.name));
}

export function dismissPluginSuggestions(site: string, names: string[]) {
  dismissedPluginSuggestions.update((all) => ({
    ...all,
    [site]: [...new Set([...(all[site] ?? []), ...names])]
  }));
}
