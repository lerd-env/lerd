import { it, expect, vi } from 'vitest';
import { get } from 'svelte/store';

// The hourly catalog check can bring a plugin that fits a site whose menu
// loaded its suggestions before it, so those sites ask again.
it('reloads the suggestions it holds after the catalog check', async () => {
  let reply: object[] = [];
  globalThis.fetch = vi.fn(async () => new Response(JSON.stringify(reply))) as unknown as typeof fetch;
  const { pluginSuggestions, loadPluginSuggestions } = await import('./pluginSuggestions');
  const { wsMessage } = await import('$lib/ws');
  await loadPluginSuggestions('shop');
  expect(get(pluginSuggestions).shop).toEqual([]);

  reply = [{ name: 'fresh', installed: false, compatible: true }];
  wsMessage.set({ type: 'plugins' });
  await vi.waitFor(() => expect(get(pluginSuggestions).shop?.map((e) => e.name)).toEqual(['fresh']));
});
