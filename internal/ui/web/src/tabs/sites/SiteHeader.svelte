<script lang="ts">
  import CoffeeMark from '$components/CoffeeMark.svelte';
  import { pollWhileVisible } from '$lib/pollWhileVisible';
  import { onMount, onDestroy } from 'svelte';
  import Badge from '$components/Badge.svelte';
  import BackButton from '$components/BackButton.svelte';
  import { isDesktop } from '$lib/media';
  import { sidePanelHidden } from '$stores/sidePanel';
  import FrameworkMark from '$components/FrameworkMark.svelte';
  import { frameworkMarks } from '$stores/frameworkMarks';
  import {
    type Site,
    fpmContainer,
    pauseSite,
    resumeSite,
    pinSite,
    unpinSite,
    restartSite,
    initGit,
    openSiteInBrowser,
    openTerminal,
    openInEditor,
    openFolder,
    loadSites,
    activeWorktreeDomain,
    checkoutInstances,
    toggleTLS,
    toggleLANShare,
    shareKey,
    shareState,
    startTunnel,
    stopTunnel,
    siteURL
  } from '$stores/sites';
  import {
    openDomainModal,
    openErrorModal,
    openGroupModal,
    openSiteUnlinkModal,
    openWorktreeAddModal,
    openBranchSwitchModal,
    openWorktreeRemoveModal
  } from '$stores/modals';
  import GitChangesButton from '$components/GitChangesButton.svelte';
  import Icon from '$components/Icon.svelte';
  import { tooltip } from '$lib/tooltip';
  import { accessMode } from '$stores/accessMode';
  import { editors, loadEditors } from '$stores/editors';
  import { idleEnabled } from '$stores/idle';
  import { status, loadStatus } from '$stores/status';
  import { xdebugOn, xdebugOff, type XdebugMode } from '$stores/xdebug';
  import { apiBase } from '$lib/api';
  import { notifyLocalFailure } from '$lib/notify';
  import { homeShorten } from '$lib/path';
  import DomainMorePill from './DomainMorePill.svelte';
  import ShareLink from './ShareLink.svelte';
  import ShareMenu from './ShareMenu.svelte';
  import WorkspaceMenuItems from './WorkspaceMenuItems.svelte';
  import InstanceTabs from './InstanceTabs.svelte';
  import GitStatusBadge from '$components/GitStatusBadge.svelte';
  import GitSync from '$components/GitSync.svelte';
  import BrowserLogsSiteToggle from '$components/BrowserLogsSiteToggle.svelte';
  import DumpBridgeToggle from '$components/DumpBridgeToggle.svelte';
  import ProfilerToggle from '$components/ProfilerToggle.svelte';
  import PagePluginsMenu from '$components/PagePluginsMenu.svelte';
  import { debugCaptureEnabled } from '$stores/queries';
  import { loadGitStatus, checkoutFor, gitDirty, noRepoBySite, refreshNoRepo, type GitCheckout } from '$lib/gitStatus';
  import { marquee } from '$lib/marquee';
  import { m } from '../../paraglide/messages.js';

  import type { Snippet } from 'svelte';
  import { tablist } from '$lib/tablist';

  interface Props {
    site: Site;
    tabs?: Snippet;
    activeWorktreeBranch?: string;
    onWorktreeChange?: (branch: string) => void;
    // The picked instance, which the URL and the open button follow.
    instance?: string;
    onInstanceChange?: (name: string) => void;
    onOpenNginx?: () => void;
  }
  let {
    site,
    tabs,
    activeWorktreeBranch = '',
    onWorktreeChange = () => {},
    instance = '',
    onInstanceChange = () => {},
    onOpenNginx = () => {}
  }: Props = $props();

  let pauseBusy = $state(false);
  let restartBusy = $state(false);
  let tlsBusy = $state(false);
  let lanBusy = $state(false);
  let pinBusy = $state(false);
  let xdebugBusy = $state(false);

  async function togglePin() {
    pinBusy = true;
    try {
      await (site.pinned ? unpinSite(site.domain) : pinSite(site.domain));
    } finally {
      pinBusy = false;
    }
  }
  let overflowOpen = $state(false);
  let overflowEl: HTMLDivElement | null = $state(null);

  // Xdebug toggles the per-version xdebug ini, which both the shared FPM image
  // and a FrankenPHP site's own container mount, so the toggle applies to
  // FrankenPHP sites too. Custom (non-PHP) containers have no xdebug.
  const showXdebug = $derived(
    Boolean(site.uses_php) && !site.custom_container
  );
  const xdebugFpm = $derived(
    site.php_version ? $status.php_fpms.find((f) => f.version === site.php_version) : undefined
  );
  const xdebugEnabled = $derived(Boolean(xdebugFpm?.xdebug_enabled));
  const xdebugMode = $derived((xdebugFpm?.xdebug_mode || 'debug') as XdebugMode);

  async function toggleXdebug() {
    if (!site.php_version || xdebugBusy) return;
    xdebugBusy = true;
    try {
      if (xdebugEnabled) await xdebugOff(site.php_version);
      else await xdebugOn(site.php_version, xdebugMode);
      await loadStatus();
    } finally {
      xdebugBusy = false;
    }
  }

  const activeDomain = $derived(activeWorktreeDomain(site, activeWorktreeBranch, instance));
  const activeWorktree = $derived.by(() => {
    if (!activeWorktreeBranch) return undefined;
    return (site.worktrees || []).find((w) => w.branch === activeWorktreeBranch);
  });
  const activePath = $derived(activeWorktree?.path || site.path || '');
  const activePathLabel = $derived(homeShorten(activePath, $status.home));
  const activeFrameworkLabel = $derived(activeWorktree?.framework_label || site.framework_label);

  type TabEntry = { branch: string; gitBranch: string; domain: string; path: string; isMain: boolean };
  const tabEntries = $derived.by<TabEntry[]>(() => {
    const main: TabEntry = {
      branch: site.branch || 'main',
      gitBranch: site.branch || 'main',
      domain: site.domain,
      path: site.path || '',
      isMain: true
    };
    const wts: TabEntry[] = (site.worktrees || []).map((wt) => ({
      branch: wt.branch || '',
      gitBranch: wt.git_branch || wt.branch || '',
      domain: wt.domain || '',
      path: wt.path || '',
      isMain: false
    }));
    return [main, ...wts];
  });
  const showWorktreeTabs = $derived(Boolean(site.branch) && !site.paused);
  // The main checkout's instances, picked from its tab, or a strip of their own without git.
  const mainInstances = $derived(checkoutInstances(site, ''));
  const activeEntry = $derived(
    tabEntries.find((e) => (e.isMain ? activeWorktreeBranch === '' : e.branch === activeWorktreeBranch))
  );

  // Git state changes outside lerd (an editor, a terminal), so it is polled while
  // the site is open and re-read when the window regains focus.
  // The last answer stays up until the next one lands: clearing it on every rerun
  // made the marker blink. Keyed by domain so another site's state never shows.
  let gitLast = $state<{ domain: string; checkouts: GitCheckout[] }>({ domain: '', checkouts: [] });
  const gitCheckouts = $derived(gitLast.domain === site.domain ? gitLast.checkouts : []);
  // Keyed on a string, not the site object every snapshot replaces: rerunning
  // the effect restarts the poll, and a restart reads git at once.
  const gitPollDomain = $derived(showWorktreeTabs ? site.domain : '');
  $effect(() => {
    const domain = gitPollDomain;
    if (!domain) return;
    return pollWhileVisible(() => {
      loadGitStatus(domain)
        .then((checkouts) => (gitLast = { domain, checkouts }))
        .catch(() => {});
    }, 10_000);
  });
  // No branch can also mean a subfolder of a bigger repo, where a nested init
  // would shadow the parent. Keyed on the values that matter, not the site
  // object every list refresh replaces, and re-asked like the tabs' state.
  const repoCheckFor = $derived(site.branch || site.paused ? '' : site.domain);
  const noRepo = $derived(repoCheckFor !== '' && $noRepoBySite[repoCheckFor] === true);
  $effect(() => {
    const domain = repoCheckFor;
    if (!domain) return;
    return pollWhileVisible(() => void refreshNoRepo(domain).catch(() => {}), 10_000);
  });
  // Pull is fast-forward only, so a failure means git refused and its own words say why.
  function refreshGit() {
    const domain = site.domain;
    loadGitStatus(domain)
      .then((checkouts) => (gitLast = { domain, checkouts }))
      .catch(() => {});
  }
  let initingGit = $state(false);
  async function runInitGit() {
    initingGit = true;
    const res = await initGit(site.domain);
    initingGit = false;
    if (!res.ok) {
      openErrorModal(res.error || m.common_requestFailed(), m.sites_initGit());
      return;
    }
    await loadSites();
  }

  const urlEditable = $derived(!site.paused && !activeWorktreeBranch);
  const dnsEnabled = $derived($status.dns?.enabled !== false);
  const tlsToggleable = $derived(urlEditable && dnsEnabled);
  // The picked worktree or instance is shared on its own, so the chips follow it.
  const sharedKey = $derived(shareKey(activeWorktreeBranch, instance));
  const share = $derived(shareState(site, sharedKey));
  const lanURL = $derived(share.lan_share_url ?? '');
  const lanOn = $derived(Boolean(share.lan_port));
  // QR lookup keys off the parent site's primary domain (the only one in the
  // registry); branch carries the share key so the backend can resolve the
  // worktree's or the instance's port.
  const lanQrSrc = $derived(
    apiBase + '/api/lan-qr/' + site.domain + (sharedKey ? '?branch=' + encodeURIComponent(sharedKey) : '')
  );
  const tunnelURL = $derived(share.tunnel_url ?? '');
  const tunnelQrSrc = $derived(
    apiBase + '/api/tunnel-qr/' + site.domain + (sharedKey ? '?branch=' + encodeURIComponent(sharedKey) : '')
  );
  const publicShared = $derived(Boolean(share.public_shared));
  const publicURL = $derived(share.public_share_url ?? '');
  const publicQrSrc = $derived(
    apiBase + '/api/public-qr/' + site.domain + (sharedKey ? '?branch=' + encodeURIComponent(sharedKey) : '')
  );
  let tunnelBusy = $state(false);

  async function startTunnelAuto() {
    if (tunnelBusy) return;
    tunnelBusy = true;
    try {
      const res = await startTunnel(site, '', sharedKey);
      if (!res.ok) openErrorModal(res.error || m.common_requestFailed());
      await loadSites();
    } finally {
      tunnelBusy = false;
    }
  }

  async function stopTunnelNow() {
    await stopTunnel(site, sharedKey);
    await loadSites();
  }

  // A host-proxy site's dev server is its only runtime, and restarting it is the
  // routine fix when it wedges, so it gets a first-class header button rather
  // than an overflow entry. Proxy-only sites have no process lerd can bounce.
  const showDevServerRestart = $derived(
    Boolean(site.host_has_dev_server) && !site.paused && !activeWorktreeBranch
  );

  const useTLS = $derived(Boolean(site.tls));
  const scheme = $derived(useTLS ? 'https://' : 'http://');

  // Without dashboard-control authority, treat the view conservatively as
  // off-host and prefer an active LAN share URL. Authenticated remote
  // dashboards receive authority and intentionally match the local dashboard.
  const remoteView = $derived(!$accessMode.localControl);
  const primaryShare = $derived(remoteView && !lanOn && !site.paused);
  const showLanToggle = $derived(!site.paused && ($accessMode.localControl || lanOn));

  function openTarget() {
    const instanceURL = instance ? siteURL(site, activeDomain) : undefined;
    openSiteInBrowser(site, activeWorktreeBranch, remoteView && lanOn && lanURL ? lanURL : instanceURL);
  }

  async function togglePause() {
    pauseBusy = true;
    try {
      const res = await (site.paused ? resumeSite(site.domain) : pauseSite(site.domain));
      if (!res.ok) notifyLocalFailure('site_pause', site.domain, res.error || m.common_failed());
      await loadSites();
    } finally {
      pauseBusy = false;
    }
  }

  async function restart() {
    restartBusy = true;
    try {
      const res = await restartSite(site.domain);
      if (!res.ok) openErrorModal(m.sites_restartFailed({ error: res.error || '' }));
    } finally {
      restartBusy = false;
    }
  }

  async function flipTLS() {
    if (tlsBusy) return;
    tlsBusy = true;
    try {
      await toggleTLS(site);
      await loadSites();
    } finally {
      tlsBusy = false;
    }
  }

  async function flipLAN() {
    if (lanBusy) return;
    lanBusy = true;
    try {
      await toggleLANShare(site, sharedKey);
      await loadSites();
    } finally {
      lanBusy = false;
    }
  }

  // A branch is its checkout's main instance, so picking it drops any instance.
  function pickWorktree(e: TabEntry) {
    onWorktreeChange(e.isMain ? '' : e.branch);
    onInstanceChange('');
  }

  function onDocClick(ev: MouseEvent) {
    if (!overflowOpen) return;
    if (overflowEl && !overflowEl.contains(ev.target as Node)) overflowOpen = false;
  }
  function onDocKey(ev: KeyboardEvent) {
    if (ev.key === 'Escape' && overflowOpen) {
      overflowOpen = false;
      ev.stopPropagation();
    }
  }
  // Only the host may read the editor choice; a remote session would get a 403.
  $effect(() => {
    if ($accessMode.local) loadEditors();
  });
  async function openEditor() {
    const res = await openInEditor(site.domain, activeWorktreeBranch);
    if (!res.ok) openErrorModal(res.error ?? '');
  }
  onMount(() => {
    document.addEventListener('click', onDocClick, true);
    document.addEventListener('keydown', onDocKey);
  });
  onDestroy(() => {
    document.removeEventListener('click', onDocClick, true);
    document.removeEventListener('keydown', onDocKey);
  });
