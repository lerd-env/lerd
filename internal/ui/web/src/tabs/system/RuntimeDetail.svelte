<script lang="ts">
  import DetailHeader from '$components/DetailHeader.svelte';
  import { m } from '../../paraglide/messages.js';
  import { onMount } from 'svelte';
  import { phpRuntime, phpRuntimeApplies, loadPHPRuntime, type PHPRuntime } from '$stores/phpRuntime';
  import { workerExecMode, workerModeApplies, loadWorkerMode } from '$stores/workerMode';
  import PHPRuntimeDetail from './PHPRuntimeDetail.svelte';
  import WorkerModeDetail from './WorkerModeDetail.svelte';
  import MachineMemoryDetail from './MachineMemoryDetail.svelte';
  import MachineAutoStopDetail from './MachineAutoStopDetail.svelte';
  import ContainerRuntimeDetail from './ContainerRuntimeDetail.svelte';
  import { containerRuntime } from '$stores/containerRuntime';
  import { machineSize, loadMachineSize } from '$stores/machineSize';
  import { machineStoppedByChoice } from '$stores/status';

  onMount(() => {
    loadPHPRuntime();
    loadWorkerMode();
  });

  // The container size the VM is judged against depends on the worker mode.
  $effect(() => {
    void $workerExecMode;
    loadMachineSize();
  });

  // Follows the pending selection rather than the saved runtime, so choosing
  // container reveals the worker choice immediately and both can be set in one
  // pass. How workers are launched is a container-only decision: under native
  // every PHP process is a host process, so there is no exec versus
  // per-worker-container choice left to make.
  let selected = $state<PHPRuntime>('container');
  // Stopped by choice means native PHP, and the picker that sets selected is hidden.
  const showWorkerMode = $derived($workerModeApplies && !$machineStoppedByChoice && selected !== 'native');
</script>

<div class="flex-1 flex flex-col min-h-0">
  <DetailHeader title={m.system_runtime_listLabel()} />
  <!-- One settings card like System > Lerd. The VM row sits under the runtime it sizes for;
       max_mib 0 means there is no VM to size (not macOS, or the Mac's memory is unknown). -->
  <div class="flex-1 min-h-0 overflow-y-auto p-3">
    <div class="rounded-xl border border-gray-100 dark:border-lerd-border bg-white dark:bg-lerd-card divide-y divide-gray-100 dark:divide-lerd-border">
      <!-- Container PHP needs the VM auto-stop holds down, so there is nothing to switch to. -->
      {#if $phpRuntimeApplies && !$machineStoppedByChoice}
        <PHPRuntimeDetail onselect={(m) => (selected = m)} />
      {/if}
      <ContainerRuntimeDetail />
      <!-- The VM settings size and stop the Podman Machine, which Apple's runtime does not use. -->
      {#if $containerRuntime === 'podman'}
        {#if $machineSize && $machineSize.max_mib > 0}
          <MachineMemoryDetail size={$machineSize} />
        {/if}
        <MachineAutoStopDetail />
      {/if}
      {#if showWorkerMode}
        <WorkerModeDetail />
      {/if}
    </div>
  </div>
</div>
