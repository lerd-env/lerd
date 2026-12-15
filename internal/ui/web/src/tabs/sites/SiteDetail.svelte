<script lang="ts">
  import { untrack } from 'svelte';
  import DetailPanel from '$components/DetailPanel.svelte';
  import SiteHeader from './SiteHeader.svelte';
  import SiteOverview from './SiteOverview.svelte';
  import SiteLogs from './SiteLogs.svelte';
  import SiteBuildTab from './SiteBuildTab.svelte';
  import { watchSiteBuild, type SiteBuild } from '$lib/siteBuild';
  import SiteTinkerTab from './SiteTinkerTab.svelte';
  import SiteEnvTab from './SiteEnvTab.svelte';
  import SiteNginxModal from '../../modals/SiteNginxModal.svelte';
  import SiteDebugTab from '$tabs/sites/SiteDebugTab.svelte';
  import { resumeSite, loadSites, activeWorktreeDomain, checkoutInstances, checkoutOfDomain, siteHasLogSources, type Site } from '$stores/sites';
  import { routeRest, goToTab } from '$stores/route';
  import { debugLens, isDebugLens, type DebugLens } from '$stores/debugLens';
  import { status as dumpsStatus, refreshStatus } from '$stores/dumps';
  import { debugCaptureEnabled } from '$stores/queries';
  import { notifyLocalFailure } from '$lib/notify';
  import { m } from '../../paraglide/messages.js';
  import PluginFrame from '$components/PluginFrame.svelte';
  import { siteTabPlugins, whenApplies, checkoutOf } from '$stores/plugins';

  let resumeBusy = $state(false);
  async function onResume() {
    resumeBusy = true;
    try {
      const res = await resumeSite(site.domain);
      if (!res.ok) notifyLocalFailure('site_resume', site.domain, res.error || m.common_failed());
      await loadSites();
    } finally {
      resumeBusy = false;
    }
  }

  interface Props {
    site: Site;
  }
  let { site }: Props = $props();

  // A plugin's tab is plugin:<name>.
  type TabId = 'overview' | 'logs' | 'build' | 'tinker' | 'env' | 'dumps' | `plugin:${string}`;
  const TAB_STORAGE_KEY = 'lerd:siteDetailTab';

  function readStoredTab(): TabId {
    if (typeof localStorage === 'undefined') return 'overview';
    const v = localStorage.getItem(TAB_STORAGE_KEY);
    if (v === 'logs' || v === 'build' || v === 'tinker' || v === 'env' || v === 'dumps' || v?.startsWith('plugin:')) return v as TabId;
    return 'overview';
  }

  let active = $state<TabId>(readStoredTab());
  let activeWorktreeBranch = $state<string>('');
  // The instance the checkout's tab has picked, none for the main until one is
  // picked; the URL, the workers, the logs and Tinker follow it.
  let pickedInstance = $state('');
  const activeInstance = $derived.by(() => {
    const all = checkoutInstances(site, activeWorktreeBranch);
    return all.find((i) => i.name === pickedInstance)?.name ?? '';
  });
  let nginxOpen = $state(false);
  const canTinker = $derived(Boolean(site.uses_php));
  // A site without PHP has only browser events to show, so its Debug tab
  // appears once debug capture is on.
  const canDumps = $derived(Boolean(site.uses_php) || $debugCaptureEnabled);
  void refreshStatus();
  const canEnv = $derived(Boolean(site.has_env));
  // Logs get their own tab in the resource layout rather than living under the
  // overview. Offer it whenever the site exposes any log source, including a
  // worker-only source like a stripe listener on a proxy-only host site.
  const canLogs = $derived(siteHasLogSources(site));
  // A dev server whose framework compiles it first gets a Build tab, and the
  // overview's Proxy badge says when it is building.
  let build = $state<SiteBuild | null>(null);
  $effect(() => {
    if (!site.host_proxy) {
      build = null;
      return;
    }
    return watchSiteBuild(site.domain, activeWorktreeBranch, (b) => (build = b));
  });
  const canBuild = $derived(Boolean(build?.enabled));
  // A lone Overview tab can't be switched to anything, so don't render the tab
  // row at all when no other tab is available (e.g. static sites).
  // Plugin tabs show until hidden, where `when` holds for the checkout shown.
  const checkout = $derived(checkoutOf(site, activeWorktreeBranch));
  const tabPlugins = $derived(
    $siteTabPlugins.filter(
      (p) => !(site.hidden_tabs ?? []).includes(p.name) && whenApplies(p.site_tab?.cond, checkout)
    )
  );
  const hasExtraTabs = $derived(canLogs || canBuild || canEnv || canTinker || canDumps || tabPlugins.length > 0);
  const activePlugin = $derived(tabPlugins.find((p) => active === `plugin:${p.name}`));
  // A tab whose plugin is gone, hidden or not loaded yet shows the overview,
  // and the tab row marks it, without forgetting the choice for when it returns.
  const shown = $derived((active.startsWith('plugin:') && !activePlugin) || (active === 'build' && !canBuild) ? 'overview' : active);

  // A percent sign that escapes nothing is part of the id itself.
  function unescape(id: string): string {
    try {
      return decodeURIComponent(id);
    } catch {
      return id;
    }
  }

  // What a link to a plugin's tab points at inside it, handed to its page:
  // #sites/<domain>/plugin:<name>/<open>.
  const pluginOpen = $derived.by(() => {
    const [domain, seg, ...open] = $routeRest.split('/');
    const at = checkoutOfDomain(site, domain);
    return seg === active && at.branch === activeWorktreeBranch && at.instance === activeInstance ? unescape(open.join('/')) : '';
  });

  // The route can deep-link a sub-tab (e.g. dump notifications go to
  // #sites/<domain>/dumps). When the second segment names a tab, honour it
  // and overwrite the stored selection. A third segment names the Debug lens,
  // so a notification opens on what was clicked rather than on whichever lens
  // was last looked at.
  $effect(() => {
    const parts = $routeRest.split('/');
    const seg = parts[1] ?? '';
    if (seg === 'nginx') {
      nginxOpen = true;
    } else if (seg === 'logs' || seg === 'build' || seg === 'tinker' || seg === 'env' || seg === 'dumps' || seg === 'overview') {
      active = seg;
    } else if (seg.startsWith('plugin:')) {
      active = seg as TabId;
    }
    // A worktree's or an instance's domain picks it, and a plugin tab's hash
    // always names its checkout, so the site's own domain picks the main.
    // Untracked, so the sites poll does not undo a later pick.
    const at = untrack(() => checkoutOfDomain(site, parts[0]));
    if (at.branch || at.instance || seg.startsWith('plugin:')) {
      activeWorktreeBranch = at.branch;
      pickedInstance = at.instance;
    }
    if (seg === 'dumps' && isDebugLens(parts[2])) debugLens.set(parts[2] as DebugLens);
  });

  $effect(() => {
    if (active === 'logs' && !canLogs) active = 'overview';
    if (active === 'tinker' && !canTinker) active = 'overview';
    if (active === 'env' && !canEnv) active = 'overview';
    if (active === 'dumps' && !canDumps && (site.uses_php || $dumpsStatus !== null)) active = 'overview';
  });

  $effect(() => {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(TAB_STORAGE_KEY, active);
    }
  });

  // Reset selection when the site changes or the chosen branch disappears.
  $effect(() => {
    if (!activeWorktreeBranch) return;
    const exists = (site.worktrees || []).some((w) => w.branch === activeWorktreeBranch);
    if (!exists) activeWorktreeBranch = '';
  });

  // Select a tab and mirror it into the URL hash so the two never drift. Without
  // this, clicking a tab left the hash pointing at whatever deep link last set it
  // (e.g. the doctor's "edit env" #sites/<d>/env), so a refresh snapped back to
  // that tab and a repeat deep link to the same hash fired no hashchange and so
  // appeared to do nothing.
  function selectTab(t: TabId) {
    active = t;
    const domain = t.startsWith('plugin:') ? activeWorktreeDomain(site, activeWorktreeBranch, activeInstance) : site.domain;
    goToTab('sites', `${domain}/${t}`);
  }

  // Picking another checkout or instance leaves the one the hash names, so it
  // is rewritten.
  function followPick() {
    const at = checkoutOfDomain(site, $routeRest.split('/')[0]);
    if (active.startsWith('plugin:') || at.branch || at.instance) selectTab(active);
  }
  function pickWorktree(branch: string) {
    activeWorktreeBranch = branch;
    followPick();
  }
  function pickInstance(name: string) {
    pickedInstance = name;
    followPick();
  }

  const tabBtn = (tab: TabId, isActive: boolean) =>
    'pb-1 text-xs font-medium border-b-2 transition-colors ' +
    (isActive
      ? 'border-lerd-red text-lerd-red'
      : 'border-transparent text-gray-500 hover:text-gray-700 dark:hover:text-gray-300');
