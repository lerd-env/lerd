<script lang="ts">
  import EnvEditor from '$components/EnvEditor.svelte';
  import { accessMode } from '$stores/accessMode';
  import EditorTextSize from '$components/EditorTextSize.svelte';
  import Dropdown from '$components/Dropdown.svelte';
  import {
    loadSiteEnv,
    loadSiteEnvFiles,
    loadSiteEnvBackups,
    loadSiteEnvBackupContent,
    proposeSiteEnv,
    type Site,
    type SiteEnvBackup,
    type EnvProposeEntry
  } from '$stores/sites';
  import {
    openEnvSaveModal,
    openEnvRestoreModal,
    openEnvProposeModal,
    openEnvDuplicatesModal,
    openEnvOverridesModal,
    pendingEnvDuplicates
  } from '$stores/modals';
  import { status } from '$stores/status';
  import { addedLineNumbers } from '$lib/diff';
  import { homeShorten } from '$lib/path';
  import { findDuplicates, keepOnlyEach } from '$lib/envDuplicates';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    site: Site;
    branch: string;
  }
  let { site, branch }: Props = $props();

  // Both empty until the file list loads: the server sorts the framework's
  // primary dotenv first, so we snap to files[0] rather than assuming a root
  // .env (which a framework like Symfony/CakePHP may not even have). Nothing
  // loads while file is still empty, so there is no request for the wrong file.
  let files = $state<string[]>([]);
  let file = $state<string>('');
  let original = $state<string>('');
  let text = $state<string>('');
  let loading = $state(true);
  let error = $state<string>('');
  let copied = $state(false);
  let copyTimer: ReturnType<typeof setTimeout> | null = null;
  let backups = $state<SiteEnvBackup[]>([]);
  let restoring = $state(false);
  // Missing-key proposal state. The proposal is framework-scoped (its own env
  // file), so it's tracked separately from the file dropdown and only surfaced
  // when that file is the one selected.
  let missingCount = $state(0);
  let proposeFile = $state('.env');
  let proposeEntries = $state<EnvProposeEntry[]>([]);
  let inserting = $state(false);
  let insertError = $state('');

  // The sites store replaces every site object on each snapshot, so an effect
  // that reads site.domain re-runs on a payload that changed nothing here and
  // reloads the file under the user, losing their place in it. Reading the
  // string through a derived stops at the value, which does not change.
  const siteDomain = $derived(site.domain);

  const envPath = $derived.by(() => {
    if (branch) {
      const wt = (site.worktrees || []).find((w) => w.branch === branch);
      if (wt?.path) return wt.path + '/' + file;
    }
    return (site.path || '') + '/' + file;
  });
  const envPathLabel = $derived(homeShorten(envPath, $status.home));

  const dirty = $derived(text !== original);
  // Duplicates are read from the buffer, not from disk, so resolving one and
  // then changing your mind updates the banner immediately.
  const duplicates = $derived(loading || error ? [] : findDuplicates(text));

  // Resolving in the modal drops the other occurrences from the buffer. That
  // leaves an ordinary unsaved change the user reviews and saves with the normal
  // button, the same way a staged missing key does. Every choice carries a line
  // number read from the same buffer, so they are resolved in one pass: removing
  // one key's extra lines renumbers the ones below, and applying the choices one
  // after another would drop lines the user asked to keep.
  function applyDuplicateChoices(choices: { key: string; line: number }[]) {
    text = keepOnlyEach(text, choices);
  }

  function reviewDuplicates() {
    openEnvDuplicatesModal({ file, duplicates, onResolve: applyDuplicateChoices });
  }

  // The doctor sends the user here with the resolver already asked for; open it
  // once the file has actually loaded, and clear the request either way so it
  // never fires twice.
  $effect(() => {
    if (!$pendingEnvDuplicates || loading) return;
    pendingEnvDuplicates.set(false);
    if (duplicates.length > 0) reviewDuplicates();
  });
  const latestBackup = $derived(backups[0]);
  // Which editor lines are unsaved insertions, recomputed live from the diff
  // against the on-disk content so the green markers track edits (a line the
  // user deletes simply stops being reported, no stale/hopping decoration).
  const highlightLines = $derived(addedLineNumbers(original, text));
  // Offer the insert banner only for the file the proposal targets, once its
  // content has loaded and there are no unsaved edits (staging would clobber).
  const canPropose = $derived(missingCount > 0 && file === proposeFile && !loading && !error && !dirty);

  function refreshProposal() {
    const domain = siteDomain;
    const b = branch;
    proposeSiteEnv(domain, b, false)
      .then((p) => {
        if (siteDomain !== domain || branch !== b) return;
        missingCount = p.added.length;
        proposeFile = p.file;
        proposeEntries = p.entries;
      })
      .catch(() => {
        if (siteDomain !== domain || branch !== b) return;
        missingCount = 0;
        proposeEntries = [];
      });
  }

  // Open the review modal so the user sees every missing key with the value it
  // would get, ticks the ones to add, and only then stages them.
  function reviewKeys() {
    openEnvProposeModal({ file: proposeFile, entries: proposeEntries, onAdd: stageKeys });
  }

  // Stage exactly the picked keys into the editable buffer: the user then fills
  // in values, drops any they change their mind on, and saves with the normal
  // Save button. The green bars track their edits, so this is an ordinary
  // unsaved change, not a separate mode.
  async function stageKeys(keys: string[]) {
    if (keys.length === 0) return;
    const domain = siteDomain;
    const b = branch;
    inserting = true;
    insertError = '';
    try {
      const p = await proposeSiteEnv(domain, b, false, keys);
      if (siteDomain !== domain || branch !== b || file !== p.file) return;
      // Staging the merge makes the buffer differ from disk, so highlightLines
      // (derived from that diff) lights up the inserted lines on its own.
      text = p.merged;
    } catch (e: unknown) {
      if (siteDomain !== domain || branch !== b) return;
      insertError = e instanceof Error ? e.message : m.envEditor_proposeFailed();
    } finally {
      inserting = false;
    }
  }

  // Refresh the file list whenever the site or branch changes. When the
  // selected file disappears (or is still the empty initial value) we snap to
  // the primary files[0] if there are no unsaved edits; a dirty buffer for a
  // file that vanished on disk stays open so the user can copy out or save it.
  $effect(() => {
    const domain = siteDomain;
    const b = branch;
    loadSiteEnvFiles(domain, b).then((list) => {
      if (siteDomain !== domain || branch !== b) return;
      files = list;
      if (!list.includes(file) && !dirty) file = list[0] ?? '.env';
    });
  });

  // Rescan for missing example keys when the site or branch changes. The
  // proposal targets the framework env file, so it's independent of the file
  // dropdown and doesn't need to re-run when only `file` changes.
  $effect(() => {
    void siteDomain;
    void branch;
    refreshProposal();
  });

  // Bumped after the shared overrides are saved, which rewrite the .env on disk.
  let reloads = $state(0);

  // Reload content + backups whenever the chosen file (or site/branch) changes.
  // Stay in the loading state until the file list has named a file: fetching on
  // the empty initial value would load one file and then immediately reload the
  // one we snap to, and the editor must not be typeable against no file at all.
  $effect(() => {
    const domain = siteDomain;
    const b = branch;
    const f = file;
    void reloads;
    loading = true;
    error = '';
    if (!f) return;
    insertError = '';
    original = '';
    text = '';
    backups = [];
    Promise.all([loadSiteEnv(domain, b, f), loadSiteEnvBackups(domain, b, f)])
      .then(([t, list]) => {
        if (siteDomain !== domain || branch !== b || file !== f) return;
        original = t;
        text = t;
        backups = list;
      })
      .catch((e: unknown) => {
        // Guard the error setter the same way the success branch does, so
        // a stale rejection from a previous site cannot blow away the
        // current view's error state.
        if (siteDomain !== domain || branch !== b || file !== f) return;
        error = e instanceof Error ? e.message : String(e);
      })
      .finally(() => {
        if (siteDomain === domain && branch === b && file === f) loading = false;
      });
  });

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      copied = true;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => (copied = false), 1500);
    } catch {
      /* no-op */
    }
  }

  // Drop unsaved edits (including a staged Add) back to what's on disk. This is
  // the plain "undo my changes" the Discard button offers; it never touches
  // backups, which is what the old single Revert button conflated.
  function discardChanges() {
    text = original;
  }

  async function restoreBackup() {
    if (latestBackup) {
      // The diff modal's "current" baseline is the on-screen text (which
      // includes any unsaved edits), so accepting the restore visibly
      // discards everything the user could still see — no silent loss.
      // The backup content is loaded into the modal so the modal does not
      // need its own loader.
      restoring = true;
      try {
        // Snapshot the file the user is on now; if it changes during the
        // network round-trip the success callback should still apply to
        // the file we restored, not whatever is current at completion.
        const restoredFile = file;
        const restoredBranch = branch;
        const restoredDomain = siteDomain;
        const backupContent = await loadSiteEnvBackupContent(
          restoredDomain,
          latestBackup.name,
          restoredBranch,
          restoredFile
        );
        openEnvRestoreModal(
          {
            domain: restoredDomain,
            branch: restoredBranch,
            file: restoredFile,
            current: text,
            backupName: latestBackup.name,
            backup: backupContent
          },
          async () => {
            // Only refresh local state if the user is still looking at
            // the file we restored; if they navigated away, the next
            // load effect for the new context will populate fresh state.
            if (
              siteDomain !== restoredDomain ||
              branch !== restoredBranch ||
              file !== restoredFile
            ) {
              return;
            }
            // The restore endpoint already returns the new content, so
            // we use the backupContent we loaded for the diff instead of
            // re-fetching via loadSiteEnv. We do refetch the backups list
            // because it shrank by one.
            original = backupContent;
            text = backupContent;
            backups = await loadSiteEnvBackups(restoredDomain, restoredBranch, restoredFile);
          }
        );
      } catch (e: unknown) {
        error = e instanceof Error ? e.message : String(e);
      } finally {
        restoring = false;
      }
    }
  }

  function save() {
    // Snapshot the file we are saving so a concurrent file-list refresh
    // (or any other reactive change) cannot redirect the post-save reload
    // at the wrong file.
    const savedDomain = siteDomain;
    const savedBranch = branch;
    const savedFile = file;
    openEnvSaveModal(
      { domain: savedDomain, branch: savedBranch, file: savedFile, content: text, original },
      async () => {
        const [t, list] = await Promise.all([
          loadSiteEnv(savedDomain, savedBranch, savedFile),
          loadSiteEnvBackups(savedDomain, savedBranch, savedFile)
        ]);
        // Only apply if the user is still on the file we saved; otherwise
        // the load effect for the new file will populate its own state.
        if (
          siteDomain !== savedDomain ||
          branch !== savedBranch ||
          file !== savedFile
        ) {
          return;
        }
        original = t;
        text = t;
        backups = list;
        // The keys we just inserted are now on disk, so rescan to clear the
        // banner (or surface whatever's still missing).
        refreshProposal();
      }
    );
  }
