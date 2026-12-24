<script lang="ts">
  import { onMount } from 'svelte';
  import type { SiteAction } from '$lib/siteAction.svelte';
  import BuildLog from '$components/BuildLog.svelte';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import StatusDot from '$components/StatusDot.svelte';
  import DefaultRadio from '$components/DefaultRadio.svelte';
  import Icon from '$components/Icon.svelte';
  import { accessMode } from '$stores/accessMode';
  import { openLinkModal } from '$stores/modals';
  import { saveWizardState } from '$lib/wizardState';
  import { projectQuestions } from '$stores/wizard';
  import { sites, isGroupSecondary, siteDotColor, type Site } from '$stores/sites';
  import {
    loadProject,
    removeProjectApp,
    setProjectEntry,
    type Project,
    type ProjectApp
  } from '$stores/projects';
  import WizardBrowse from './wizard/WizardBrowse.svelte';
  import { m } from '../paraglide/messages.js';

  // A project's apps as its root .lerd.yaml lists them, the entry first. With
  // full control each change writes that file and links the project again, and
  // on a site in no project the first app added starts one, the site its entry.
  interface Props {
    site: Site;
    action: SiteAction;
    browsing?: boolean;
  }
  let { site, action, browsing = $bindable(!site.project) }: Props = $props();

  let project = $state<Project | null>(null);
  let removing = $state<ProjectApp | null>(null);
  let entering = $state<ProjectApp | null>(null);
  // The folder the browser is in: its path from the root and its name are the app's.
  let current = $state('');
  let startDir = $state('');
  // Whether the app added shares the entry's database, offered when the entry has one to share.
  let share = $state(false);
  let entryDb = $state('');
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
    try {
      const loaded = await loadProject(site);
      // A site in no project only learns where one would start.
      if (!site.project) {
        startDir = loaded.dir;
        return;
      }
      project = loaded;
    } catch {
      project = null;
    }
  }
  const rootDir = $derived(project?.dir || startDir);

  const newPath = $derived(rootDir && current.startsWith(rootDir + '/') ? current.slice(rootDir.length + 1) : '');
  const newName = $derived(
    (newPath.split('/').pop() ?? '').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '')
  );
  // The entry is the site itself until a project exists, then the app marked entry.
  const entrySite = $derived(site.project ? (apps.find((a) => a.entry) ? linkedSite(apps.find((a) => a.entry)!) : undefined) : site);
  $effect(() => {
    const path = entrySite?.path;
    if (!path || !editable) return;
    // A file database cannot be shared, as lerd group refuses a SQLite main.
    void projectQuestions(path)
      .then((q) => (entryDb = q.database && q.database !== 'sqlite' ? q.database : ''))
      .catch(() => (entryDb = ''));
  });

  // The entry and the apps already listed cannot be added again.
  const taken = $derived(
    !!newPath && (current === site.path || apps.some((a) => a.path && rootDir + '/' + a.path.replace(/^\.\/?/, '') === current))
  );
  onMount(refresh);

  function linkedSite(app: ProjectApp): Site | undefined {
    return $sites.find((s) => s.name === app.site);
  }


  async function change(fn: (onLine: (line: string) => void) => Promise<{ ok: boolean; error?: string }>, flash: string) {
    logs = [];
    await action.run(() => fn((line) => (logs = [...logs, line])), flash);
    if (!action.error) logs = [];
    await refresh();
  }

  // The app is asked about as a new site is, its PHP, database, services and
  // workers, in the site wizard, which then adds it here and sets it up.
  function addApp() {
    if (!newName || !newPath || !site.path) return;
    const entryDir = entrySite?.path ?? site.path;
    saveWizardState({ step: 'questions', dir: current, projectAdd: { dir: current, entryDir, name: newName, path: newPath, share: share && !!entryDb } });
    openLinkModal();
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

  const inputCls =
    'min-w-0 text-sm font-mono bg-transparent border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1.5 text-gray-700 dark:text-gray-300 placeholder-gray-400 dark:placeholder-gray-600 focus:outline-hidden focus:border-lerd-red/50';
</script>

<div class="px-5 py-4 space-y-3">
  {#if !site.project}
    <p class="text-sm text-gray-600 dark:text-gray-300">{m.group_projectStart({ name: site.name ?? '', domain: site.domain })}</p>
  {/if}
  <ul class="-mx-2 space-y-0.5">
    {#each apps as app (app.name)}
      {const s = $derived(linkedSite(app))}
      {const isCurrent = $derived(s?.name === site.name)}
      <li aria-current={isCurrent ? 'true' : undefined}>
        <div class="flex items-center gap-1">
          <span class="ml-2 flex">
            <DefaultRadio
              checked={!!app.entry}
              label={app.name}
              title={m.group_projectMakeEntry()}
              disabled={!editable || action.loading || app.local}
              onpick={() => { if (!app.entry) entering = app; }}
            />
          </span>
          <div class="flex-1 flex items-center gap-2 min-w-0 px-2 py-1.5">
            {#if s}
              <StatusDot color={siteDotColor(s)} label={s.fpm_running ? m.common_running() : m.common_stopped()} />
              <!-- Marked as the worktree picker marks the checkout in view. -->
              <span class="text-sm font-mono truncate {isCurrent ? 'text-lerd-red font-semibold' : 'text-gray-700 dark:text-gray-300'}">{s.domain}</span>
            {:else}
              <StatusDot color="gray" label={m.group_projectNotLinked()} />
              <span class="text-sm font-mono text-gray-500 dark:text-gray-400 truncate">{m.group_projectNotLinked()}</span>
            {/if}
            <span class="text-[10px] font-medium text-gray-500 dark:text-gray-400 truncate">{app.site}</span>
            {#if app.path}
              <span class="ml-auto text-xs font-mono text-gray-400 truncate">{app.path}</span>
            {/if}
          </div>
          {#if editable}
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
      </li>
    {/each}
  </ul>

  {#if editable}
    {#if browsing && rootDir}
      <div class="-mx-5 border-y border-gray-100 dark:border-lerd-border">
        <WizardBrowse dir={rootDir} root={rootDir} onnavigate={(d) => (current = d)} />
      </div>
      <div class="flex items-center gap-2">
        <span class="flex-1 min-w-0 truncate text-sm font-mono text-gray-700 dark:text-gray-300">{newPath || '…'}</span>

        {#if site.project}
          <DetailButton onclick={() => (browsing = false)} disabled={action.loading}>{m.common_cancel()}</DetailButton>
        {/if}
        <DetailButton tone="primary" onclick={addApp} disabled={action.loading || !newName || taken} loading={action.loading}>
          {m.group_projectAddApp()}
        </DetailButton>
      </div>
      {#if entryDb && entrySite}
        <label class="flex items-center gap-2 text-xs text-gray-600 dark:text-gray-400 cursor-pointer select-none">
          <input type="checkbox" bind:checked={share} disabled={action.loading} class="accent-lerd-red" />
          {m.group_shareDbCheckbox({ name: entrySite.name || 'main' })}
        </label>
      {/if}
    {:else}
      <DetailButton onclick={() => (browsing = true)} disabled={action.loading || !rootDir}>{m.group_projectAddApp()}</DetailButton>
    {/if}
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
