<script lang="ts">
  import Modal from '$components/Modal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import ResourceList from './ResourceList.svelte';
  import type { ContainerStat } from '$stores/stats';
  import type { ResourceSort } from '$lib/resourceKinds';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    open: boolean;
    rows: ContainerStat[];
    by: ResourceSort;
    onsort: (by: ResourceSort) => void;
    onclose: () => void;
  }
  let { open, rows, by, onsort, onclose }: Props = $props();
</script>

<Modal {open} title={m.dashboard_resources_allTitle()} {onclose} size="md">
  <div class="px-5 py-4 space-y-1">
    <ResourceList {rows} {by} {onsort} onnavigate={onclose} />
  </div>

  {#snippet footer()}
    <DetailButton onclick={onclose}>{m.common_close()}</DetailButton>
  {/snippet}
</Modal>
