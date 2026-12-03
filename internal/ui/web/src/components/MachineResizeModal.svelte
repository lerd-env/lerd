<script lang="ts">
  import { lerdResizeMachine, lerdStarting, lerdStartStep, lerdStartUnit, lerdStartError } from '$stores/lerdLifecycle';
  import { loadMachineMemory } from '$stores/machineMemory';
  import { loadMachineSize } from '$stores/machineSize';
  import { startStepLabel } from '$lib/startStep';
  import { m } from '../paraglide/messages.js';
  import ConfirmModal from './ConfirmModal.svelte';

  // Confirms and runs a Podman Machine restart at gb. It stays open through the
  // restart, so progress and a failure land in it.
  interface Props {
    open: boolean;
    gb: number;
    onclose: () => void;
  }
  let { open, gb, onclose }: Props = $props();

  let resizing = $state(false);
  let failure = $state('');

  const body = $derived.by(() => {
    if (resizing) return ($lerdStarting && ($lerdStartUnit || startStepLabel($lerdStartStep))) || m.machine_memory_confirm_body({ gb });
    if (failure) return m.machine_memory_banner_failed({ error: failure });
    return m.machine_memory_confirm_body({ gb });
  });

  async function resize() {
    if (resizing) return;
    resizing = true;
    failure = '';
    if (!(await lerdResizeMachine(gb * 1024))) failure = $lerdStartError || '?';
    resizing = false;
    await Promise.all([loadMachineMemory(), loadMachineSize()]);
    if (!failure) onclose();
  }
</script>

<ConfirmModal
  {open}
  title={m.machine_memory_confirm_title()}
  {body}
  confirmLabel={m.machine_memory_banner_restart({ gb })}
  loading={resizing}
  onconfirm={resize}
  onclose={() => {
    failure = '';
    onclose();
  }}
/>
