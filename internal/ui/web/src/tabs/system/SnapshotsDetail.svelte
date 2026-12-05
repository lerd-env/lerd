<script lang="ts">
  import DetailPanel from '$components/DetailPanel.svelte';
  import DetailHeader from '$components/DetailHeader.svelte';
  import SettingsPage from '$components/SettingsPage.svelte';
  import SettingsCard from '$components/SettingsCard.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import LoadingRow from '$components/LoadingRow.svelte';
  import SnapshotScheduleFields from '$components/SnapshotScheduleFields.svelte';
  import SnapshotsTable from '$components/SnapshotsTable.svelte';
  import { snapshotRow } from '$lib/snapshots';
  import { listAllSnapshots, type Snapshot } from '$stores/databases';
  import { autoSnapshot, loadAutoSnapshot } from '$stores/autoSnapshot';
  import { onMount } from 'svelte';
  import { m } from '../../paraglide/messages.js';

  let snaps = $state<Snapshot[] | null>(null);
  let loadError = $state('');

  async function reload() {
    try {
      snaps = await listAllSnapshots();
      loadError = '';
    } catch (e) {
      loadError = e instanceof Error ? e.message : String(e);
      snaps ??= [];
    }
  }

  onMount(() => {
    void loadAutoSnapshot();
    void reload();
  });

  // The daemon sorts newest first across engines already.
  const rows = $derived(
    (snaps ?? []).map((s) => snapshotRow(s, s.service ?? '', s.database, $autoSnapshot.sites))
  );
</script>

{#snippet pill()}
  <StatusPill
    tone={$autoSnapshot.enabled ? 'ok' : 'muted'}
    label={$autoSnapshot.enabled ? m.common_enabled() : m.common_disabled()}
  />
{/snippet}

{#snippet loading()}
  <LoadingRow />
{/snippet}

<DetailPanel>
  <DetailHeader title={m.snapshots_title()} trailing={pill} />
  <SettingsPage>
    <SettingsCard>
      <SnapshotScheduleFields />
    </SettingsCard>
    <p class="text-xs text-gray-500 dark:text-gray-400">{m.snapshots_auto_perDatabaseHint()}</p>
    <SnapshotsTable {rows} {reload} {loadError} showService status={snaps === null ? loading : undefined} />
  </SettingsPage>
</DetailPanel>