</script>

{#snippet address()}
  <span class="text-sm text-gray-500 dark:text-gray-400 shrink-0 leading-none">{scheme}</span>
  <span class="text-sm font-semibold text-gray-800 dark:text-gray-100 truncate leading-none">{activeDomain}</span>
  {#if site.url_port}
    <span class="text-sm text-gray-500 dark:text-gray-400 shrink-0 leading-none">:{site.url_port}</span>
  {/if}
{/snippet}

<div class="border-b border-gray-100 dark:border-lerd-border shrink-0 @container flex flex-col">
  {#if showWorktreeTabs}
    <div class="flex items-center page-header">
      <div class="flex items-center gap-1 px-3 py-1 -my-1 overflow-x-auto flex-1 min-w-0">
      {#if !$isDesktop}<BackButton />{/if}
      {#each tabEntries as e (e.isMain ? '__main__' : e.branch)}
        {const isActive = $derived(e.isMain ? activeWorktreeBranch === '' : e.branch === activeWorktreeBranch)}
        {const git = $derived(checkoutFor(gitCheckouts, e))}
        {const withInstances = $derived(isActive && checkoutInstances(site, e.isMain ? '' : e.branch).length > 0)}
        {const branchPicked = $derived(isActive && !(withInstances && instance))}
        <!-- The active tab grows to hold its instances, so its branch keeps the cap. -->
        <div
          class="group flex items-center rounded-lg transition-colors shrink-0 {withInstances ? '' : 'max-w-56'} {isActive
            ? 'bg-white dark:bg-white/10 shadow-sm dark:shadow-none'
            : 'hover:bg-gray-200/60 dark:hover:bg-white/5'}"
        >
          <button
            type="button"
            onclick={() => pickWorktree(e)}
            {@attach tooltip(() => `${e.gitBranch} · ${e.domain}`)}
            aria-pressed={withInstances ? branchPicked : undefined}
            class="flex items-center gap-1.5 pl-3 pr-3 py-2 text-xs min-w-0 {withInstances ? 'max-w-48' : ''} {branchPicked
              ? 'text-gray-800 dark:text-gray-100 font-medium'
              : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'}"
          >
            {#if e.isMain}
              <svg
                class="w-3.5 h-3.5 shrink-0 {branchPicked ? 'text-lerd-red' : 'text-gray-500 dark:text-gray-400'}"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
                viewBox="0 0 24 24"
                aria-label={m.sites_ariaMain()}
              >
                <path d="M6 3v12M15 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M18 9a9 9 0 0 1-9 9" />
              </svg>
            {:else}
              <svg
                class="w-3.5 h-3.5 shrink-0 {branchPicked ? 'text-lerd-red' : 'text-violet-400'}"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
                viewBox="0 0 24 24"
              >
                <path d="M6 3v12M15 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M18 9a9 9 0 0 1-9 9" />
              </svg>
            {/if}
            <span class="font-mono truncate leading-none" {@attach marquee()}><span>{e.branch}</span></span>
            {#if git}<GitStatusBadge status={git} />{/if}
          </button>
          {#if !e.isMain}
            <button
              type="button"
              onclick={(ev) => {
                ev.stopPropagation();
                openWorktreeRemoveModal(site, e.branch);
              }}
              {@attach tooltip(() => m.common_remove() + ' ' + e.branch)}
              aria-label={m.common_remove() + ' ' + e.branch}
              class="shrink-0 mr-1 w-4 h-4 flex items-center justify-center rounded-sm text-gray-400 hover:text-red-500 hover:bg-gray-100 dark:hover:bg-white/10 transition-colors"
            >
              <svg class="w-3 h-3" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
                <path d="M6 18L18 6M6 6l12 12" />
              </svg>
            </button>
          {:else if $accessMode.localControl}
            <button
              type="button"
              onclick={(ev) => {
                ev.stopPropagation();
                openBranchSwitchModal(site);
              }}
              {@attach tooltip(() => m.sites_switchBranch())}
              aria-label={m.sites_switchBranch()}
              class="shrink-0 mr-1 w-4 h-4 flex items-center justify-center rounded-sm text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/10 transition-colors"
            >
              <svg class="w-3 h-3" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
                <path d="M8 9l4-4 4 4M16 15l-4 4-4-4" />
              </svg>
            </button>
          {/if}
          {#if withInstances}
            <InstanceTabs
              {site}
              active={instance}
              branch={e.isMain ? '' : e.branch}
              onpick={onInstanceChange}
            />
          {/if}
        </div>
      {/each}
      {#if !site.paused && site.branch}
        <button
          type="button"
          onclick={() => openWorktreeAddModal(site)}
          class="ml-1 w-6 h-6 flex items-center justify-center rounded-md text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors shrink-0"
          {@attach tooltip(() => m.worktreeMgr_add())}
          aria-label={m.worktreeMgr_add()}
        >
          <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4" />
          </svg>
        </button>
      {/if}
      </div>
      {#if activeEntry}
        {const git = $derived(checkoutFor(gitCheckouts, activeEntry))}
        {const syncs = $derived(git?.upstream || git?.publishable)}
        {#if git && (syncs || gitDirty(git)) && $accessMode.localControl}
          <div class="shrink-0 mr-3 flex items-center gap-0.5">
            {#if gitDirty(git)}
              <GitChangesButton domain={site.domain} path={git.path} branchLabel={activeEntry.branch} />
            {/if}
            {#if syncs}
              <GitSync
                domain={site.domain}
                branch={activeEntry.isMain ? '' : activeEntry.branch}
                branchLabel={activeEntry.branch}
                path={git.path}
                status={git}
                onDone={refreshGit}
              />
            {/if}
          </div>
        {/if}
      {/if}
    </div>
  {:else if !site.paused && (noRepo || mainInstances.length > 0)}
    <!-- Without git there are no checkout tabs, but the instances still need a picker. -->
    <div class="flex items-center page-header">
      <div class="flex items-center gap-1 px-3 py-1 -my-1 overflow-x-auto flex-1 min-w-0">
        {#if noRepo}
          <button
            type="button"
            onclick={runInitGit}
            disabled={initingGit}
            {@attach tooltip(() => m.sites_initGitHint())}
            class="flex items-center gap-1.5 px-3 py-2 text-xs rounded-lg bg-white dark:bg-white/10 shadow-sm dark:shadow-none text-gray-800 dark:text-gray-100 font-medium opacity-60 hover:opacity-100 transition-opacity disabled:opacity-40"
          >
            <svg class="w-3.5 h-3.5 shrink-0 text-lerd-red" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
              <path d="M6 3v12M15 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M18 9a9 9 0 0 1-9 9" />
            </svg>
            <span>{m.sites_initGit()}</span>
          </button>
        {/if}
        {#if mainInstances.length > 0}
          <InstanceTabs
            {site}
            active={instance}
            main={site.name}
            divider={noRepo}
            onpick={onInstanceChange}
          />
        {/if}
      </div>
    </div>
  {:else if $sidePanelHidden && $isDesktop}
    <!-- The list's restore button pins to this strip; without it it would cover the address row. -->
    <div class="page-header"></div>
  {/if}

  <div class="p-3 flex items-center gap-3">
    {#if !$isDesktop && !showWorktreeTabs}<BackButton />{/if}
    <div
      class="group flex-1 min-w-0 flex items-center gap-2 h-8 pl-3 pr-2 rounded-full border bg-gray-50 dark:bg-white/[0.03] transition-colors {site.paused
        ? 'border-gray-200 dark:border-lerd-border opacity-70'
        : 'border-gray-200 dark:border-lerd-border hover:bg-white dark:hover:bg-white/[0.06] hover:border-gray-300 dark:hover:border-gray-600 focus-within:bg-white focus-within:border-lerd-red/40'}"
    >
      {#if tlsToggleable}
        <button
          type="button"
          onclick={flipTLS}
          disabled={tlsBusy}
          aria-label={site.tls ? m.sites_controls_httpsToggle_on() : m.sites_controls_httpsToggle_off()}
          {@attach tooltip(() => site.tls ? m.sites_controls_httpsToggle_on() : m.sites_controls_httpsToggle_off())}
          class="shrink-0 -ml-1 p-1 rounded-sm transition-colors disabled:opacity-50 {site.tls
            ? 'text-emerald-500 hover:text-emerald-600 hover:bg-emerald-50 dark:hover:bg-emerald-900/20'
            : 'text-gray-500 dark:text-gray-400 hover:text-gray-600 dark:hover:text-gray-300 hover:bg-gray-100 dark:hover:bg-white/5'}"
        >
          {#if tlsBusy}
            <svg class="animate-spin w-3.5 h-3.5" fill="none" viewBox="0 0 24 24">
              <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
              <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8H4z" />
            </svg>
          {:else if site.tls}
            <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M12 15v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2zm10-10V7a4 4 0 00-8 0v4h8z"
              />
            </svg>
          {:else}
            <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M8 11V7a4 4 0 118 0m-4 8v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2z"
              />
            </svg>
          {/if}
        </button>
      {:else if useTLS}
        <span class="shrink-0 -ml-1 p-1 inline-flex items-center text-emerald-500" aria-label={m.sites_tls_on()}>
          <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M12 15v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2zm10-10V7a4 4 0 00-8 0v4h8z"
            />
          </svg>
        </span>
      {:else if !dnsEnabled}
        <span
          class="shrink-0 -ml-1 p-1 inline-flex items-center text-gray-500 dark:text-gray-400"
          title={m.sites_controls_httpsUnavailable()}
          aria-label={m.sites_controls_httpsUnavailable()}
        >
          <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M12 15v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2zm10-10V7a4 4 0 00-8 0v4h8z"
            />
          </svg>
        </span>
      {:else}
        <span class="shrink-0 -ml-1 p-1 inline-flex items-center text-gray-500 dark:text-gray-400" aria-label={m.sites_tls_off()}>
          <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M8 11V7a4 4 0 118 0m-4 8v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2z"
            />
          </svg>
        </span>
      {/if}

      {#if site.has_favicon}
        <img
          src={apiBase + '/api/sites/' + site.domain + '/favicon'}
          class="w-4 h-4 shrink-0 rounded-xs object-contain"
          loading="lazy"
          alt=""
        />
      {:else}
        <svg
          class="w-4 h-4 shrink-0 text-gray-500 dark:text-gray-400"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M21 12a9 9 0 11-18 0 9 9 0 0118 0zM3.6 9h16.8M3.6 15h16.8M12 3a17 17 0 010 18M12 3a17 17 0 000 18"
          />
        </svg>
      {/if}

      {#if urlEditable}
        <button
          type="button"
          onclick={() => openDomainModal(site)}
          {@attach tooltip(() => m.sites_manageDomains())}
          aria-label={m.sites_manageDomains()}
          class="flex items-center min-w-0 flex-1 font-mono cursor-text text-left pt-1.5"
        >
          {@render address()}
        </button>
      {:else}
        <span title={siteURL(site, activeDomain)} class="flex items-baseline min-w-0 flex-1 font-mono pt-1.5">
          {@render address()}
        </span>
      {/if}

      <DomainMorePill {site} />

      <span class="flex items-center gap-1.5 shrink-0">
        {#if activeFrameworkLabel}
          <!-- A worktree reports its own framework_label but never a framework
               name of its own, so the mark and the tone come from the site. -->
          {const framework = $derived(site.framework)}
          <span
            class="@2xl:hidden inline-flex w-4 h-4"
            role="img"
            aria-label={activeFrameworkLabel}
            {@attach tooltip(() => activeFrameworkLabel)}><FrameworkMark name={framework} /></span
          >
          <span class="hidden @2xl:inline-flex">
            <Badge tone="framework" brand={framework ? $frameworkMarks[framework]?.color : undefined}>
              <FrameworkMark name={framework} tint={false} />
              {activeFrameworkLabel}
            </Badge>
          </span>
        {/if}
        {#if site.runtime === 'frankenphp'}
          <Badge tone="frankenphp" title={m.sites_badges_frankenphpTip()}>
            {m.sites_badges_frankenphp()}{#if site.runtime_worker}
              · {m.sites_badges_frankenphpWorker()}{/if}
          </Badge>
        {/if}
        {#if lanOn && lanURL}
          <span class="hidden @md:inline-flex items-center gap-1 text-[10px] text-teal-600 dark:text-teal-400">
            <Icon name="wifi" class="w-3 h-3 shrink-0" />
            <ShareLink url={lanURL} qrSrc={lanQrSrc} />
          </span>
        {/if}
        {#if tunnelURL}
          <span class="hidden @md:inline-flex items-center gap-1 text-[10px] text-violet-600 dark:text-violet-400">
            <Icon name="globe" class="w-3 h-3 shrink-0" />
            <ShareLink url={tunnelURL} qrSrc={tunnelQrSrc} />
          </span>
        {/if}
        {#if publicShared && publicURL}
          <span class="hidden @md:inline-flex items-center gap-1 text-[10px] text-sky-600 dark:text-sky-400">
            <Icon name="globe" class="w-3 h-3 shrink-0" />
            <ShareLink url={publicURL} qrSrc={publicQrSrc} />
          </span>
        {/if}
        {#if site.paused}
          <span class="inline-flex items-center gap-1 text-[11px] text-amber-600 dark:text-amber-400 font-medium">
            <svg class="w-3 h-3" fill="currentColor" viewBox="0 0 24 24">
              <path d="M6 5h4v14H6zM14 5h4v14h-4z" />
            </svg>
            {m.sites_paused().toLowerCase()}
          </span>
        {/if}
      </span>

      {#if !site.paused}
        <button
          type="button"
          onclick={onOpenNginx}
          aria-label={m.sites_nginx_editTitle()}
          {@attach tooltip(() => m.sites_nginx_editTitle())}
          class="shrink-0 -mr-1 p-1 rounded-sm text-gray-500 dark:text-gray-400 hover:text-gray-600 dark:hover:text-gray-300 hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
        >
          <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
            <line x1="3" y1="8" x2="21" y2="8" />
            <line x1="3" y1="16" x2="21" y2="16" />
            <line x1="9" y1="6" x2="9" y2="10" />
            <line x1="15" y1="14" x2="15" y2="18" />
          </svg>
        </button>
      {/if}
    </div>

    <div class="flex items-center shrink-0">
      {#if primaryShare}
        <ShareMenu
          {site}
          {activeWorktreeBranch}
          {instance}
          {lanOn}
          {lanBusy}
          lanUrl={lanURL}
          onToggleLan={flipLAN}
          visibleClass="flex"
        />
      {:else}
        <button
          type="button"
          onclick={openTarget}
          aria-label={m.common_open()}
          {@attach tooltip(() => m.common_open() + ' — ' + (remoteView && lanOn && lanURL ? lanURL : activeDomain))}
          class="w-8 h-8 flex items-center justify-center rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
        >
          <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M10 6H6a2 2 0 00-2 2v10a2 2 0 002 2h10a2 2 0 002-2v-4M14 4h6m0 0v6m0-6L10 14"
            />
          </svg>
        </button>
      {/if}

      {#if showDevServerRestart}
        <button
          type="button"
          onclick={restart}
          disabled={restartBusy}
          aria-label={m.sites_restartDevServer()}
          {@attach tooltip(() => m.sites_restartDevServer())}
          class="w-8 h-8 flex items-center justify-center rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors disabled:opacity-50"
        >
          <Icon name={restartBusy ? 'spinner' : 'refresh'} class="w-4 h-4 {restartBusy ? 'animate-spin' : ''}" />
        </button>
      {/if}

      {#if !activeWorktreeBranch}
        <button
          type="button"
          onclick={() => openGroupModal(site)}
          aria-label={m.group_manage()}
          {@attach tooltip(() => site.group ? 'Manage group' : 'Group with another site')}
          class="hidden @2xl:flex w-8 h-8 items-center justify-center rounded-md transition-colors hover:bg-gray-100 dark:hover:bg-white/5 {site.group
            ? 'text-lerd-red'
            : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red'}"
        >
          <Icon name="group" class="w-4 h-4" />
        </button>
      {/if}

      {#if showLanToggle}
        <ShareMenu
          {site}
          {activeWorktreeBranch}
          {instance}
          {lanOn}
          {lanBusy}
          lanUrl={lanURL}
          onToggleLan={flipLAN}
          visibleClass="hidden @2xl:flex"
        />
      {/if}

      <!-- These switches sit in the site list's header; with the list hidden they come here, beside Xdebug. -->
      {#if $sidePanelHidden && $isDesktop && $accessMode.localControl}
        <div class="hidden @md:flex items-center">
          <span class="w-8 h-8 flex items-center justify-center"><DumpBridgeToggle /></span>
          <span class="w-8 h-8 flex items-center justify-center"><ProfilerToggle /></span>
        </div>
      {/if}

      {#if showXdebug && !site.paused}
        <button
          type="button"
          onclick={toggleXdebug}
          disabled={xdebugBusy}
          aria-label={m.sites_badges_xdebug()}
          aria-pressed={xdebugEnabled}
          {@attach tooltip(() => xdebugEnabled ? m.sites_badges_xdebugOn({ mode: xdebugMode }) : m.sites_badges_xdebugDisabled())}
          class="hidden @md:flex w-8 h-8 items-center justify-center rounded-md transition-colors disabled:opacity-50 {xdebugEnabled
            ? 'text-emerald-500 dark:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-900/20'
            : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5'}"
        >
          {#if xdebugBusy}
            <svg class="animate-spin w-4 h-4" fill="none" viewBox="0 0 24 24">
              <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
              <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8H4z" />
            </svg>
          {:else}
            <svg class="w-4 h-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
              <path d="m8 2 1.88 1.88M14.12 3.88 16 2M9 7.13v-1a3.003 3.003 0 1 1 6 0v1" />
              <path d="M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6zM12 20v-9" />
              <path d="M6.53 9C4.6 8.8 3 7.1 3 5M6 13H2M3 21c0-2.1 1.7-3.9 3.8-4M20.97 5c0 2.1-1.6 3.8-3.5 4M22 13h-4M17.2 17c2.1.1 3.8 1.9 3.8 4" />
            </svg>
          {/if}
        </button>
      {/if}

      <!-- Pages carry the script only while debug capture is on, and FrankenPHP
           sites are not covered yet. -->
      {#if $accessMode.localControl && $debugCaptureEnabled && !site.paused && site.runtime !== 'frankenphp'}
        <BrowserLogsSiteToggle site={site.name ?? site.domain} class="hidden @md:flex" />
      {/if}
      {#if $accessMode.localControl && !site.paused && site.runtime !== 'frankenphp'}
        <PagePluginsMenu site={site.name ?? site.domain} class="hidden @md:flex" />
      {/if}

      {#if $accessMode.local && $editors.global}
        <button
          type="button"
          onclick={() => openEditor()}
          aria-label={m.sites_openInEditor()}
          {@attach tooltip(() => m.sites_openInEditor())}
          class="hidden @md:flex w-8 h-8 items-center justify-center rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
        >
          <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10 20l4-16m4 4l4 4-4 4M6 16l-4-4 4-4" />
          </svg>
        </button>
      {/if}

      {#if $accessMode.localControl}
        <button
          type="button"
          onclick={() => openTerminal(site.domain, activeWorktreeBranch)}
          aria-label={m.common_terminal()}
          {@attach tooltip(() => m.sites_openInTerminal())}
          class="hidden @md:flex w-8 h-8 items-center justify-center rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
        >
          <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"
            />
          </svg>
        </button>
      {/if}

      <!-- Pinning lives in the overflow menu; only a pinned site earns a switch here. -->
      {#if $idleEnabled && site.pinned && !site.paused && !activeWorktreeBranch}
        <button
          type="button"
          onclick={togglePin}
          disabled={pinBusy}
          aria-label={m.sites_unpin()}
          aria-pressed="true"
          {@attach tooltip(() => m.sites_pinned())}
          class="w-8 h-8 flex items-center justify-center rounded-md transition-colors disabled:opacity-50 text-emerald-500 dark:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-900/20"
        ><CoffeeMark class="w-4 h-4" /></button>
      {/if}

      <div class="relative" bind:this={overflowEl}>
        <button
          type="button"
          onclick={() => (overflowOpen = !overflowOpen)}
          aria-label={m.common_moreActions()}
          aria-haspopup="menu"
          aria-expanded={overflowOpen}
          {@attach tooltip(() => m.common_moreActions())}
          class="w-8 h-8 flex items-center justify-center rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
        >
          <svg class="w-4 h-4" fill="currentColor" viewBox="0 0 24 24">
            <path d="M12 6a2 2 0 100-4 2 2 0 000 4zm0 8a2 2 0 100-4 2 2 0 000 4zm0 8a2 2 0 100-4 2 2 0 000 4z" />
          </svg>
        </button>
        {#if overflowOpen}
          <div
            role="menu"
            class="absolute right-0 top-full mt-1 min-w-[12rem] rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-bg shadow-lg z-30 py-1"
          >
            <!-- Only offered when there is a container behind the site: under the
                 native runtime a plain FPM site is a host process, and the
                 restart used to reach for an image nothing had built. -->
            {#if !site.paused && !site.host_proxy && (site.uses_php || site.custom_container) && fpmContainer(site) !== ''}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  restart();
                }}
                disabled={restartBusy}
                class="w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50"
              >
                <svg class="w-3.5 h-3.5 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
                  />
                </svg>
                {restartBusy ? '...' : m.sites_restartContainer()}
              </button>
            {/if}
            {#if $idleEnabled && !site.paused && !activeWorktreeBranch}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  togglePin();
                }}
                disabled={pinBusy}
                class="w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50 {site.pinned
                  ? 'text-amber-600 dark:text-amber-400'
                  : 'text-gray-700 dark:text-gray-200'}"
              >
                <CoffeeMark class="w-3.5 h-3.5 shrink-0" />
                {pinBusy ? '...' : site.pinned ? m.sites_unpin() : m.sites_pin()}
              </button>
            {/if}
            {#if !activeWorktreeBranch}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  togglePause();
                }}
                disabled={pauseBusy}
                class="w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50 {site.paused
                  ? 'text-emerald-600 dark:text-emerald-400'
                  : 'text-amber-600 dark:text-amber-400'}"
              >
                {#if site.paused}
                  <svg class="w-3.5 h-3.5 shrink-0" fill="currentColor" viewBox="0 0 24 24"><path d="M6 4.5v15l13-7.5z" /></svg>
                {:else}
                  <svg class="w-3.5 h-3.5 shrink-0" fill="currentColor" viewBox="0 0 24 24"><path d="M6.5 4.5h4v15h-4zM13.5 4.5h4v15h-4z" /></svg>
                {/if}
                {pauseBusy ? '...' : site.paused ? m.sites_resume() : m.sites_pause()}
              </button>
            {/if}
            {#if $accessMode.localControl}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  openTerminal(site.domain, activeWorktreeBranch);
                }}
                class="@md:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors"
              >
                <svg class="w-3.5 h-3.5 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"
                  />
                </svg>
                {m.common_terminal()}
              </button>
            {/if}
            {#if !site.paused && !activeWorktreeBranch}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  openDomainModal(site);
                }}
                class="@md:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors"
              >
                <svg class="w-3.5 h-3.5 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M15.232 5.232l3.536 3.536m-2.036-5.036a2.5 2.5 0 113.536 3.536L6.5 21.036H3v-3.572L16.732 3.732z"
                  />
                </svg>
                {m.sites_manageDomains()}
              </button>
            {/if}
            {#if !activeWorktreeBranch}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  openGroupModal(site);
                }}
                class="@2xl:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 transition-colors hover:bg-gray-50 dark:hover:bg-white/5 {site.group
                  ? 'text-lerd-red'
                  : 'text-gray-700 dark:text-gray-200'}"
              >
                <Icon name="group" class="w-3.5 h-3.5 shrink-0" />
                {site.group ? 'Manage group' : 'Group with another site'}
              </button>
            {/if}
            {#if showLanToggle}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  flipLAN();
                }}
                disabled={lanBusy}
                class="@2xl:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50 {lanOn ? 'text-teal-600 dark:text-teal-400' : 'text-gray-700 dark:text-gray-200'}"
              >
                <Icon name="wifi" class="w-3.5 h-3.5 shrink-0" />
                {lanOn ? m.sites_controls_lanToggle_on() : m.sites_controls_lanToggle_off()}
              </button>
            {/if}
            {#if !site.paused}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  if (tunnelURL) stopTunnelNow();
                  else startTunnelAuto();
                }}
                disabled={tunnelBusy}
                class="@2xl:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50 {tunnelURL ? 'text-violet-600 dark:text-violet-400' : 'text-gray-700 dark:text-gray-200'}"
              >
                <Icon name="globe" class="w-3.5 h-3.5 shrink-0" />
                {tunnelBusy ? '...' : tunnelURL ? m.share_stopTunnel() : m.share_viaTunnel()}
              </button>
            {/if}
            {#if showXdebug && !site.paused}
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  overflowOpen = false;
                  toggleXdebug();
                }}
                disabled={xdebugBusy}
                class="@md:hidden w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors disabled:opacity-50 {xdebugEnabled ? 'text-emerald-600 dark:text-emerald-400' : 'text-gray-700 dark:text-gray-200'}"
              >
                <svg class="w-3.5 h-3.5 shrink-0" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" viewBox="0 0 24 24">
                  <path d="m8 2 1.88 1.88M14.12 3.88 16 2M9 7.13v-1a3.003 3.003 0 1 1 6 0v1" />
                  <path d="M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6zM12 20v-9" />
                  <path d="M6.53 9C4.6 8.8 3 7.1 3 5M6 13H2M3 21c0-2.1 1.7-3.9 3.8-4M20.97 5c0 2.1-1.6 3.8-3.5 4M22 13h-4M17.2 17c2.1.1 3.8 1.9 3.8 4" />
                </svg>
                {xdebugEnabled ? m.sites_badges_xdebugOn({ mode: xdebugMode }) : m.sites_badges_xdebugDisabled()}
              </button>
            {/if}
            <!-- A group secondary shows its main's workspace and moves with it, so it
                 has nothing of its own to pick. -->
            {#if $accessMode.localControl && !activeWorktreeBranch && !site.group_subdomain}
              <div class="border-t border-gray-100 dark:border-lerd-border my-1 py-1">
                <p class="px-3 pt-0.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-gray-400">{m.workspaces_pickerLabel()}</p>
                <WorkspaceMenuItems {site} onDone={() => (overflowOpen = false)} />
              </div>
            {/if}
            {#if !site.paused || !activeWorktreeBranch}
              <div class="my-1 border-t border-gray-100 dark:border-lerd-border"></div>
            {/if}
            <button
              type="button"
              role="menuitem"
              onclick={() => {
                overflowOpen = false;
                openSiteUnlinkModal({ domain: site.domain });
              }}
              class="w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-900/20 transition-colors"
            >
              <svg class="w-3.5 h-3.5 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                <path
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  stroke-width="2"
                  d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"
                />
              </svg>
              {m.sites_unlink()}
            </button>
          </div>
        {/if}
      </div>
    </div>
  </div>

  {#if lanOn && lanURL}
    <div class="@md:hidden px-3 pb-2 flex items-center gap-1.5 text-[11px] text-teal-600 dark:text-teal-400 min-w-0">
      <Icon name="wifi" class="w-3 h-3 shrink-0" />
      <ShareLink url={lanURL} qrSrc={lanQrSrc} />
    </div>
  {/if}

  {#if tunnelURL}
    <div class="@md:hidden px-3 pb-2 flex items-center gap-1.5 text-[11px] text-violet-600 dark:text-violet-400 min-w-0">
      <Icon name="globe" class="w-3 h-3 shrink-0" />
      <ShareLink url={tunnelURL} qrSrc={tunnelQrSrc} />
    </div>
  {/if}

  {#if publicShared && publicURL}
    <div class="@md:hidden px-3 pb-2 flex items-center gap-1.5 text-[11px] text-sky-600 dark:text-sky-400 min-w-0">
      <Icon name="globe" class="w-3 h-3 shrink-0" />
      <ShareLink url={publicURL} qrSrc={publicQrSrc} />
    </div>
  {/if}

  {#snippet pathLabel()}
    {#if $accessMode.localControl}
      <button
        type="button"
        onclick={() => openFolder(activePath)}
        {@attach tooltip(() => m.sites_openFolder())}
        class="font-mono leading-none truncate hover:text-lerd-red transition-colors"
      >{activePathLabel}</button>
    {:else}
      <span class="font-mono leading-none truncate" title={activePath}>{activePathLabel}</span>
    {/if}
  {/snippet}

  {#if activePath && !tabs}
    <div class="px-3 pb-2 flex items-center text-[11px] text-gray-500 dark:text-gray-400 min-w-0">
      {@render pathLabel()}
    </div>
  {/if}

  {#if tabs}
    <div class="px-3 flex items-end justify-between gap-4 -mb-px pt-1">
      <div {@attach tablist} role="tablist" class="flex items-end gap-4 min-w-0 overflow-x-auto">{@render tabs()}</div>
      {#if activePath}
        <div class="self-center min-w-0 max-w-[50%] flex items-center text-[11px] leading-none text-gray-500 dark:text-gray-400">
          {@render pathLabel()}
        </div>
      {/if}
    </div>
  {/if}
</div>
