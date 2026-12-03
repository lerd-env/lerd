<script lang="ts">
  import { onMount } from 'svelte';
  import {
    workerExecMode,
    workerModeApplies,
    workerModeLoading,
    workerModeProgress,
    loadWorkerMode,
    setWorkerMode,
    type WorkerExecMode
  } from '$stores/workerMode';
  import Modal from '$components/Modal.svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import SegmentedControl from '$components/SegmentedControl.svelte';
  import { m } from '../../paraglide/messages.js';

  onMount(loadWorkerMode);

  let draft = $state<WorkerExecMode>($workerExecMode);
  $effect(() => {
    draft = $workerExecMode;
  });

  const dirty = $derived(draft !== $workerExecMode);

  let confirmOpen = $state(false);
  let applyError = $state('');

  // Picking a side asks to confirm at once; closing the dialog puts it back.
  function pick(mode: WorkerExecMode) {
    if ($workerModeLoading) return;
    draft = mode;
    openConfirm();
  }

  function openConfirm() {
    if (!dirty || $workerModeLoading) return;
    applyError = '';
    confirmOpen = true;
  }

  function cancelConfirm() {
    if ($workerModeLoading) return;
    confirmOpen = false;
    draft = $workerExecMode;
  }

  async function applyChange() {
    applyError = '';
    const r = await setWorkerMode(draft);
    if (r.ok) {
      workerModeProgress.set(null);
      confirmOpen = false;
    } else {
      applyError = r.error
        ? m.system_workerMode_apply_failed() + ' (' + r.error + ')'
        : m.system_workerMode_apply_failed();
    }
  }

  // Human-readable progress line for the modal. Maps phase + unit + step
  // into something like "Stopping lerd-horizon-parkapp" / "Starting …".
  function progressLabel(p: { phase: string; unit?: string; step?: string; message?: string } | null): string {
    if (!p) return m.system_workerMode_apply_running();
    if (p.message) return p.message;
    switch (p.phase) {
      case 'saving_config':
        return m.system_workerMode_progress_savingConfig();
      case 'sweeping_orphans':
        return m.system_workerMode_progress_sweeping();
      case 'migrating_worker': {
        const unit = p.unit || '';
        switch (p.step) {
          case 'stopping':
            return m.system_workerMode_progress_stopping({ unit });
          case 'cleaning':
            return m.system_workerMode_progress_cleaning({ unit });
          case 'starting':
            return m.system_workerMode_progress_starting({ unit });
          default:
            return unit;
        }
      }
      default:
        return m.system_workerMode_apply_running();
    }
  }
</script>

{#if $workerModeApplies}
  <SettingRow title={m.system_workerMode_title()} description={m.system_workerMode_short()}>
    {#snippet control()}
      <SegmentedControl
        label={m.system_workerMode_title()}
        value={draft}
        onchange={pick}
        options={[
          { value: 'exec', label: m.system_workerMode_exec_title(), title: m.system_workerMode_exec_description(), disabled: $workerModeLoading },
          { value: 'container', label: m.system_workerMode_container_title(), title: m.system_workerMode_container_description(), disabled: $workerModeLoading }
        ]}
      />
    {/snippet}
  </SettingRow>

  {#snippet confirmFooter()}
    <button
      type="button"
      onclick={cancelConfirm}
      disabled={$workerModeLoading}
      class="px-3 py-1.5 rounded-lg text-sm font-medium bg-gray-100 hover:bg-gray-200 dark:bg-white/5 dark:hover:bg-white/10 text-gray-700 dark:text-gray-300 disabled:opacity-50 transition-colors"
    >{m.common_cancel()}</button>
    <button
      type="button"
      onclick={applyChange}
      disabled={$workerModeLoading}
      class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm font-medium bg-lerd-red hover:bg-lerd-redhov text-lerd-onred disabled:opacity-60 transition-colors"
    >
      {#if $workerModeLoading}
        <svg class="w-3.5 h-3.5 animate-spin" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"/>
          <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8H4z"/>
        </svg>
        <span class="truncate max-w-[26ch]">{progressLabel($workerModeProgress)}</span>
      {:else}
        {m.system_workerMode_apply_confirm()}
      {/if}
    </button>
  {/snippet}

  <Modal open={confirmOpen} title={m.system_workerMode_confirm_title()} onclose={cancelConfirm} size="sm" footer={confirmFooter}>
    <div class="px-5 py-4 space-y-3">
      <p class="text-sm text-gray-700 dark:text-gray-300">
        {m.system_workerMode_confirm_body({
          from: $workerExecMode === 'container' ? m.system_workerMode_containerBadge() : m.system_workerMode_execBadge(),
          to: draft === 'container' ? m.system_workerMode_containerBadge() : m.system_workerMode_execBadge()
        })}
      </p>
      <p class="text-xs text-gray-500 dark:text-gray-400">{m.system_workerMode_confirm_hint()}</p>
      {#if applyError}
        <p class="text-xs text-red-500">{applyError}</p>
      {/if}
    </div>
  </Modal>
{/if}
