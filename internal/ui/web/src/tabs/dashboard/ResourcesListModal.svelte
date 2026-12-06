<script lang="ts">
  import Modal from '$components/Modal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import SegmentedControl from '$components/SegmentedControl.svelte';
  import ResourceList from './ResourceList.svelte';
  import { KIND_LABELS } from './ResourceKinds.svelte';
  import type { ContainerStat } from '$stores/stats';
  import { kindGroup, sortRows, type KindGroup, type ResourceSort } from '$lib/resourceKinds';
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

  let by = $state<ResourceSort>('memory');
  const shown = $derived(sortRows(kind === 'all' ? rows : rows.filter((r) => kindGroup(r) === kind), by));
  const options = $derived([
    { value: 'all' as const, label: m.dashboard_resources_kindAll() },
    ...kinds.map((k) => ({ value: k, label: KIND_LABELS[k]() }))
  ]);
</script>

<Modal {open} title={m.dashboard_resources_allTitle()} {onclose} size="md">
  <div class="px-5 py-4 space-y-3">
    <SegmentedControl {options} value={kind} label={m.dashboard_resources_byKind()} onchange={onkind} />
    <div class="space-y-1">
      <ResourceList rows={shown} {by} onsort={(next) => (by = next)} onnavigate={onclose} />
    </div>
  </div>

  {#snippet footer()}
    <DetailButton onclick={onclose}>{m.common_close()}</DetailButton>
  {/snippet}
</Modal>
