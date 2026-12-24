<script lang="ts">
  import SettingsCard from '$components/SettingsCard.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import Dropdown from '$components/Dropdown.svelte';
  import Icon from '$components/Icon.svelte';
  import Modal from '$components/Modal.svelte';
  import Pager from '$components/Pager.svelte';
  import { tooltip } from '$lib/tooltip';
  import { formatBytes } from '$lib/bytes';
  import { snapshotBaseName, type SnapshotRow } from '$lib/snapshots';
  import {
    keepSnapshot,
    deleteSnapshot,
    restoreSnapshot,
    snapshotExportUrl,
    snapshotExpiryLabel
  } from '$stores/databases';
  import { autoSnapshot } from '$stores/autoSnapshot';
  import type { Snippet } from 'svelte';
  import { m } from '../paraglide/messages.js';

  interface Props {
    rows: SnapshotRow[];
    // Refetches the rows after an action changed them.
    reload: () => Promise<void>;
    // Adds the Service column and filter, for a list spanning engines.
    showService?: boolean;
    // A site to open filtered to, from a link on its page.
    site?: string;
    // Stands in for the table while the rows cannot be shown yet.
    status?: Snippet;
    // An error from loading the rows, shown on the same line as action errors.
    loadError?: string;
  }
  let { rows, reload, showService = false, site = '', status, loadError = '' }: Props = $props();

  let error = $state('');
  let busy = $state('');
  let serviceFilter = $state('');
  let siteFilter = $state('');
  let timeFilter = $state('');
  let page = $state(0);
  let selected = $state(new Set<string>());
  // What a confirmation is standing in front of: a removal covering one or many
  // rows, or a restore, which overwrites the database it came from.
  let pending = $state<{ kind: 'remove' | 'restore'; rows: SnapshotRow[] } | null>(null);

  // A link from a site page sets the filter, again on each new link while the
  // table stays mounted; the dropdown can still change it in between.
  $effect(() => {
    siteFilter = site;
    page = 0;
  });

  const serviceOptions = $derived([
    { value: '', label: m.snapshots_filterAllServices() },
    ...[...new Set(rows.map((r) => r.service))].sort().map((s) => ({ value: s, label: s }))
  ]);
  // Narrowed to the chosen service, so the menu never offers a site with no
  // snapshot on it.
  const siteOptions = $derived([
    { value: '', label: m.snapshots_filterAllSites() },
    ...[
      ...new Set(
        [...rows.filter((r) => !serviceFilter || r.service === serviceFilter).map((r) => r.site), siteFilter].filter(
          Boolean
        )
      )
    ]
      .sort()
      .map((s) => ({ value: s, label: s }))
  ]);
  const timeOptions = [
    { value: '', label: m.snapshots_filterAnyTime() },
    { value: '1', label: m.snapshots_filterLast24h() },
    { value: '7', label: m.snapshots_filterLastDays({ count: 7 }) },
    { value: '30', label: m.snapshots_filterLastDays({ count: 30 }) },
    { value: 'older', label: m.snapshots_filterOlder({ count: 30 }) }
  ];

  function withinFilter(at: Date | null): boolean {
    if (!timeFilter) return true;
    if (!at) return false;
    const days = (Date.now() - at.getTime()) / 86_400_000;
    return timeFilter === 'older' ? days > 30 : days <= Number(timeFilter);
  }

  // Sites can share one database, and the Site column names only one of them,
  // so the filter matches any site that owns the row's database.
  function ownedBy(row: SnapshotRow, site: string): boolean {
    if (row.site === site) return true;
    return $autoSnapshot.sites.some(
      (s) => s.service === row.service && s.database === row.database && s.site === site
    );
  }

  const filtered = $derived(
    rows.filter(
      (r) =>
        (!serviceFilter || r.service === serviceFilter) &&
        (!siteFilter || ownedBy(r, siteFilter)) &&
        withinFilter(r.at)
    )
  );
  const selectedRows = $derived(filtered.filter((r) => selected.has(r.key)));

  // A long history is paged rather than scrolled: an engine keeps every
  // snapshot of every database it holds.
  const PAGE_SIZE = 20;
  const maxPage = $derived(Math.max(0, Math.ceil(filtered.length / PAGE_SIZE) - 1));
  // Clamped rather than reset, so deleting the last row of a page steps back
  // instead of showing an empty table.
  const current = $derived(Math.min(page, maxPage));
  const paged = $derived(filtered.slice(current * PAGE_SIZE, current * PAGE_SIZE + PAGE_SIZE));
  const pageSelected = $derived(paged.filter((r) => selected.has(r.key)));
  const allSelected = $derived(paged.length > 0 && pageSelected.length === paged.length);

  function toggleRow(key: string) {
    const next = new Set(selected);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    selected = next;
  }

  // Select-all covers the rows on screen, so it can never reach a row the
  // filters or the paging are hiding. What is already selected on another page
  // stays selected, which is what the removal count reflects.
  function toggleAll() {
    const next = new Set(selected);
    for (const row of paged) {
      if (allSelected) next.delete(row.key);
      else next.add(row.key);
    }
    selected = next;
  }

  function setServiceFilter(v: string) {
    serviceFilter = v;
    // A site with nothing on the new service would leave the table empty.
    if (siteFilter && !rows.some((r) => (!v || r.service === v) && ownedBy(r, siteFilter))) siteFilter = '';
    page = 0;
  }

  function setSiteFilter(v: string) {
    siteFilter = v;
    page = 0;
  }

  function setTimeFilter(v: string) {
    timeFilter = v;
    page = 0;
  }

  function dateLabel(at: Date | null): string {
    return at ? at.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '';
  }

  async function toggleKeep(row: SnapshotRow) {
    error = '';
    busy = row.key;
    const res = await keepSnapshot(row.service, row.database, row.snap.name, !row.snap.kept);
    busy = '';
    if (!res.ok) {
      error = res.error || m.common_failed();
      return;
    }
    await reload();
  }

  async function removeConfirmed() {
    const targets = pending?.rows ?? [];
    pending = null;
    error = '';
    busy = 'remove';
    const failed: string[] = [];
    for (const row of targets) {
      const res = await deleteSnapshot(row.service, row.database, row.snap.name);
      if (!res.ok) failed.push(snapshotBaseName(row.snap.name) + (res.error ? ': ' + res.error : ''));
    }
    busy = '';
    // Only the rows that survived stay selected, so a retry acts on what is left.
    const gone = new Set(targets.map((r) => r.key));
    selected = new Set([...selected].filter((k) => !gone.has(k)));
    if (failed.length > 0) error = failed.join(' · ');
    await reload();
  }

  async function restoreConfirmed() {
    const row = pending?.rows[0];
    pending = null;
    if (!row) return;
    error = '';
    busy = row.key;
    const res = await restoreSnapshot(row.service, row.database, row.snap.name);
    busy = '';
    if (!res.ok) {
      error = res.error || m.common_failed();
      return;
    }
    if (res.errors) {
      error = m.databases_restoredWithErrors({
        name: snapshotBaseName(row.snap.name),
        count: res.errors
      });
      return;
    }
    await reload();
  }
