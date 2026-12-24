<script lang="ts">
  import { portal } from '$lib/portal';
  import { gitRemote, type GitRemoteOp } from '$stores/sites';
  import { openErrorModal, openPullModal } from '$stores/modals';
  import type { GitStatus } from '$lib/gitStatus';
  import { tooltip } from '$lib/tooltip';
  import ConfirmModal from './ConfirmModal.svelte';
  import GitCommitList from './GitCommitList.svelte';
  import SyncStats from './SyncStats.svelte';
  import GitDiffModal from '../modals/GitDiffModal.svelte';
  import { loadOutgoingFiles, type GitCommit } from '$lib/gitDiff';
  import { m } from '../paraglide/messages.js';

  interface Props {
    domain: string;
    // '' is the main checkout; otherwise the worktree's branch as lerd lists it.
    branch: string;
    // The branch name as shown on the tab, for the confirmation copy.
    branchLabel: string;
    // The checkout's folder as git-status reported it.
    path: string;
    status: GitStatus;
    onDone?: () => void;
  }
  let { domain, branch, branchLabel, path, status, onDone = () => {} }: Props = $props();

  const allOps: { op: GitRemoteOp; label: () => string; failed: () => string }[] = [
    { op: 'fetch', label: m.sites_gitFetch, failed: m.sites_gitFetchFailed },
    { op: 'pull', label: m.sites_gitPull, failed: m.sites_gitPullFailed },
    { op: 'push', label: m.sites_gitPush, failed: m.sites_gitPushFailed }
  ];
  // With no upstream there is nothing to fetch or pull; the push publishes to origin.
  const publishing = $derived(!status.upstream);
  const ops = $derived(
    publishing ? [{ op: 'push' as const, label: m.sites_gitPublish, failed: m.sites_gitPushFailed }] : allOps
  );

  // Results are keyed by checkout so switching tabs never shows another one's ✓.
  let busy = $state<{ key: string; op: GitRemoteOp } | null>(null);
  let done = $state<{ key: string; op: GitRemoteOp; message: string } | null>(null);
  let doneTimer: ReturnType<typeof setTimeout> | undefined;
  const key = $derived(domain + '\n' + branch);
  $effect(() => () => clearTimeout(doneTimer));

  const diverged = $derived(status.ahead > 0 && status.behind > 0);

  function count(op: GitRemoteOp): number {
    return op === 'pull' ? status.behind : op === 'push' ? status.ahead : 0;
  }

  // Pull and push change the branch or the remote, so they ask first; fetch
  // only refreshes what is known about the remote. Pull asks with what the
  // incoming commits call for, the way a branch switch does.
  let confirming = $state<(typeof allOps)[number] | null>(null);
  // Opens over the confirmation, which keeps its place underneath.
  let viewing = $state<GitCommit | null>(null);
  let viewingFiles = $state(false);
  // What the push changes, counted from the list the files card opens; null while read.
  let pushFiles = $state<number | null>(null);
  function ask(o: (typeof allOps)[number]) {
    if (o.op !== 'fetch' && diverged) return;
    if (o.op === 'fetch') void run(o.op, o.failed());
    else if (o.op === 'pull') openPullModal(domain, branch, branchLabel, path, onDone);
    else {
      confirming = o;
      if (!publishing) void countPushFiles();
    }
  }
  async function countPushFiles() {
    pushFiles = null;
    try {
      pushFiles = (await loadOutgoingFiles(domain, path)).length;
    } catch {
      // The card stays without a count; the commit list below still says what goes.
    }
  }
  function confirmed() {
    const o = confirming;
    confirming = null;
    if (o) void run(o.op, o.failed());
  }

  async function run(op: GitRemoteOp, failed: string) {
    const k = key;
    busy = { key: k, op };
    const res = await gitRemote(domain, op, branch);
    busy = null;
    if (!res.ok) {
      openErrorModal(res.error || m.common_requestFailed(), failed);
    } else {
      clearTimeout(doneTimer);
      done = { key: k, op, message: res.message || m.sites_gitUpToDate() };
      doneTimer = setTimeout(() => (done = null), 4000);
    }
    onDone();
  }
