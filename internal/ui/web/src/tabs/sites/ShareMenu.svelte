<script lang="ts">
  import {
    type Site,
    type ShareToolsInfo,
    loadShareTools,
    loadSites,
    saveShareDomain,
    saveShareNgrok,
    saveShareToolOptions,
    type ShareToolStatus,
    startTunnel,
    stopTunnel
  } from '$stores/sites';
  import Icon from '$components/Icon.svelte';
  import ShareDomainModal from './ShareDomainModal.svelte';
  import ShareTokenModal from './ShareTokenModal.svelte';
  import ShareToolCog from './ShareToolCog.svelte';
  import ShareToolOptionsModal from './ShareToolOptionsModal.svelte';
  import PublicBaseModal from './PublicBaseModal.svelte';
  import { togglePublicShare, savePublicBase } from '$stores/sites';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    site: Site;
    activeWorktreeBranch?: string;
    lanOn: boolean;
    lanBusy: boolean;
    lanUrl?: string;
    onToggleLan: () => void;
    // Visibility classes for the trigger, so the header can keep its
    // responsive slots ("flex" for the remote primary, "hidden @md:flex"
    // for the regular toggle).
    visibleClass?: string;
  }
  let {
    site,
    activeWorktreeBranch = '',
    lanOn,
    lanBusy,
    lanUrl = '',
    onToggleLan,
    visibleClass = 'flex'
  }: Props = $props();

  const MENU_WIDTH = 264;
  let open = $state(false);
  let menuX = $state(0);
  let menuY = $state(0);
  let btnEl: HTMLButtonElement | null = $state(null);
  let closeTimer: ReturnType<typeof setTimeout> | undefined;

  let toolsInfo: ShareToolsInfo | null = $state(null);
  let toolsLoading = $state(false);
  let tunnelBusy = $state(false);
  let startingLabel = $state('');
  let tunnelError = $state('');
  let errorTool = $state('');
  let cancelRequested = false;

  // A worktree is served on its own subdomain and tunnels it separately, so
  // the section reads and acts on the active branch's tunnel, not the site's.
  const activeWorktree = $derived(
    activeWorktreeBranch
      ? (site.worktrees || []).find((w) => w.branch === activeWorktreeBranch)
      : undefined
  );
  const tunnelUrl = $derived(
    (activeWorktreeBranch ? activeWorktree?.tunnel_url : site.tunnel_url) ?? ''
  );
  const tunnelTool = $derived(
    (activeWorktreeBranch ? activeWorktree?.tunnel_tool : site.tunnel_tool) ?? ''
  );
  const tunnelOn = $derived(Boolean(tunnelUrl));
  const tunnelExternal = $derived(
    Boolean(activeWorktreeBranch ? activeWorktree?.tunnel_external : site.tunnel_external)
  );
  const autoTool = $derived(toolsInfo?.tools.find((t) => t.name === toolsInfo?.auto));

  // The label a Cloudflare named tunnel serves the site on, mirroring the
  // hostname the backend composes: the site's own domain without the TLD, so
  // it follows the domain the user picked rather than the project folder.
  const hostLabel = $derived(
    labelFor((activeWorktreeBranch ? activeWorktree?.domain : site.domain) || site.domain)
  );

  function labelFor(domain: string): string {
    const parts = domain.toLowerCase().split('.').filter(Boolean);
    return (parts.length > 1 ? parts.slice(0, -1) : parts).join('-');
  }

  function toolLabel(name: string): string {
    return toolsInfo?.tools.find((t) => t.name === name)?.label || name;
  }

  function installHint(tool: { binary: string; install_url?: string }): string {
    if (tool.binary === 'ssh') return m.share_needsSsh();
    if (!tool.install_url) return m.share_notInstalled();
    return m.share_notInstalled() + ' · ' + new URL(tool.install_url).host;
  }

  function openMenu() {
    clearTimeout(closeTimer);
    if (!open) {
      open = true;
      // Refetch on every open so a tool installed mid-session shows up;
      // stale data stays rendered while the refresh is in flight.
      if (!toolsLoading) {
        toolsLoading = !toolsInfo;
        loadShareTools()
          .then((info) => (toolsInfo = info))
          .catch(() => {})
          .finally(() => (toolsLoading = false));
      }
    }
    if (btnEl) {
      const r = btnEl.getBoundingClientRect();
      menuX = Math.max(8, Math.min(r.right - MENU_WIDTH, window.innerWidth - MENU_WIDTH - 8));
      menuY = r.bottom + 6;
    }
  }

  function scheduleClose() {
    clearTimeout(closeTimer);
    closeTimer = setTimeout(() => (open = false), 250);
  }

  function closeNow() {
    clearTimeout(closeTimer);
    open = false;
  }

  // The hover grace is for a pointer crossing the gap to the menu; focus that
  // has moved elsewhere is not coming back, so the menu goes at once.
  function onFocusOut(e: FocusEvent) {
    const root = e.currentTarget as HTMLElement;
    if (e.relatedTarget instanceof Node && !root.contains(e.relatedTarget)) closeNow();
    else scheduleClose();
  }

  function onKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') closeNow();
  }

  // Cloudflare is the only tool that can serve a site on your own domain, so
  // picking it asks for one first, until the answer has been remembered.
  const CLOUDFLARE = 'cloudflare';
  let domainModal = $state<'start' | 'configure' | ''>('');
  let domainError = $state('');
  let domainBusy = $state(false);

  // ngrok is the only tool with a published image, so a token makes it usable
  // on a machine that never installed it.
  const NGROK = 'ngrok';
  let tokenModal = $state(false);
  let tokenError = $state('');
  let tokenBusy = $state(false);

  // A plugin's tool brings its own settings, drawn from what it declares.
  let optionsTool = $state<ShareToolStatus | null>(null);
  let optionsError = $state('');
  let optionsBusy = $state(false);

  async function submitOptions(changes: Record<string, string>) {
    if (!optionsTool) return;
    optionsBusy = true;
    optionsError = '';
    try {
      const res = await saveShareToolOptions(optionsTool.name, changes);
      if (!res.ok) {
        optionsError = res.error || m.common_requestFailed();
        return;
      }
      toolsInfo = await loadShareTools().catch(() => toolsInfo);
      optionsTool = null;
    } finally {
      optionsBusy = false;
    }
  }

  async function submitToken(p: { token?: string; args?: string }) {
    tokenBusy = true;
    tokenError = '';
    try {
      const res = await saveShareNgrok(p);
      if (!res.ok) {
        tokenError = res.error || m.common_requestFailed();
        return;
      }
      toolsInfo = await loadShareTools().catch(() => toolsInfo);
      tokenModal = false;
    } finally {
      tokenBusy = false;
    }
  }

  function pickTool(tool: string, label: string) {
    if (tool === CLOUDFLARE && !toolsInfo?.base_domain_answered) {
      startingLabel = label;
      domainError = '';
      domainModal = 'start';
      return;
    }
    startTool(tool, label);
  }

  async function submitDomain(domain: string, remember: boolean) {
    const starting = domainModal === 'start';
    domainBusy = true;
    domainError = '';
    try {
      const res = await saveShareDomain(domain, remember);
      if (!res.ok) {
        domainError = res.error || m.common_requestFailed();
        return;
      }
      toolsInfo = await loadShareTools().catch(() => toolsInfo);
      domainModal = '';
      if (starting) await startTool(CLOUDFLARE, startingLabel, domain);
    } finally {
      domainBusy = false;
    }
  }

  async function startTool(tool: string, label: string, domain: string = '') {
    if (tunnelBusy) return;
    tunnelBusy = true;
    startingLabel = label;
    tunnelError = '';
    cancelRequested = false;
    try {
      const res = await startTunnel(site, tool, activeWorktreeBranch, domain);
      if (!res.ok && !cancelRequested) {
        tunnelError = res.error || m.common_requestFailed();
        errorTool = label;
      }
      await loadSites();
    } finally {
      tunnelBusy = false;
    }
  }

  async function cancelStart() {
    cancelRequested = true;
    await stopTunnel(site, activeWorktreeBranch);
  }

  let stopBusy = $state(false);

  async function stopT() {
    if (stopBusy) return;
    stopBusy = true;
    try {
      await stopTunnel(site, activeWorktreeBranch);
      await loadSites();
    } finally {
      stopBusy = false;
    }
  }

  // The button acts on the state it shows: a globe stops whichever public
  // exposure is live (a tunnel, or the reverse-proxy share), a wifi icon
  // toggles the LAN share. A share in flight owns the button, otherwise a
  // click would start a second share next to the one still opening.
  function onButtonClick() {
    if (shareBusy) return;
    if (tunnelOn) stopT();
    else if (publicShared) togglePublic();
    else onToggleLan();
  }

  // Public (reverse-proxy) share: lerd serves the site on a stable port and the
  // user points their own proxy at "<site>.<base>" -> that port. Runtime share,
  // start/stop, per site and per active worktree.
  const publicBase = $derived(toolsInfo?.public_base_domain ?? '');
  const publicShared = $derived(
    Boolean(activeWorktreeBranch ? activeWorktree?.public_shared : site.public_shared)
  );
  const publicUrl = $derived(
    (activeWorktreeBranch ? activeWorktree?.public_share_url : site.public_share_url) ?? ''
  );
  let publicBusy = $state(false);
  // A site is shared one way at a time. Each section can still stop its own
  // share, but starting one is blocked while any other is live or opening.
  const shareBusy = $derived(lanBusy || tunnelBusy || stopBusy || publicBusy);
  const lanBlocked = $derived(tunnelOn || tunnelBusy || publicShared || publicBusy);
  const publicBlocked = $derived(tunnelOn || tunnelBusy || lanOn || lanBusy);
  const tunnelBlocked = $derived(publicShared || publicBusy || lanOn || lanBusy);
  let baseModal = $state(false);
  let baseError = $state('');
  let baseBusy = $state(false);

  async function togglePublic() {
    if (publicBusy) return;
    publicBusy = true;
    try {
      await togglePublicShare(site, activeWorktreeBranch);
      await loadSites();
    } finally {
      publicBusy = false;
    }
  }
  async function saveBase(base: string) {
    baseBusy = true;
    baseError = '';
    try {
      const res = await savePublicBase(base);
      if (!res.ok) {
        baseError = res.error || m.common_requestFailed();
        return;
      }
      toolsInfo = await loadShareTools().catch(() => toolsInfo);
      await loadSites();
      baseModal = false;
    } finally {
      baseBusy = false;
    }
  }

  const itemClass =
    'w-full px-3 py-1.5 text-xs text-left flex items-center gap-2 transition-colors';
  const itemIdle =
    'text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-white/5';
