<script lang="ts">
  import { onMount } from 'svelte';
  import DetailPanel from '$components/DetailPanel.svelte';
  import DetailHeader from '$components/DetailHeader.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import SettingsPage from '$components/SettingsPage.svelte';
  import SettingsList from '$components/SettingsList.svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import InstallLineRow from '$components/InstallLineRow.svelte';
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
  // The list is otherwise polled every few minutes, so a version installed from
  // the terminal would stay hidden in an open dashboard.
  onMount(loadRuntimes);
  const rt = $derived($runtimes.find((r) => r.tool === tool));
  // The definition's version after the @; latest is the default and goes unsaid.
  const pinned = $derived.by(() => {
    const v = rt?.tool.split('@')[1] ?? '';
    return v === 'latest' ? '' : v;
  });
  // Every version mise holds, lerd's default among them, newest first as Node's read.
  const versions = $derived(
    [...(rt?.version ? [rt.version] : []), ...(rt?.other_versions ?? [])].sort((a, b) => b.localeCompare(a, undefined, { numeric: true }))
  );
  const sitesBlock = $derived((rt?.sites?.length ?? 0) > 0);
  let busy = $state(false);
  let checking = $state(false);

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

  // The toast answers the click; the rows follow from what the check returns.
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

  // A release line goes in beside the others at its newest release; the default stays.
  async function installVersion(v: string) {
    if (!rt || !v) return;
    busy = true;
    try {
      await executeRuntimeInstall(rt.tool, m.siteWizard_runtimeInstall({ runtime: rt.label + ' ' + v }), v);
      await loadRuntimes();
    } finally {
      busy = false;
    }
  }

  // The version the confirm is open for, null while it is closed.
  let confirmVersion = $state<string | null>(null);
  const confirmIsDefault = $derived(confirmVersion !== null && confirmVersion === rt?.version);

  // The default drops lerd's global request; any other version is just uninstalled.
  async function remove() {
    if (!rt || confirmVersion === null) return;
    const v = confirmVersion;
    confirmVersion = null;
    busy = true;
    try {
      if (v === rt.version) await executeRuntimeRemove(rt.tool, m.system_runtimes_remove({ runtime: rt.label }));
      else await executeRuntimeRemove(rt.tool, m.system_runtimes_remove({ runtime: rt.label + ' ' + v }), v);
      await loadRuntimes();
    } finally {
      busy = false;
    }
  }
</script>

