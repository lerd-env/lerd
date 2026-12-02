<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import { m } from './paraglide/messages.js';
  import { announcement } from '$lib/announce';
  import { overlaySubject, pageSubject, pageTitle } from '$lib/pageTitle';
  import NavRail from '$components/NavRail.svelte';
  import SidePanel from '$components/SidePanel.svelte';
  import { sidePanelHidden } from '$stores/sidePanel';
  import PanelToggleButton from '$components/PanelToggleButton.svelte';
  import MobileHeader from '$components/MobileHeader.svelte';
  import MobileNav from '$components/MobileNav.svelte';
  import { tab, routeRest } from '$stores/route';
  import { isDesktop } from '$lib/media';
  import { loadVersion } from '$stores/version';
  import { loadAccessMode, accessMode } from '$stores/accessMode';
  import { loadStatus, statusLoaded, allCoreRunning } from '$stores/status';
  import { loadPhpVersions } from '$stores/phpVersions';
  import { watchNodeVersions } from '$stores/nodeVersions';
  import { loadAutostart, startOnDashboardOpen } from '$stores/autostart';
  import { loadPalettes, watchThemeChanges } from '$stores/palettes';
  import { loadIdle } from '$stores/idle';
  import { loadSites } from '$stores/sites';
  import { loadServices } from '$stores/services';
  import { loadServiceIcons } from '$stores/serviceIcons';
  import { loadFrameworkMarks } from '$stores/frameworkMarks';
  import { loadWorkerMarks } from '$stores/workerMarks';
  import { loadWorkerHealth } from '$stores/workerHealth';
  import MachineMemoryBanner from './components/MachineMemoryBanner.svelte';
  import { watchActiveRun } from '$stores/wizard';
  import { connectWs, disconnectWs } from '$lib/ws';
  import { dashboardOpen, initDashboardRoute } from '$stores/dashboard';
  import { docsIndex, docsLocation, docsPageTitle } from '$stores/docs';
  import { autoStartOnce } from '$stores/lerdLifecycle';
  import { handOverToVhost } from '$lib/vhost';
  import '$stores/activity';
  import { mobileView } from '$stores/mobileView';
  import ModalHost from './modals/ModalHost.svelte';
  import DashboardOverlay from '$components/DashboardOverlay.svelte';
  import WorkerHealthBanner from '$components/WorkerHealthBanner.svelte';
  import { loadSetup, watchSetup } from '$stores/setup';
  import NotifyBanner from '$components/NotifyBanner.svelte';
  import ThemeSuggestBanner from '$components/ThemeSuggestBanner.svelte';
  import IdleServicesBanner from '$components/IdleServicesBanner.svelte';
  import RevokedPluginsBanner from '$components/RevokedPluginsBanner.svelte';
  import NotificationToasts from '$components/NotificationToasts.svelte';
  import WizardBubble from '$components/WizardBubble.svelte';
  import CommandPalette from '$components/CommandPalette.svelte';
  import CommandRunModal from '$components/CommandRunModal.svelte';
  import { initNotify } from '$lib/notify';

  import SitesTab from '$tabs/SitesTab.svelte';
  import ServicesTab from '$tabs/ServicesTab.svelte';
  import SystemTab from '$tabs/SystemTab.svelte';
  import SitesDetail from '$tabs/SitesDetail.svelte';
  import ServicesDetail from '$tabs/ServicesDetail.svelte';
  import SystemDetail from '$tabs/SystemDetail.svelte';
  import AppsPage from '$tabs/AppsPage.svelte';
  import DashboardTab from '$tabs/DashboardTab.svelte';
  import PluginsDetail from '$tabs/system/PluginsDetail.svelte';

  let stopNodeWatch: (() => void) | undefined;

  function handlePageHide() {
    disconnectWs();
  }

  onMount(() => {
    loadVersion();
    loadAccessMode();
    loadStatus();
    loadPhpVersions();
    stopNodeWatch = watchNodeVersions();
    loadAutostart();
    loadPalettes();
    watchThemeChanges();
    loadSetup();
    watchSetup();
    loadIdle();
    loadSites();
    loadServices();
    loadServiceIcons();
    loadFrameworkMarks();
    loadWorkerMarks();
    loadWorkerHealth();
    // A scaffold or setup the wizard sent to the background outlives the page,
    // so the dashboard asks on load whether anything is still going.
    watchActiveRun();
    connectWs();
    initDashboardRoute();
    initNotify();
    window.addEventListener('pagehide', handlePageHide);
    // 127.0.0.1:7073 is the fallback for a stopped stack. Once the vhost is
    // back, move onto it rather than settle on a second origin that would ask
    // for its own notification permission and push subscription.
    void handOverToVhost();
  });

  onDestroy(() => {
    window.removeEventListener('pagehide', handlePageHide);
    stopNodeWatch?.();
    disconnectWs();
  });

  // With "start when the dashboard opens" on, finding the stack down is what
  // brings it up, so opening the app is enough and no terminal is needed.
  // autoStartOnce keeps this to a single attempt per page load.
  $effect(() => {
    if ($startOnDashboardOpen && $accessMode.localControl && $statusLoaded && !$allCoreRunning) {
      void autoStartOnce();
    }
  });

  // On mobile, show the detail pane once an item is selected (routeRest non-empty).
  // System tab always has a default selection (lerd) so we only show detail there
  // if the user explicitly picked something, to avoid jumping past the list.
  const showMobileDetail = $derived(Boolean($routeRest));
  const onApps = $derived($mobileView === 'apps');
  const onDashboard = $derived($tab === 'dashboard');
  // Pages with no list beside them, which take the width the list would.
  const fullPage = $derived(onDashboard || $tab === 'plugins');
  const listHidden = $derived($sidePanelHidden && !fullPage);

  const sectionLabels = $derived({
    dashboard: m.nav_dashboard(),
    sites: m.nav_sites(),
    services: m.nav_services(),
    system: m.nav_system(),
    plugins: m.system_plugins_title()
  });
  // An open overlay covers the page, so it names the title on its own, and a
  // documentation page sits under Documentation as a site sits under Sites.
  const overlay = $derived(overlaySubject($dashboardOpen));
  const docsPage = $derived(
    $dashboardOpen?.name === 'docs' ? docsPageTitle($docsLocation?.route ?? '', $docsIndex) : ''
  );
  const section = $derived(docsPage ? overlay : overlay ? '' : sectionLabels[$tab]);
  const subject = $derived(docsPage || overlay || pageSubject($tab, $routeRest));
  const installed = window.matchMedia('(display-mode: standalone)').matches;
  $effect(() => {
    document.title = pageTitle(section, subject, installed);
  });