</script>

<SettingsCard>
  <div class="flex flex-wrap items-center justify-between gap-2 mb-3">
    <p class="text-sm font-semibold text-gray-700 dark:text-gray-300">{m.snapshots_title()}</p>
    <div class="flex flex-wrap items-center gap-1.5">
      {#if showService}
        <Dropdown value={serviceFilter} options={serviceOptions} onchange={setServiceFilter} />
      {/if}
      <Dropdown value={siteFilter} options={siteOptions} onchange={setSiteFilter} />
      <Dropdown value={timeFilter} options={timeOptions} onchange={setTimeFilter} />
      {#if selectedRows.length > 0}
        <DetailButton
          tone="danger"
          loading={busy === 'remove'}
          disabled={Boolean(busy)}
          onclick={() => (pending = { kind: 'remove', rows: selectedRows })}
        >
          {m.snapshots_removeSelected({ count: selectedRows.length })}
        </DetailButton>
      {/if}
    </div>
  </div>

  {#if error || loadError}
    <p class="text-xs text-red-500 mb-2">{error || loadError}</p>
  {/if}

  {#if status}
    {@render status()}
  {:else if rows.length === 0}
    <p class="text-sm text-gray-500 dark:text-gray-400">{m.databases_noSnapshots()}</p>
  {:else if filtered.length === 0}
    <p class="text-sm text-gray-500 dark:text-gray-400">{m.snapshots_noMatches()}</p>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full text-left text-sm">
        <thead class="text-[11px] uppercase tracking-wide text-gray-500 dark:text-gray-400">
          <tr class="border-b border-gray-100 dark:border-lerd-border">
            <th class="w-8 py-2 pr-2">
              <input
                type="checkbox"
                checked={allSelected}
                indeterminate={pageSelected.length > 0 && !allSelected}
                onchange={toggleAll}
                aria-label={m.snapshots_selectAll()}
                class="align-middle accent-lerd-red"
              />
            </th>
            <th class="py-2 pr-3 font-medium">{m.snapshots_colName()}</th>
            {#if showService}
              <th class="py-2 pr-3 font-medium">{m.snapshots_colService()}</th>
            {/if}
            <th class="py-2 pr-3 font-medium">{m.snapshots_colSite()}</th>
            <th class="py-2 pr-3 font-medium">{m.snapshots_colDatabase()}</th>
            <th class="py-2 pr-3 font-medium">{m.snapshots_colTaken()}</th>
            <th class="py-2 pr-3 font-medium tabular-nums">{m.snapshots_colSize()}</th>
            <th class="py-2 pr-3 font-medium">{m.snapshots_colRetention()}</th>
            <th class="w-28 py-2"></th>
          </tr>
        </thead>
        <tbody class="divide-y divide-gray-100 dark:divide-lerd-border/60">
          {#each paged as row (row.key)}
            <tr class="text-gray-700 dark:text-gray-300">
              <td class="py-2 pr-2">
                <input
                  type="checkbox"
                  checked={selected.has(row.key)}
                  onchange={() => toggleRow(row.key)}
                  aria-label={m.snapshots_selectOne({ name: snapshotBaseName(row.snap.name) })}
                  class="align-middle accent-lerd-red"
                />
              </td>
              <td class="py-2 pr-3 max-w-48 truncate" title={row.snap.name}>
                {snapshotBaseName(row.snap.name)}
              </td>
              {#if showService}
                <td class="py-2 pr-3 max-w-32 truncate text-gray-500 dark:text-gray-400">{row.service}</td>
              {/if}
              <td class="py-2 pr-3 max-w-40 truncate text-gray-500 dark:text-gray-400" title={row.site}>
                {row.site || '—'}
              </td>
              <td class="py-2 pr-3 max-w-40 truncate text-gray-500 dark:text-gray-400">{row.database}</td>
              <td class="py-2 pr-3 whitespace-nowrap text-gray-500 dark:text-gray-400">{dateLabel(row.at)}</td>
              <td class="py-2 pr-3 whitespace-nowrap tabular-nums text-gray-500 dark:text-gray-400">
                {formatBytes(row.snap.size_bytes)}
              </td>
              <td class="py-2 pr-3 whitespace-nowrap text-gray-500 dark:text-gray-400">
                {snapshotExpiryLabel(row.snap) || '—'}
              </td>
              <td class="py-2">
                <div class="flex items-center justify-end gap-1">
                  {#if row.snap.auto}
                    <button
                      type="button"
                      onclick={() => toggleKeep(row)}
                      disabled={Boolean(busy)}
                      {@attach tooltip(() => row.snap.kept ? m.databases_snapshotRelease() : m.databases_snapshotKeep())}
                      aria-label={row.snap.kept ? m.databases_snapshotRelease() : m.databases_snapshotKeep()}
                      aria-pressed={Boolean(row.snap.kept)}
                      class="flex items-center justify-center w-7 h-7 rounded-md transition-colors {row.snap.kept
                        ? 'text-lerd-red'
                        : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5'}"
                    >
                      <Icon name="bookmark" class="w-3.5 h-3.5" />
                    </button>
                  {/if}
                  <a
                    href={snapshotExportUrl(row.service, row.database, row.snap.name)}
                    {@attach tooltip(() => m.databases_export())}
                    aria-label={m.databases_export()}
                    class="flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
                  >
                    <Icon name="download" class="w-3.5 h-3.5" />
                  </a>
                  <button
                    type="button"
                    onclick={() => (pending = { kind: 'restore', rows: [row] })}
                    disabled={Boolean(busy)}
                    {@attach tooltip(() => m.databases_restore())}
                    aria-label={m.databases_restore()}
                    class="flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
                  >
                    <Icon name="refresh" class="w-3.5 h-3.5" />
                  </button>
                  <button
                    type="button"
                    onclick={() => (pending = { kind: 'remove', rows: [row] })}
                    disabled={Boolean(busy)}
                    {@attach tooltip(() => m.databases_delete())}
                    aria-label={m.databases_delete()}
                    class="flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-red-500 hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
                  >
                    <Icon name="trash" class="w-3.5 h-3.5" />
                  </button>
                </div>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>

    <Pager page={current} total={filtered.length} size={PAGE_SIZE} onchange={(p) => (page = p)} />
  {/if}
</SettingsCard>

{#if pending}
  {const restoring = $derived(pending.kind === 'restore')}
  <Modal
    open
    title={restoring ? m.databases_restore() : m.databases_delete()}
    onclose={() => (pending = null)}
    size="sm"
  >
    <div class="px-5 py-4 space-y-2">
      <p class="text-sm text-gray-700 dark:text-gray-300">
        {restoring
          ? m.snapshots_restoreConfirmBody({ database: pending.rows[0].database })
          : m.snapshots_removeConfirmBody({ count: pending.rows.length })}
      </p>
      <ul class="text-xs text-gray-500 dark:text-gray-400 space-y-0.5 max-h-40 overflow-y-auto">
        {#each pending.rows.slice(0, 8) as row (row.key)}
          <li class="truncate" title={row.snap.name}>{snapshotBaseName(row.snap.name)} · {row.database}</li>
        {/each}
        {#if pending.rows.length > 8}
          <li>…</li>
        {/if}
      </ul>
    </div>
    {#snippet footer()}
      <DetailButton onclick={() => (pending = null)}>{m.common_cancel()}</DetailButton>
      <DetailButton tone="danger" onclick={restoring ? restoreConfirmed : removeConfirmed}>
        {restoring ? m.databases_restoreConfirm() : m.databases_deleteConfirm()}
      </DetailButton>
    {/snippet}
  </Modal>
{/if}
