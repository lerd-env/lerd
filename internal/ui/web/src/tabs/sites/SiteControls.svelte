<script lang="ts">
  import type { SiteBuild } from '$lib/siteBuild';
  import { scrollbarInPadding } from '$lib/scrollbarInPadding';
  import Toggle from '$components/Toggle.svelte';
  import {
    type Site,
    setSiteVersion,
    toggleQueue,
    toggleHorizon,
    setHorizonReload,
    setOctaneReload,
    toggleSchedule,
    toggleReverb,
    toggleStripe,
    setStripeConfig,
    stripeSettings,
    toggleWorker,
    instanceWorker,
    checkoutInstances,
    saveWorkerOptions,
    editCustomWorker,
    removeCustomWorker,
    setWorktreeDBIsolated,
    siteHasLogSources,
    loadSites
  } from '$stores/sites';
  import { goToTab } from '$stores/route';
  import { loadServices } from '$stores/services';
  import { phpVersions, phpOptionsForSite } from '$stores/phpVersions';
  import { nodeVersions } from '$stores/nodeVersions';
  import { runtimes, loadRuntimes, setSiteRuntimeVersion } from '$stores/runtimes';
  import { status } from '$stores/status';
  import WorktreeDBIsolateModal from './WorktreeDBIsolateModal.svelte';
  import WorktreeDBDropModal from './WorktreeDBDropModal.svelte';
  import HorizonControl from './HorizonControl.svelte';
  import HorizonReloadWatcherModal from './HorizonReloadWatcherModal.svelte';
  import OctaneControl from './OctaneControl.svelte';
  import OctaneReloadWatcherModal from './OctaneReloadWatcherModal.svelte';
  import StripeControl from './StripeControl.svelte';
  import WorkerControl from './WorkerControl.svelte';
  import CustomWorkerModal from './CustomWorkerModal.svelte';
  import CommandsDropdown from '$components/CommandsDropdown.svelte';
  import SiteDoctorModal from './SiteDoctorModal.svelte';
  import Dropdown from '$components/Dropdown.svelte';
  import ToggleButton from '$components/ToggleButton.svelte';
  import { openErrorModal } from '$stores/modals';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    site: Site;
    activeWorktreeBranch?: string;
    instance?: string;
    build?: SiteBuild | null;
  }
  let { site, activeWorktreeBranch = '', instance = '', build = null }: Props = $props();

  // ctl wires every worker toggle: a picked instance shows and toggles only the
  // copies it runs itself; a worker run once is the main's, shared, so it shows there.
  type Ctl = { running: boolean; failing: boolean; loading: boolean; disabled: boolean; onToggle: () => void };
  function shown(name: string): boolean {
    return !instance || Boolean(instanceWorker(site, activeWorktreeBranch, instance, name).copy);
  }
  function ctl(
    key: string,
    name: string,
    running: boolean | undefined,
    failing: boolean | undefined,
    toggle: () => Promise<{ ok: boolean; error?: string }>
  ): Ctl {
    const { copy } = instanceWorker(site, activeWorktreeBranch, instance, name);
    const inst = instance;
    if (copy) {
      key = `${key}@${inst}`;
      ({ running, failing } = copy);
      toggle = async () => {
        const r = await toggleWorker(site, copy, activeWorktreeBranch, inst);
        if (!r.ok) openErrorModal(r.error || m.common_requestFailed());
        return r;
      };
    } else if (!inst && checkoutInstances(site, activeWorktreeBranch).some((i) => instanceWorker(site, activeWorktreeBranch, i.name, name).copy)) {
      // The picked main toggles its own unit, leaving the instances' copies be.
      const was = Boolean(running);
      toggle = async () => {
        const r = await toggleWorker(site, { name, running: was }, activeWorktreeBranch, '', true);
        if (!r.ok) openErrorModal(r.error || m.common_requestFailed());
        return r;
      };
    }
    const on = Boolean(running);
    const pending = isPending(key);
    return { running: on, failing: Boolean(failing), loading: pending, disabled: pending, onToggle: () => transition(key, !on, toggle) };
  }

  const activeWorktree = $derived.by(() => {
    if (!activeWorktreeBranch) return undefined;
    return (site.worktrees || []).find((w) => w.branch === activeWorktreeBranch);
  });
  // Workers idle-suspend has stopped: shown as "asleep" on their toggles rather
  // than a plain "off", so they don't look broken.
  const asleepWorkers = $derived(new Set(site.idle_suspended_workers || []));

  // Every worker toggle carries a shortcut to its own journal, deep-linking the
  // Logs tab at that source. Left off when the site has no Logs tab to land on.
  const canReadLogs = $derived(siteHasLogSources(site));
  function logsFor(source: string): (() => void) | undefined {
    if (!canReadLogs) return undefined;
    return () => goToTab('sites', `${site.domain}/logs/${source}`);
  }

  const effectivePhp = $derived(activeWorktree?.php_version ?? site.php_version ?? '');
  const effectiveNode = $derived(activeWorktree?.node_version ?? site.node_version ?? '');
  const phpInherited = $derived(Boolean(activeWorktree) && !activeWorktree?.php_version_override);
  const nodeInherited = $derived(Boolean(activeWorktree) && !activeWorktree?.node_version_override);
  // Framework PHP range (empty when guessed), used to disable out-of-range
  // versions in the picker. A worktree carries the parent's range.
  const effectivePhpMin = $derived(activeWorktree?.php_min ?? site.php_min);
  const effectivePhpMax = $derived(activeWorktree?.php_max ?? site.php_max);
  const phpOptions = $derived(
    phpOptionsForSite(
      site.runtime,
      $phpVersions,
      $status.frankenphp_php_versions,
      effectivePhp,
      effectivePhpMin,
      effectivePhpMax,
      $status.prerelease_php_versions
    )
  );
  // When host bun is available, the Node dropdown offers a "bun" entry that
  // pins .lerd.yaml js_runtime (project-level), leaving node_version intact.
  // js_runtime is project-level, so the bun toggle only belongs on the main
  // site dropdown — offering it per worktree would let a worktree action flip
  // the whole project's runtime and show a confusing selection.
  const usingBun = $derived(!activeWorktreeBranch && site.js_runtime === 'bun');
  // Bake "Node " into the version labels so the bun entry can stay bare "bun"
  // instead of reading "Node bun" (the Dropdown prefixes its label onto rows).
  const nodeOptions = $derived([
    ...$nodeVersions.map((v) => ({ value: v, label: 'Node ' + v })),
    ...(!activeWorktreeBranch && $status.bun_available
      ? [{ value: 'bun', label: 'bun', description: 'JS runtime' }]
      : [])
  ]);
  const nodeValue = $derived(usingBun ? 'bun' : effectiveNode);
  const dbCapable = $derived(Boolean(site.external_db) || (site.services || []).some((s) => /^(mysql|mariadb|postgres)/.test(s)));
  const dbIsolated = $derived(Boolean(activeWorktree?.db_isolated));
  let dbBusy = $state(false);
  let isolateModalOpen = $state(false);
  let dropModalOpen = $state(false);

  // The doctor lives behind an on-demand button next to Commands rather than a
  // permanent tab: its checks (command and audit execs) only run when the modal
  // is opened, so a healthy site carries no extra weight. Hidden when no check
  // can apply (a host-proxy Python/Ruby/Go site with nothing to inspect); a
  // missing flag defaults to showing it so older snapshots aren't caught out.
  const canDoctor = $derived(site.doctor_applicable !== false);
  let doctorOpen = $state(false);

  function onDBIsolatedChange() {
    if (!activeWorktreeBranch || dbBusy) return;
    if (dbIsolated) {
      dropModalOpen = true;
    } else {
      isolateModalOpen = true;
    }
  }

  async function disableIsolation() {
    dbBusy = true;
    try {
      const res = await setWorktreeDBIsolated(site.domain, activeWorktreeBranch, false);
      if (!res.ok) openErrorModal(m.sites_controls_dbToggleFailed({ error: res.error || '' }));
      await loadSites();
    } finally {
      dbBusy = false;
    }
  }

  async function enableIsolation(source: string) {
    dbBusy = true;
    try {
      const res = await setWorktreeDBIsolated(site.domain, activeWorktreeBranch, true, source);
      if (!res.ok) openErrorModal(m.sites_controls_dbIsolateFailed({ error: res.error || '' }));
      await loadSites();
    } finally {
      dbBusy = false;
    }
  }

  let versionBusy = $state(false);

  // Worker toggles need a different busy semantic than the other toggles:
  // the API returns when the unit is asked to start, but the actual
  // running/failing state in `site` only catches up after AfterUnitChange's
  // PollNow goroutine completes and the WS push lands. Without this delay,
  // the toggle re-enables in its old position for a beat before the new
  // state arrives, looking broken. We track the desired post-action value
  // per worker and keep the toggle loading+disabled until site state
  // matches it (or 15s elapses, in case the unit failed to come up).
  type Pending = { desired: boolean; timeoutId: ReturnType<typeof setTimeout> };
  const pending = $state<Record<string, Pending | undefined>>({});

  function isPending(key: string): boolean {
    return pending[key] !== undefined;
  }

  function startTransition(key: string, desired: boolean): boolean {
    if (pending[key]) return false;
    const timeoutId = setTimeout(() => {
      delete pending[key];
    }, 15000);
    pending[key] = { desired, timeoutId };
    return true;
  }

  function clearTransition(key: string) {
    const p = pending[key];
    if (!p) return;
    clearTimeout(p.timeoutId);
    delete pending[key];
  }

  function reconcile(key: string, actual: boolean) {
    const p = pending[key];
    if (p && p.desired === actual) clearTransition(key);
  }

  // Reconcile every time site state changes (from WS push or loadSites).
  $effect(() => {
    reconcile('queue', Boolean(site.queue_running));
    reconcile('horizon', Boolean(site.horizon_running));
    reconcile('schedule', Boolean(site.schedule_running));
    reconcile('reverb', Boolean(site.reverb_running));
    reconcile('stripe', Boolean(site.stripe_running));
    const sourceWorkers = activeWorktreeBranch
      ? activeWorktree?.framework_workers || []
      : site.framework_workers || [];
    for (const w of sourceWorkers) {
      reconcile('worker:' + w.name, Boolean(w.running));
    }
    const copies = activeWorktreeBranch
      ? activeWorktree?.instance_workers?.[instance] || []
      : site.instances?.find((i) => i.name === instance)?.workers || [];
    for (const w of copies) {
      const running = Boolean(w.running);
      for (const key of [w.name, 'worker:' + w.name]) reconcile(`${key}@${instance}`, running);
    }
  });

  async function transition(
    key: string,
    desired: boolean,
    action: () => Promise<{ ok: boolean; error?: string }>
  ) {
    if (!startTransition(key, desired)) return;
    const r = await action();
    // Server refused — clear immediately so the user can retry. Successful
    // calls leave the transition in flight; the $effect above clears it
    // when site state catches up.
    if (!r.ok) {
      clearTransition(key);
      return;
    }
    // Kick a refresh so we pick up the change even if the WS push is late.
    await Promise.all([loadSites(), loadServices()]);
  }

  // Saving a worker's options restarts it server-side when it is running, so
  // the refresh below is what puts the row back in sync.
  async function saveOptions(worker: string, values: Record<string, string>) {
    const r = await saveWorkerOptions(site, worker, values);
    if (!r.ok) {
      openErrorModal(m.sites_controls_workerOptionsFailed({ error: r.error || '' }));
      return;
    }
    await loadSites();
  }

  // The project worker whose gear was clicked, edited in CustomWorkerModal.
  let editingWorker = $state('');

  let watcherModalOpen = $state(false);
  // Held for the whole reload toggle, which restarts Horizon under the hood.
  // Horizon's running flag dips false mid-restart; without this the segment
  // would flicker to "off". We keep it in its loading-dot state instead, the
  // same as a worker that's starting, until the restart settles.
  let reloadRestarting = $state(false);

  // Flip Horizon auto-reload and ride out the restart. Any failure surfaces so
  // a click always gives feedback rather than silently reverting.
  async function applyReload(desired: boolean) {
    if (reloadRestarting) return;
    reloadRestarting = true;
    try {
      const r = await setHorizonReload(site, desired);
      if (!r.ok) {
        openErrorModal(m.sites_controls_horizonReloadFailed({ error: r.error || '' }));
        return;
      }
      await Promise.all([loadSites(), loadServices()]);
    } finally {
      // Always release the guard, even on a thrown rejection, so the toggle
      // can't deadlock in its loading state.
      reloadRestarting = false;
    }
  }

  // Enabling needs the chokidar watcher. When it's missing (Vite 8 no longer
  // ships it) we open a modal offering to install it rather than letting the
  // toggle silently refuse. Disabling, and enabling when chokidar is already
  // present, go straight through.
  async function onToggleHorizonReload() {
    const desired = !site.horizon_reload;
    if (desired && !site.horizon_reload_ready) {
      watcherModalOpen = true;
      return;
    }
    await applyReload(desired);
  }

  // Octane (FrankenPHP worker mode) auto-reload, mirroring the Horizon flow:
  // re-applying the FrankenPHP container restarts it, so the control dips and
  // settles the same way the Horizon segment does.
  let octaneWatcherModalOpen = $state(false);
  let octaneReloadRestarting = $state(false);

  async function applyOctaneReload(desired: boolean) {
    if (octaneReloadRestarting) return;
    octaneReloadRestarting = true;
    try {
      const r = await setOctaneReload(site, desired);
      if (!r.ok) {
        openErrorModal(m.sites_controls_octaneReloadFailed({ error: r.error || '' }));
        return;
      }
      await Promise.all([loadSites(), loadServices()]);
    } finally {
      octaneReloadRestarting = false;
    }
  }

  async function onToggleOctaneReload() {
    const desired = !site.octane_reload;
    if (desired && !site.octane_reload_ready) {
      octaneWatcherModalOpen = true;
      return;
    }
    await applyOctaneReload(desired);
  }

  async function onPhpChange(e: Event) {
    const v = (e.target as HTMLSelectElement).value;
    versionBusy = true;
    try {
      const r = await setSiteVersion(site, 'php', v, activeWorktreeBranch);
      if (!r.ok) openErrorModal(m.sites_controls_versionChangeFailed({ error: r.error || '' }));
      await loadSites();
    } finally {
      versionBusy = false;
    }
  }

  // Each language runtime the site runs, with the versions mise holds, as Node's
  // dropdown has; worktrees share the main checkout's .tool-versions, so only it shows.
  const siteRuntimes = $derived(
    activeWorktreeBranch
      ? []
      : $runtimes
          .filter((r) => (r.sites ?? []).includes(site.domain))
          .map((r) => {
            const held = [...(r.version ? [r.version] : []), ...(r.other_versions ?? [])].sort((a, b) => b.localeCompare(a, undefined, { numeric: true }));
            // The site's own pin, even one equal to the default, so it can be dropped.
            return { r, held, value: r.site_pins?.[site.domain] ?? '' };
          })
          .filter((x) => x.held.length > 0)
  );

  async function onRuntimeVersionChange(tool: string, v: string) {
    versionBusy = true;
    try {
      const r = await setSiteRuntimeVersion(tool, site.domain, v);
      if (!r.ok) openErrorModal(m.sites_controls_versionChangeFailed({ error: r.error || '' }));
      await loadRuntimes();
    } finally {
      versionBusy = false;
    }
  }

  async function onNodeChange(e: Event) {
    const v = (e.target as HTMLSelectElement).value;
    versionBusy = true;
    try {
      const r = await setSiteVersion(site, 'node', v, activeWorktreeBranch);
      if (!r.ok) openErrorModal(m.sites_controls_versionChangeFailed({ error: r.error || '' }));
      await loadSites();
    } finally {
      versionBusy = false;
    }
  }
