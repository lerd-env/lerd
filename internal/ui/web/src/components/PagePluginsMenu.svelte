<script lang="ts">
  import { onMount } from 'svelte';
  import Popover from './Popover.svelte';
  import Icon from './Icon.svelte';
  import { tooltip } from '$lib/tooltip';
  import { notifyLocalFailure } from '$lib/notify';
  import { loadPagePlugins, setPagePlugin, siteSwitches, type PagePlugin, type PagePluginKind } from '$stores/plugins';
  import {
    pluginSuggestions,
    dismissedPluginSuggestions,
    loadPluginSuggestions,
    unseenSuggestions,
    dismissPluginSuggestions
  } from '$stores/pluginSuggestions';
  import { goToTab } from '$stores/route';
  import { sites } from '$stores/sites';
  import { m } from '../paraglide/messages.js';

  // Switches what plugins put on one site: scripts on its pages, cards on its
  // Overview and tabs beside it, and points at catalog plugins suggested for
  // it. Draws nothing until there is one of those, so the header stays as it was.

  interface Props {
    site: string;
    class?: string;
  }
  let { site, class: cls = '' }: Props = $props();

  const uid = $props.id();
  let busy = $state('');
  const list = $derived($siteSwitches[site] ?? []);
  const suggested = $derived($pluginSuggestions[site] ?? []);
  const unseen = $derived(unseenSuggestions(suggested, $dismissedPluginSuggestions[site]));
  // Tabs are on until hidden, so only an opt-in switch lights the icon.
  const anyOn = $derived(list.some((p) => p.on && p.kind !== 'site_tab'));
  // One row per plugin and a column per kind any of them has, so a plugin's
  // name and description show once however many switches it brings.
  const columns = $derived(
    [
      { kind: 'page_script' as PagePluginKind, title: m.sites_pagePlugins_scripts(), hint: m.sites_pagePlugins_scriptsHint() },
      { kind: 'overview_card' as PagePluginKind, title: m.sites_tabs_overview(), hint: '' },
      { kind: 'site_tab' as PagePluginKind, title: m.sites_pagePlugins_tabs(), hint: '' }
    ].filter((c) => list.some((p) => p.kind === c.kind))
  );
  const rows = $derived(
    [...new Set(list.map((p) => p.name))].map((name) => ({
      name,
      description: list.find((p) => p.name === name)?.description,
      switches: columns.map((c) => list.find((p) => p.name === name && p.kind === c.kind))
    }))
  );

  // What a checkbox does, in words: the plugin, then the column's own hint.
  const describe = (description: string | undefined, hint: string) =>
    [description?.replace(/\.$/, ''), hint].filter(Boolean).join('. ');

  onMount(() => {
    loadPagePlugins(site).catch(() => {});
  });

  // What suggestions match on, so a service or worktree added while the page is open asks again.
  const facts = $derived.by(() => {
    const s = $sites.find((x) => x.name === site);
    return JSON.stringify([s?.framework, s?.services, s?.has_database, s?.worktrees?.length]);
  });
  $effect(() => {
    void facts;
    loadPluginSuggestions(site).catch(() => {});
  });

  function browse(close: () => void) {
    dismissPluginSuggestions(site, suggested.map((e) => e.name));
    close();
    goToTab('plugins', 'browse/for/' + encodeURIComponent(site));
  }

  function dismiss(close: () => void) {
    dismissPluginSuggestions(site, suggested.map((e) => e.name));
    close();
  }

  async function flip(p: PagePlugin, box: HTMLInputElement) {
    busy = p.kind + ':' + p.name;
    try {
      await setPagePlugin(site, p.name, p.kind, !p.on);
    } catch (err) {
      box.checked = p.on;
      notifyLocalFailure('page_plugin', m.sites_pagePlugins_label(), err instanceof Error ? err.message : String(err));
    } finally {
      busy = '';
    }
  }
</script>

