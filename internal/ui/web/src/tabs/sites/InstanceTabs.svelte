<script lang="ts">
  import Icon from '$components/Icon.svelte';
  import { tooltip } from '$lib/tooltip';
  import type { Site } from '$stores/sites';
  import { m } from '../../paraglide/messages.js';

  // The instances of the checkout tab they sit in. A worktree serves each
  // instance under its own label, so its tab names the domain it answers on.
  interface Props {
    site: Site;
    active: string;
    branch?: string;
    onpick: (name: string) => void;
    // Only the main checkout's tab offers to add one.
    onadd?: () => void;
    // Off where nothing sits before the instances, as in a project without git.
    divider?: boolean;
  }
  let { site, active, branch = '', onpick, onadd, divider = true }: Props = $props();

  const host = (domain: string) => (branch ? `${branch}.${domain}` : domain);
</script>

{#if divider}<span class="w-px h-4 mx-1 shrink-0 bg-gray-300 dark:bg-white/15" aria-hidden="true"></span>{/if}
<div role="group" aria-label={m.sites_instances()} class="flex items-center gap-0.5 pr-1">
  {#each site.instances ?? [] as inst (inst.name)}
    {@const selected = inst.name === active}
    <button
      type="button"
      aria-pressed={selected}
      onclick={() => onpick(inst.name)}
      use:tooltip={host(inst.domain)}
      class="flex items-center gap-1.5 px-2 py-1 rounded-md text-xs font-mono leading-none transition-colors {selected
        ? 'bg-gray-100 dark:bg-white/10 text-gray-800 dark:text-gray-100 font-medium'
        : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'}"
    >
      <Icon name="layers" class="w-3.5 h-3.5 shrink-0 {selected ? 'text-lerd-red' : 'text-sky-500 dark:text-sky-400'}" />
      {inst.name}
    </button>
  {/each}
  {#if onadd}
    <button
      type="button"
      onclick={onadd}
      use:tooltip={m.sites_instances_add()}
      aria-label={m.sites_instances_add()}
      class="w-5 h-5 flex items-center justify-center rounded-sm text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/10 transition-colors"
    >
      <Icon name="plus" class="w-3.5 h-3.5" />
    </button>
  {/if}
</div>
