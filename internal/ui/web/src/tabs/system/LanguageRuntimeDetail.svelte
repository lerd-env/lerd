<script lang="ts">
  import DetailPanel from '$components/DetailPanel.svelte';
  import DetailHeader from '$components/DetailHeader.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import SettingsPage from '$components/SettingsPage.svelte';
  import SettingsList from '$components/SettingsList.svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import VersionRow from '$components/VersionRow.svelte';
  import SitesPopover from '$components/SitesPopover.svelte';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import Icon from '$components/Icon.svelte';
  import DefaultRadio from '$components/DefaultRadio.svelte';
  import CheckUpdatesButton from '$components/CheckUpdatesButton.svelte';
  import { notifyLocalInfo } from '$lib/notify';
  import { runtimes, loadRuntimes, checkRuntimes, setRuntimeDefault } from '$stores/runtimes';
  import { executeRuntimeInstall, executeRuntimeRemove } from '$stores/commands';
  import { accessMode } from '$stores/accessMode';
  import { m } from '../../paraglide/messages.js';

  let { tool }: { tool: string } = $props();
  const rt = $derived($runtimes.find((r) => r.tool === tool));
  // The definition's version after the @; latest is the default and goes unsaid.
  const pinned = $derived.by(() => {
    const v = rt?.tool.split('@')[1] ?? '';
    return v === 'latest' ? '' : v;
  });
  let busy = $state(false);
  // Newest first, as Node's versions read.
  const others = $derived([...(rt?.other_versions ?? [])].sort((a, b) => b.localeCompare(a, undefined, { numeric: true })));
  // The pick shows while it saves, then what mise reports decides.
  let defaultBusy = $state<string | null>(null);
  let defaultError = $state('');
  const selected = $derived(defaultBusy ?? rt?.version ?? '');

  async function pickDefault(v: string) {
    if (!rt || v === rt.version || defaultBusy !== null) return;
    defaultBusy = v;
    defaultError = '';
    try {
      if (!(await setRuntimeDefault(rt.tool, v))) defaultError = m.common_failed();
      await loadRuntimes();
    } finally {
      defaultBusy = null;
    }
  }
  let confirmRemove = $state(false);
  // Only what lerd's mise installed is lerd's to remove, and a paused site still needs it.
  const removeBlocker = $derived(
    (rt?.sites?.length ?? 0) > 0 ? m.system_runtimes_cannotRemoveSites() : !rt?.version ? m.system_runtimes_cannotRemoveExternal() : ''
  );
  let checking = $state(false);

  // The toast answers the click; the row follows from what the check returns.
  async function runCheck() {
    if (!rt) return;
    checking = true;
    try {
      const res = await checkRuntimes();
      const found = res.runtimes?.find((r) => r.tool === tool)?.update_available;
      notifyLocalInfo(
        'update_check',
        rt.label,
        !res.ok ? m.system_tools_checkFailed() : found ? m.system_tools_checkFound() : m.system_runtimes_checkUpToDate({ runtime: rt.label })
      );
    } finally {
      checking = false;
    }
  }

  // Installing and updating are the same mise use: it fetches the newest the definition allows.
  async function install(label: string) {
    if (!rt) return;
    busy = true;
    try {
      await executeRuntimeInstall(rt.tool, label);
      await loadRuntimes();
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!rt) return;
    confirmRemove = false;
    busy = true;
    try {
      await executeRuntimeRemove(rt.tool, m.system_runtimes_remove({ runtime: rt.label }));
      await loadRuntimes();
    } finally {
      busy = false;
    }
  }
</script>