</script>

<div class="shrink-0">
  <div class="flex items-center gap-3">
  <div class="flex items-center gap-3 overflow-x-auto scrollbar-autohide pb-1.5 flex-1 min-w-0" {@attach scrollbarInPadding('x')}>
    {#if site.container_build_failed}
      <span
        title={m.sites_controls_buildFailedHint()}
        class="shrink-0 text-xs text-amber-600 dark:text-amber-400 border border-amber-200 dark:border-amber-500/30 rounded-sm px-2 py-1"
      >
        {m.sites_controls_buildFailedBadge()}
      </span>
    {/if}
    {#if site.custom_container}
      <span class="text-xs text-violet-500 dark:text-violet-400 border border-violet-200 dark:border-violet-500/30 rounded-sm px-2 py-1">
        {(site.container_image || 'container') + ' :' + site.container_port}
      </span>
    {:else if site.host_proxy}
      <span class="inline-flex items-center gap-1.5 text-xs text-violet-500 dark:text-violet-400 border border-violet-200 dark:border-violet-500/30 rounded-sm px-2 py-1" data-testid="proxy-badge">
        {m.sites_controls_proxyBadge()}{site.host_port ? ' :' + site.host_port : ''}
        {#if build?.state === 'building'}
          <span class="inline-flex items-center gap-1 text-gray-500 dark:text-gray-400">
            <span class="w-2.5 h-2.5 rounded-full border-[1.5px] border-current border-t-transparent animate-spin" aria-hidden="true"></span>
            {build.built ? m.sites_build_rebuilding() : m.sites_build_compiling()}
          </span>
        {:else if build?.state === 'failed'}
          <span class="text-red-500">{m.sites_build_failed()}</span>
        {/if}
      </span>
    {:else if site.runtime === 'fpm-custom'}
      <span class="text-xs text-violet-500 dark:text-violet-400 border border-violet-200 dark:border-violet-500/30 rounded-sm px-2 py-1">
        PHP {effectivePhp} · {m.sites_controls_customImageBadge()}
      </span>
    {:else if site.uses_php}
      {#if phpOptions.length > 0}
        <Dropdown
          label="PHP"
          value={effectivePhp}
          options={phpOptions}
          disabled={versionBusy}
          inherited={phpInherited}
          inheritedSuffix={m.sites_controls_inheritedSuffix()}
          title={phpInherited ? m.sites_controls_inheritsFromMain() : ''}
          placeholder={m.sites_controls_phpPlaceholder()}
          onchange={(v) => onPhpChange({ target: { value: v } } as unknown as Event)}
        />
      {:else}
        <span class="text-xs text-gray-400 border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1 opacity-50">PHP ...</span>
      {/if}
    {/if}

    {#each siteRuntimes as { r, held, value } (r.tool)}
      <Dropdown
        {value}
        options={[
          ...(r.version ? [{ value: '', label: m.sites_controls_runtimeDefaultVersion({ runtime: r.label, version: r.version }) }] : []),
          // The default already has its entry above; only a pin to it needs a second one.
          ...held.filter((v) => v !== r.version || value === v).map((v) => ({ value: v, label: r.label + ' ' + v }))
        ]}
        disabled={versionBusy}
        placeholder={r.version ? m.sites_controls_runtimeDefaultVersion({ runtime: r.label, version: r.version }) : r.label}
        onchange={(v) => onRuntimeVersionChange(r.tool, v)}
      />
    {/each}

    {#if $status.node_managed_by_lerd && $nodeVersions.length > 0}
      <Dropdown
        value={nodeValue}
        options={nodeOptions}
        disabled={versionBusy}
        inherited={nodeInherited && !usingBun}
        inheritedSuffix={m.sites_controls_inheritedSuffix()}
        title={nodeInherited ? m.sites_controls_inheritsFromMain() : ''}
        placeholder={$status.node_default ? m.sites_controls_nodeDefaultVersion({ version: $status.node_default }) : m.sites_controls_nodeDefault()}
        onchange={(v) => onNodeChange({ target: { value: v } } as unknown as Event)}
      />
    {/if}


    {#if site.runtime === 'frankenphp' && site.runtime_worker && site.is_laravel}
      <OctaneControl
        reload={Boolean(site.octane_reload)}
        reloadLoading={octaneReloadRestarting}
        onToggleReload={onToggleOctaneReload}
      />
    {/if}

    {#if activeWorktreeBranch && dbCapable}
      <ToggleButton
        label={m.sites_controls_dbIsolated()}
        on={dbIsolated}
        loading={dbBusy}
        onclick={onDBIsolatedChange}
        title={dbIsolated ? m.sites_controls_dbIsolatedTitle({ db: activeWorktree?.db_database ?? '' }) : m.sites_controls_dbShareParent()}
      />
    {/if}

    {#if activeWorktreeBranch}
      {const wtWorkers = $derived((activeWorktree?.framework_workers || []).filter((w) => shown(w.name)))}
      {#if wtWorkers.length === 0}
        <span
          class="text-[11px] text-gray-500 dark:text-gray-400 italic"
          title={m.sites_controls_workersFromMainTitle()}
        >
          {m.sites_controls_workersFromMain()}
        </span>
      {:else}
        {#each wtWorkers as w (w.name)}
          {const c = $derived(ctl('worker:' + w.name, w.name, w.running, w.failing, () => toggleWorker(site, w, activeWorktreeBranch)))}
          <WorkerControl
            label={w.label || w.name}
            {...c}
            unreachable={Boolean(w.unreachable)}
            onLogs={logsFor('worker:' + w.name)}
            title={c.running ? m.sites_controls_workerToggle_on({ label: w.label || w.name }) : m.sites_controls_workerToggle_off({ label: w.label || w.name })}
          />
        {/each}
      {/if}
    {:else}
      {#if site.has_queue_worker && shown('queue')}
        {const c = $derived(ctl('queue', 'queue', site.queue_running, site.queue_failing, () => toggleQueue(site)))}
        <WorkerControl
          label={m.sites_controls_queue()}
          {...c}
          asleep={asleepWorkers.has('queue')}
          options={site.worker_options?.queue || []}
          onSaveOptions={(values) => saveOptions('queue', values)}
          onLogs={logsFor('queue')}
          title={c.failing ? m.sites_controls_queueToggle_failing() : c.running ? m.sites_controls_queueToggle_on() : m.sites_controls_queueToggle_off()}
        />
      {/if}

      {#if site.has_horizon && shown('horizon')}
        {const c = $derived(ctl('horizon', 'horizon', site.horizon_running, site.horizon_failing, () => toggleHorizon(site)))}
        <HorizonControl
          running={c.running}
          failing={c.failing}
          onToggle={c.onToggle}
          asleep={asleepWorkers.has('horizon')}
          reload={Boolean(site.horizon_reload)}
          horizonLoading={c.loading || reloadRestarting}
          reloadLoading={reloadRestarting}
          onToggleReload={onToggleHorizonReload}
          onLogs={logsFor('horizon')}
        />
      {/if}

      {#if site.has_schedule_worker && shown('schedule')}
        {const c = $derived(ctl('schedule', 'schedule', site.schedule_running, site.schedule_failing, () => toggleSchedule(site)))}
        <WorkerControl
          label={m.sites_controls_schedule()}
          {...c}
          asleep={asleepWorkers.has('schedule')}
          onLogs={logsFor('schedule')}
          title={c.running ? m.sites_controls_scheduleToggle_on() : m.sites_controls_scheduleToggle_off()}
        />
      {/if}

      {#if site.has_reverb && shown('reverb')}
        {const c = $derived(ctl('reverb', 'reverb', site.reverb_running, site.reverb_failing, () => toggleReverb(site)))}
        <WorkerControl
          label={m.sites_controls_reverb()}
          {...c}
          asleep={asleepWorkers.has('reverb')}
          onLogs={logsFor('reverb')}
          title={c.running ? m.sites_controls_reverbToggle_on() : m.sites_controls_reverbToggle_off()}
        />
      {/if}

      {#if site.stripe_secret_set && !instance}
        <StripeControl
          running={Boolean(site.stripe_running)}
          asleep={asleepWorkers.has('stripe')}
          loading={isPending('stripe')}
          settings={stripeSettings(site)}
          onToggle={() => transition('stripe', !site.stripe_running, () => toggleStripe(site))}
          onSaveConfig={(settings) => setStripeConfig(site, settings)}
          onLogs={logsFor('stripe')}
        />
      {/if}

      {#each (site.framework_workers || []).filter((w) => shown(w.name)) as w (w.name)}
        {const isVite = $derived(w.name === 'vite')}
        {const shortLabel = $derived(isVite ? m.sites_controls_vite() : w.label || w.name)}
        {const c = $derived(ctl('worker:' + w.name, w.name, w.running, w.failing, () => toggleWorker(site, w)))}
        <WorkerControl
          label={shortLabel}
          {...c}
          asleep={asleepWorkers.has(w.name)}
          unreachable={Boolean(w.unreachable)}
          options={site.worker_options?.[w.name] || []}
          onSaveOptions={(values) => saveOptions(w.name, values)}
          onEdit={site.custom_workers?.[w.name] ? () => (editingWorker = w.name) : undefined}
          onLogs={logsFor('worker:' + w.name)}
          title={isVite
            ? c.running
              ? m.sites_controls_viteToggle_on()
              : m.sites_controls_viteToggle_off()
            : c.running
              ? 'Stop ' + shortLabel
              : 'Start ' + shortLabel}
        />
      {/each}

      {#each instance ? [] : site.plugin_processes || [] as p (p.name)}
        {const label = $derived(p.label || p.name)}
        <WorkerControl
          {label}
          running={Boolean(p.running)}
          asleep={asleepWorkers.has(p.name)}
          failing={Boolean(p.failing)}
          loading={isPending('worker:' + p.name)}
          disabled={isPending('worker:' + p.name)}
          onToggle={() => transition('worker:' + p.name, !p.running, () => toggleWorker(site, p))}
          onLogs={logsFor('plugin:' + p.name)}
          title={p.running ? m.sites_controls_workerToggle_on({ label }) : m.sites_controls_workerToggle_off({ label })}
        />
      {/each}
    {/if}

    <div class="ml-auto flex items-center gap-3 shrink-0">
    {#if canDoctor}
      <button
              type="button"
              onclick={() => (doctorOpen = true)}
              class="shrink-0 inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card hover:border-lerd-red hover:text-lerd-red transition-colors text-xs font-medium text-gray-700 dark:text-gray-200"
              aria-label={m.sites_doctor_button()}
      >
        <svg class="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
          <path d="M4.8 2.3A.3.3 0 1 0 5 2H4a2 2 0 00-2 2v5a6 6 0 006 6 6 6 0 006-6V4a2 2 0 00-2-2h-1a.3.3 0 10.2.3" />
          <path d="M8 15v1a6 6 0 006 6 6 6 0 006-6v-4" />
          <circle cx="20" cy="10" r="2" />
        </svg>
        <span>{m.sites_doctor_title()}</span>
      </button>
    {/if}

    <CommandsDropdown domain={site.domain} branch={activeWorktreeBranch} {instance} />
    </div>
  </div>
  </div>
</div>

{#if canDoctor}
  <SiteDoctorModal
    open={doctorOpen}
    {site}
    branch={activeWorktreeBranch}
    {instance}
    onclose={() => (doctorOpen = false)}
  />
{/if}

{#if activeWorktreeBranch}
  <WorktreeDBIsolateModal
    open={isolateModalOpen}
    {site}
    branch={activeWorktreeBranch}
    onclose={() => (isolateModalOpen = false)}
    onconfirm={(source) => {
      isolateModalOpen = false;
      void enableIsolation(source);
    }}
  />
  <WorktreeDBDropModal
    open={dropModalOpen}
    branch={activeWorktreeBranch}
    database={activeWorktree?.db_database ?? ''}
    onclose={() => (dropModalOpen = false)}
    onconfirm={() => {
      dropModalOpen = false;
      void disableIsolation();
    }}
  />
{/if}

<CustomWorkerModal
  open={editingWorker !== ''}
  name={editingWorker}
  worker={site.custom_workers?.[editingWorker]}
  onclose={() => (editingWorker = '')}
  onsave={(name, w) => editCustomWorker(site, name, w)}
  onremove={() => removeCustomWorker(site, editingWorker)}
/>

<HorizonReloadWatcherModal
  open={watcherModalOpen}
  {site}
  onclose={() => (watcherModalOpen = false)}
  oninstalled={() => void applyReload(true)}
/>

<OctaneReloadWatcherModal
  open={octaneWatcherModalOpen}
  {site}
  onclose={() => (octaneWatcherModalOpen = false)}
  oninstalled={() => void applyOctaneReload(true)}
/>
