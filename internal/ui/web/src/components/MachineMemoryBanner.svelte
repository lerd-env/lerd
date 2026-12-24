<script lang="ts">
  import { machineMemory, machineMemoryLoaded, loadMachineMemory } from '$stores/machineMemory';
  import { lerdStarting, lerdStopping } from '$stores/lerdLifecycle';
  import { accessMode } from '$stores/accessMode';
  import { m } from '../paraglide/messages.js';
  import BottomBanner from './BottomBanner.svelte';
  import MachineResizeModal from './MachineResizeModal.svelte';
  import { portal } from '$lib/portal';

  // Dismissed for this many kills; a further kill brings the banner back.
  // Kept across reloads, since the count only resets when the VM reboots.
  const DISMISS_KEY = 'lerd:machine-memory:dismissed-at';
  let dismissedAt = $state(Number(localStorage.getItem(DISMISS_KEY)) || 0);
  let confirming = $state(false);
  // Held from the click, since the reboot clears the kills and with them the suggestion.
  let targetGB = $state(0);

  const kills = $derived($machineMemory.kills ?? []);
  const suggestedGB = $derived(($machineMemory.suggested_mib ?? 0) / 1024);
  // A start or stop already owns the progress stores and the machine.
  const busy = $derived($lerdStarting || $lerdStopping);
  const canResize = $derived(suggestedGB > 0 && $accessMode.localControl && !busy);
  // No current size means it could not be read, not that the Mac is full.
  const full = $derived(($machineMemory.current_mib ?? 0) > 0 && suggestedGB === 0);
  const subtitle = $derived(
    full ? m.machine_memory_banner_noRoom() : m.machine_memory_banner_killed({ processes: [...new Set(kills)].join(', ') })
  );
  // The count starts over on every boot, so a lower one is a new boot.
  // Before the first load the count says nothing about a boot.
  $effect(() => {
    if ($machineMemoryLoaded && kills.length < dismissedAt) dismiss(0);
  });

  function dismiss(at: number) {
    dismissedAt = at;
    localStorage.setItem(DISMISS_KEY, String(at));
  }

  // The check reads a log on the host, so a minute's poll costs nothing in the VM.
  $effect(() => {
    loadMachineMemory();
    const t = setInterval(loadMachineMemory, 60_000);
    return () => clearInterval(t);
  });
</script>

{#if kills.length > dismissedAt && !confirming}
  <BottomBanner
    title={m.machine_memory_banner_title({ count: kills.length })}
    {subtitle}
    actionLabel={canResize ? m.machine_memory_banner_restart({ gb: suggestedGB }) : undefined}
    dismissLabel={m.machine_memory_banner_dismiss()}
    onAction={() => {
      targetGB = suggestedGB;
      confirming = true;
    }}
    onDismiss={() => dismiss(kills.length)}
  >
    {#snippet icon()}
      <svg class="w-5 h-5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
        <path stroke-linecap="round" stroke-linejoin="round" d="M9 3v2m6-2v2M9 19v2m6-2v2M5 9H3m2 6H3m18-6h-2m2 6h-2M7 19h10a2 2 0 002-2V7a2 2 0 00-2-2H7a2 2 0 00-2 2v10a2 2 0 002 2zM9 9h6v6H9V9z"/>
      </svg>
    {/snippet}
  </BottomBanner>
{/if}

<!-- The banner stack is centred with a transform, which would pin a fixed modal to it.
     z-70 keeps the modal above that stack (z-60) once it moves to <body>. -->
<div {@attach portal} class="relative z-70">
  <MachineResizeModal open={confirming} gb={targetGB} onclose={() => (confirming = false)} />
</div>