<!-- Dismissed suggestions alone do not keep a slot, so the header goes back to how it was. -->
{#if list.length > 0 || unseen.length > 0}
  <div class="{cls} items-center">
    <Popover label={m.sites_pagePlugins_label()} align="right" width={320}>
      {#snippet triggerButton(toggle, open)}
        <button
          type="button"
          onclick={() => {
            // Read again on every open, so a switch made in another dashboard shows.
            if (!open) loadPagePlugins(site).catch(() => {});
            toggle();
          }}
          aria-label={m.sites_pagePlugins_label()}
          aria-expanded={open}
          {@attach tooltip(() => m.sites_pagePlugins_label())}
          class="relative w-8 h-8 flex items-center justify-center rounded-md transition-colors {anyOn
            ? 'text-emerald-500 dark:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-900/20'
            : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5'}"
        >
          <Icon name="puzzle" class="w-4 h-4" />
          {#if unseen.length > 0}
            <span
              class="absolute -top-0.5 -right-0.5 flex items-center justify-center w-3.5 h-3.5 rounded-full bg-sky-600 text-white text-[9px] font-semibold leading-none"
              aria-label={m.sites_pluginSuggest_badge({ count: unseen.length })}
            >{unseen.length > 9 ? '9+' : unseen.length}</span>
          {/if}
        </button>
      {/snippet}
      {#snippet children(close)}
        {#if list.length > 0}
        <table class="w-full my-1.5">
          <thead>
            <tr class="text-[10px] font-semibold uppercase tracking-wider text-gray-400">
              <th class="px-3 py-1.5"></th>
              {#each columns as c (c.kind)}
                <th class="px-2 py-1.5 text-center font-semibold" {@attach tooltip(() => c.hint || undefined)}>{c.title}</th>
              {/each}
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-lerd-border">
            {#each rows as r (r.name)}
              <tr>
                <td class="px-3 py-2">
                  <span class="text-sm font-medium text-gray-900 dark:text-white" {@attach tooltip(() => ({ label: r.description ?? '', maxWidth: 280 }))}>{r.name}</span>
                </td>
                {#each r.switches as p, i (columns[i].kind)}
                  <td class="px-2 py-2 text-center">
                    {#if p}
                      <input
                        type="checkbox"
                        class="align-middle accent-lerd-red disabled:opacity-50"
                        aria-label="{p.name}: {columns[i].title}"
                        aria-describedby="{uid}-{r.name}-{columns[i].kind}"
                        {@attach tooltip(() => ({ label: describe(r.description, columns[i].hint), maxWidth: 280 }))}
                        checked={p.on}
                        disabled={busy !== ''}
                        onchange={(e) => flip(p, e.currentTarget)}
                      />
                      <span id="{uid}-{r.name}-{columns[i].kind}" class="sr-only">{describe(r.description, columns[i].hint)}</span>
                    {/if}
                  </td>
                {/each}
              </tr>
            {/each}
          </tbody>
        </table>
        {/if}
        {#if suggested.length > 0}
          <div class="px-3 py-2.5 {list.length > 0 ? 'border-t border-gray-100 dark:border-lerd-border' : ''}">
            <p class="text-xs text-gray-700 dark:text-gray-200">
              {suggested.length === 1 ? m.sites_pluginSuggest_one() : m.sites_pluginSuggest_many({ count: suggested.length })}
            </p>
            <div class="mt-1.5 flex items-center justify-between gap-3">
              <button type="button" onclick={() => browse(close)} class="text-xs font-medium text-lerd-red hover:underline">
                {m.sites_pluginSuggest_browse()}
              </button>
              {#if unseen.length > 0}
                <button type="button" onclick={() => dismiss(close)} class="text-xs text-gray-400 hover:text-gray-600 dark:hover:text-gray-300">
                  {m.sites_pluginSuggest_dismiss()}
                </button>
              {/if}
            </div>
          </div>
        {/if}
      {/snippet}
    </Popover>
  </div>
{/if}