</script>

<div class="h-screen flex">
  <!-- A button, not a #main link: the hash is the router, so a fragment would navigate away. -->
  <button
    type="button"
    onclick={() => document.getElementById('main')?.focus()}
    class="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-[100] focus:px-3 focus:py-2 focus:rounded-md focus:bg-white dark:focus:bg-lerd-card focus:text-gray-900 dark:focus:text-white focus:shadow-lg focus:ring-2 focus:ring-lerd-red"
  >{m.common_skipToContent()}</button>
  <NavRail />

  {#if !fullPage}
    <SidePanel hidden={listHidden}>
      {#if $tab === 'sites'}
        <SitesTab />
      {:else if $tab === 'services'}
        <ServicesTab />
      {:else if $tab === 'system'}
        <SystemTab />
      {/if}
    </SidePanel>
  {/if}

  <div class="sr-only" aria-live="polite">{$announcement}</div>
  <main id="main" tabindex="-1" class="flex-1 flex flex-col overflow-hidden outline-none">
    <!-- The Sites and Services overviews carry their own h1; an open item and System do not. -->
    {#if subject || $tab === 'system' || $tab === 'plugins'}
      <h1 class="sr-only">{subject || section}</h1>
    {/if}
    {#if !showMobileDetail}
      <MobileHeader />
    {/if}

    <!-- One layout is mounted, never both, so a page loads its data once. -->
    {#if $isDesktop}
      <!-- With the list hidden the detail meets the rail: list-hidden curves the body under its header and makes room for the button that brings the list back. -->
      <div class="flex flex-col flex-1 overflow-hidden relative" class:list-hidden={listHidden} class:rail-edge={$tab === 'plugins'}>
        {#if listHidden}<PanelToggleButton title={m.nav_showList()} />{/if}
        {#if $tab === 'dashboard'}
          <DashboardTab />
        {:else if $tab === 'sites'}
          <SitesDetail />
        {:else if $tab === 'services'}
          <ServicesDetail />
        {:else if $tab === 'system'}
          <SystemDetail />
        {:else if $tab === 'plugins'}
          <PluginsDetail />
        {/if}
      </div>
    {:else if $tab === 'plugins'}
      <div class="flex-1 flex flex-col overflow-hidden pb-16">
        <PluginsDetail />
      </div>
    {:else if onApps}
      <div class="flex-1 flex flex-col overflow-hidden pb-16">
        <AppsPage />
      </div>
    {:else if onDashboard}
      <div class="flex-1 overflow-y-auto pb-16">
        <DashboardTab />
      </div>
    {:else if !showMobileDetail}
      <div class="flex-1 overflow-y-auto pb-16">
        {#if $tab === 'sites'}
          <SitesTab />
        {:else if $tab === 'services'}
          <ServicesTab />
        {:else if $tab === 'system'}
          <SystemTab />
        {/if}
      </div>
    {:else}
      <div class="flex-1 flex flex-col overflow-hidden pb-16">
        {#if $tab === 'sites'}
          <SitesDetail />
        {:else if $tab === 'services'}
          <ServicesDetail />
        {:else if $tab === 'system'}
          <SystemDetail />
        {/if}
      </div>
    {/if}
  </main>

  <MobileNav />
  <ModalHost />
  <DashboardOverlay />
  <WorkerHealthBanner />
  <div class="fixed bottom-3 left-1/2 -translate-x-1/2 z-60 w-[min(92vw,640px)] flex flex-col gap-2">
    <RevokedPluginsBanner />
    <NotifyBanner />
    <ThemeSuggestBanner />
    <IdleServicesBanner />
    <MachineMemoryBanner />
  </div>
  <NotificationToasts />
  <WizardBubble />
  <CommandPalette />
  <CommandRunModal />
</div>
