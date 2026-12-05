<script lang="ts">
  import SettingsCard from '$components/SettingsCard.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import LoadingRow from '$components/LoadingRow.svelte';
  import SnapshotsTable from '$components/SnapshotsTable.svelte';
  import SnapshotSettingsModal from '../../modals/SnapshotSettingsModal.svelte';
  import { formatBytes } from '$lib/bytes';
  import { intervalParts, snapshotRow, type SnapshotRow } from '$lib/snapshots';
  import { databases, loadEngine } from '$stores/databases';
  import { autoSnapshot, loadAutoSnapshot, nextSnapshotAt } from '$stores/autoSnapshot';
  import type { Service } from '$stores/services';
  import { keepServiceAwake } from '$stores/dashboard';
  import { onMount } from 'svelte';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    svc: Service;
    // A site to open filtered to, from a link on its page.
    site?: string;
  }
  let { svc, site = '' }: Props = $props();

  onMount(loadAutoSnapshot);
  // Snapshots ride along with the engine's databases listing, which an asleep
  // engine returns empty, so the tab wakes it and loads only once it is ready.
  $effect(() => {
    if (!svc.is_database || !up) return;
    void loadEngine(svc.name);
  });
  $effect(() => {
    if (!svc.is_database) return;
    return keepServiceAwake(svc.name);
  });
  const up = $derived(svc.status === 'active' && !svc.idle_suspended);
  const stopped = $derived(!up && !svc.idle_suspended);

  let showSettings = $state(false);

  const engine = $derived($databases.find((e) => e.service === svc.name));
  const covered = $derived(
    $autoSnapshot.sites.filter((s) => s.service === svc.name && s.covered).length
  );

  const rows = $derived<SnapshotRow[]>(
    (engine?.databases ?? [])
      .flatMap((db) =>
        (db.snapshots ?? []).map((snap) => snapshotRow(snap, svc.name, db.name, $autoSnapshot.sites))
      )
      .sort((a, b) => (b.at?.getTime() ?? 0) - (a.at?.getTime() ?? 0))
  );

  const totalBytes = $derived(rows.reduce((sum, r) => sum + (r.snap.size_bytes ?? 0), 0));

  // The same count-and-unit split the settings dialog edits, rendered as text.
  // Scoped to this engine: the soonest run among the databases it holds.
  const nextRun = $derived(nextSnapshotAt($autoSnapshot, svc.name));
  const interval = $derived(intervalParts($autoSnapshot.every));
  const unitLabels: Record<string, [string, string]> = {
    hour: [m.snapshots_unitHour(), m.snapshots_unitHours()],
    day: [m.snapshots_unitDay(), m.snapshots_unitDays()],
    week: [m.snapshots_unitWeek(), m.snapshots_unitWeeks()],
    month: [m.snapshots_unitMonth(), m.snapshots_unitMonths()]
  };
  const intervalLabel = $derived(
    interval.amount + ' ' + unitLabels[interval.unit][interval.amount === 1 ? 0 : 1]
  );
  const keepForLabel = $derived.by(() => {
    if (!$autoSnapshot.keep_for) return m.snapshots_auto_keepForNever();
    const { amount, unit } = intervalParts($autoSnapshot.keep_for);
    return amount + ' ' + unitLabels[unit][amount === 1 ? 0 : 1];
  });
</script>

<div class="p-3 sm:p-5 space-y-4 overflow-y-auto">
  <SettingsCard>
    <div class="flex items-start justify-between gap-3">
      <div class="min-w-0">
        <p class="text-sm font-semibold text-gray-700 dark:text-gray-300">{m.snapshots_auto_title()}</p>
        <p class="text-xs text-gray-500 dark:text-gray-400">
          {$autoSnapshot.enabled
            ? m.snapshots_auto_coveredCount({ count: covered })
            : m.common_disabled()}
        </p>
      </div>
      <DetailButton onclick={() => (showSettings = true)}>{m.snapshots_auto_settings()}</DetailButton>
    </div>

    <!-- A read-only glance: the schedule is changed in the settings dialog, so
         the tab states it rather than offering a second set of controls. -->
    <dl class="mt-3 grid grid-cols-2 sm:grid-cols-4 gap-x-4 gap-y-2 text-xs">
      <div>
        <dt class="text-gray-500 dark:text-gray-400">{m.snapshots_auto_every()}</dt>
        <dd class="text-gray-700 dark:text-gray-300">{intervalLabel}</dd>
      </div>
      <div>
        <dt class="text-gray-500 dark:text-gray-400">{m.snapshots_auto_keep()}</dt>
        <dd class="text-gray-700 dark:text-gray-300 tabular-nums">{$autoSnapshot.keep}</dd>
      </div>
      <div>
        <dt class="text-gray-500 dark:text-gray-400">{m.snapshots_auto_keepFor()}</dt>
        <dd class="text-gray-700 dark:text-gray-300">{keepForLabel}</dd>
      </div>
      <div>
        <dt class="text-gray-500 dark:text-gray-400">{m.snapshots_auto_selection()}</dt>
        <dd class="text-gray-700 dark:text-gray-300">
          {$autoSnapshot.selection === 'opt_in'
            ? m.snapshots_auto_selectionOptIn()
            : m.snapshots_auto_selectionOptOut()}
        </dd>
      </div>
    </dl>

    <!-- The facts run along one line on a wide card and wrap on a narrow one;
         the hint always takes its own row rather than trailing them. -->
    <div
      class="mt-3 pt-3 border-t border-gray-100 dark:border-lerd-border flex flex-wrap items-baseline gap-x-5 gap-y-1 text-xs text-gray-500 dark:text-gray-400"
    >
      {#if $autoSnapshot.enabled && covered > 0}
        <p>
          {m.snapshots_auto_nextRun()}:
          <span class="text-gray-700 dark:text-gray-300">
            {nextRun
              ? nextRun.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
              : m.snapshots_auto_nextCheck()}
          </span>
        </p>
      {/if}
      <p>{m.snapshots_totalUsage({ count: rows.length, size: formatBytes(totalBytes) })}</p>
      <p class="basis-full text-gray-500 dark:text-gray-400">{m.snapshots_auto_perDatabaseHint()}</p>
    </div>
  </SettingsCard>

  <SnapshotsTable {rows} {site} reload={() => loadEngine(svc.name)} status={up ? undefined : engineStatus} />
</div>

{#snippet engineStatus()}
  {#if stopped}
    <p class="text-sm text-gray-500 dark:text-gray-400">{svc.status === 'offline' ? m.externalDb_serverOffline({ address: svc.external ?? '' }) : m.databases_startHint()}</p>
  {:else}
    <LoadingRow />
  {/if}
{/snippet}

{#if showSettings}
  <SnapshotSettingsModal onclose={() => (showSettings = false)} />
{/if}
