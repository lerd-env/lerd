<script lang="ts">
  import { onMount, onDestroy, untrack } from 'svelte';
  import DashboardCard from './DashboardCard.svelte';
  import Icon from '$components/Icon.svelte';
  import DiskModal from './DiskModal.svelte';
  import ResourceKinds, { KIND_LABELS } from './ResourceKinds.svelte';
  import ResourceRow, { shortName } from './ResourceRow.svelte';
  import ResourcesListModal from './ResourcesListModal.svelte';
  import { stats, statsLoaded, startStatsPolling, formatBytes } from '$stores/stats';
  import { tooltip } from '$lib/tooltip';
  import { goToTab } from '$stores/route';
  import { disk, startDiskPolling, runCleanup, refreshDisk, removePodmanVM } from '$stores/disk';
  import { serviceAction } from '$stores/services';
  import { accessMode } from '$stores/accessMode';
  import { KIND_COLORS, kindTotals, memorySegments, type KindGroup } from '$lib/resourceKinds';
  import { m } from '../../paraglide/messages.js';

  let stop: (() => void) | null = null;
  let stopDisk: (() => void) | null = null;
  onMount(() => {
    stop = startStatsPolling();
    stopDisk = startDiskPolling();
  });
  onDestroy(() => {
    if (stop) stop();
    if (stopDisk) stopDisk();
  });

  let diskOpen = $state(false);
  let diskSection = $state<'used' | 'reclaim'>('used');
  let cleaning = $state(false);
  let cleanupError = $state<string | undefined>(undefined);

  function openDisk(section: 'used' | 'reclaim') {
    cleanupError = undefined;
    diskSection = section;
    diskOpen = true;
  }

  // A reclaim reloads the snapshot, so the dialog stays to show what is left,
  // or says the lists are old until a read lands.
  let stale = $state(false);
  $effect(() => {
    void $disk;
    untrack(() => (stale = false));
  });

  async function doCleanup() {
    cleaning = true;
    cleanupError = undefined;
    const res = await runCleanup();
    cleaning = false;
    if (!res.ok) cleanupError = res.error ?? 'Cleanup failed';
    else if (!res.refreshed) stale = true;
  }

  async function doRemoveVM() {
    cleaning = true;
    cleanupError = undefined;
    const res = await removePodmanVM();
    cleaning = false;
    if (!res.ok) cleanupError = res.error ?? 'Removing the Podman VM failed';
  }

  // The Podman VM's disk counts toward what can be reclaimed while it sits unused.
  const reclaimTotal = $derived($disk.reclaimable_bytes + ($disk.podman_vm_bytes ?? 0));

  async function retryRefresh() {
    cleaning = true;
    await refreshDisk();
    cleaning = false;
  }

  // Orphans get their own list: they are not lerd's to count as running.
  const rows = $derived($stats.containers.filter((c) => !c.orphaned));
  const orphans = $derived($stats.containers.filter((c) => c.orphaned));
  const cpuBarWidth = $derived(Math.min(100, $stats.total_cpu_percent));

  // A bar per pool of memory lerd draws on, split by the kinds that fill it. On
  // macOS the containers fill the Podman VM, and the Mac holds lerd's own
  // processes and the VM, whose footprint holds the containers once it is known.
  const share = (used: number, total: number) => (total > 0 ? (used / total) * 100 : 0);
  const memMeters = $derived.by(() => {
    const s = $stats;
    // With every service asleep no container reports the VM's size, so its allocation stands in.
    const vm = s.vm_mem_bytes || s.vm?.memory_bytes || 0;
    if (vm <= 0) {
      const pct = share(s.total_mem_bytes, s.host_mem_bytes);
      const caption = s.host_mem_bytes > 0 ? `${pct.toFixed(1)}% ${m.dashboard_resources_ofHost()} ${formatBytes(s.host_mem_bytes)}` : '';
      return [{ caption, vm: false, segments: memorySegments(kindTotals(s.containers), s.host_mem_bytes) }];
    }
    const caption = (used: number, total: number, label: typeof m.dashboard_resources_vmShare) =>
      label({ used: formatBytes(used), percent: share(used, total).toFixed(1), total: formatBytes(total) });
    // The host bar leads because the headline is the host total. The VM bar reads
    // against what the VM was given, the size its settings and the footer show.
    const given = s.vm?.memory_bytes || vm;
    const vmMeter = { caption: caption(s.vm_used_bytes ?? 0, given, m.dashboard_resources_vmShare), vm: true, segments: memorySegments(kindTotals(s.containers.filter((c) => c.in_vm)), given) };
    if (s.host_mem_bytes <= 0) return [vmMeter];
    const hostUsed = s.host_used_bytes ?? s.total_mem_bytes - (s.vm_used_bytes ?? 0);
    const onHost = kindTotals(s.containers.some((c) => c.kind === 'vm') ? s.containers : s.containers.filter((c) => !c.in_vm));
    return [{ caption: caption(hostUsed, s.host_mem_bytes, m.dashboard_resources_hostShare), vm: false, segments: memorySegments(onHost, s.host_mem_bytes) }, vmMeter];
  });

  // Removing an orphan goes through the normal service removal, which the
  // server allows for a unit no installed service owns; its data is kept.
  let removing = $state<string | null>(null);
  async function removeOrphan(name: string) {
    removing = name;
    try {
      await serviceAction(name, 'remove');
    } finally {
      removing = null;
    }
  }

  // Orphans keep their own section and stay out of the kinds, but their memory
  // still fills the bars, in grey with anything lerd cannot place.
  const kinds = $derived(kindTotals(rows, $stats.containers));
  let allOpen = $state(false);
  let allKind = $state<KindGroup | 'all'>('all');
  function showAll(kind: KindGroup | 'all') {
    allKind = kind;
    allOpen = true;
  }
