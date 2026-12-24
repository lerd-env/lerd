<script lang="ts">
  import Icon from '$components/Icon.svelte';
  import StatusDot from '$components/StatusDot.svelte';
  import MoonMark from '$components/MoonMark.svelte';
  import CoffeeMark from '$components/CoffeeMark.svelte';
  import { runningWorkerDots, idleWorkerDots, siteWorkerFailing, siteHasWorkers, type Site, type WorkerDot } from '$stores/sites';
  import { idleEnabled } from '$stores/idle';
  import { openGroupModal } from '$stores/modals';
  import { tooltip } from '$lib/tooltip';
  import { m } from '../paraglide/messages.js';

  interface Props {
    site: Site;
  }
  let { site }: Props = $props();

  const dots = $derived(runningWorkerDots(site));
  // While asleep, keep showing the suspended workers' dots (dimmed) so the site
  // doesn't look like it lost its workers.
  const idleDots = $derived(idleWorkerDots(site));
  // The dots' tooltips need a mouse, so the group's label carries the names too.
  const names = (list: WorkerDot[]) => list.map((d) => d.label).join(', ');
  const runningLabel = $derived(`${m.sites_workersRunning({ count: dots.length })}: ${names(dots)}`);
  const idleLabel = $derived(`${m.sites_idleHint()} ${names(idleDots)}`);

  // A share on a branch counts for the row: the list shows one row per site,
  // and a shared worktree or instance is still that site reachable from outside.
  const shares = $derived([site, ...(site.worktrees ?? []), ...Object.values(site.instance_shares ?? {})]);
  const tunnelUrl = $derived(shares.find((s) => s.tunnel_url)?.tunnel_url ?? '');
  const lanUrl = $derived(shares.find((s) => s.lan_share_url)?.lan_share_url ?? '');
</script>

{#if tunnelUrl}
  <span title={m.sites_sharedPublicly({ url: tunnelUrl })} role="img" aria-label={m.sites_sharedPublicly({ url: tunnelUrl })} class="inline-flex shrink-0 text-violet-500 dark:text-violet-400">
    <Icon name="globe" class="w-3 h-3" />
  </span>
{/if}
{#if lanUrl}
  <span title={m.sites_sharedOnLan({ url: lanUrl })} role="img" aria-label={m.sites_sharedOnLan({ url: lanUrl })} class="inline-flex shrink-0 text-teal-500 dark:text-teal-400">
    <Icon name="wifi" class="w-3 h-3" />
  </span>
{/if}

{#if site.project}
  <!-- Mouse-only, like the site row's drag grip: keyboard users open it with the site header's Manage group. -->
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <span
    title={m.sites_project({ project: site.project })}
    role="img"
    aria-label={m.sites_project({ project: site.project })}
    onclick={(e) => (e.stopPropagation(), openGroupModal(site))}
    onkeydown={(e) => e.stopPropagation()}
    class="inline-flex shrink-0 cursor-pointer text-indigo-500 dark:text-indigo-400 hover:text-lerd-red transition-colors"
  >
    <Icon name="project" class="w-3 h-3" />
  </span>
{/if}
{#if site.instances?.length}
  <span title={m.sites_instances()} role="img" aria-label={m.sites_instances()} class="inline-flex shrink-0 text-sky-500 dark:text-sky-400">
    <Icon name="layers" class="w-3 h-3" />
  </span>
{/if}
{#if site.worktrees && site.worktrees.length > 0}
  <span title={m.sites_gitWorktrees()} role="img" aria-label={m.sites_gitWorktrees()} class="inline-flex shrink-0">
    <svg class="w-3 h-3 text-violet-400" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
      <path d="M6 3v12M15 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M18 9a9 9 0 0 1-9 9"/>
    </svg>
  </span>
{/if}
{#if siteWorkerFailing(site)}
  <span title={m.sites_workerFailing()} class="shrink-0"><StatusDot color="red" size="xs" pulse label={m.sites_workerFailing()} /></span>
{/if}
{#if site.pinned && $idleEnabled}
  <span class="inline-flex shrink-0 {site.paused ? 'text-gray-400' : 'text-emerald-500 dark:text-emerald-400'}" {@attach tooltip(() => m.sites_pinned())} role="img" aria-label={m.sites_pinned()}>
    <CoffeeMark class="w-3 h-3" />
  </span>
{/if}
{#if site.idle_suspended && siteHasWorkers(site)}
  <!-- Asleep: keep the worker dots (dimmed) and float a moon above them. A site
       with no workers never sleeps, so it gets no moon at all. We key off
       idle_suspended (the engine's actual stopped-workers state, cleared the
       instant resume publishes) rather than idle (the timeout prediction read
       from the watcher's activity file, only re-saved every tick) so the moon
       drops in real time on resume instead of lingering until the next poll. -->
  {#if idleDots.length > 0}
    <span class="relative inline-flex items-center shrink-0" role="img" aria-label={idleLabel}>
      <span class="absolute -top-2.5 left-1/2 -translate-x-1/2 z-10 text-sky-500 dark:text-sky-400" {@attach tooltip(() => ({ label: m.sites_idleHint(), maxWidth: 260 }))}>
        <MoonMark class="w-3.5 h-3.5 drop-shadow-[0_1px_2px_rgba(0,0,0,0.45)]" />
      </span>
      <span class="inline-flex items-center opacity-50">
        {#each idleDots as d, i (i + ':' + d.label)}
          {@render workerDot(d)}
        {/each}
      </span>
    </span>
  {:else}
    <span class="inline-flex shrink-0 text-sky-500 dark:text-sky-400" {@attach tooltip(() => ({ label: m.sites_idleHint(), maxWidth: 260 }))} role="img" aria-label={m.sites_idleHint()}>
      <MoonMark class="w-4 h-4" />
    </span>
  {/if}
{:else if dots.length > 0}
  <span class="inline-flex items-center shrink-0" role="img" aria-label={runningLabel}>
    {#each dots as d, i (i + ':' + d.label)}
      {@render workerDot(d)}
    {/each}
  </span>
{/if}

<!-- Padding instead of a gap, so each dot gets a hover target bigger than itself
     while the dots keep the same spacing. -->
{#snippet workerDot(d: WorkerDot)}
  <span class="inline-flex px-0.5 py-1" {@attach tooltip(() => d.label)}><StatusDot color={d.color} size="xs" /></span>
{/snippet}
