<script lang="ts">
  import { onMount } from 'svelte';
  import type { SiteAction } from '$lib/siteAction.svelte';
  import BuildLog from '$components/BuildLog.svelte';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import Icon from '$components/Icon.svelte';
  import StatusDot from '$components/StatusDot.svelte';
  import { accessMode } from '$stores/accessMode';
  import { closeModal } from '$stores/modals';
  import { goToTab } from '$stores/route';
  import { sites, isGroupSecondary, siteDotColor, type Site } from '$stores/sites';
  import {
    loadProject,
    addProjectApp,
    removeProjectApp,
    setProjectEntry,
    setProjectValues,
    type Project,
    type ProjectApp
  } from '$stores/projects';
  import ProjectAppValues from './ProjectAppValues.svelte';
  import { m } from '../paraglide/messages.js';

  // A project's apps as its root .lerd.yaml lists them, the entry first. With
  // full control each change writes that file and links the project again, and
  // on a site in no project the first app added starts one, the site its entry.
  interface Props {
    site: Site;
    action: SiteAction;
  }
  let { site, action }: Props = $props();

  let project = $state<Project | null>(null);
  let editing = $state('');
  let removing = $state<ProjectApp | null>(null);
  let entering = $state<ProjectApp | null>(null);
  let newName = $state('');
  let newPath = $state('');
  let logs = $state<string[]>([]);

  // Until the root is read, the apps lerd has linked stand in, as before.
  const apps = $derived<ProjectApp[]>(
    project?.apps ??
      $sites
        .filter((s) => site.project && s.project === site.project)
        .sort((a, b) => Number(isGroupSecondary(a)) - Number(isGroupSecondary(b)))
        .map((s) => ({ name: s.group_subdomain || s.name || '', site: s.name ?? '', path: '', entry: !isGroupSecondary(s) }))
  );
  const entryDomain = $derived.by(() => {
    const entry = apps.find((a) => a.entry);
    return (entry && linkedSite(entry)?.domain) || '';
  });
  const editable = $derived($accessMode.localControl && (project !== null || !site.project));

  async function refresh() {
    if (!site.project) return;
    try {
      project = await loadProject(site);
    } catch {
      project = null;
    }
  }
  onMount(refresh);

  function linkedSite(app: ProjectApp): Site | undefined {
    return $sites.find((s) => s.name === app.site);
  }

  function open(app: ProjectApp) {
    const s = linkedSite(app);
    if (!s) return;
    closeModal();
    goToTab('sites', s.domain);
  }

  async function change(fn: (onLine: (line: string) => void) => Promise<{ ok: boolean; error?: string }>, flash: string) {
    logs = [];
    await action.run(() => fn((line) => (logs = [...logs, line])), flash);
    if (!action.error) logs = [];
    await refresh();
  }

  async function addApp() {
    const name = newName.trim();
    const path = newPath.trim();
    if (!name || !path) return;
    await change((on) => addProjectApp(site, name, path, on), m.group_projectFlashAdded());
    if (!action.error) newName = newPath = '';
  }
  async function confirmRemove() {
    if (!removing) return;
    const name = removing.name;
    removing = null;
    await change((on) => removeProjectApp(site, name, on), m.group_projectFlashRemoved());
  }
  // The new entry takes the project's domain and the rest move under it, so the
  // switch is confirmed first; the server unlinks and links the apps again.
  async function confirmEntry() {
    if (!entering) return;
    const name = entering.name;
    entering = null;
    await change((on) => setProjectEntry(site, name, on), m.group_projectFlashEntry());
  }
  async function saveValues(app: ProjectApp, values: Record<string, string>) {
    await change((on) => setProjectValues(site, app.name, values, on), m.group_projectFlashValues());
    if (!action.error) editing = '';
  }

  const inputCls =
    'min-w-0 text-sm font-mono bg-transparent border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1.5 text-gray-700 dark:text-gray-300 placeholder-gray-400 dark:placeholder-gray-600 focus:outline-hidden focus:border-lerd-red/50';
</script>

