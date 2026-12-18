<script lang="ts">
  import { untrack } from 'svelte';
  import Modal from '$components/Modal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import Icon from '$components/Icon.svelte';
  import SegmentedControl from '$components/SegmentedControl.svelte';
  import ResourceList from './ResourceList.svelte';
  import ResourceHistoryChart, { historyTime } from './ResourceHistoryChart.svelte';
  import { KIND_LABELS } from './ResourceKinds.svelte';
  import type { ContainerStat } from '$stores/stats';
  import { TIME_RANGES, type TimeRange } from '$stores/analytics';
  import { loadStatsHistory, type StatsHistory } from '$stores/statsHistory';
  import { KIND_GROUPS, kindGroup, sortRows, type KindGroup, type ResourceSort } from '$lib/resourceKinds';
  import { RANGE_MILLIS, pointAt, pointRows, type HistoryMetric } from '$lib/resourceHistory';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    open: boolean;
    rows: ContainerStat[];
    /** The kinds on the card, offered as filters in the same order. */
    kinds: KindGroup[];
    kind: KindGroup | 'all';
    onkind: (kind: KindGroup | 'all') => void;
    onclose: () => void;
  }
  let { open, rows, kinds, kind, onkind, onclose }: Props = $props();

  let range = $state<TimeRange>('1h');
  let metric = $state<HistoryMetric>('memory');
  let history = $state<StatsHistory | null>(null);
  let failed = $state(false);
  let fetchedAt = $state(0);
  // The moment picked, or null for now. It is kept apart from the bucket shown,
  // so a wider range's coarser bucket does not move it.
  let moment = $state<number | null>(null);

  // Fetched as the dialog opens and when the range changes, never on the card's
  // poll, since a week of history is the costliest read lerd-ui serves.
  // Only the latest load lands, so an older one for the same range answering late can't.
  let latest = 0;
  async function load(rg: TimeRange) {
    const id = ++latest;
    failed = false;
    try {
      const h = await loadStatsHistory(rg);
      if (id !== latest || !open) return;
      history = h;
      // The points are on the server's clock, so the window ends at its time.
      fetchedAt = h.now ?? Date.now();
      if (moment !== null && !pointAt(h, moment)) moment = null;
    } catch {
      if (id !== latest || !open) return;
      // The old range's chart would read as this one's, so it goes.
      history = null;
      failed = true;
    }
  }
  // Through a derived, so only open or close reruns this, not a new prop beside it.
  const isOpen = $derived(open);
  $effect(() => {
    if (!isOpen) {
      untrack(() => (moment = null));
      return;
    }
    const rg = range;
    untrack(() => load(rg));
  });

  const pinnedPoint = $derived(history && moment !== null ? pointAt(history, moment) : undefined);
  const pinned = $derived(pinnedPoint?.at ?? null);
  // Orphans stay out of the list as they do on the card.
  const listed = $derived(pinnedPoint && history ? pointRows(history, pinnedPoint).filter((r) => !r.orphaned) : rows);

  let by = $state<ResourceSort>('memory');
  const shown = $derived(sortRows(kind === 'all' ? listed : listed.filter((r) => kindGroup(r) === kind), by));
  // A pinned minute can hold kinds the card no longer has, so both are offered.
  const offered = $derived(KIND_GROUPS.filter((g) => kinds.includes(g) || (pinnedPoint && listed.some((r) => kindGroup(r) === g))));
  // A filter whose kind has gone, as a stopped worker's does on going back to now, falls back to all.
  $effect(() => {
    if (kind !== 'all' && !offered.includes(kind)) untrack(() => onkind('all'));
  });
  const options = $derived([
    { value: 'all' as const, label: m.dashboard_resources_kindAll() },
    ...offered.map((k) => ({ value: k, label: KIND_LABELS[k]() }))
  ]);
  const rangeOptions = TIME_RANGES.map((r) => ({ value: r, label: r }));
  const metricOptions = $derived([
    { value: 'memory' as const, label: m.dashboard_resources_memory() },
    { value: 'cpu' as const, label: m.dashboard_resources_cpu() }
  ]);
</script>

<Modal {open} title={m.dashboard_resources_allTitle()} {onclose} size="md">
  <div class="px-5 py-4 space-y-3">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <SegmentedControl options={rangeOptions} value={range} label={m.dashboard_resources_historyRange()} onchange={(r) => (range = r)} />
      <SegmentedControl options={metricOptions} value={metric} label={m.dashboard_resources_historyMetric()} onchange={(v) => (metric = by = v)} />
    </div>

    {#if history && history.points.length > 0}
      <ResourceHistoryChart {history} {metric} from={fetchedAt - RANGE_MILLIS[history.range]} to={fetchedAt} {pinned} onpin={(at) => (moment = at)} />
    {:else}
      <div data-history-empty class="h-40 flex items-center justify-center text-center px-6 rounded-lg bg-gray-50 dark:bg-white/[0.03] text-[11px] text-gray-500 dark:text-gray-400">
        {failed ? m.dashboard_resources_historyFailed() : history ? m.dashboard_resources_historyEmpty() : m.dashboard_resources_loading()}
      </div>
    {/if}

    {#if pinned !== null && history}
      <div class="flex items-center gap-3">
        <span data-history-pinned class="shrink-0 inline-flex items-center gap-1 rounded-full bg-gray-100 dark:bg-white/5 pl-2.5 pr-1 py-0.5 text-xs text-gray-700 dark:text-gray-200">
          {m.dashboard_resources_pinned({ time: historyTime(pinned, RANGE_MILLIS[history.range]) })}
          <button
            type="button"
            data-history-unpin
            aria-label={m.dashboard_resources_historyNow()}
            class="w-5 h-5 inline-flex items-center justify-center rounded-full text-gray-500 dark:text-gray-400 hover:text-gray-800 dark:hover:text-gray-100 hover:bg-gray-200 dark:hover:bg-white/10 focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
            onclick={() => (moment = null)}
          ><Icon name="close" class="w-3 h-3" /></button>
        </span>
        <span class="text-[11px] text-gray-500 dark:text-gray-400">{m.dashboard_resources_pinnedHint()}</span>
      </div>
    {/if}

    <div class="pt-3 border-t border-gray-100 dark:border-lerd-border space-y-3">
      <SegmentedControl {options} value={kind} label={m.dashboard_resources_byKind()} onchange={onkind} />
      <div class="space-y-1">
        <ResourceList rows={shown} {by} onsort={(next) => (by = next)} onnavigate={onclose} bySite={kind === 'sites'} />
      </div>
    </div>
  </div>

  {#snippet footer()}
    <DetailButton onclick={onclose}>{m.common_close()}</DetailButton>
  {/snippet}
</Modal>
