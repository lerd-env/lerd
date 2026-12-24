<script lang="ts" module>
  import type { KindGroup } from '$lib/resourceKinds';
  import { m } from '../../paraglide/messages.js';

  export const KIND_LABELS: Record<KindGroup, () => string> = {
    services: m.dashboard_resources_kindServices,
    sites: m.dashboard_resources_kindSites,
    lerd: m.dashboard_resources_kindLerd,
    vm: m.dashboard_resources_kindVm,
    other: m.dashboard_resources_kindOther
  };
</script>

<script lang="ts">
  import { formatBytes } from '$stores/stats';
  import { tooltip } from '$lib/tooltip';
  import { KIND_COLORS, type KindTotal } from '$lib/resourceKinds';

  interface Props {
    kinds: KindTotal[];
    onpick: (group: KindGroup) => void;
  }
  let { kinds, onpick }: Props = $props();
</script>

<div data-resources-head class="flex items-center gap-2 text-[10px] font-semibold text-gray-500 dark:text-gray-400 uppercase tracking-wide">
  <span class="flex-1">{m.dashboard_resources_byKind()}</span>
  <span class="shrink-0 w-16 text-right">{m.dashboard_resources_memory()}</span>
  <span class="shrink-0 w-14 text-right">{m.dashboard_resources_cpu()}</span>
</div>
<div class="-mx-3">
  {#each kinds as k (k.group)}
    <button
      type="button"
      data-resource-kind={k.group}
      {@attach tooltip(() => k.group === 'vm' ? m.dashboard_resources_kindVmHint() : null)}
      onclick={() => onpick(k.group)}
      class="w-full flex items-center gap-2 px-3 py-1 text-xs text-left odd:bg-gray-50/50 dark:odd:bg-white/[0.015] hover:bg-gray-100 dark:hover:bg-white/[0.06] transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-lerd-red/40"
    >
      <span class="shrink-0 w-2.5 h-2.5 rounded-sm {KIND_COLORS[k.group]}"></span>
      <span class="flex-1 truncate text-gray-600 dark:text-gray-300">
        {KIND_LABELS[k.group]()} <span class="text-gray-400 dark:text-gray-500 tabular-nums">{k.count}</span>
      </span>
      <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400 w-16 text-right">{formatBytes(k.bytes)}</span>
      <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400 w-14 text-right">{k.cpu.toFixed(2)}%</span>
    </button>
  {/each}
</div>