</script>

<DashboardCard title={m.dashboard_resources_title()}>
  {#if $statsLoaded && !$stats.available}
    <p class="text-sm text-gray-500 dark:text-gray-400">{m.dashboard_resources_unavailable()}</p>
  {:else if !$statsLoaded}
    <p class="text-sm text-gray-500 dark:text-gray-400">{m.dashboard_resources_loading()}</p>
  {:else}
    <div class="grid grid-cols-2 gap-3">
      <div data-resources-col>
        <div class="flex items-baseline justify-between mb-1">
          <span class="text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_resources_cpu()}</span>
          <span class="text-sm font-semibold text-gray-900 dark:text-white tabular-nums">{$stats.total_cpu_percent.toFixed(2)}%</span>
        </div>
        <div class="h-1.5 rounded-full bg-gray-100 dark:bg-white/5 overflow-hidden">
          <div class="h-full bg-emerald-500 transition-[width] duration-500 ease-out" style="width: {cpuBarWidth}%"></div>
        </div>

        {#if $disk.available && ($disk.used_by_lerd_bytes > 0 || reclaimTotal > 0)}
          <div class="mt-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <!-- Labels sit in their own row so a long translation wraps above the
                   buttons instead of squeezing them. -->
              <div class="grid w-fit max-w-full gap-x-2 gap-y-1 {reclaimTotal > 0 ? 'grid-cols-[auto_auto]' : 'grid-cols-1'}">
                <div class="self-end text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_disk_usedByLerd()}</div>
                {#if reclaimTotal > 0}
                  <div class="self-end text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_disk_reclaimable()}</div>
                {/if}
                <button
                  type="button"
                  class="justify-self-start text-left whitespace-nowrap px-2.5 py-1 text-sm font-semibold tabular-nums text-gray-900 dark:text-white border border-gray-200 dark:border-lerd-border hover:bg-gray-50 dark:hover:bg-white/5 transition-colors rounded-md"
                  aria-label={`${m.dashboard_disk_usedByLerd()} ${formatBytes($disk.used_by_lerd_bytes)}`}
                  onclick={() => openDisk('used')}
                >
                  {formatBytes($disk.used_by_lerd_bytes)}
                </button>
                {#if reclaimTotal > 0}
                  <button
                    type="button"
                    class="justify-self-start flex items-center gap-1.5 whitespace-nowrap px-2.5 py-1 rounded-md border border-amber-500/40 bg-amber-500/10 hover:bg-amber-500/20 text-sm font-semibold tabular-nums text-amber-700 dark:text-amber-300 transition-colors"
                    aria-label={`${m.dashboard_disk_cleanup()} ${formatBytes(reclaimTotal)}`}
                    {@attach tooltip(() => m.dashboard_disk_cleanup())}
                    onclick={() => openDisk('reclaim')}
                  >
                    <Icon name="broom" class="w-4 h-4 shrink-0" />
                    {formatBytes(reclaimTotal)}
                  </button>
                {/if}
              </div>
            </div>
          </div>
        {/if}
      </div>

      <div>
        <div class="flex items-baseline justify-between mb-1">
          <span class="text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_resources_memory()}</span>
          <span class="text-sm font-semibold text-gray-900 dark:text-white tabular-nums">{formatBytes($stats.total_mem_bytes)}</span>
        </div>
        {#each memMeters as meter, i (i)}
          <div data-memory-bar class="h-1.5 flex rounded-full bg-gray-100 dark:bg-white/5 overflow-hidden {i > 0 ? 'mt-1.5' : ''}">
            <!-- The separator is a border inside each segment's own width, so a full bar never overflows its track.
                 A minimum keeps a sliver's colour beside its separator; the wider segments shrink to make room. -->
            {#each meter.segments as seg, j (seg.group)}
              <div
                data-memory-segment={seg.group}
                {@attach tooltip(() => `${KIND_LABELS[seg.group]()} ${formatBytes(seg.bytes)}`)}
                class="h-full {j > 0 ? 'min-w-1.5 border-l-2 border-white dark:border-lerd-card' : 'min-w-1'} {KIND_COLORS[seg.group]} transition-[width] duration-500 ease-out"
                style="width: {Math.min(100, seg.pct)}%"
              ></div>
            {/each}
          </div>
          {#if meter.vm}
            <!-- The VM's size is set on System > Runtime, so its bar leads there. -->
            <button
              type="button"
              class="block text-left text-[10px] text-gray-500 dark:text-gray-400 mt-0.5 underline decoration-dotted underline-offset-2 rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
              onclick={() => goToTab('system', 'runtime')}
            >
              {meter.caption}
            </button>
          {:else if meter.caption}
            <div class="text-[10px] text-gray-500 dark:text-gray-400 mt-0.5">{meter.caption}</div>
          {/if}
        {/each}
      </div>
    </div>
    {#if $stats.vm}
      <div class="text-[10px] text-gray-500 dark:text-gray-400 mt-1">
        {m.dashboard_resources_vmGiven({
          cpus: $stats.vm.cpus,
          memory: formatBytes($stats.vm.memory_bytes),
          disk: formatBytes($stats.vm.disk_bytes)
        })}
      </div>
    {/if}

    {#if kinds.length > 0}
      <div class="pt-2 border-t border-gray-100 dark:border-lerd-border space-y-1">
        <ResourceKinds {kinds} onpick={showAll} />
        <button
          type="button"
          data-resources-all
          class="text-[10px] text-gray-500 dark:text-gray-400 underline decoration-dotted underline-offset-2 rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
          onclick={() => showAll('all')}
        >
          {m.dashboard_resources_showAll({ count: rows.length })}
        </button>
      </div>
    {/if}

    {#if orphans.length > 0}
      <div class="pt-2 mt-2 border-t border-gray-100 dark:border-lerd-border space-y-1">
        <div
          class="text-[10px] font-semibold text-amber-600 dark:text-amber-400 uppercase tracking-wide"
          title={m.dashboard_resources_orphanedHint()}
        >{m.dashboard_resources_orphaned()}</div>
        <div class="-mx-3">
        {#each orphans as c (c.name)}
          <ResourceRow {c} linked={false} hint={m.dashboard_resources_orphanedHint()}>
            {#snippet trailing()}
              {#if $accessMode.localControl}
                <button
                  type="button"
                  class="shrink-0 flex items-center justify-center w-7 h-7 -my-1 rounded-md text-gray-500 dark:text-gray-400 hover:text-red-600 dark:hover:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/10 transition-colors disabled:opacity-50"
                  title={m.dashboard_resources_orphanedHint()}
                  aria-label={m.common_remove() + ' ' + shortName(c.name)}
                  disabled={removing === shortName(c.name)}
                  onclick={() => removeOrphan(shortName(c.name))}
                >
                  <Icon name="trash" class="w-4 h-4" />
                </button>
              {/if}
            {/snippet}
          </ResourceRow>
        {/each}
        </div>
      </div>
    {/if}
  {/if}
</DashboardCard>

<ResourcesListModal
  open={allOpen}
  {rows}
  kinds={kinds.map((k) => k.group)}
  kind={allKind}
  onkind={(k) => (allKind = k)}
  onclose={() => (allOpen = false)}
/>

<DiskModal
  open={diskOpen}
  usedImages={$disk.used_images}
  usedBytes={$disk.used_by_lerd_bytes}
  heldBytes={$disk.held_bytes}
  lerdBytes={$disk.lerd_bytes}
  otherBytes={$disk.other_bytes}
  images={$disk.images}
  reclaimableBytes={$disk.reclaimable_bytes}
  podmanVMBytes={$disk.podman_vm_bytes}
  onremovevm={doRemoveVM}
  section={diskSection}
  loading={cleaning}
  error={cleanupError}
  {stale}
  onconfirm={doCleanup}
  onretry={retryRefresh}
  onclose={() => {
    if (!cleaning) diskOpen = false;
  }}
/>
