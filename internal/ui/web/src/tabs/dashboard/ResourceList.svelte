<script lang="ts">
  import ResourceRow from './ResourceRow.svelte';
  import Icon from '$components/Icon.svelte';
  import { formatBytes, type ContainerStat } from '$stores/stats';
  import { siteGroups, type ResourceSort } from '$lib/resourceKinds';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    rows: ContainerStat[];
    by: ResourceSort;
    onsort: (by: ResourceSort) => void;
    onnavigate?: () => void;
    /** Groups the rows under the site each runs for, with a total per site. */
    bySite?: boolean;
  }
  let { rows, by, onsort, onnavigate, bySite = false }: Props = $props();

  const groups = $derived(bySite ? siteGroups(rows, by) : []);
</script>

{#snippet column(key: ResourceSort, label: string, width: string)}
  <button
    type="button"
    data-resources-sort={key}
    aria-pressed={by === key}
    onclick={() => onsort(key)}
    class="shrink-0 {width} inline-flex items-center justify-end gap-0.5 rounded uppercase tracking-wide focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40 {by === key
      ? 'text-gray-900 dark:text-white'
      : 'hover:text-gray-700 dark:hover:text-gray-200'}"
  >
    {#if by === key}<Icon name="chevron" class="w-3 h-3" />{/if}{label}
  </button>
{/snippet}

<div data-resources-head class="flex items-center gap-2 text-[10px] font-semibold text-gray-500 dark:text-gray-400 uppercase tracking-wide">
  <span class="flex-1">{m.dashboard_resources_top()}</span>
  {@render column('memory', m.dashboard_resources_memory(), 'w-16')}
  {@render column('cpu', m.dashboard_resources_cpu(), 'w-14')}
</div>
<div data-resources-list class="-mx-3">
  {#if bySite}
    {#each groups as g (g.site)}
      <div class="mt-2 first:mt-0">
        <div data-site-group={g.site || 'shared'} class="flex items-center gap-2 px-3 py-1 text-xs font-semibold text-gray-800 dark:text-gray-100 border-b border-gray-100 dark:border-lerd-border">
          <span class="flex-1 truncate">{g.site || m.dashboard_resources_shared()}</span>
          <span class="shrink-0 font-mono tabular-nums w-16 text-right">{formatBytes(g.bytes)}</span>
          <span class="shrink-0 font-mono tabular-nums w-14 text-right">{g.cpu.toFixed(2)}%</span>
        </div>
        {#each g.rows as c (c.name)}
          <ResourceRow {c} {onnavigate} underSite={!!g.site} />
        {/each}
      </div>
    {/each}
  {:else}
    {#each rows as c (c.name)}
      <ResourceRow {c} {onnavigate} />
    {/each}
  {/if}
</div>
{#if bySite && groups.length > 0}
  <p data-site-total-hint class="text-[11px] text-gray-500 dark:text-gray-400">{m.dashboard_resources_siteTotalHint()}</p>
{/if}