<DetailPanel>
  <DetailHeader title={rt?.label ?? tool}>
    {#snippet trailing()}
      <!-- Only a runtime lerd's mise installed has a newer release lerd can fetch. -->
      {#if rt?.version}
        <CheckUpdatesButton onclick={runCheck} {checking} title={m.system_runtimes_checkTitle()} />
      {/if}
    {/snippet}
  </DetailHeader>
  {#if rt}
    <SettingsPage>
      <SettingsList>
        <VersionRow name={rt.label} version={rt.version ?? ''}>
          {#snippet leading()}
            {#if rt.version && others.length}
              <DefaultRadio checked={selected === rt.version} label={rt.label + ' ' + rt.version} disabled={defaultBusy !== null} onpick={() => pickDefault(rt.version ?? '')} />
            {:else}
              <span
                class="w-2 h-2 rounded-full shrink-0 {rt.installed ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-gray-600'}"
                role="img"
                aria-label={rt.installed ? m.common_installed() : m.services_notInstalled()}
              ></span>
            {/if}
          {/snippet}
          {#snippet badges()}
            {#if rt.version && others.length}
              <span class="text-[10px] font-medium text-lerd-red bg-red-50 dark:bg-red-900/20 px-1.5 py-0.5 rounded-sm">{m.common_default()}</span>
            {/if}
            {#if pinned}
              <span class="text-xs text-gray-500 dark:text-gray-400">{m.system_runtimes_pinned({ version: pinned })}</span>
            {/if}
            {#if !rt.installed}
              <StatusPill tone="muted" label={m.services_notInstalled()} />
            {:else if rt.update_available}
              <StatusPill tone="warn" label={m.system_lerd_updateTag()} />
              <span class="text-xs font-medium text-yellow-700 dark:text-yellow-400 truncate">{m.system_tools_updateAvailable({ version: rt.latest ?? '' })}</span>
            {:else if rt.latest}
              <StatusPill tone="ok" label={m.system_tools_current()} />
            {/if}
          {/snippet}
          {#snippet actions()}
            <SitesPopover domains={rt.sites ?? []} />
            {#if $accessMode.localControl && !rt.installed}
              <DetailButton tone="primary" onclick={() => install(m.siteWizard_runtimeInstall({ runtime: rt.label }))} disabled={busy} loading={busy}>
                {m.siteWizard_runtimeInstall({ runtime: rt.label })}
              </DetailButton>
            {:else if $accessMode.localControl && rt.update_available}
              <DetailButton tone="success" onclick={() => install(m.services_update() + ' ' + rt.label)} disabled={busy} loading={busy}>
                {m.services_update()}
              </DetailButton>
            {/if}
            {#if $accessMode.localControl && rt.installed}
              <DetailButton
                tone="danger"
                onclick={() => (confirmRemove = true)}
                disabled={busy || removeBlocker !== ''}
                title={removeBlocker || m.system_runtimes_remove({ runtime: rt.label })}
                icon={trashIcon}
              />
            {/if}
          {/snippet}
          {#if rt.installed && !rt.version}
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{m.system_runtimes_external()}</p>
          {/if}
        </VersionRow>
        {#each others as v (v)}
          <VersionRow name={rt.label} version={v}>
            {#snippet leading()}
              <DefaultRadio checked={selected === v} label={rt.label + ' ' + v} disabled={defaultBusy !== null} onpick={() => pickDefault(v)} />
            {/snippet}
          </VersionRow>
        {/each}
        {#if defaultError}<p class="text-xs text-red-500">{defaultError}</p>{/if}
        <SettingRow title={m.system_runtimes_usedBy()} description={rt.frameworks.join(', ')} />
      </SettingsList>
    </SettingsPage>
  {/if}
</DetailPanel>

{#snippet trashIcon()}
  <Icon name="trash" class="w-4 h-4" />
{/snippet}

{#if rt}
  <ConfirmModal
    open={confirmRemove}
    title={m.system_runtimes_remove({ runtime: rt.label })}
    body={m.system_runtimes_removeConfirm({ runtime: rt.label })}
    confirmLabel={m.system_runtimes_remove({ runtime: rt.label })}
    danger
    onconfirm={remove}
    onclose={() => (confirmRemove = false)}
  />
{/if}