</script>

<svelte:window onkeydown={onKeydown} />

<div
  class="relative"
  role="none"
  onmouseenter={openMenu}
  onmouseleave={scheduleClose}
  onfocusin={openMenu}
  onfocusout={onFocusOut}
>
  <button
    bind:this={btnEl}
    type="button"
    onclick={onButtonClick}
    aria-disabled={shareBusy}
    aria-label={tunnelOn
      ? m.share_stopTunnel()
      : publicShared
        ? m.publicShare_stop()
        : lanOn
          ? m.sites_controls_lanToggle_on()
          : m.sites_controls_lanToggle_off()}
    aria-haspopup="menu"
    aria-expanded={open}
    class="{visibleClass} w-8 h-8 items-center justify-center rounded-md transition-colors {tunnelOn
      ? 'text-violet-500 dark:text-violet-400 hover:bg-violet-50 dark:hover:bg-violet-900/20'
      : publicShared
        ? 'text-sky-500 dark:text-sky-400 hover:bg-sky-50 dark:hover:bg-sky-900/20'
        : lanOn
          ? 'text-teal-500 dark:text-teal-400 hover:bg-teal-50 dark:hover:bg-teal-900/20'
          : 'text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5'}"
  >
    {#if shareBusy}
      <Icon name="spinner" class="w-4 h-4 animate-spin" />
    {:else if tunnelOn || publicShared}
      <Icon name="globe" class="w-4 h-4" />
    {:else}
      <Icon name="wifi" class="w-4 h-4" />
    {/if}
  </button>

  {#if open}
    <div
      role="menu"
      aria-label={m.share_menuLabel({ domain: site.domain })}
      data-testid="share-menu"
      style="position:fixed; left:{menuX}px; top:{menuY}px; width:{MENU_WIDTH}px; z-index:40"
      class="rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-bg shadow-lg py-1"
    >
      <div class="px-3 pt-1.5 pb-0.5 text-[9px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">
        {m.share_localNetwork()}
      </div>
      {#if lanBusy}
        <div class="{itemClass} text-gray-500 dark:text-gray-400">
          <Icon name="spinner" class="w-3.5 h-3.5 shrink-0 animate-spin" />
          {m.share_switching()}
        </div>
      {:else if lanOn}
        <div class="{itemClass} border-l-2 border-teal-500 bg-teal-50/60 dark:bg-teal-900/15">
          <Icon name="wifi" class="w-3.5 h-3.5 shrink-0 text-teal-600 dark:text-teal-400" />
          <span class="flex-1 min-w-0">
            <span class="block font-medium text-gray-700 dark:text-gray-200">{m.share_lanActive()}</span>
            {#if lanUrl}
              <a href={lanUrl} target="_blank" rel="noopener" class="block font-mono text-[10px] text-teal-600 dark:text-teal-400 truncate hover:underline">{lanUrl}</a>
            {/if}
          </span>
          <button
            type="button"
            role="menuitem"
            onclick={onToggleLan}
            class="shrink-0 text-[10px] font-medium px-2 py-0.5 rounded border border-gray-200 dark:border-lerd-border text-gray-500 dark:text-gray-400 hover:text-red-600 hover:border-red-400 dark:hover:text-red-400 transition-colors"
          >{m.share_stop()}</button>
        </div>
      {:else}
        <button
          type="button"
          role="menuitem"
          disabled={lanBlocked}
          onclick={onToggleLan}
          class="{itemClass} {lanBlocked ? 'text-gray-400 dark:text-gray-600' : itemIdle}"
        >
          <Icon name="wifi" class="w-3.5 h-3.5 shrink-0" />
          <span class="flex-1 min-w-0 text-left">
            <span class="block font-medium">{m.sites_controls_lanToggle_off()}</span>
            <span class="block text-[10px] text-gray-500 dark:text-gray-400">
              {lanBlocked ? m.share_busyElsewhere() : m.share_lanDevices()}
            </span>
          </span>
        </button>
      {/if}

      <div class="my-1 border-t border-gray-100 dark:border-lerd-border"></div>
      <div class="px-3 pt-0.5 pb-0.5 text-[9px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">
        {m.publicShare_title()}
      </div>

      {#if publicBusy}
        <div class="{itemClass} text-gray-500 dark:text-gray-400">
          <Icon name="spinner" class="w-3.5 h-3.5 shrink-0 animate-spin" />
          {m.share_switching()}
        </div>
      {:else if publicShared}
        <div class="{itemClass} border-l-2 border-sky-500 bg-sky-50/60 dark:bg-sky-900/15">
          <Icon name="globe" class="w-3.5 h-3.5 shrink-0 text-sky-600 dark:text-sky-400" />
          <span class="flex-1 min-w-0">
            <span class="block font-medium text-gray-700 dark:text-gray-200">{m.publicShare_active()}</span>
            <a href={publicUrl} target="_blank" rel="noopener" class="block font-mono text-[10px] text-sky-600 dark:text-sky-400 truncate hover:underline">{publicUrl}</a>
          </span>
          <button
            type="button"
            role="menuitem"
            onclick={togglePublic}
            class="shrink-0 text-[10px] font-medium px-2 py-0.5 rounded border border-gray-200 dark:border-lerd-border text-gray-500 dark:text-gray-400 hover:text-red-600 hover:border-red-400 dark:hover:text-red-400 transition-colors"
          >{m.share_stop()}</button>
        </div>
      {:else}
        <div class="flex items-stretch">
          <button
            type="button"
            role="menuitem"
            disabled={publicBlocked}
            onclick={() => (publicBase ? togglePublic() : ((baseError = ''), (baseModal = true)))}
            class="{itemClass} {publicBlocked ? 'text-gray-400 dark:text-gray-600' : itemIdle}"
          >
            <Icon name="globe" class="w-3.5 h-3.5 shrink-0" />
            <span class="flex-1 min-w-0 text-left">
              <span class="block font-medium">{m.publicShare_start()}</span>
              <span class="block text-[10px] {publicBase && !publicBlocked ? 'font-mono' : ''} text-gray-500 dark:text-gray-400 truncate">
                {publicBlocked ? m.share_busyElsewhere() : publicBase ? publicUrl : m.publicShare_noBase()}
              </span>
            </span>
          </button>
          <ShareToolCog
            title={m.publicShare_configureBase()}
            testid="public-base-cog"
            onclick={() => ((baseError = ''), (baseModal = true))}
          />
        </div>
      {/if}

      <div class="my-1 border-t border-gray-100 dark:border-lerd-border"></div>
      <div class="px-3 pt-0.5 pb-0.5 text-[9px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">
        {m.share_publicTunnel()}
      </div>

      {#if tunnelBlocked}
        <div class="{itemClass} text-gray-400 dark:text-gray-600">
          <Icon name="globe" class="w-3.5 h-3.5 shrink-0" />
          <span class="flex-1 min-w-0 text-left text-[10px]">{m.share_busyElsewhere()}</span>
        </div>
      {:else if tunnelBusy}
        <div class="{itemClass} text-gray-700 dark:text-gray-200">
          <Icon name="spinner" class="w-3.5 h-3.5 shrink-0 animate-spin" />
          <span class="flex-1 min-w-0">
            <span class="block font-medium">{m.share_starting({ tool: startingLabel })}</span>
            <span class="block text-[10px] text-gray-500 dark:text-gray-400">{m.share_waitingURL()}</span>
          </span>
          <button
            type="button"
            role="menuitem"
            onclick={cancelStart}
            class="shrink-0 text-[10px] font-medium px-2 py-0.5 rounded border border-gray-200 dark:border-lerd-border text-gray-500 dark:text-gray-400 hover:text-red-600 hover:border-red-400 dark:hover:text-red-400 transition-colors"
          >{m.common_cancel()}</button>
        </div>
      {:else if tunnelOn}
        <div class="{itemClass} border-l-2 border-violet-500 bg-violet-50/60 dark:bg-violet-900/15">
          <Icon name="globe" class="w-3.5 h-3.5 shrink-0 text-violet-600 dark:text-violet-400" />
          <span class="flex-1 min-w-0">
            <span class="block font-medium text-gray-700 dark:text-gray-200">
              {tunnelExternal
                ? m.share_tunnelViaCli({ tool: toolLabel(tunnelTool) })
                : m.share_tunnelVia({ tool: toolLabel(tunnelTool) })}
            </span>
            <a href={tunnelUrl} target="_blank" rel="noopener" class="block font-mono text-[10px] text-violet-600 dark:text-violet-400 truncate hover:underline">{tunnelUrl}</a>
          </span>
          <button
            type="button"
            role="menuitem"
            onclick={stopT}
            class="shrink-0 text-[10px] font-medium px-2 py-0.5 rounded border border-gray-200 dark:border-lerd-border text-gray-500 dark:text-gray-400 hover:text-red-600 hover:border-red-400 dark:hover:text-red-400 transition-colors"
          >{m.share_stop()}</button>
        </div>
      {:else}
        {#if tunnelError}
          <button
            type="button"
            role="menuitem"
            onclick={() => (tunnelError = '')}
            class="{itemClass} text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-900/20"
          >
            <Icon name="alert" class="w-3.5 h-3.5 shrink-0" />
            <span class="flex-1 min-w-0">
              <span class="block font-medium">{m.share_startFailed({ tool: errorTool })}</span>
              <span class="block text-[10px] break-words">{tunnelError}</span>
            </span>
          </button>
        {/if}
        {#if toolsLoading}
          <div class="{itemClass} text-gray-500 dark:text-gray-400">
            <Icon name="spinner" class="w-3.5 h-3.5 shrink-0 animate-spin" />
          </div>
        {:else if toolsInfo}
          <button
            type="button"
            role="menuitem"
            disabled={!autoTool}
            onclick={() => pickTool(autoTool?.name === CLOUDFLARE ? CLOUDFLARE : '', m.share_autoLabel())}
            class="{itemClass} {autoTool ? itemIdle : 'text-gray-400 dark:text-gray-600'}"
          >
            <Icon name="external" class="w-3.5 h-3.5 shrink-0" />
            <span class="flex-1 min-w-0 text-left">
              <span class="block font-medium">{m.share_viaTunnel()}</span>
              <span class="block text-[10px] {autoTool ? 'text-gray-500 dark:text-gray-400' : ''}">
                {autoTool ? m.share_autoPicks({ tool: autoTool.label }) : m.share_noTools()}
              </span>
            </span>
          </button>
          {#each toolsInfo.tools as tool (tool.name)}
            <div class="flex items-stretch">
              <button
                type="button"
                role="menuitem"
                disabled={!tool.installed && !tool.needs_token}
                data-testid={tool.needs_token ? 'share-tool-needs-token' : undefined}
                onclick={() =>
                  tool.needs_token
                    ? ((tokenError = ''), (tokenModal = true))
                    : pickTool(tool.name, tool.label)}
                class="{itemClass} {tool.installed || tool.needs_token
                  ? itemIdle
                  : 'text-gray-400 dark:text-gray-600'}"
              >
                <Icon name="globe" class="w-3.5 h-3.5 shrink-0" />
                <span class="flex-1 min-w-0 text-left">
                  <span class="block font-medium">{tool.label}</span>
                  <span
                    class="block text-[10px] {tool.installed || tool.needs_token
                      ? 'text-gray-500 dark:text-gray-400'
                      : ''}"
                  >
                    {tool.needs_token
                      ? m.share_needsToken()
                      : !tool.installed
                        ? installHint(tool)
                        : tool.containerised
                          ? m.share_runsAsContainer()
                          : tool.name === CLOUDFLARE && toolsInfo.base_domain
                            ? hostLabel + '.' + toolsInfo.base_domain
                            : tool.binary}
                  </span>
                </span>
              </button>
              {#if tool.name === CLOUDFLARE && tool.installed}
                <ShareToolCog
                  title={m.shareDomain_configure()}
                  testid="share-domain-cog"
                  onclick={() => ((domainError = ''), (domainModal = 'configure'))}
                />
              {:else if tool.name === NGROK}
                <ShareToolCog
                  title={m.shareToken_configure()}
                  testid="share-token-cog"
                  onclick={() => ((tokenError = ''), (tokenModal = true))}
                />
              {:else if tool.options?.length}
                <ShareToolCog
                  title={m.shareOptions_configure({ tool: tool.label })}
                  testid="share-options-cog-{tool.name}"
                  onclick={() => ((optionsError = ''), (optionsTool = tool))}
                />
              {/if}
            </div>
          {/each}
        {/if}
      {/if}
    </div>
  {/if}
</div>

<!-- Outside the menu: moving the pointer onto the modal closes the hover menu,
     which would take the modal with it. -->
<ShareDomainModal
  open={domainModal !== ''}
  mode={domainModal === 'configure' ? 'configure' : 'start'}
  label={hostLabel}
  baseDomain={toolsInfo?.base_domain ?? ''}
  remembered={toolsInfo?.base_domain_answered ?? false}
  error={domainError}
  busy={domainBusy}
  onclose={() => (domainModal = '')}
  onsubmit={submitDomain}
/>

<ShareTokenModal
  open={tokenModal}
  tokenSet={toolsInfo?.ngrok_token_set ?? false}
  ngrokArgs={toolsInfo?.ngrok_args ?? ''}
  error={tokenError}
  busy={tokenBusy}
  onclose={() => (tokenModal = false)}
  onsubmit={submitToken}
/>

<ShareToolOptionsModal
  open={optionsTool !== null}
  label={optionsTool?.label ?? ''}
  options={optionsTool?.options ?? []}
  error={optionsError}
  busy={optionsBusy}
  onclose={() => (optionsTool = null)}
  onsubmit={submitOptions}
/>

<PublicBaseModal
  open={baseModal}
  base={publicBase}
  error={baseError}
  busy={baseBusy}
  onclose={() => (baseModal = false)}
  onsubmit={saveBase}
/>
