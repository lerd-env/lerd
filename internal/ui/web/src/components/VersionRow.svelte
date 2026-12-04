<script lang="ts">
  import type { Snippet } from 'svelte';

  // One installed version of a runtime, as a row of a SettingsList: what it is
  // on the left, what acts on it on the right. Every runtime page uses it so
  // PHP, Node and the rest read the same.
  let {
    name,
    version = '',
    title = '',
    selected = false,
    dimmed = false,
    onclick,
    leading,
    badges,
    actions,
    children
  }: {
    name: string;
    version?: string;
    title?: string;
    selected?: boolean;
    // A version that is not on disk yet, such as the one an install would bring.
    dimmed?: boolean;
    onclick?: () => void;
    leading?: Snippet;
    badges?: Snippet;
    actions?: Snippet;
    children?: Snippet;
  } = $props();
</script>

{#snippet label()}
  <span class="font-mono text-sm font-semibold text-gray-800 dark:text-gray-100">{name}</span>
  {#if version}<span class="font-mono text-xs tabular-nums {dimmed ? 'text-gray-400 dark:text-gray-600' : 'text-gray-500 dark:text-gray-400'}">{version}</span>{/if}
  {@render badges?.()}
{/snippet}

<div class="px-4 py-2.5 first:rounded-t-xl last:rounded-b-xl transition-colors {selected ? 'bg-lerd-red/5 shadow-[inset_2px_0_0_var(--color-lerd-red)]' : ''}">
  <div class="flex flex-wrap items-center gap-x-3 gap-y-2 min-h-8">
    {@render leading?.()}
    {#if onclick}
      <button type="button" {onclick} {title} aria-pressed={selected} class="flex-auto min-w-0 flex items-center gap-2 text-left">
        {@render label()}
      </button>
    {:else}
      <div {title} class="flex-auto min-w-0 flex items-center gap-2">{@render label()}</div>
    {/if}
    {#if actions}<div class="ml-auto flex flex-wrap items-center justify-end gap-2">{@render actions()}</div>{/if}
  </div>
  {@render children?.()}
</div>
