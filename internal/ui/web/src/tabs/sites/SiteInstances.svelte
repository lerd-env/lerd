<script lang="ts">
  import Icon from '$components/Icon.svelte';
  import StatusDot, { type StatusColor } from '$components/StatusDot.svelte';
  import { siteWorkerName, type FrameworkWorker, type Site } from '$stores/sites';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    site: Site;
    activeWorktreeBranch?: string;
  }
  let { site, activeWorktreeBranch = '' }: Props = $props();

  // A worktree serves each instance under its own label. The database and the
  // workers shown are the main checkout's, so a worktree's tab leaves them out.
  const scheme = $derived(site.tls ? 'https://' : 'http://');
  const host = (domain: string) => (activeWorktreeBranch ? `${activeWorktreeBranch}.${domain}` : domain);

  const chip = 'flex items-center gap-1 rounded-md bg-gray-100 dark:bg-white/5 px-1.5 py-0.5 text-[11px] text-gray-600 dark:text-gray-300';

  function workerState(w: FrameworkWorker): { label: string; color: StatusColor } {
    if (w.failing) return { label: m.common_failed(), color: 'red' };
    if (w.running) return { label: m.common_running(), color: 'green' };
    return { label: m.common_stopped(), color: 'gray' };
  }
</script>

<ul class="grid grid-cols-1 @3xl:grid-cols-2 @5xl:grid-cols-3 gap-3">
  {#each site.instances ?? [] as inst (inst.name)}
    <li class="rounded-xl border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card p-3 space-y-2 min-w-0">
      <div class="flex items-center gap-2 min-w-0">
        <Icon name="cube" class="w-4 h-4 shrink-0 text-gray-500 dark:text-gray-400" />
        <span class="text-sm font-medium text-gray-800 dark:text-gray-100">{inst.name}</span>
        <a
          href={scheme + host(inst.domain)}
          target="_blank"
          rel="noopener noreferrer"
          title={m.sites_openInBrowser()}
          class="ml-auto flex min-w-0 items-center gap-1 text-xs text-gray-500 dark:text-gray-400 hover:text-lerd-red transition-colors"
        >
          <span class="truncate">{host(inst.domain)}</span>
          <Icon name="external" class="w-3 h-3 shrink-0" />
        </a>
      </div>
      {#if !activeWorktreeBranch && (inst.database || inst.workers?.length)}
        <div class="flex flex-wrap items-center gap-1.5">
          {#if inst.database}
            <span class={chip}>
              <Icon name="database" class="w-3 h-3" />{inst.database}
            </span>
          {/if}
          {#each inst.workers ?? [] as w (w.name)}
            {@const state = workerState(w)}
            <span title={state.label} class={chip}>
              <StatusDot color={state.color} size="xs" />
              {siteWorkerName(w)}
              <span class="sr-only">{state.label}</span>
            </span>
          {/each}
        </div>
      {/if}
    </li>
  {/each}
</ul>
