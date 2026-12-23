<script lang="ts">
  import { onMount } from 'svelte';
  import {
    phpRuntime,
    phpRuntimeApplies,
    phpRuntimeLoading,
    loadPHPRuntime,
    setPHPRuntime,
    type PHPRuntime
  } from '$stores/phpRuntime';
  import SettingRow from '$components/SettingRow.svelte';
  import SegmentedControl from '$components/SegmentedControl.svelte';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import RuntimeSwitchProgress from './RuntimeSwitchProgress.svelte';
  import { machineSize } from '$stores/machineSize';
  import { containerRuntime } from '$stores/containerRuntime';
  import { m } from '../../paraglide/messages.js';

  // The page around this pane shows the worker-runtime choice only when the
  // pending selection is container, so the selection has to leave this
  // component before it is applied, not after.
  interface Props {
    onselect?: (mode: PHPRuntime) => void;
  }
  let { onselect }: Props = $props();

  onMount(loadPHPRuntime);

  let draft = $state<PHPRuntime>($phpRuntime);
  $effect(() => {
    draft = $phpRuntime;
    onselect?.($phpRuntime);
  });

  // Container PHP runs every site and worker in the VM, which a small one cannot hold.
  const vmTooSmall = $derived(
    draft === 'container' && !!$machineSize && $machineSize.current_mib > 0 && $machineSize.current_mib < $machineSize.container_mib
  );
  let confirmOpen = $state(false);
  let applyError = $state('');
  // Only offered when moving to native: on the container runtime those images
  // are what serves every site.
  let removeImages = $state(false);
  let imagesNote = $state('');
  // A switch can spend minutes rebuilding images that were removed, so what it
  // is doing is shown rather than left behind a spinner.
  let progress = $state<string[]>([]);

  // Picking a side asks to confirm at once; closing the dialog puts it back.
  function pick(mode: PHPRuntime) {
    if ($phpRuntimeLoading) return;
    draft = mode;
    onselect?.(mode);
    applyError = '';
    confirmOpen = true;
  }

  function cancel() {
    if ($phpRuntimeLoading) return;
    confirmOpen = false;
    draft = $phpRuntime;
    onselect?.($phpRuntime);
  }

  async function apply() {
    applyError = '';
    imagesNote = '';
    progress = [];
    const res = await setPHPRuntime(draft, removeImages && draft === 'native', (line) => {
      // Bounded: an image build is chatty and only the tail is worth showing.
      progress = [...progress, line].slice(-8);
    });
    if (!res.ok) {
      applyError = res.error || '';
      return;
    }
    // The runtime has moved either way, so a reclaim that could not finish is
    // reported without making the switch look failed.
    if (res.imagesError) {
      imagesNote = res.imagesError;
    } else if (res.imagesRemoved) {
      imagesNote = m.system_phpRuntime_imagesRemoved({ count: String(res.imagesRemoved) });
    }
    confirmOpen = false;
    removeImages = false;
    progress = [];
  }
</script>

{#if $phpRuntimeApplies}
  <SettingRow title={m.system_phpRuntime_title()} description={m.system_phpRuntime_short()}>
    {#snippet control()}
      <SegmentedControl
        label={m.system_phpRuntime_title()}
        value={draft}
        onchange={pick}
        options={[
          // Container PHP needs the Podman VM, which Apple's runtime replaces.
          {
            value: 'container',
            label: m.system_phpRuntime_container_title(),
            title: $containerRuntime === 'apple' ? m.system_phpRuntime_containerNeedsPodman() : m.system_phpRuntime_container_description(),
            disabled: $phpRuntimeLoading || $containerRuntime === 'apple'
          },
          { value: 'native', label: m.system_phpRuntime_native_title(), title: m.system_phpRuntime_native_description(), disabled: $phpRuntimeLoading }
        ]}
      />
    {/snippet}
  </SettingRow>

  <ConfirmModal
    open={confirmOpen}
    title={m.system_phpRuntime_title()}
    body={m.system_phpRuntime_confirm()}
    confirmLabel={$phpRuntimeLoading ? m.system_phpRuntime_applying() : m.system_phpRuntime_apply()}
    loading={$phpRuntimeLoading}
    onconfirm={apply}
    onclose={cancel}
  >
    {#snippet extra()}
      {#if vmTooSmall && $machineSize}
        <p class="mb-3 text-sm text-amber-700 dark:text-amber-400">
          {m.system_phpRuntime_vmTooSmall({ current: $machineSize.current_mib / 1024, gb: $machineSize.container_mib / 1024 })}
        </p>
      {/if}
      {#if draft === 'native'}
        <label class="flex items-start gap-2 cursor-pointer">
          <input
            type="checkbox"
            bind:checked={removeImages}
            disabled={$phpRuntimeLoading}
            class="mt-0.5 rounded border-gray-300 dark:border-lerd-border text-lerd-red focus:ring-lerd-red"
          />
          <span class="text-sm">
            <span class="text-gray-800 dark:text-gray-200">{m.system_phpRuntime_removeImages()}</span>
            <span class="block text-xs text-gray-500 dark:text-gray-400">
              {m.system_phpRuntime_removeImagesHint()}
            </span>
          </span>
        </label>
      {/if}
      <RuntimeSwitchProgress {progress} error={applyError} />
    {/snippet}
  </ConfirmModal>
{/if}