<DetailPanel>
  <DetailHeader title={rt?.label ?? tool}>
    {#snippet trailing()}
      <div class="flex items-center gap-2">
        <!-- Only a runtime lerd's mise installed has a newer release lerd can fetch. -->
        {#if rt?.version}
          <CheckUpdatesButton onclick={runCheck} {checking} title={m.system_runtimes_checkTitle()} />
        {/if}
      </div>
    {/snippet}
  </DetailHeader>
  {#if rt}
    <SettingsPage>
      <SettingsList>
        {#each versions as v (v)}
          {const isDefault = $derived(v === rt.version)}
          {const rowSites = $derived(rt.sites_by_version?.[v] ?? [])}
          {const rowWorktrees = $derived(rt.worktrees_by_version?.[v] ?? [])}
          <!-- The default's trash removes the whole runtime, so any site holds it back. -->
          {const rowBlock = $derived(isDefault ? sitesBlock : rowSites.length + rowWorktrees.length > 0)}
          <VersionRow name={rt.label} version={v}>
            {#snippet leading()}
              {#if versions.length > 1 || v !== rt.version}
                <DefaultRadio checked={selected === v} label={rt.label + ' ' + v} disabled={defaultBusy !== null || !$accessMode.localControl} onpick={() => pickDefault(v)} />
              {:else}
                <span class="w-2 h-2 rounded-full shrink-0 bg-emerald-500" role="img" aria-label={m.common_installed()}></span>
              {/if}
            {/snippet}
            {#snippet badges()}
              {#if isDefault && versions.length > 1}
                <span class="text-[10px] font-medium text-lerd-red bg-red-50 dark:bg-red-900/20 px-1.5 py-0.5 rounded-sm">{m.common_default()}</span>
              {/if}
              {#if isDefault && pinned}
                <span class="text-xs text-gray-500 dark:text-gray-400">{m.system_runtimes_pinned({ version: pinned })}</span>
              {/if}
              {#if isDefault && rt.update_available}
                <StatusPill tone="warn" label={m.system_lerd_updateTag()} />
                <span class="text-xs font-medium text-yellow-700 dark:text-yellow-400 truncate">{m.system_tools_updateAvailable({ version: rt.latest ?? '' })}</span>
              {:else if isDefault && rt.latest}
                <StatusPill tone="ok" label={m.system_tools_current()} />
              {/if}
            {/snippet}
            {#snippet actions()}
              {#if $accessMode.localControl}
                {#if isDefault && rt.update_available}
                  <DetailButton tone="success" onclick={() => install(m.services_update() + ' ' + rt.label)} disabled={busy} loading={busy}>
                    {m.services_update()}
                  </DetailButton>
                {/if}
              {/if}
              <SitesPopover domains={rowSites} />
              {#if $accessMode.localControl}
                <DetailButton
                  tone="danger"
                  onclick={() => (confirmVersion = v)}
                  disabled={busy || rowBlock}
                  title={rowBlock ? m.system_runtimes_cannotRemoveSites() : m.system_runtimes_remove({ runtime: rt.label + ' ' + v })}
                  icon={trashIcon}
                />
              {/if}
            {/snippet}
          </VersionRow>
        {:else}
          <!-- No version mise holds: the program found, or the one missing, since
               the title already names the runtime. -->
          <VersionRow name={rt.path || rt.binary || rt.label} version="">
            {#snippet leading()}
              <span
                class="w-2 h-2 rounded-full shrink-0 {rt.installed ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-gray-600'}"
                role="img"
                aria-label={rt.installed ? m.common_installed() : m.services_notInstalled()}
              ></span>
            {/snippet}
            {#snippet badges()}
              {#if pinned}
                <span class="text-xs text-gray-500 dark:text-gray-400">{m.system_runtimes_pinned({ version: pinned })}</span>
              {/if}
              {#if !rt.installed}<StatusPill tone="muted" label={m.services_notInstalled()} />{/if}
            {/snippet}
            {#snippet actions()}
              <SitesPopover domains={rt.sites ?? []} />
              {#if $accessMode.localControl && !rt.installed}
                <DetailButton tone="primary" onclick={() => install(m.siteWizard_runtimeInstall({ runtime: rt.label }))} disabled={busy} loading={busy}>
                  {m.siteWizard_runtimeInstall({ runtime: rt.label })}
                </DetailButton>
              {/if}
            {/snippet}
            {#if rt.installed}
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{m.system_runtimes_external()}</p>
            {/if}
          </VersionRow>
        {/each}
        {#if defaultError}<p class="text-xs text-red-500">{defaultError}</p>{/if}
        {#if $accessMode.localControl}
          <InstallLineRow lines={rt.lines ?? []} held={versions} prefix={rt.label} manager="mise" {busy} oninstall={installVersion} />
        {/if}
        <SettingRow title={m.system_runtimes_usedBy()} description={rt.frameworks.join(', ')} />
      </SettingsList>
    </SettingsPage>
  {/if}
</DetailPanel>

{#snippet trashIcon()}
  <Icon name="trash" class="w-4 h-4" />
{/snippet}

{#if rt}
  {const target = $derived(confirmIsDefault ? rt.label : rt.label + ' ' + (confirmVersion ?? ''))}
  <ConfirmModal
    open={confirmVersion !== null}
    title={m.system_runtimes_remove({ runtime: target })}
    body={confirmIsDefault ? m.system_runtimes_removeConfirm({ runtime: rt.label }) : m.system_runtimes_removeVersionConfirm({ runtime: target })}
    confirmLabel={m.system_runtimes_remove({ runtime: target })}
    danger
    onconfirm={remove}
    onclose={() => (confirmVersion = null)}
  />
{/if}
