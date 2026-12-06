<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import DashboardCard from './DashboardCard.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import Icon from '$components/Icon.svelte';
  import CleanupModal from './CleanupModal.svelte';
  import UsageModal from './UsageModal.svelte';
  import ResourceList from './ResourceList.svelte';
  import ResourceRow, { shortName } from './ResourceRow.svelte';
  import ResourcesListModal from './ResourcesListModal.svelte';
  import { stats, statsLoaded, startStatsPolling, formatBytes } from '$stores/stats';
  import { tooltip } from '$lib/tooltip';
  import { goToTab } from '$stores/route';
  import { disk, startDiskPolling, runCleanup } from '$stores/disk';
  import { serviceAction } from '$stores/services';
  import { accessMode } from '$stores/accessMode';
  import { KIND_COLORS, kindTotals, memorySegments, sortRows, type KindGroup, type ResourceSort } from '$lib/resourceKinds';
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

  let modalOpen = $state(false);
  let usageOpen = $state(false);
  let cleaning = $state(false);
  let cleanupError = $state<string | undefined>(undefined);

  function openModal() {
    cleanupError = undefined;
    modalOpen = true;
  }

  async function doCleanup() {
    cleaning = true;
    cleanupError = undefined;
    const res = await runCleanup();
    cleaning = false;
    if (res.ok) {
      modalOpen = false;
    } else {
      cleanupError = res.error ?? 'Cleanup failed';
    }
  }

  // Orphans get their own list: they are not lerd's to count as running.
  const rows = $derived($stats.containers.filter((c) => !c.orphaned));
  const orphans = $derived($stats.containers.filter((c) => c.orphaned));
  const cpuBarWidth = $derived(Math.min(100, $stats.total_cpu_percent));

  // A bar per pool of memory lerd draws on, split by the kinds that fill it. On
  // macOS the containers fill the Podman VM and lerd's own processes the Mac.
  const share = (used: number, total: number) => (total > 0 ? (used / total) * 100 : 0);
  const memMeters = $derived.by(() => {
    const s = $stats;
    const vm = s.vm_mem_bytes ?? 0;
    if (vm <= 0) {
      const pct = share(s.total_mem_bytes, s.host_mem_bytes);
      const caption = s.host_mem_bytes > 0 ? `${pct.toFixed(1)}% ${m.dashboard_resources_ofHost()} ${formatBytes(s.host_mem_bytes)}` : '';
      return [{ caption, vm: false, segments: memorySegments(s.containers, s.host_mem_bytes) }];
    }
    const caption = (used: number, total: number, label: typeof m.dashboard_resources_vmShare) =>
      label({ used: formatBytes(used), percent: share(used, total).toFixed(1), total: formatBytes(total) });
    const inVM = s.containers.filter((c) => c.in_vm);
    const onHost = s.containers.filter((c) => !c.in_vm);
    const meters = [{ caption: caption(s.vm_used_bytes ?? 0, vm, m.dashboard_resources_vmShare), vm: true, segments: memorySegments(inVM, vm) }];
    // The VM's own footprint, once known, already holds the containers.
    const hostUsed = s.host_used_bytes ?? s.total_mem_bytes - (s.vm_used_bytes ?? 0);
    if (s.host_mem_bytes > 0) {
      meters.push({ caption: caption(hostUsed, s.host_mem_bytes, m.dashboard_resources_hostShare), vm: false, segments: memorySegments(onHost, s.host_mem_bytes) });
    }
    return meters;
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

  const TOP = 5;
  let sortBy = $state<ResourceSort>('memory');
  let allOpen = $state(false);
  const sorted = $derived(sortRows(rows, sortBy));
  const legend = $derived(kindTotals($stats.containers));
  const kindLabel: Record<KindGroup, () => string> = {
    services: m.dashboard_resources_kindServices,
    sites: m.dashboard_resources_kindSites,
    lerd: m.dashboard_resources_kindLerd,
    vm: m.dashboard_resources_kindVm,
    other: m.dashboard_resources_kindOther
  };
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

        {#if $disk.available && ($disk.used_by_lerd_bytes > 0 || $disk.reclaimable_bytes > 0)}
          <div class="mt-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex gap-5">
                <button
                  type="button"
                  class="text-left rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
                  onclick={() => (usageOpen = true)}
                >
                  <div class="text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_disk_usedByLerd()}</div>
                  <div class="text-sm font-semibold text-gray-900 dark:text-white tabular-nums underline decoration-dotted underline-offset-2">
                    {formatBytes($disk.used_by_lerd_bytes)}
                  </div>
                </button>
                {#if $disk.reclaimable_bytes > 0}
                  <div>
                    <div class="text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_disk_reclaimable()}</div>
                    <div class="text-sm font-semibold text-gray-900 dark:text-white tabular-nums">{formatBytes($disk.reclaimable_bytes)}</div>
                  </div>
                {/if}
              </div>
              {#if $disk.reclaimable_bytes > 0}
                <DetailButton tone="warn" onclick={openModal}>{m.dashboard_disk_cleanup()}</DetailButton>
              {/if}
            </div>
            {#if $disk.lerd_bytes > 0 && $disk.other_bytes > 0}
              <div class="text-[10px] text-gray-500 dark:text-gray-400 mt-1">
                {m.dashboard_disk_split({
                  lerd: formatBytes($disk.lerd_bytes),
                  other: formatBytes($disk.other_bytes)
                })}
              </div>
            {/if}
            {#if $disk.held_bytes > 0}
              <div class="text-[10px] text-gray-500 dark:text-gray-400 mt-1">
                {m.dashboard_disk_held({ size: formatBytes($disk.held_bytes) })}
              </div>
            {/if}
          </div>
        {/if}
      </div>

      <div>
        <div class="flex items-baseline justify-between mb-1">
          <span class="text-[10px] uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.dashboard_resources_memory()}</span>
          <span class="text-sm font-semibold text-gray-900 dark:text-white tabular-nums">{formatBytes($stats.total_mem_bytes)}</span>
        </div>
        {#each memMeters as meter, i (i)}
          <div data-memory-bar class="h-1.5 flex gap-0.5 rounded-full bg-gray-100 dark:bg-white/5 overflow-hidden {i > 0 ? 'mt-1.5' : ''}">
            {#each meter.segments as seg (seg.group)}
              <div
                data-memory-segment={seg.group}
                use:tooltip={`${kindLabel[seg.group]()} ${formatBytes(seg.bytes)}`}
                class="h-full shrink-0 {KIND_COLORS[seg.group]} transition-[width] duration-500 ease-out"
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
        {#if legend.length > 0}
          <ul data-memory-legend class="flex flex-wrap gap-x-3 gap-y-0.5 mt-1.5 text-[10px] text-gray-500 dark:text-gray-400">
            {#each legend as k (k.group)}
              <li class="inline-flex items-center gap-1">
                <span class="w-2 h-2 rounded-sm {KIND_COLORS[k.group]}"></span>
                {kindLabel[k.group]()} <span class="tabular-nums">{formatBytes(k.bytes)}</span>
              </li>
            {/each}
          </ul>
        {/if}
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

    {#if rows.length > 0}
      <div class="pt-2 border-t border-gray-100 dark:border-lerd-border space-y-1">
        <ResourceList rows={sorted.slice(0, TOP)} by={sortBy} onsort={(by) => (sortBy = by)} />
        {#if rows.length > TOP}
          <button
            type="button"
            data-resources-all
            class="text-[10px] text-gray-500 dark:text-gray-400 underline decoration-dotted underline-offset-2 rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
            onclick={() => (allOpen = true)}
          >
            {m.dashboard_resources_showAll({ count: rows.length })}
          </button>
        {/if}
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
  rows={sorted}
  by={sortBy}
  onsort={(by) => (sortBy = by)}
  onclose={() => (allOpen = false)}
/>

<UsageModal
  open={usageOpen}
  images={$disk.used_images}
  usedBytes={$disk.used_by_lerd_bytes}
  onclose={() => (usageOpen = false)}
/>

<CleanupModal
  open={modalOpen}
  images={$disk.images}
  reclaimableBytes={$disk.reclaimable_bytes}
  loading={cleaning}
  error={cleanupError}
  onconfirm={doCleanup}
  onclose={() => {
    if (!cleaning) modalOpen = false;
  }}
/>
