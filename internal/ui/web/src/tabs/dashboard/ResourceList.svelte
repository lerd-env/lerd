<script lang="ts">
  import ResourceRow from './ResourceRow.svelte';
  import Icon from '$components/Icon.svelte';
  import type { ContainerStat } from '$stores/stats';
  import type { ResourceSort } from '$lib/resourceKinds';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    rows: ContainerStat[];
    by: ResourceSort;
    onsort: (by: ResourceSort) => void;
    onnavigate?: () => void;
  }
  let { rows, by, onsort, onnavigate }: Props = $props();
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
  {#each rows as c (c.name)}
    <ResourceRow {c} {onnavigate} />
  {/each}
</div>
