<script lang="ts">
  import DashboardCard from './DashboardCard.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import StreamingToggle from '$components/StreamingToggle.svelte';
  import SitesEmptyState from '$components/SitesEmptyState.svelte';
  import Icon from '$components/Icon.svelte';
  import SiteTile from '$tabs/sites/SiteTile.svelte';
  import WorkspaceHideToggle from '$components/WorkspaceHideToggle.svelte';
  import { sites, sitesLoaded, siteWorkerFailing, brokenSites } from '$stores/sites';
  import { status } from '$stores/status';
  import { openLinkModal } from '$stores/modals';
  import { goToTab } from '$stores/route';
  import { accessMode } from '$stores/accessMode';
  import { sitesSort } from '$stores/sitesSort';
  import { groupSites } from '$lib/sitesOrder';
  import { UNGROUPED, workspaceCollapse, toggleWorkspaceCollapse } from '$stores/workspaces';
  import { slide } from 'svelte/transition';
  import { m } from '../../paraglide/messages.js';

  const total = $derived($sites.length);
  const running = $derived($sites.filter((s) => s.fpm_running && !s.paused).length);
  const failing = $derived($sites.filter((s) => siteWorkerFailing(s)).length);

  // The Sites tab layout, collapsed sections included, so a site sits in the same
  // place on both. Paused sites stay out; they are only on the Sites tab. Empty
  // workspaces stay out too: the Sites tab keeps them only as drop targets.
  const active = $derived($sites.filter((s) => !s.paused));
  const layout = $derived(groupSites(active, $status.workspaces ?? [], $sitesSort));

  function countIn(key: string): number {
    return active.filter((s) => s.workspace === key).length;
  }
</script>

<DashboardCard title={m.dashboard_sites_title()} tone={failing > 0 ? 'critical' : 'default'}>
  {#snippet badge()}
    {#if $sitesLoaded}
      <span class="inline-flex items-center gap-1.5">
        <!-- The empty state carries the toggle once streaming hides every site. -->
        {#if total > 0 || !$status.streaming_mode}<StreamingToggle />{/if}
        <StatusPill
          size="sm"
          tone={failing > 0 ? 'error' : $brokenSites.length > 0 ? 'warn' : running > 0 ? 'ok' : 'muted'}
          label={m.dashboard_sites_summary({ running, total })}
        />
      </span>
    {/if}
  {/snippet}

  {#if $sitesLoaded && total === 0}
    <SitesEmptyState size="sm" />
  {:else}
    <div class="space-y-1.5">
      {#each layout.sections as section (section.workspace)}
        {@const key = section.workspace}
        {@const collapsed = key !== UNGROUPED && $workspaceCollapse.includes(key)}
        <!-- The Workers card's group heading rather than the sidebar's full-width band,
             which reads as out of place between rounded tiles. -->
        {#if key !== UNGROUPED && section.groups.length > 0}
          <div class="group flex items-center gap-1 pl-1 pr-px rounded-sm hover:bg-gray-50 dark:hover:bg-white/3 transition-colors">
            <button
              type="button"
              onclick={() => toggleWorkspaceCollapse(key)}
              aria-expanded={!collapsed}
              aria-label={collapsed ? m.workspaces_expand() : m.workspaces_collapse()}
              class="flex-1 min-w-0 flex items-center gap-1.5 py-0.5 text-left text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400"
            >
              <Icon name="chevron" class="w-3 h-3 shrink-0 transition-transform {collapsed ? '-rotate-90' : ''}" />
              <span class="truncate">{key}</span>
              <span class="shrink-0 font-normal normal-case tracking-normal text-gray-400 dark:text-gray-600">{countIn(key)}</span>
            </button>
            {#if $accessMode.localControl}<WorkspaceHideToggle workspace={key} />{/if}
          </div>
        {/if}
        {#if !collapsed}
          <div class="space-y-1.5" transition:slide={{ duration: 160 }}>
            {#each section.groups as group (group.main.domain)}
              <SiteTile site={group.main} compact />
              {#each group.secondaries as sec (sec.domain)}
                <SiteTile site={sec} compact />
              {/each}
            {/each}
          </div>
        {/if}
      {/each}
      {#each layout.orphans as site (site.domain)}
        <SiteTile {site} compact />
      {/each}
    </div>
  {/if}

  {#snippet footer()}
    <div class="flex flex-wrap items-center gap-2">
      {#if $accessMode.localControl}
        <button
          onclick={openLinkModal}
          class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium bg-lerd-red hover:bg-lerd-redhov text-lerd-onred transition-colors"
        >
          <Icon name="plus" class="w-3.5 h-3.5" />
          {m.dashboard_sites_link()}
        </button>
      {/if}
      <button
        onclick={() => goToTab('sites')}
        class="ml-auto text-xs font-medium text-lerd-red hover:text-lerd-redhov"
      >{m.dashboard_sites_open()}</button>
    </div>
  {/snippet}
</DashboardCard>
