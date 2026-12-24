<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import {
    loadSiteAnalytics,
    removeRecorded,
    unexcludeRoute,
    TIME_RANGES,
    type Analytics,
    type RecentRequest,
    type RouteStat,
    type TimeRange
  } from '$stores/analytics';
  import ConfirmModal from '$components/ConfirmModal.svelte';
  import Modal from '$components/Modal.svelte';
  import RequestInspectModal from '$components/RequestInspectModal.svelte';
  import Icon from '$components/Icon.svelte';
  import ProfilerIcon from '$components/ProfilerIcon.svelte';
  import { profileRoute as profileRouteRequest } from '$lib/profileRoute';
  import { openProfiler } from '$stores/dashboard';
  import { debugCaptureEnabled, setDebugCapture } from '$stores/queries';
  import { debugLens, debugSearch } from '$stores/debugLens';
  import { goToTab } from '$stores/route';
  import { activeWorktreeDomain, siteURL, type Site } from '$stores/sites';
  import { tooltip } from '$lib/tooltip';
  import { watchRequests, wsMessage } from '$lib/ws';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    site: Site;
    activeWorktreeBranch?: string;
    // The picked instance, whose requests are timed apart from the main's.
    instance?: string;
  }
  let { site, activeWorktreeBranch = '', instance = '' }: Props = $props();

  // Requests are served by the active worktree's own subdomain, so opening or
  // profiling a route has to target that, not the parent site.
  let targetDomain = $derived(activeWorktreeDomain(site, activeWorktreeBranch, instance));

  // The Debug tab reads a search shaped like "GET /path" as that whole route.
  function inspectRoute(route: string) {
    debugSearch.set(route);
    debugLens.set('queries');
    goToTab('sites', `${site.domain}/dumps`);
  }

  // The recent request whose lenses are open, by the id it was logged with.
  let inspecting = $state<RecentRequest | null>(null);

  let range = $state<TimeRange>('1h');
  let data = $state<Analytics | null>(null);
  let tab = $state<'routes' | 'recent'>('routes');

  // Recent requests page 20 at a time; the server says whether there is more.
  let recentLimit = $state(20);
  function showMoreRecent() {
    recentLimit += 20;
    void load();
  }

  async function load() {
    const d = site.domain;
    const b = activeWorktreeBranch;
    const inst = instance;
    const rg = range;
    const lim = recentLimit;
    const stale = () => d !== site.domain || b !== activeWorktreeBranch || inst !== instance || rg !== range || lim !== recentLimit;
    try {
      const a = await loadSiteAnalytics(d, rg, b, lim, inst);
      if (stale()) return;
      data = a;
    } catch {
      if (stale()) return;
      data = null;
    }
  }

  // The sites snapshot hands over a fresh site object whenever its traffic counts
  // move, so the effects key on its domain and branch to rerun only on a real change.
  const domain = $derived(site.domain);
  const branch = $derived(activeWorktreeBranch);
  const inst = $derived(instance);
  $effect(() => {
    domain;
    branch;
    inst;
    range;
    untrack(load);
  });

  // The server nudges this page over the dashboard socket when the site it shows
  // gets a new request, so nothing polls while the site is quiet.
  $effect(() => watchRequests(domain, branch, inst));
  onMount(() =>
    // The server also nudges as a watch begins, which covers a reconnect.
    wsMessage.subscribe((msg) => {
      if (msg?.type === 'requests' && msg.domain === site.domain && (msg.branch ?? '') === activeWorktreeBranch && (msg.instance ?? '') === instance) void load();
    })
  );

  // A pending removal, held until the modal is confirmed. A route removal drops
  // the route's whole history; a request removal drops the single recent row it
  // was raised from, which is the only place a request has its own identity.
  type Pending =
    | { kind: 'route'; route: string; label: string }
    | { kind: 'request'; route: string; uri: string; at: number; label: string };
  let pending = $state<Pending | null>(null);
  let alsoExclude = $state(false);
  let removing = $state(false);
  let removeError = $state('');
  let excludesOpen = $state(false);

  function askRemoveRoute(r: RouteStat) {
    pending = { kind: 'route', route: r.route, label: r.route };
    alsoExclude = false;
    removeError = '';
  }
  function askRemoveRequest(r: RecentRequest) {
    pending = { kind: 'request', route: r.route, uri: r.uri, at: r.at_millis, label: r.uri };
    alsoExclude = false;
    removeError = '';
  }

  async function confirmRemove() {
    if (!pending || removing) return;
    removing = true;
    try {
      await removeRecorded(site.domain, {
        route: pending.route,
        branch: activeWorktreeBranch,
        instance,
        exclude: alsoExclude,
        ...(pending.kind === 'request' ? { uri: pending.uri, at_millis: pending.at } : {})
      });
      pending = null;
      await load();
    } catch {
      removeError = m.sites_timing_removeFailed();
    } finally {
      removing = false;
    }
  }

  async function watchAgain(route: string) {
    try {
      await unexcludeRoute(site.domain, route, activeWorktreeBranch);
      await load();
    } catch {
      removeError = m.sites_timing_removeFailed();
    }
  }

  const excluded = $derived(data?.excluded ?? []);
  const hasData = $derived(!!data && data.samples > 0);
  const errorCount = $derived((data?.status.c4xx ?? 0) + (data?.status.c5xx ?? 0));
  const errorRate = $derived(data && data.samples ? (errorCount / data.samples) * 100 : 0);
  // The slowest list ranks and reads by each route's recent p95, so a route that
  // was slow but has since been fixed drops down or off as newer, faster requests
  // arrive, even while its old slow samples still sit in the window's overall p95.
  const recentP95 = (r: RouteStat) => r.recent_p95_millis ?? r.p95_millis;
  const slowest = $derived(
    [...(data?.routes ?? [])].sort((a, b) => recentP95(b) - recentP95(a)).slice(0, 5)
  );
  const histMax = $derived(Math.max(1, ...(data?.distribution ?? []).map((b) => b.count)));
  // Offer the capture switch here, where a dead bar is noticed, since the Debug
  // window's own toggle may be on another tab or behind a hidden site list.
  const offerCapture = $derived(!$debugCaptureEnabled && slowest.some((r) => r.slowest && !r.slowest.rid && !r.slowest.profile_key));
  const routeMax = $derived(Math.max(1, ...(data?.routes ?? []).map((r) => r.p95_millis)));
  const slowMax = $derived(Math.max(1, ...slowest.map((r) => recentP95(r))));

  // Throughput area+line in a 0..100 box (scaled to any width via preserveAspect),
  // with points placed by their real time so the x axis reads as a clock, and the
  // peak carried out so the y axis can be labelled. Null when there's no traffic.
  const tput = $derived.by(() => {
    const pts = data?.throughput ?? [];
    if (pts.length === 0) return null;
    const max = Math.max(1, ...pts.map((p) => p.count));
    const first = pts[0].at_millis;
    const last = pts[pts.length - 1].at_millis;
    const span = Math.max(1, last - first);
    const x = (at: number) => (pts.length === 1 ? 50 : ((at - first) / span) * 100);
    const y = (v: number) => 96 - (v / max) * 92;
    const line = pts.map((p, i) => `${i ? 'L' : 'M'}${x(p.at_millis).toFixed(1)},${y(p.count).toFixed(1)}`).join(' ');
    const area = `M${x(first).toFixed(1)},100 ${line.replace('M', 'L')} L${x(last).toFixed(1)},100 Z`;
    return { max, first, last, line, area };
  });

  function fmtMs(ms: number): string {
    if (ms >= 1000) return (ms / 1000).toFixed(ms >= 10000 ? 0 : 1).replace(/\.0$/, '') + ' s';
    return Math.round(ms) + ' ms';
  }
  function sev(ms: number): 'good' | 'warn' | 'bad' {
    return ms < 100 ? 'good' : ms < 500 ? 'warn' : 'bad';
  }
  const SEV_TEXT = { good: 'text-emerald-600 dark:text-emerald-400', warn: 'text-amber-600 dark:text-amber-400', bad: 'text-red-600 dark:text-red-400' };
  const SEV_BG = { good: 'bg-emerald-500', warn: 'bg-amber-500', bad: 'bg-red-500' };
  function bucketSev(upperMillis: number): 'good' | 'warn' | 'bad' {
    if (upperMillis === 0) return 'bad';
    return upperMillis <= 100 ? 'good' : upperMillis <= 500 ? 'warn' : 'bad';
  }
  function bucketLabel(b: { upper_millis: number }, i: number, arr: { upper_millis: number }[]): string {
    if (b.upper_millis === 0) return '>' + fmtMs(arr[i - 1]?.upper_millis ?? 1000).replace(' ', '');
    return '<' + fmtMs(b.upper_millis).replace(' ', '');
  }
  const METH = {
    GET: 'text-emerald-600 dark:text-emerald-400 bg-emerald-500/10',
    POST: 'text-sky-600 dark:text-sky-400 bg-sky-500/10',
    PUT: 'text-amber-600 dark:text-amber-400 bg-amber-500/10',
    PATCH: 'text-amber-600 dark:text-amber-400 bg-amber-500/10',
    DELETE: 'text-red-600 dark:text-red-400 bg-red-500/10'
  } as Record<string, string>;
  function methClass(m: string): string {
    return METH[m] ?? 'text-gray-500 dark:text-gray-400 bg-gray-500/10';
  }
  function statusClass(s: number): string {
    if (s < 300) return 'text-emerald-600 dark:text-emerald-400';
    if (s < 400) return 'text-sky-600 dark:text-sky-400';
    if (s < 500) return 'text-amber-600 dark:text-amber-400';
    return 'text-red-600 dark:text-red-400';
  }
  function fmtTime(atMillis: number): string {
    return new Date(atMillis).toLocaleTimeString([], { hour12: false });
  }

  // SPX ships in the FPM image, so only a PHP site served by FPM has anything to
  // profile. Elsewhere the slow routes still read, they just don't arm anything.
  const canProfile = $derived(Boolean(site.can_profile));
  const slowRowClass =
    'flex-1 min-w-0 grid grid-cols-[minmax(7rem,14rem)_1fr_auto] items-center gap-3';

  let arming = $state(false);
  let profileStatus = $state('');
  let profileFailed = $state(false);
  function routeUrl(r: RouteStat): string {
    if (r.method !== 'GET' || !r.example) return '';
    return siteURL(site, targetDomain) + r.example;
  }
  // Profiling a route hands over to SPX once the capture is on disk, so the
  // report the user lands on is the request they just triggered. A route with
  // no URL to open arms nothing.
  async function profileRoute(r: RouteStat) {
    const url = routeUrl(r);
    if (arming || !url) return;
    arming = true;
    profileFailed = false;
    const caught = await profileRouteRequest(targetDomain, r.route, url, (p) => {
      profileStatus = p === 'arming' ? m.sites_reqstats_profileArming() : m.sites_reqstats_profileWaiting();
    });
    profileStatus = caught ? '' : m.sites_reqstats_profileMissed();
    profileFailed = !caught;
    arming = false;
    if (caught) openProfiler();
  }
