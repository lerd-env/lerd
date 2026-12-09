<script lang="ts">
  import { onMount } from 'svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import SettingToggle from '$components/SettingToggle.svelte';
  import {
    machineAutoStop,
    machineAutoStopApplies,
    loadMachineAutoStop,
    toggleMachineAutoStop
  } from '$stores/machineAutoStop';
  import { m } from '../../paraglide/messages.js';

  onMount(loadMachineAutoStop);

  let busy = $state(false);
  async function onToggle() {
    busy = true;
    try {
      await toggleMachineAutoStop(!$machineAutoStop);
    } finally {
      busy = false;
    }
  }
</script>

{#if $machineAutoStopApplies}
  <SettingRow title={m.system_machineAutoStop_title()} description={m.system_machineAutoStop_description()}>
    {#snippet control()}
      <SettingToggle
        on={$machineAutoStop}
        loading={busy}
        onclick={onToggle}
        titleOn={m.system_machineAutoStop_toggleOn()}
        titleOff={m.system_machineAutoStop_toggleOff()}
      />
    {/snippet}
  </SettingRow>
{/if}