</script>

<div class="flex items-center gap-0.5">
  {#each ops as o (o.op)}
    {const n = $derived(count(o.op))}
    {const running = $derived(busy?.key === key && busy.op === o.op)}
    {const ok = $derived(done?.key === key && done.op === o.op)}
    {const held = $derived(diverged && o.op !== 'fetch')}
    {const label = $derived(ok && done ? done.message : held ? m.gitSync_diverged({ ahead: status.ahead, behind: status.behind }) : o.label())}
    <button
      type="button"
      onclick={() => ask(o)}
      disabled={busy?.key === key || (o.op === 'push' && n === 0 && !publishing)}
      aria-disabled={held}
      {@attach tooltip(() => label)}
      aria-label={label}
      class="h-8 min-w-8 px-1.5 flex items-center justify-center gap-0.5 rounded-md transition-colors hover:bg-gray-100 dark:hover:bg-white/5 disabled:opacity-40 disabled:hover:bg-transparent {held
        ? 'opacity-40 cursor-not-allowed text-gray-500 dark:text-gray-400'
        : n > 0
          ? 'text-lerd-red'
          : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red'}"
    >
      <svg
        class="w-4 h-4 shrink-0 {ok ? 'text-emerald-500' : ''} {running && o.op === 'fetch' ? 'animate-spin' : ''}"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        stroke-linecap="round"
        stroke-linejoin="round"
        viewBox="0 0 24 24"
      >
        {#if ok}
          <path d="M5 13l4 4L19 7" />
        {:else if o.op === 'fetch'}
          <path d="M20 11a8 8 0 0 0-14.9-3M4 4v4h4M4 13a8 8 0 0 0 14.9 3M20 20v-4h-4" />
        {:else if o.op === 'pull'}
          <path d="M12 4v12m-5-5l5 5 5-5M5 20h14" class={running ? 'animate-pulse' : ''} />
        {:else}
          <path d="M12 20V8m-5 5l5-5 5 5M5 4h14" class={running ? 'animate-pulse' : ''} />
        {/if}
      </svg>
      {#if n > 0}
        <span class="text-[11px] font-medium leading-none tabular-nums">{n}</span>
      {/if}
    </button>
  {/each}
</div>

<!-- On the body: the site header's @container would frame these fixed dialogs and stack them under the nav rail. -->
<div {@attach portal}>
<ConfirmModal
  open={confirming !== null}
  title={publishing ? m.gitSync_publishTitle({ branch: branchLabel }) : m.gitSync_pushTitle({ branch: branchLabel })}
  body={publishing
    ? m.gitSync_publishBody({ branch: branchLabel })
    : m.gitSync_pushBody({ branch: branchLabel, count: status.ahead })}
  confirmLabel={publishing ? m.gitSync_publish() : m.gitSync_push()}
  size="md"
  onconfirm={confirmed}
  onclose={() => (confirming = null)}
>
  {#snippet extra()}
    <div class="space-y-4">
      {#if !publishing}
        <SyncStats
          behind={status.behind}
          ahead={status.ahead}
          files={pushFiles}
          onfiles={() => (viewingFiles = true)}
          filesTitle={m.gitDiff_outgoingOpen()}
        />
      {/if}
      <GitCommitList {domain} {path} direction="outgoing" onopen={(c) => (viewing = c)} />
    </div>
  {/snippet}
</ConfirmModal>
{#if viewing}
  <GitDiffModal {domain} {path} branch={branchLabel} commit={viewing} onclose={() => (viewing = null)} />
{:else if viewingFiles}
  <GitDiffModal {domain} {path} branch={branchLabel} outgoing onclose={() => (viewingFiles = false)} />
{/if}
</div>