<div class="px-5 py-4 space-y-3">
  {#if !site.project}
    <p class="text-sm text-gray-600 dark:text-gray-300">{m.group_projectStart({ name: site.name ?? '', domain: site.domain })}</p>
  {/if}
  <ul class="-mx-2 space-y-0.5">
    {#each apps as app (app.name)}
      {@const s = linkedSite(app)}
      <li>
        <div class="flex items-center gap-1">
          <button
            type="button"
            onclick={() => open(app)}
            disabled={!s}
            class="flex-1 flex items-center gap-2 min-w-0 rounded-md px-2 py-1.5 text-left enabled:hover:bg-gray-50 dark:enabled:hover:bg-white/5 transition-colors"
          >
            {#if s}
              <StatusDot color={siteDotColor(s)} label={s.fpm_running ? m.common_running() : m.common_stopped()} />
              <span class="text-sm font-mono text-gray-700 dark:text-gray-300 truncate">{s.domain}</span>
            {:else}
              <StatusDot color="gray" label={m.group_projectNotLinked()} />
              <span class="text-sm font-mono text-gray-500 dark:text-gray-400 truncate">{m.group_projectNotLinked()}</span>
            {/if}
            <span class="text-[10px] font-medium text-gray-500 dark:text-gray-400 truncate">{app.site}</span>
            {#if app.entry}
              <span class="text-[10px] font-medium px-1.5 py-0.5 rounded-sm shrink-0 text-violet-700 dark:text-violet-300 bg-violet-50 dark:bg-violet-900/20">{m.group_projectEntry()}</span>
            {/if}
            {#if app.path}
              <span class="ml-auto text-xs font-mono text-gray-400 truncate">{app.path}</span>
            {/if}
          </button>
          {#if editable}
            {#if !app.entry}
              <button
                type="button"
                onclick={() => (entering = app)}
                disabled={action.loading || app.local}
                class="shrink-0 text-[10px] font-medium px-1.5 py-0.5 rounded-sm text-gray-500 dark:text-gray-400 hover:text-violet-500 transition-colors disabled:opacity-50"
                title={app.local ? m.group_projectLocal() : m.group_projectMakeEntry()}
              >
                {m.group_projectMakeEntry()}
              </button>
            {/if}
            <button
              type="button"
              onclick={() => (editing = editing === app.name ? '' : app.name)}
              disabled={action.loading || app.local}
              class="shrink-0 p-1 text-gray-400 hover:text-lerd-red transition-colors disabled:opacity-50"
              title={app.local ? m.group_projectLocal() : m.group_projectEditValues()}
              aria-label="{m.group_projectEditValues()} {app.name}"
            >
              <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"/></svg>
            </button>
            {#if !app.entry}
              <button
                type="button"
                onclick={() => (removing = app)}
                disabled={action.loading || app.local}
                class="shrink-0 p-1 text-gray-400 hover:text-red-500 transition-colors disabled:opacity-50"
                title={app.local ? m.group_projectLocal() : m.common_remove()}
                aria-label="{m.common_remove()} {app.name}"
              >
                <Icon name="trash" class="w-3.5 h-3.5" />
              </button>
            {/if}
          {/if}
        </div>
        {#if editable && editing === app.name}
          <ProjectAppValues
            values={app.values ?? {}}
            disabled={action.loading}
            onsave={(v) => saveValues(app, v)}
            oncancel={() => (editing = '')}
          />
        {/if}
      </li>
    {/each}
  </ul>

  {#if editable}
    <div class="flex items-center gap-2">
      <input bind:value={newName} placeholder={m.group_projectAppName()} aria-label={m.group_projectAppName()} disabled={action.loading} class="{inputCls} w-32" />
      <input
        bind:value={newPath}
        placeholder={m.group_projectAppPath()}
        aria-label={m.group_projectAppPath()}
        onkeydown={(e) => e.key === 'Enter' && addApp()}
        disabled={action.loading}
        class="{inputCls} flex-1"
      />
      <DetailButton tone="primary" onclick={addApp} disabled={action.loading || !newName.trim() || !newPath.trim()} loading={action.loading}>
        {m.group_projectAddApp()}
      </DetailButton>
    </div>
  {/if}

  {#if project?.root}
    <div>
      <div class="text-xs text-gray-400 mb-0.5">{m.group_projectRoot()}</div>
      <div class="text-sm font-mono text-gray-700 dark:text-gray-300 break-all select-all">{project.root}</div>
    </div>
  {/if}
  {#if !editable}
    <p class="text-xs text-gray-500 dark:text-gray-400">
      {#each m.group_projectEdit().split(/(apps:|\.lerd\.yaml)/) as part, i (i)}
        {#if i % 2}<span class="font-mono text-gray-700 dark:text-gray-300">{part}</span>{:else}{part}{/if}
      {/each}
    </p>
  {/if}
  {#if logs.length > 0}
    <BuildLog {logs} />
  {/if}
</div>

<ConfirmModal
  open={entering !== null}
  title={m.group_projectEntryTitle({ name: entering?.name ?? '' })}
  body={m.group_projectEntryBody({ name: entering?.name ?? '', domain: entryDomain })}
  confirmLabel={m.group_projectMakeEntry()}
  onconfirm={confirmEntry}
  onclose={() => (entering = null)}
/>

<ConfirmModal
  open={removing !== null}
  title={m.group_projectRemoveTitle()}
  body={m.group_projectRemoveBody({ name: removing?.name ?? '', project: site.project ?? '' })}
  confirmLabel={m.common_remove()}
  danger
  onconfirm={confirmRemove}
  onclose={() => (removing = null)}
/>
