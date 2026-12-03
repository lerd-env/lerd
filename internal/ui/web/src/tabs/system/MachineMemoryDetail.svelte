<script lang="ts">
  import { untrack } from 'svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import MachineResizeModal from '$components/MachineResizeModal.svelte';
  import type { MachineSize } from '$stores/machineSize';
  import { lerdStarting, lerdStopping } from '$stores/lerdLifecycle';
  import { accessMode } from '$stores/accessMode';
  import { phpRuntime } from '$stores/phpRuntime';
  import { m } from '../../paraglide/messages.js';

  let { size }: { size: MachineSize } = $props();

  let picked = $state(0);
  let confirming = $state(false);
  // Snaps back to the VM's size each time it is read again, as after a restart,
  // but not while a restart is open: a failed one must retry the size it was given.
  $effect(() => {
    const current = size.current_mib;
    if (!untrack(() => confirming)) picked = current;
  });

  const gb = (mib: number) => mib / 1024;
  const busy = $derived($lerdStarting || $lerdStopping || !$accessMode.localControl);
  const dirty = $derived(picked !== size.current_mib);
  const tooSmall = $derived(picked < size.container_mib);
  // Only a warning when containers serve PHP; under native it is just advice.
  const warn = $derived(tooSmall && $phpRuntime === 'container');
</script>

<SettingRow title={m.system_machineMemory_title()} description={m.system_machineMemory_description()}>
  {#snippet control()}
    {#if dirty}
      <button
        type="button"
        onclick={() => (picked = size.current_mib)}
        class="px-2.5 py-1 rounded-md text-xs font-semibold text-gray-500 dark:text-gray-400 hover:text-gray-700 dark:hover:text-gray-200 transition-colors"
      >{m.common_cancel()}</button>
      <button
        type="button"
        onclick={() => (confirming = true)}
        disabled={busy}
        class="px-2.5 py-1 rounded-md text-xs font-semibold bg-lerd-red hover:bg-lerd-redhov text-lerd-onred disabled:opacity-40 transition-colors"
      >{m.machine_memory_banner_restart({ gb: gb(picked) })}</button>
    {:else}
      <StatusPill size="sm" tone={warn ? 'warn' : 'ok'} label="{gb(size.current_mib)} GB" />
    {/if}
  {/snippet}
  <div class="mt-3 flex items-center gap-3">
    <span class="text-xs text-gray-500 dark:text-gray-400 tabular-nums">{gb(size.min_mib)} GB</span>
    <input
      type="range"
      class="flex-1 accent-lerd-red"
      aria-label={m.system_machineMemory_title()}
      min={size.min_mib}
      max={size.max_mib}
      step={size.step_mib}
      bind:value={picked}
      disabled={busy}
    />
    <span class="text-xs text-gray-500 dark:text-gray-400 tabular-nums">{gb(size.max_mib)} GB</span>
  </div>
  {#if tooSmall}
    <p class="mt-2 text-xs {warn ? 'text-amber-600 dark:text-amber-400' : 'text-gray-500 dark:text-gray-400'}">
      {m.system_machineMemory_nativeOnly({ gb: gb(size.container_mib) })}
    </p>
  {/if}
</SettingRow>
<MachineResizeModal open={confirming} gb={gb(picked)} onclose={() => (confirming = false)} />
