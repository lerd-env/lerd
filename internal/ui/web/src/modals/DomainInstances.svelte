<script lang="ts">
  import Icon from '$components/Icon.svelte';
  import type { SiteAction } from '$lib/siteAction.svelte';
  import type { Site } from '$stores/sites';
  import { accessMode } from '$stores/accessMode';
  import { m } from '../paraglide/messages.js';

  // The site's instances, listed under its domains, each removable with full control.
  interface Props {
    site: Site;
    action: SiteAction;
    onremove: (inst: { name: string; domain: string }) => void;
  }
  let { site, action, onremove }: Props = $props();

  // The name is the subdomain, so show it once, like the domain rows: eu .acme.test
  function parentOf(inst: { name: string; domain: string }): string {
    return inst.domain.startsWith(inst.name + '.') ? inst.domain.slice(inst.name.length) : inst.domain;
  }
</script>

{#each site.instances ?? [] as inst (inst.name)}
  <div class="flex items-center gap-2">
    <Icon name="layers" class="w-3.5 h-3.5 shrink-0 text-sky-500 dark:text-sky-400" />
    <div class="flex-1 min-w-0 flex items-center gap-1.5">
      <span class="text-sm font-mono text-gray-700 dark:text-gray-300 truncate">{inst.name}</span>
      <span class="text-sm text-gray-500 dark:text-gray-400 truncate">{parentOf(inst)}</span>
    </div>
    {#if $accessMode.localControl}
      <button
        type="button"
        onclick={() => onremove(inst)}
        disabled={action.loading}
        class="shrink-0 text-gray-400 hover:text-red-500 transition-colors disabled:opacity-50"
        title={m.common_remove()}
        aria-label="{m.common_remove()} {inst.name}"
      >
        <Icon name="trash" class="w-3.5 h-3.5" />
      </button>
    {/if}
  </div>
{/each}
