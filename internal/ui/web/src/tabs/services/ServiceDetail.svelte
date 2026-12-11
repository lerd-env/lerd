<script lang="ts">
  import DetailPanel from '$components/DetailPanel.svelte';
  import LogViewer from '$components/LogViewer.svelte';
  import { logHighlight } from '$lib/logHighlight';
  import DetailTabs, { type TabItem } from '$components/DetailTabs.svelte';
  import ServiceHeader from './ServiceHeader.svelte';
  import ServiceEnvTab from './ServiceEnvTab.svelte';
  import ServiceTuningTab from './ServiceTuningTab.svelte';
  import ServiceToolsTab from './ServiceToolsTab.svelte';
  import ServicePortsTab from './ServicePortsTab.svelte';
  import ServiceDatabasesTab from './ServiceDatabasesTab.svelte';
  import ServiceSnapshotsTab from './ServiceSnapshotsTab.svelte';
  import ServiceEntitiesTab from './ServiceEntitiesTab.svelte';
  import PresetSuggestionBanner from './PresetSuggestionBanner.svelte';
  import { isServiceWorker, type Service } from '$stores/services';
  import { accessMode } from '$stores/accessMode';
  import { routeRest } from '$stores/route';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    svc: Service;
  }
  let { svc }: Props = $props();

  type TabId = 'databases' | 'snapshots' | 'entities' | 'logs' | 'env' | 'config' | 'tools' | 'ports';
  // A database engine opens on its Databases tab, since the databases it holds
  // are the primary thing to look at; every other service opens on logs. The
  // default is applied by the effect below on first run (shownService starts
  // empty), so switching services always lands on the right tab.
  let active = $state<TabId>('logs');
  let shownService = $state('');
  let shownRoute = $state('');

  const hasEnv = $derived(!svc.external && (Boolean(svc.env_vars && Object.keys(svc.env_vars).length > 0)));
  const hasTools = $derived(Boolean(svc.client_shims && svc.client_shims.length > 0));
  // Workers publish nothing, so the ports tab tracks the header gear's old guard.
  const hasPorts = $derived(!isServiceWorker(svc) && !svc.external);
  // Database and entity actions require dashboard-control authority because
  // they can read, create, and delete service data. Authenticated remote
  // dashboards receive that authority.
  const hasDatabases = $derived(svc.is_database && $accessMode.localControl);
  const hasEntities = $derived((svc.entity_kinds?.length ?? 0) > 0 && $accessMode.localControl);
  // Snapshots are the databases tab's own subject, so the tab follows it.
  const hasSnapshots = $derived(hasDatabases);
  // A single declared kind names its own tab (Buckets, Keyspaces); several
  // fold under a generic label.
  const entitiesLabel = $derived.by(() => {
    const kinds = svc.entity_kinds ?? [];
    if (kinds.length === 1) return kinds[0].charAt(0).toUpperCase() + kinds[0].slice(1);
    return m.entities_title();
  });
  const tabs = $derived<TabItem<TabId>[]>([
    { id: 'databases', label: m.databases_title(), hidden: !hasDatabases },
    { id: 'snapshots', label: m.snapshots_title(), hidden: !hasSnapshots },
    { id: 'entities', label: entitiesLabel, hidden: !hasEntities },
    { id: 'logs', label: m.services_tabs_logs(), hidden: !!svc.external },
    { id: 'env', label: m.services_env_title(), hidden: !hasEnv },
    { id: 'config', label: m.services_tabs_tuning(), hidden: !svc.tunable || !!svc.external },
    { id: 'tools', label: m.services_tabs_tools(), hidden: !hasTools },
    { id: 'ports', label: m.services_tabs_ports(), hidden: !hasPorts }
  ]);

  // Selecting a different service resets to its default tab; within one service
  // the user's tab choice sticks, falling back off any tab hidden for it. What
  // a service holds (databases, buckets) is the primary thing to look at, so
  // it beats logs as the landing tab.
  // A route naming a tab (#services/<name>/snapshots/<site>) wins over the
  // default, so a link from a site card lands where it points. Hash navigation
  // keeps this panel mounted, so a new route is applied even on the same service.
  const routeParts = $derived($routeRest.split('/'));
  const routeTab = $derived(tabs.some((t) => t.id === routeParts[1]) ? (routeParts[1] as TabId) : null);
  const routeSite = $derived(routeTab === 'snapshots' ? decodeURIComponent(routeParts[2] ?? '') : '');
  $effect(() => {
    const fallback: TabId = hasDatabases ? 'databases' : hasEntities ? 'entities' : 'logs';
    if (svc.name !== shownService) {
      shownService = svc.name;
      shownRoute = $routeRest;
      active = routeTab ?? fallback;
    } else if ($routeRest !== shownRoute) {
      shownRoute = $routeRest;
      if (routeTab) active = routeTab;
    }
    if (active === 'logs' && svc.external && hasDatabases) active = 'databases';
    if (active === 'databases' && !hasDatabases) active = fallback;
    if (active === 'snapshots' && !hasSnapshots) active = fallback;
    if (active === 'entities' && !hasEntities) active = fallback;
    if (active === 'env' && !hasEnv) active = fallback;
    if (active === 'config' && (!svc.tunable || svc.external)) active = fallback;
    if (active === 'tools' && !hasTools) active = fallback;
    if (active === 'ports' && !hasPorts) active = fallback;
  });

  // A stopped or sleeping service has no container to stream from, so the tab
  // would only keep reconnecting. A worker keeps its journal, worth reading
  // while it is down.
  const logsIdle = $derived(!isServiceWorker(svc) && svc.status !== 'active');

  const logPath = $derived.by(() => {
    if (svc.queue_site) return `/api/queue/${svc.queue_site}/logs`;
    if (svc.horizon_site) return `/api/horizon/${svc.horizon_site}/logs`;
    if (svc.stripe_listener_site) return `/api/stripe/${svc.stripe_listener_site}/logs`;
    if (svc.schedule_worker_site) return `/api/schedule/${svc.schedule_worker_site}/logs`;
    if (svc.reverb_site) return `/api/reverb/${svc.reverb_site}/logs`;
    if (svc.worker_site && svc.worker_name) {
      const site = svc.worker_worktree ? `${svc.worker_site}-${svc.worker_worktree}` : svc.worker_site;
      return `/api/worker/${site}/${svc.worker_name}/logs`;
    }
    return `/api/logs/lerd-${svc.name}`;
  });