</script>

{#snippet tabs()}
  <button role="tab" aria-selected={shown === 'overview'} tabindex={shown === 'overview' ? 0 : -1} class={tabBtn('overview', shown === 'overview')} onclick={() => selectTab('overview')}>{m.sites_tabs_overview()}</button>
  {#if canLogs}
    <button role="tab" aria-selected={shown === 'logs'} tabindex={shown === 'logs' ? 0 : -1} class={tabBtn('logs', shown === 'logs')} onclick={() => selectTab('logs')}>{m.services_tabs_logs()}</button>
  {/if}
  {#if canBuild}
    <button role="tab" aria-selected={shown === 'build'} tabindex={shown === 'build' ? 0 : -1} class={tabBtn('build', shown === 'build')} onclick={() => selectTab('build')}>{m.sites_tabs_build()}</button>
  {/if}
  {#if canEnv}
    <button role="tab" aria-selected={shown === 'env'} tabindex={shown === 'env' ? 0 : -1} class={tabBtn('env', shown === 'env')} onclick={() => selectTab('env')}>{m.sites_tabs_env()}</button>
  {/if}
  {#if canTinker}
    <button role="tab" aria-selected={shown === 'tinker'} tabindex={shown === 'tinker' ? 0 : -1} class={tabBtn('tinker', shown === 'tinker')} onclick={() => selectTab('tinker')}>{m.sites_tabs_tinker()}</button>
  {/if}
  {#if canDumps}
    <button role="tab" aria-selected={shown === 'dumps'} tabindex={shown === 'dumps' ? 0 : -1} class={tabBtn('dumps', shown === 'dumps')} onclick={() => selectTab('dumps')}>{m.debug_title()}</button>
  {/if}
  {#each tabPlugins as p (p.name)}
    {@const id = `plugin:${p.name}` as TabId}
    <button role="tab" aria-selected={shown === id} tabindex={shown === id ? 0 : -1} class={tabBtn(id, shown === id)} onclick={() => selectTab(id)}>{p.site_tab?.title}</button>
  {/each}
{/snippet}

<DetailPanel>
  <SiteHeader
    {site}
    tabs={site.paused || !hasExtraTabs ? undefined : tabs}
    {activeWorktreeBranch}
    onWorktreeChange={pickWorktree}
    instance={activeInstance}
    onInstanceChange={pickInstance}
    onOpenNginx={() => (nginxOpen = true)}
  />
  {#if site.paused}
    <div class="flex-1 flex items-center justify-center px-6">
      <div class="flex flex-col items-center gap-3 max-w-md text-center">
        <svg class="w-10 h-10 text-gray-400 dark:text-gray-600" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5">
          <rect x="6" y="5" width="4" height="14" rx="1" />
          <rect x="14" y="5" width="4" height="14" rx="1" />
        </svg>
        <h2 class="text-base font-semibold text-gray-700 dark:text-gray-200">{m.sites_pausedDetail_title()}</h2>
        <p class="text-xs text-gray-500 dark:text-gray-400 leading-relaxed">
          {m.sites_pausedDetail_hint({ domain: site.domain })}
        </p>
        <button
          type="button"
          onclick={onResume}
          disabled={resumeBusy}
          class="mt-1 inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-xs font-medium bg-lerd-red hover:bg-lerd-redhov text-lerd-onred disabled:opacity-50 transition-colors"
        >
          {resumeBusy ? m.sites_pausedDetail_busy() : m.sites_pausedDetail_action()}
        </button>
      </div>
    </div>
  {:else if shown === 'overview'}
    <SiteOverview {site} {activeWorktreeBranch} instance={activeInstance} {build} />
  {:else if shown === 'logs'}
    <SiteLogs {site} {activeWorktreeBranch} instance={activeInstance} />
  {:else if shown === 'build' && build}
    <SiteBuildTab {build} />
  {:else if shown === 'env'}
    {#key site.domain + '@' + activeWorktreeBranch}
      <SiteEnvTab {site} branch={activeWorktreeBranch} />
    {/key}
  {:else if shown === 'tinker'}
    {#key site.domain + '@' + activeWorktreeBranch}
      <SiteTinkerTab {site} branch={activeWorktreeBranch} instance={activeInstance} />
    {/key}
  {:else if shown === 'dumps'}
    <SiteDebugTab siteName={site.name} framework={site.framework} domain={site.domain} branch={activeWorktreeBranch} phpLenses={Boolean(site.uses_php)} origin={site.can_profile ? `${site.tls ? 'https' : 'http'}://${activeWorktreeDomain(site, activeWorktreeBranch, activeInstance)}` : ''} />
  {:else if activePlugin?.site_tab}
    <div class="flex-1 min-h-0 flex flex-col">
      <PluginFrame
        plugin={activePlugin.name}
        url={activePlugin.site_tab.url}
        title={activePlugin.site_tab.title}
        context={{ site: site.name ?? '', domain: activeWorktreeDomain(site, activeWorktreeBranch, activeInstance), branch: activeWorktreeBranch, instance: activeInstance, ...(pluginOpen && { open: pluginOpen }) }}
      />
    </div>
  {/if}
</DetailPanel>

<SiteNginxModal
  {site}
  domain={activeWorktreeDomain(site, activeWorktreeBranch)}
  open={nginxOpen}
  onclose={() => (nginxOpen = false)}
/>