</script>

{#snippet kpi(label: string, value: string, unit: string, meta: string, tone: string)}
  <div class="rounded-lg border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card p-3">
    <div class="text-[10px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">{label}</div>
    <div class="mt-2 text-2xl font-semibold tracking-tight tabular-nums {tone}">
      {value}<span class="text-sm font-medium text-gray-500 dark:text-gray-400 ml-0.5">{unit}</span>
    </div>
    <div class="mt-1.5 text-[11px] text-gray-500 dark:text-gray-400 truncate">{meta}</div>
  </div>
{/snippet}

{#snippet slowRow(r: RouteStat, clickable: boolean)}
  <span class="flex items-center gap-1.5 min-w-0">
    <span class="shrink-0 font-mono text-[9px] font-semibold px-1 py-0.5 rounded {methClass(r.method)}">{r.method}</span>
    <span class="font-mono text-xs text-gray-700 dark:text-gray-200 truncate {clickable ? 'group-hover:text-lerd-red' : ''}">{r.route.replace(r.method + ' ', '')}</span>
  </span>
  <span class="h-2 rounded-full bg-gray-100 dark:bg-white/5 overflow-hidden">
    <span class="block h-full rounded-full {SEV_BG[sev(recentP95(r))]}" style="width:{(recentP95(r) / slowMax) * 100}%"></span>
  </span>
  <span class="text-xs font-semibold tabular-nums text-right {SEV_TEXT[sev(recentP95(r))]}">{fmtMs(recentP95(r))}</span>
{/snippet}

{#snippet removeBtn(onclick: () => void)}
  <button
    type="button"
    onclick={(e) => { e.stopPropagation(); onclick(); }}
    {@attach tooltip(() => m.sites_timing_removeRow())}
    aria-label={m.sites_timing_removeRow()}
    class="shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
  >
    <Icon name="trash" class="w-3.5 h-3.5" />
  </button>
{/snippet}

{#snippet inspectBtn(routeKey: string)}
  {#if $debugCaptureEnabled}
    <button
      type="button"
      onclick={(e) => { e.stopPropagation(); inspectRoute(routeKey); }}
      {@attach tooltip(() => m.sites_timing_inspectRoute())}
      aria-label={m.sites_timing_inspectRoute()}
      class="shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
    >
      <Icon name="filter" class="w-3.5 h-3.5" />
    </button>
  {/if}
{/snippet}

<section>
  <div class="mb-2.5 flex items-center justify-between gap-3">
    <h3 class="text-[11px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">
      {m.sites_reqstats_title()}
    </h3>
    <div class="flex items-center gap-1.5">
      <div class="inline-flex rounded-md border border-gray-200 dark:border-lerd-border bg-gray-50 dark:bg-white/5 p-0.5">
        {#each TIME_RANGES as rg (rg)}
          <button
            type="button"
            onclick={() => (range = rg)}
            class="px-2 py-0.5 text-[11px] rounded-sm transition-colors {range === rg
              ? 'bg-white dark:bg-lerd-card text-gray-800 dark:text-gray-100 font-medium shadow-sm'
              : 'text-gray-500 dark:text-gray-400 hover:text-gray-700 dark:hover:text-gray-200'}"
          >{rg}</button>
        {/each}
      </div>
      <button
        type="button"
        onclick={() => (excludesOpen = true)}
        {@attach tooltip(() => m.sites_timing_excludedManage())}
        aria-label={m.sites_timing_excludedManage()}
        class="relative shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
      >
        <Icon name="system" class="w-3.5 h-3.5" />
        {#if excluded.length > 0}
          <span class="absolute -top-0.5 -right-0.5 w-1.5 h-1.5 rounded-full bg-lerd-red"></span>
        {/if}
      </button>
    </div>
  </div>

  {#if !hasData}
    <div class="rounded-lg border border-dashed border-gray-200 dark:border-lerd-border p-6 text-center text-xs text-gray-500 dark:text-gray-400">
      {m.sites_reqstats_watching()}
    </div>
  {:else if data}
    <!-- KPIs -->
    <div class="grid grid-cols-2 xl:grid-cols-4 gap-3">
      {@render kpi(m.sites_timing_typical(), String(data.median_millis), 'ms', 'median', 'text-gray-800 dark:text-gray-100')}
      {@render kpi('p95', String(data.p95_millis), 'ms', m.sites_timing_tail(), sev(data.p95_millis) === 'bad' ? SEV_TEXT.bad : 'text-gray-800 dark:text-gray-100')}
      {@render kpi(m.sites_timing_requests(), data.samples.toLocaleString(), '', m.sites_timing_inWindow({ range }), 'text-gray-800 dark:text-gray-100')}
      {@render kpi(m.sites_timing_errorRate(), errorRate.toFixed(errorRate < 10 ? 1 : 0), '%', m.sites_timing_errorsOf({ errors: errorCount, total: data.samples }), errorCount > 0 ? SEV_TEXT.warn : 'text-gray-800 dark:text-gray-100')}
    </div>

    {#if data.cold_starts > 0}
      <div class="mt-2 flex items-center gap-1.5 text-[11px] text-gray-500 dark:text-gray-400">
        <span class="text-sky-500 dark:text-sky-400">❄</span>
        {m.sites_timing_coldExcluded({ n: data.cold_starts })}
      </div>
    {/if}

    <!-- charts -->
    <div class="mt-3 grid md:grid-cols-2 gap-3">
      <div class="rounded-lg border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card p-3">
        <div class="text-[10px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400 mb-3">{m.sites_timing_responseTime()}</div>
        <div class="flex items-end gap-1.5 h-24">
          {#each data.distribution as b, i (i)}
            {const tip = $derived(`${b.count} · ${bucketLabel(b, i, data.distribution)}`)}
            <div class="flex-1 flex flex-col items-center justify-end h-full gap-1" {@attach tooltip(() => tip)}>
              <div class="w-full rounded-t-sm {SEV_BG[bucketSev(b.upper_millis)]}" style="height:{Math.max(2, (b.count / histMax) * 100)}%"></div>
              <div class="text-[8px] text-gray-500 dark:text-gray-400 leading-none">{bucketLabel(b, i, data.distribution)}</div>
            </div>
          {/each}
        </div>
      </div>

      <div class="rounded-lg border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card p-3">
        <div class="flex items-baseline justify-between mb-3">
          <div class="text-[10px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">{m.sites_timing_throughput()}</div>
          <div class="text-[10px] text-gray-500 dark:text-gray-400">{m.sites_timing_perMin()}</div>
        </div>
        {#if tput}
          <div class="flex gap-1.5">
            <div class="flex flex-col justify-between items-end w-6 py-0.5 text-[9px] tabular-nums text-gray-500 dark:text-gray-400 leading-none">
              <span>{tput.max}</span>
              <span>0</span>
            </div>
            <div class="flex-1 min-w-0">
              <svg viewBox="0 0 100 100" preserveAspectRatio="none" class="w-full h-24">
                <line x1="0" y1="4" x2="100" y2="4" class="stroke-gray-200/70 dark:stroke-white/5" stroke-width="1" vector-effect="non-scaling-stroke" />
                <path d={tput.area} class="fill-lerd-red/10" />
                <path d={tput.line} fill="none" class="stroke-lerd-red" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linejoin="round" />
              </svg>
              <div class="flex justify-between text-[9px] tabular-nums text-gray-500 dark:text-gray-400 mt-1">
                <span>{fmtTime(tput.first)}</span>
                <span>{fmtTime(tput.last)}</span>
              </div>
            </div>
          </div>
        {:else}
          <div class="h-24 flex items-center justify-center text-[11px] text-gray-500 dark:text-gray-400">{m.sites_reqstats_watching()}</div>
        {/if}
      </div>
    </div>

    <!-- slowest routes -->
    <div class="mt-3 rounded-lg border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card p-3">
      <div class="flex items-center justify-between gap-2 mb-2.5">
        <div class="text-[10px] font-semibold uppercase tracking-wider text-gray-500 dark:text-gray-400">{m.sites_timing_slowest()}</div>
        {#if offerCapture}
          <div role="status" class="text-[11px] text-gray-500 dark:text-gray-400 text-right">
            {m.sites_timing_captureOffHint()}
            <button type="button" onclick={() => setDebugCapture(true)} class="ml-1 font-medium text-lerd-red hover:underline">{m.sites_timing_captureTurnOn()}</button>
          </div>
        {/if}
      </div>
      <div class="flex flex-col gap-2">
        {#each slowest as r (r.method + r.route)}
          <div class="flex items-center gap-2">
            {#if r.slowest?.rid || r.slowest?.profile_key}
              {const slow = $derived(r.slowest)}
              <button type="button" onclick={() => (inspecting = { ...slow, method: r.method, route: r.route, cold: false })}
                {@attach tooltip(() => m.sites_timing_openSlowest({ ms: fmtMs(slow.millis) }))} aria-label={m.sites_timing_openSlowest({ ms: fmtMs(slow.millis) })}
                class="{slowRowClass} text-left group">
                {@render slowRow(r, true)}
              </button>
            {:else if r.slowest}
              <!-- Nothing of the request is left to open, so say why instead; a button so keyboard focus reaches the tooltip. -->
              {const why = $derived($debugCaptureEnabled ? m.sites_timing_slowestNotKept() : m.sites_timing_slowestCaptureOff())}
              <button type="button" aria-disabled="true" class="{slowRowClass} text-left cursor-default" {@attach tooltip(() => why)} aria-label={why}>{@render slowRow(r, false)}</button>
            {:else}
              <div class={slowRowClass}>{@render slowRow(r, false)}</div>
            {/if}
            <span class="shrink-0 flex items-center gap-2">
              {#if canProfile}
                <button
                  type="button"
                  onclick={() => profileRoute(r)}
                  disabled={arming || !routeUrl(r)}
                  {@attach tooltip(() => routeUrl(r) ? m.sites_reqstats_profile() : m.sites_reqstats_profileOnly())}
                  aria-label={routeUrl(r) ? m.sites_reqstats_profile() : m.sites_reqstats_profileOnly()}
                  class="shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors disabled:opacity-40 disabled:hover:text-gray-500 disabled:hover:bg-transparent"
                >
                  <ProfilerIcon />
                </button>
              {/if}
              {@render inspectBtn(r.route)}
              {@render removeBtn(() => askRemoveRoute(r))}
            </span>
          </div>
        {/each}
      </div>
      {#if profileStatus}
        <div class="mt-2.5 text-[11px] {profileFailed ? 'text-amber-600 dark:text-amber-400' : 'text-gray-500 dark:text-gray-400'}">
          {profileStatus}
        </div>
      {/if}
    </div>

    <!-- routes / recent -->
    <div class="mt-3 rounded-lg border border-gray-200/80 dark:border-lerd-border bg-white dark:bg-lerd-card">
      <div class="flex items-center gap-4 px-3 pt-2.5 border-b border-gray-100 dark:border-lerd-border">
        <button type="button" onclick={() => (tab = 'routes')}
          class="pb-2 text-xs font-medium border-b-2 -mb-px transition-colors {tab === 'routes' ? 'border-lerd-red text-lerd-red' : 'border-transparent text-gray-500 hover:text-gray-700 dark:hover:text-gray-300'}">{m.sites_timing_routes()}</button>
        <button type="button" onclick={() => (tab = 'recent')}
          class="pb-2 text-xs font-medium border-b-2 -mb-px transition-colors {tab === 'recent' ? 'border-lerd-red text-lerd-red' : 'border-transparent text-gray-500 hover:text-gray-700 dark:hover:text-gray-300'}">{m.sites_timing_recent()}</button>
      </div>

      {#if tab === 'routes'}
        <div class="overflow-x-auto">
          <table class="w-full text-xs">
            <thead>
              <tr class="text-[10px] uppercase tracking-wider text-gray-500 dark:text-gray-400">
                <th class="text-left font-semibold px-3 py-2">{m.sites_timing_route()}</th>
                <th class="text-right font-semibold px-3 py-2">p50</th>
                <th class="text-right font-semibold px-3 py-2">p95</th>
                <th class="text-left font-semibold px-3 py-2 w-24">{m.sites_timing_latency()}</th>
                <th class="text-right font-semibold px-3 py-2">{m.sites_timing_requests()}</th>
                <th class="px-2 py-2"></th>
              </tr>
            </thead>
            <tbody>
              {#each data.routes as r (r.method + r.route)}
                <tr class="border-t border-gray-100 dark:border-lerd-border hover:bg-gray-50 dark:hover:bg-white/[0.02]">
                  <td class="px-3 py-2">
                    <span class="flex items-center gap-1.5 min-w-0">
                      <span class="shrink-0 font-mono text-[9px] font-semibold px-1 py-0.5 rounded {methClass(r.method)}">{r.method}</span>
                      <span class="font-mono text-gray-700 dark:text-gray-200 truncate">{r.route.replace(r.method + ' ', '')}</span>
                    </span>
                  </td>
                  <td class="px-3 py-2 text-right tabular-nums text-gray-600 dark:text-gray-300">{fmtMs(r.p50_millis)}</td>
                  <td class="px-3 py-2 text-right tabular-nums font-medium {SEV_TEXT[sev(r.p95_millis)]}">{fmtMs(r.p95_millis)}</td>
                  <td class="px-3 py-2">
                    <span class="block h-1.5 rounded-full bg-gray-100 dark:bg-white/5 overflow-hidden">
                      <span class="block h-full rounded-full {SEV_BG[sev(r.p95_millis)]}" style="width:{(r.p95_millis / routeMax) * 100}%"></span>
                    </span>
                  </td>
                  <td class="px-3 py-2 text-right tabular-nums text-gray-600 dark:text-gray-300">{r.samples.toLocaleString()}</td>
                  <td class="px-2 py-2">
                    <!-- Same 8px between the actions as the slowest-routes and recent rows. -->
                    <span class="flex items-center justify-end gap-2">{@render inspectBtn(r.route)}{@render removeBtn(() => askRemoveRoute(r))}</span>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <div class="divide-y divide-gray-100 dark:divide-lerd-border">
          {#each data.recent as r, i (r.at_millis + '-' + r.uri + '-' + i)}
            <div class="flex items-center gap-3 px-3 py-2 text-xs">
              <span class="shrink-0 font-mono text-[11px] tabular-nums text-gray-500 dark:text-gray-400">{fmtTime(r.at_millis)}</span>
              <span class="shrink-0 font-mono text-[9px] font-semibold px-1 py-0.5 rounded {methClass(r.method)}">{r.method}</span>
              <span class="font-mono text-gray-700 dark:text-gray-200 truncate flex-1 min-w-0">{r.uri}</span>
              {#if r.cold}
                <span class="shrink-0 text-[11px] text-sky-500 dark:text-sky-400" {@attach tooltip(() => m.sites_timing_coldHint())} aria-label={m.sites_timing_cold()}>❄</span>
              {/if}
              <span class="shrink-0 font-mono text-[11px] font-semibold {statusClass(r.status)}">{r.status}</span>
              <span class="shrink-0 tabular-nums font-medium text-right w-16 {r.cold ? 'text-gray-500 dark:text-gray-400' : SEV_TEXT[sev(r.millis)]}">{fmtMs(r.millis)}</span>
              <span class="shrink-0 flex items-center gap-2">
              {#if r.rid || r.profile_key}
                <button
                  type="button"
                  onclick={() => (inspecting = r)}
                  {@attach tooltip(() => m.sites_timing_inspectRequest())}
                  aria-label={m.sites_timing_inspectRequest()}
                  class="shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
                >
                  <Icon name="eye" class="w-3.5 h-3.5" />
                </button>
              {:else}
                <span class="shrink-0 w-6" aria-hidden="true"></span>
              {/if}
              {@render removeBtn(() => askRemoveRequest(r))}
              </span>
            </div>
          {/each}
        </div>
        {#if data.recent_more}
          <div class="py-3 flex justify-center border-t border-gray-100 dark:border-lerd-border">
            <button type="button" onclick={showMoreRecent} class="text-xs rounded-sm border border-gray-300 dark:border-lerd-border px-3 py-1 text-gray-500 dark:text-gray-400 hover:bg-gray-50 dark:hover:bg-white/5">{m.sites_timing_showMore()}</button>
          </div>
        {/if}
      {/if}
    </div>
  {/if}

  {#if removeError}
    <div class="mt-2 text-[11px] text-amber-600 dark:text-amber-400">{removeError}</div>
  {/if}
</section>

<RequestInspectModal {site} request={inspecting} origin={canProfile ? siteURL(site, targetDomain) : ''} onclose={() => (inspecting = null)} />

<Modal open={excludesOpen} title={m.sites_timing_excluded()} onclose={() => (excludesOpen = false)}>
  <div class="px-5 py-4">
    <p class="text-[11px] text-gray-500 dark:text-gray-400">{m.sites_timing_excludedHint()}</p>
    {#if excluded.length === 0}
      <p class="mt-3 text-sm text-gray-500 dark:text-gray-400">{m.sites_timing_excludedNone()}</p>
    {:else}
      <div class="mt-3 flex flex-col gap-1.5">
        {#each excluded as route (route)}
          <div class="flex items-center gap-2">
            <span class="font-mono text-xs text-gray-700 dark:text-gray-200 truncate flex-1 min-w-0">{route}</span>
            <button
              type="button"
              onclick={() => watchAgain(route)}
              {@attach tooltip(() => m.sites_timing_unexclude())}
              aria-label={m.sites_timing_unexclude()}
              class="shrink-0 w-6 h-6 flex items-center justify-center rounded text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
            >
              <Icon name="refresh" class="w-3.5 h-3.5" />
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </div>
</Modal>

<ConfirmModal
  open={pending !== null}
  title={pending?.kind === 'request' ? m.sites_timing_removeRequestTitle() : m.sites_timing_removeRouteTitle()}
  body={pending?.kind === 'request'
    ? m.sites_timing_removeRequestBody({ uri: pending.label })
    : m.sites_timing_removeRouteBody({ route: pending?.label ?? '' })}
  confirmLabel={m.sites_timing_removeConfirm()}
  danger
  loading={removing}
  onconfirm={confirmRemove}
  onclose={() => { if (!removing) pending = null; }}
>
  {#snippet extra()}
    <label class="flex items-start gap-2 text-sm text-gray-700 dark:text-gray-300 cursor-pointer">
      <input type="checkbox" bind:checked={alsoExclude} class="mt-0.5 accent-lerd-red" />
      <span>
        {m.sites_timing_excludeRoute({ route: pending?.route ?? '' })}
        <span class="block text-[11px] text-gray-500 dark:text-gray-400">{m.sites_timing_excludeHint()}</span>
      </span>
    </label>
  {/snippet}
</ConfirmModal>
