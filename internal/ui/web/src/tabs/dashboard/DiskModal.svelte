<script lang="ts">
  import Modal from '$components/Modal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import ModeTabs from '$components/ModeTabs.svelte';
  import { formatBytes } from '$stores/stats';
  import type { DiskImage, UsedImage } from '$stores/disk';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    open: boolean;
    usedImages: UsedImage[];
    usedBytes: number;
    /** Space only a restart of the running containers gives back. */
    heldBytes?: number;
    /** How much of the reclaimable space is lerd's own and how much is other images. */
    lerdBytes?: number;
    otherBytes?: number;
    images: DiskImage[];
    reclaimableBytes: number;
    /** The tab the dialog opens on: the disk figure's or Clean up's. */
    section?: 'used' | 'reclaim';
    loading?: boolean;
    error?: string;
    /** A reclaim ran but the snapshot could not be read again, so the lists are old. */
    stale?: boolean;
    onconfirm: () => void;
    onretry?: () => void;
    onclose: () => void;
  }
  let {
    open,
    usedImages,
    usedBytes,
    heldBytes = 0,
    lerdBytes = 0,
    otherBytes = 0,
    images,
    reclaimableBytes,
    section = 'used',
    loading = false,
    error,
    stale = false,
    onconfirm,
    onretry,
    onclose
  }: Props = $props();

  const reclaimable = $derived(reclaimableBytes > 0 && !stale);

  // Split by owner so it is obvious how much is lerd cleaning up after itself
  // and how much is everything else the deep tier reaches on this machine.
  const groups = $derived(
    [
      { label: m.dashboard_disk_ownerLerd(), items: images.filter((i) => i.owner !== 'other') },
      { label: m.dashboard_disk_ownerOther(), items: images.filter((i) => i.owner === 'other') }
    ].filter((g) => g.items.length > 0)
  );

  let picked = $state<'used' | 'reclaim'>('used');
  $effect(() => {
    if (open) picked = section;
  });
  // After a reclaim empties the list its tab goes away, so fall back to usage.
  const tab = $derived(reclaimable ? picked : 'used');
</script>

<Modal {open} title={m.dashboard_disk_usedByLerd()} onclose={onclose} size="md">
  {#if !stale && reclaimable}
    <div class="px-5 pt-4">
      <ModeTabs
        options={[
          { id: 'used', label: m.dashboard_disk_usageTitle() },
          { id: 'reclaim', label: m.dashboard_disk_modalTitle() }
        ]}
        value={tab}
        onchange={(id) => (picked = id)}
      />
    </div>
  {/if}
  <div class="px-5 py-4 space-y-3">
    {#if stale}
      <p class="text-sm text-gray-700 dark:text-gray-300">{m.dashboard_disk_refreshFailed()}</p>
    {:else if tab === 'used'}
      <p class="text-sm text-gray-700 dark:text-gray-300">
        {m.dashboard_disk_usageBody({ size: formatBytes(usedBytes), count: usedImages.length })}
      </p>
      {#if usedImages.length > 0}
        <div class="rounded-lg border border-gray-200 dark:border-lerd-border divide-y divide-gray-100 dark:divide-lerd-border max-h-80 overflow-y-auto">
          {#each usedImages as img (img.ref)}
            <div class="flex items-center gap-2 px-3 py-1.5 text-xs">
              <span class="flex-1 min-w-0">
                <span class="block truncate text-gray-700 dark:text-gray-200">{img.ref}</span>
                <span class="block text-[10px] text-gray-500 dark:text-gray-400">
                  {img.in_use ? m.dashboard_disk_inUse() : m.dashboard_disk_idle()}
                </span>
              </span>
              <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400">{formatBytes(img.bytes)}</span>
            </div>
          {/each}
        </div>
      {/if}
      {#if heldBytes > 0}
        <p class="text-xs text-gray-500 dark:text-gray-400">{m.dashboard_disk_held({ size: formatBytes(heldBytes) })}</p>
      {/if}
    {:else}
      <p class="text-xs text-gray-500 dark:text-gray-400">{m.dashboard_disk_idleNote()}</p>
      <p class="text-sm text-gray-700 dark:text-gray-300">
        {m.dashboard_disk_modalBody({ size: formatBytes(reclaimableBytes) })}
      </p>
      {#if lerdBytes > 0 && otherBytes > 0}
        <p class="text-xs text-gray-500 dark:text-gray-400">
          {m.dashboard_disk_split({ lerd: formatBytes(lerdBytes), other: formatBytes(otherBytes) })}
        </p>
      {/if}
      {#if images.length > 0}
        <div class="rounded-lg border border-gray-200 dark:border-lerd-border divide-y divide-gray-100 dark:divide-lerd-border max-h-80 overflow-y-auto">
          {#each groups as group (group.label)}
            <div class="px-3 py-1 bg-gray-50 dark:bg-lerd-bg text-[10px] font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">
              {group.label} ({group.items.length})
            </div>
            {#each group.items as img (img.id)}
              <div class="flex items-center gap-2 px-3 py-1.5 text-xs">
                <span class="flex-1 min-w-0">
                  <span class="block truncate text-gray-700 dark:text-gray-200">{img.id}</span>
                  <span class="block truncate text-[10px] text-gray-500 dark:text-gray-400">{img.desc}</span>
                </span>
                <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400">{formatBytes(img.bytes)}</span>
              </div>
            {/each}
          {/each}
        </div>
      {/if}
      <p class="text-xs text-gray-500 dark:text-gray-400">{m.dashboard_disk_modalDeepNote()}</p>
    {/if}
    {#if error}
      <p class="text-xs text-red-600 dark:text-red-400">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    <DetailButton onclick={onclose} disabled={loading}>{m.common_close()}</DetailButton>
    {#if stale && onretry}
      <DetailButton onclick={onretry} loading={loading} disabled={loading}>{m.common_retry()}</DetailButton>
    {:else if tab === 'reclaim'}
      <DetailButton tone="danger" onclick={onconfirm} loading={loading} disabled={loading}>
        {loading ? m.dashboard_disk_cleaning() : m.dashboard_disk_modalConfirm()}
      </DetailButton>
    {/if}
  {/snippet}
</Modal>
