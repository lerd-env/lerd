<script lang="ts">
  import LogViewer from '$components/LogViewer.svelte';
  import DetailTabs, { type TabItem } from '$components/DetailTabs.svelte';
  import AppLogsTab from './AppLogsTab.svelte';
  import { type Site, fpmContainer, instanceWorker } from '$stores/sites';
  import { logHighlight } from '$lib/logHighlight';
  import { routeRest, goToTab } from '$stores/route';
  import { m } from '../../paraglide/messages.js';

  function fpmTabLabelI18n(site: Site): string {
    if (site.custom_container) return m.sites_tabs_container();
    if (site.runtime === 'frankenphp') return m.sites_tabs_frankenphp();
    // Under the native runtime this tab reads the host listener's log, not a
    // container's, so calling it PHP-FPM would point at the wrong thing.
    if (site.php_log_unit?.startsWith('lerd-native-php')) return m.sites_tabs_nativePhp();
    return m.sites_tabs_phpFpm();
  }

  interface Props {
    site: Site;
    activeWorktreeBranch?: string;
    // The picked instance, whose copy of a worker the worker's one tab streams.
    instance?: string;
  }
  let { site, activeWorktreeBranch = '', instance = '' }: Props = $props();

  type TabId = string;

  const activeWorktree = $derived.by(() => {
    if (!activeWorktreeBranch) return undefined;
    return (site.worktrees || []).find((w) => w.branch === activeWorktreeBranch);
  });

  // A worker keeps its tab whatever state it is in, drawn muted when stopped,
  // since its journal outlives the unit. A worker run per instance reads as the
  // picked instance's copy, and has no tab when that instance does not run it.
  function workerTab(id: TabId, label: string, running?: boolean, failing?: boolean): TabItem<TabId> | undefined {
    const { perInstance, copy } = instanceWorker(site, activeWorktreeBranch, instance, id.replace(/^worker:/, ''));
    if (perInstance && !copy) return undefined;
    const on = copy ? copy.running : running;
    const bad = copy ? copy.failing : failing;
    return { id, label: label + (bad ? ' !' : ''), muted: !on && !bad };
  }

  const tabs: TabItem<TabId>[] = $derived.by(() => {
    const xs: (TabItem<TabId> | undefined)[] = [];
    if (site.has_app_logs) xs.push({ id: 'app', label: m.sites_tabs_appLogs() });
    // Static sites have no PHP-FPM (or container) runtime, so skip the runtime
    // log tab entirely; only PHP sites and custom containers have one.
    if (site.uses_php || site.custom_container) xs.push({ id: 'fpm', label: fpmTabLabelI18n(site) });
    // Host-proxy sites run a supervised dev server on the host; surface its
    // journal as a read-only tab (no start/stop, the site owns its lifecycle).
    if (site.host_has_dev_server) xs.push({ id: 'devserver', label: m.sites_tabs_devServer() });
    if (activeWorktreeBranch) {
      // The parent's workers journal against main, so only the worktree's
      // own units are listed, off its framework_workers.
      for (const w of activeWorktree?.framework_workers || []) {
        xs.push(workerTab('worker:' + w.name, w.label || w.name, w.running, w.failing));
      }
      return xs.filter((t) => t !== undefined);
    }
    if (site.has_queue_worker || site.queue_running || site.queue_failing)
      xs.push(workerTab('queue', m.sites_tabs_queue(), site.queue_running, site.queue_failing));
    if (site.has_horizon || site.horizon_running || site.horizon_failing)
      xs.push(workerTab('horizon', m.sites_tabs_horizon(), site.horizon_running, site.horizon_failing));
    if (site.stripe_running || site.stripe_secret_set)
      xs.push(workerTab('stripe', m.sites_tabs_stripe(), site.stripe_running));
    if (site.has_schedule_worker || site.schedule_running || site.schedule_failing)
      xs.push(workerTab('schedule', m.sites_tabs_schedule(), site.schedule_running, site.schedule_failing));
    if (site.has_reverb || site.reverb_running || site.reverb_failing)
      xs.push(workerTab('reverb', m.sites_tabs_reverb(), site.reverb_running, site.reverb_failing));
    for (const w of site.framework_workers || []) {
      xs.push(workerTab('worker:' + w.name, w.label || w.name, w.running, w.failing));
    }
    for (const p of site.plugin_processes || []) {
      if (p.running || p.failing) xs.push(workerTab('plugin:' + p.name, p.label || p.name, p.running, p.failing));
    }
    return xs.filter((t) => t !== undefined);
  });

  let active = $state<TabId>('app');

  // A worker's toggle links straight at its journal (#sites/<domain>/logs/<id>),
  // so the selected source lives in the hash and a tab click mirrors back into
  // it. Without the mirror the link would go dead once the user picked another
  // tab by hand: the hash would still name the old source and never change.
  $effect(() => {
    const source = $routeRest.split('/').slice(2).join('/');
    if (source) active = source;
  });

  function selectSource(id: TabId) {
    active = id;
    goToTab('sites', `${site.domain}/logs/${id}`);
  }

  // If the active tab isn't available, snap to the first one. Falling back to
  // '' (not 'fpm') matters for static sites with no tabs: defaulting to 'fpm'
  // would stream the shared FPM container's logs even though the tab is hidden.
  $effect(() => {
    const ids = new Set(tabs.map((t) => t.id));
    if (!ids.has(active)) active = tabs[0]?.id ?? '';
  });

  const name = $derived(site.name || site.domain);

  const streamPath = $derived.by(() => {
    if (active === 'fpm') {
      // The daemon names the unit only under the native runtime, where the log
      // is a host listener's rather than a container's.
      const c = site.php_log_unit || fpmContainer(site);
      return c ? '/api/logs/' + c : '';
    }
    // A worker the picked instance runs journals under that instance's unit,
    // in a worktree its worktree copy's.
    const worker = active.startsWith('worker:') ? active.slice(7) : active;
    const base = activeWorktree?.unit_slug;
    if (instanceWorker(site, activeWorktreeBranch, instance, worker).copy) {
      return `/api/worker/${name}/${worker}/${instance}${base ? '/' + base : ''}/logs`;
    }
    if (active === 'queue') return `/api/queue/${name}/logs`;
    if (active === 'horizon') return `/api/horizon/${name}/logs`;
    if (active === 'stripe') return `/api/stripe/${name}/logs`;
    if (active === 'schedule') return `/api/schedule/${name}/logs`;
    if (active === 'reverb') return `/api/reverb/${name}/logs`;
    if (active === 'devserver') return `/api/worker/${name}/app/logs`;
    // A site plugin process runs as lerd-plugin-<plugin>-<process>_<site>.
    if (active.startsWith('plugin:')) return `/api/logs/lerd-${active.slice(7)}_${name}`;
    if (active.startsWith('worker:')) {
      const workerName = active.slice(7);
      // Per-worktree units live under lerd-<worker>-<site>-<wtSlug>; the backend
      // builds the unit from <site>/<worker>, so the slug joins the site's name.
      if (base) return `/api/worker/${name}-${base}/${workerName}/logs`;
      return `/api/worker/${name}/${workerName}/logs`;
    }
    return '';
  });
</script>

<div class="flex-1 flex flex-col overflow-hidden min-h-0">
  <DetailTabs {tabs} {active} onchange={selectSource} />
  {#if active === 'app' && site.has_app_logs}
    {#key site.domain + '@' + activeWorktreeBranch}
      <AppLogsTab {site} branch={activeWorktreeBranch} />
    {/key}
  {:else if streamPath}
    {#key active + '@' + streamPath}
      <LogViewer path={streamPath} highlight={logHighlight} />
    {/key}
  {:else}
    <div class="flex-1 flex items-center justify-center text-xs text-gray-500 dark:text-gray-400">
      {m.sites_appLogs_empty()}
    </div>
  {/if}
</div>
