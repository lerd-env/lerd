<script lang="ts">
  import { onMount } from 'svelte';
  import {
    containerRuntime,
    containerRuntimeApplies,
    containerRuntimeLoading,
    loadContainerRuntime,
    setContainerRuntime,
    type ContainerRuntime
  } from '$stores/containerRuntime';
  import SettingRow from '$components/SettingRow.svelte';
  import SegmentedControl from '$components/SegmentedControl.svelte';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import RuntimeSwitchProgress from './RuntimeSwitchProgress.svelte';
  import { phpRuntime } from '$stores/phpRuntime';
  import { m } from '../../paraglide/messages.js';

  onMount(loadContainerRuntime);

  let draft = $state<ContainerRuntime>($containerRuntime);
  $effect(() => {
    draft = $containerRuntime;
  });
  let confirmOpen = $state(false);
  let applyError = $state('');
  let progress = $state<string[]>([]);

  function pick(mode: ContainerRuntime) {
    if ($containerRuntimeLoading) return;
    draft = mode;
    applyError = '';
    confirmOpen = true;
  }

  function cancel() {
    if ($containerRuntimeLoading) return;
    confirmOpen = false;
    draft = $containerRuntime;
  }

  async function apply() {
    applyError = '';
    progress = [];
    const res = await setContainerRuntime(draft, (line) => {
      progress = [...progress, line].slice(-8);
    });
    if (!res.ok) {
      applyError = res.error || '';
      return;
    }
    confirmOpen = false;
    progress = [];
  }
</script>

{#if $containerRuntimeApplies}
  <SettingRow title={m.system_containerRuntime_title()} description={m.system_containerRuntime_short()}>
    {#snippet control()}
      <SegmentedControl
        label={m.system_containerRuntime_title()}
        value={draft}
        onchange={pick}
        options={[
          { value: 'podman', label: m.system_containerRuntime_podman_title(), title: m.system_containerRuntime_podman_description(), disabled: $containerRuntimeLoading },
          // Apple carries services only; container PHP needs Podman's VM and network.
          {
            value: 'apple',
            label: m.system_containerRuntime_apple_title(),
            title: $phpRuntime === 'native' ? m.system_containerRuntime_apple_description() : m.system_containerRuntime_appleNeedsNative(),
            disabled: $containerRuntimeLoading || ($phpRuntime !== 'native' && $containerRuntime !== 'apple')
          }
        ]}
      />
    {/snippet}
  </SettingRow>

  <ConfirmModal
    open={confirmOpen}
    title={m.system_containerRuntime_title()}
    body={m.system_containerRuntime_confirm()}
    confirmLabel={$containerRuntimeLoading ? m.system_phpRuntime_applying() : m.system_phpRuntime_apply()}
    loading={$containerRuntimeLoading}
    onconfirm={apply}
    onclose={cancel}
  >
    {#snippet extra()}
      <RuntimeSwitchProgress {progress} error={applyError} />
    {/snippet}
  </ConfirmModal>
{/if}