</script>

<DetailPanel>
  {#key svc.name}
    <ServiceHeader {svc} />
  {/key}
  <PresetSuggestionBanner {svc} />
  <DetailTabs {tabs} {active} onchange={(id) => (active = id)} />
  {#if active === 'databases'}
    <ServiceDatabasesTab {svc} />
  {:else if active === 'snapshots'}
    <ServiceSnapshotsTab {svc} site={routeSite} />
  {:else if active === 'entities'}
    <ServiceEntitiesTab {svc} />
  {:else if active === 'logs'}
    {#if svc.external}
      <p class="p-3 sm:p-5 text-sm text-gray-500 dark:text-gray-400">{m.externalDb_server({ address: svc.external })}</p>
    {:else if logsIdle}
      <p class="p-3 sm:p-5 text-sm text-gray-500 dark:text-gray-400">
        {svc.idle_suspended ? m.services_logsSleeping() : m.services_logsStopped()}
      </p>
    {:else}
      {#key svc.name + ':' + logPath}
        <LogViewer path={logPath} highlight={logHighlight} />
      {/key}
    {/if}
  {:else if active === 'env'}
    <ServiceEnvTab {svc} />
  {:else if active === 'config'}
    <ServiceTuningTab {svc} />
  {:else if active === 'tools'}
    <ServiceToolsTab {svc} />
  {:else if active === 'ports'}
    <ServicePortsTab {svc} />
  {/if}
</DetailPanel>
