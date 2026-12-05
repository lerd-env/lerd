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
  import { status } from '$stores/status';
  import { onMount } from 'svelte';
  import { m } from '../../paraglide/messages.js';

  let snaps = $state<Snapshot[] | null>(null);
  let loadError = $state('');

  // Only the newest request may land, so a list fetched before a screen share
  // started can never put private rows back after it.
  let latest = 0;
  async function reload() {
    const id = ++latest;
    try {
      const list = await listAllSnapshots();
      if (id !== latest) return;
      snaps = list;
      loadError = '';
    } catch (e) {
      if (id !== latest) return;
      loadError = e instanceof Error ? e.message : String(e);
      snaps ??= [];
    }
  }

  onMount(() => void loadAutoSnapshot());

  // Streaming filters private sites on the server, so a share that starts while
  // the page is open clears the rows at once and fetches the filtered list.
  const streaming = $derived(Boolean($status.streaming_mode));
  $effect(() => {
    if (streaming) snaps = null;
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