</script>

<div class="flex-1 flex flex-col min-h-0 overflow-hidden">
  <div class="sticky top-0 z-10">
    <div class="flex items-center justify-between bg-gray-50 dark:bg-white/3 px-3 py-1.5 border-b border-gray-200 dark:border-lerd-border">
      <div class="flex items-center gap-2 min-w-0">
        {#if files.length > 0}
          <Dropdown
            value={file}
            options={files}
            disabled={loading || files.length <= 1}
            onchange={(v) => (file = v)}
          />
        {/if}
        {#if file}
          <span
            class="text-[10px] text-gray-400 dark:text-gray-600 font-mono truncate"
            title={envPath}>{envPathLabel}</span
          >
        {/if}
        {#if dirty && !loading && !error}
          <span class="text-[10px] font-medium text-amber-600 dark:text-amber-400">{m.envEditor_unsaved()}</span>
        {/if}
        {#if backups.length > 0 && !loading}
          <span
            class="text-[10px] font-medium text-gray-500 dark:text-gray-400"
            title={latestBackup?.name}
          >{m.envEditor_backupAvailable({ n: backups.length })}</span>
        {/if}
      </div>
      <div class="flex items-center gap-2 shrink-0">
        <EditorTextSize />
        <button
          type="button"
          onclick={copy}
          disabled={loading || !!error}
          class="text-xs px-2 py-1 rounded-sm border border-gray-300 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5 disabled:opacity-40"
        >
          {copied ? m.common_copied() : m.common_copy()}
        </button>
        {#if !branch && $accessMode.localControl}
          <button
            type="button"
            onclick={() => openEnvOverridesModal(site, () => reloads++)}
            class="text-xs px-2 py-1 rounded-sm border border-gray-300 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5"
          >
            {m.envOverrides_title()}
          </button>
        {/if}
        {#if backups.length > 0}
          <button
            type="button"
            onclick={restoreBackup}
            disabled={loading || !!error || restoring}
            class="text-xs px-2 py-1 rounded-sm border border-gray-300 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5 disabled:opacity-40"
          >
            {m.envEditor_restoreBtn()}
          </button>
        {/if}
        <button
          type="button"
          onclick={discardChanges}
          disabled={!dirty || loading || restoring}
          class="text-xs px-2 py-1 rounded-sm border border-gray-300 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5 disabled:opacity-40"
        >
          {m.envEditor_discard()}
        </button>
        <button
          type="button"
          onclick={save}
          disabled={!dirty || loading}
          class="text-xs px-3 py-1 rounded-sm bg-lerd-red hover:bg-lerd-redhov text-lerd-onred disabled:opacity-40 transition-colors"
        >
          {m.common_save()}
        </button>
      </div>
    </div>
  </div>

  {#if duplicates.length > 0}
    <div
      class="flex items-center justify-between gap-3 px-3 py-1.5 bg-amber-50 dark:bg-amber-900/15 border-b border-amber-200 dark:border-amber-900/40"
    >
      <span class="text-xs text-amber-700 dark:text-amber-300">
        {m.envEditor_duplicateBanner({ n: duplicates.length })}
      </span>
      <div class="flex items-center gap-2 shrink-0">
        <button
          type="button"
          onclick={reviewDuplicates}
          class="text-xs px-2 py-1 rounded-sm border border-amber-300 dark:border-amber-900/50 text-amber-800 dark:text-amber-200 hover:bg-amber-100 dark:hover:bg-amber-900/25 whitespace-nowrap"
        >
          {m.envEditor_duplicateReview()}
        </button>
      </div>
    </div>
  {/if}

  {#if canPropose}
    <div class="flex items-center justify-between gap-3 px-3 py-1.5 bg-amber-50 dark:bg-amber-900/15 border-b border-amber-200 dark:border-amber-900/40">
      <span class="text-xs text-amber-700 dark:text-amber-300">
        {m.envEditor_proposeBanner({ n: missingCount, file: proposeFile })}
      </span>
      <div class="flex items-center gap-2 shrink-0">
        <button
          type="button"
          onclick={reviewKeys}
          disabled={inserting}
          class="text-xs px-2 py-1 rounded-sm border border-amber-300 dark:border-amber-900/50 text-amber-800 dark:text-amber-200 hover:bg-amber-100 dark:hover:bg-amber-900/25 disabled:opacity-40 whitespace-nowrap"
        >
          {m.envEditor_proposeReview()}
        </button>
      </div>
    </div>
  {/if}

  {#if insertError}
    <p class="text-xs text-red-500 dark:text-red-400 px-3 py-1.5 border-b border-red-200 dark:border-red-900/40">{insertError}</p>
  {/if}

  <div class="flex-1 min-h-0 overflow-hidden bg-gray-50 dark:bg-black/40">
    {#if loading}
      <p class="text-xs text-gray-400 px-3 py-2.5">{m.common_loading()}</p>
    {:else if error}
      <p class="text-xs text-red-500 dark:text-red-400 px-3 py-2.5">{error}</p>
    {:else}
      {#if !original && highlightLines.length === 0}
        <p class="text-xs text-gray-400 px-3 py-2.5">
          {m.sites_env_missing({ path: envPath })}
        </p>
      {/if}
      <div class="h-full min-h-64">
        <EnvEditor bind:value={text} {highlightLines} onSave={() => dirty && !loading && save()} />
      </div>
    {/if}
  </div>
</div>
