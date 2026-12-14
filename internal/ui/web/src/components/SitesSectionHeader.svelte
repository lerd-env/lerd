<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from './Icon.svelte';
  import { m } from '../paraglide/messages.js';

  interface Props {
    label: string;
    count: number;
    collapsed: boolean;
    ontoggle: () => void;
    // Workspace headers are dragged by the header itself, so the whole row
    // shows a grab cursor rather than carrying a separate handle.
    draggable?: boolean;
    trailing?: Snippet; // rename/delete menu, on workspace sections
    // The dashboard card's heading: a rounded row between tiles rather than the
    // sidebar's full-width band.
    compact?: boolean;
  }
  let { label, count, collapsed, ontoggle, draggable = false, trailing, compact = false }: Props = $props();

  const ROW = {
    band: 'group flex items-center gap-1 pl-2 pr-2 border-t border-gray-100 dark:border-lerd-border bg-gray-50/60 dark:bg-white/2',
    compact: 'group flex items-center gap-1 pl-1 pr-px rounded-sm hover:bg-gray-50 dark:hover:bg-white/3 transition-colors'
  };
  const TEXT = {
    band: 'py-1.5 text-[10px] tracking-wider hover:text-gray-600 dark:hover:text-gray-300 transition-colors',
    compact: 'py-0.5 text-xs tracking-wide'
  };
</script>

<div class={compact ? ROW.compact : ROW.band}>
  <button
    type="button"
    onclick={ontoggle}
    aria-expanded={!collapsed}
    aria-label={collapsed ? m.workspaces_expand() : m.workspaces_collapse()}
    class="flex-1 min-w-0 flex items-center gap-1.5 text-left font-semibold uppercase text-gray-500 dark:text-gray-400 {compact
      ? TEXT.compact
      : TEXT.band} {draggable
      ? 'cursor-grab active:cursor-grabbing'
      : ''}"
  >
    <Icon
      name="chevron"
      class="w-3 h-3 shrink-0 transition-transform {collapsed ? '-rotate-90' : ''}"
    />
    <span class="truncate">{label}</span>
    <span class="shrink-0 font-normal normal-case tracking-normal text-gray-400 dark:text-gray-600">{count}</span>
  </button>
  {#if trailing}{@render trailing()}{/if}
</div>
