<script lang="ts" module>
  // Short ranges read as a clock, longer ones need the day too.
  export function historyTime(at: number, span: number): string {
    const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit' };
    if (span > 60 * 60_000) opts.weekday = 'short';
    return new Date(at).toLocaleString(undefined, opts);
  }
</script>

<script lang="ts">
  import { KIND_LABELS } from './ResourceKinds.svelte';
  import { formatBytes } from '$stores/stats';
  import type { StatsHistory } from '$stores/statsHistory';
  import { KIND_INKS, type KindGroup } from '$lib/resourceKinds';
  import {
    axisLabel,
    niceTicks,
    runs,
    shownKinds,
    stackPoints,
    stackTotal,
    type HistoryMetric,
    type StackPoint
  } from '$lib/resourceHistory';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    history: StatsHistory;
    metric: HistoryMetric;
    /** The window drawn, in unix milliseconds. */
    from: number;
    to: number;
    pinned: number | null;
    onpin: (at: number) => void;
  }
  let { history, metric, from, to, pinned, onpin }: Props = $props();

  // The history keeps no container rows on the Mac, so its vm kind is the whole
  // machine there, not the card's overhead beyond the containers.
  const label = (k: KindGroup) => (k === 'vm' ? m.dashboard_resources_historyKindVm() : KIND_LABELS[k]());

  const HEIGHT = 160;
  const PAD = { top: 8, right: 4, bottom: 18, left: 44 };
  let width = $state(0);
  const plotW = $derived(Math.max(1, (width || 480) - PAD.left - PAD.right));
  const plotH = HEIGHT - PAD.top - PAD.bottom;
  const span = $derived(Math.max(1, to - from));
  const step = $derived(history.step_ms);

  const points = $derived(stackPoints(history, metric));
  const kinds = $derived(shownKinds(points));
  const ticks = $derived(niceTicks(Math.max(0, ...points.map(stackTotal)), metric));
  const top = $derived(ticks[ticks.length - 1] || 1);

  const xt = (t: number) => PAD.left + Math.min(1, Math.max(0, (t - from) / span)) * plotW;
  // A bucket is drawn at its middle, so a point reads as the minutes it averages.
  const x = (at: number) => xt(at + step / 2);
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH;
  const bucketPx = $derived((step / span) * plotW);

  // Each run is stacked kind by kind, bottom up, in the order the card's bar draws them.
  const layers = $derived.by(() => {
    const out: { kind: KindGroup; area: string; line: string }[] = [];
    for (const run of runs(points, step)) {
      // A lone bucket is drawn as wide as it is, or it would vanish into a line.
      const xs = run.length === 1 ? [x(run[0].at) - bucketPx / 2, x(run[0].at) + bucketPx / 2] : run.map((p) => x(p.at));
      const ps: StackPoint[] = run.length === 1 ? [run[0], run[0]] : run;
      const base = ps.map(() => 0);
      for (const kind of kinds) {
        if (ps.every((p) => p.totals[kind] === 0)) continue;
        const upper = ps.map((p, i) => base[i] + p.totals[kind]);
        const along = (vals: number[], idx: number[]) => idx.map((i) => `${xs[i].toFixed(1)},${y(vals[i]).toFixed(1)}`);
        const fwd = ps.map((_, i) => i);
        const line = 'M' + along(upper, fwd).join(' L');
        out.push({ kind, line, area: `${line} L${along(base, [...fwd].reverse()).join(' L')} Z` });
        upper.forEach((v, i) => (base[i] = v));
      }
    }
    return out;
  });

  // Time lerd was not running sits between runs, shaded and named when there is room.
  const gaps = $derived.by(() => {
    const rs = runs(points, step);
    return rs.slice(1).map((r, i) => {
      const x0 = x(rs[i][rs[i].length - 1].at);
      return { x: x0, w: x(r[0].at) - x0 };
    });
  });

  const xTicks = $derived([0, 1, 2, 3].map((i) => from + (span * i) / 3));

  // Hover keeps the time, not the point, so a new metric or range reads fresh totals.
  let hoverAt = $state<number | null>(null);
  const hover = $derived(hoverAt === null ? null : (points.find((p) => p.at === hoverAt) ?? null));
  let svg = $state<SVGSVGElement>();
  function nearest(clientX: number): StackPoint | null {
    const mx = clientX - (svg?.getBoundingClientRect().left ?? 0);
    let best: StackPoint | null = null;
    for (const p of points) if (!best || Math.abs(x(p.at) - mx) < Math.abs(x(best.at) - mx)) best = p;
    return best && Math.abs(x(best.at) - mx) <= Math.max(8, bucketPx * 1.5) ? best : null;
  }
  // A tap brings no move before its click, so the click finds its own point.
  function onclick(e: MouseEvent) {
    const p = nearest(e.clientX);
    if (p) onpin(p.at);
  }

  function onkey(e: KeyboardEvent) {
    if (points.length === 0) return;
    const i = pinned === null ? points.length : points.findIndex((p) => p.at === pinned);
    const next =
      e.key === 'ArrowLeft' ? Math.max(0, i - 1)
      : e.key === 'ArrowRight' ? Math.min(points.length - 1, i + 1)
      : e.key === 'Home' ? 0
      : e.key === 'End' ? points.length - 1
      : -1;
    if (next < 0) return;
    e.preventDefault();
    onpin(points[next].at);
  }

  const value = (v: number) => (metric === 'memory' ? formatBytes(v) : `${v.toFixed(2)}%`);
  const pinnedX = $derived(pinned !== null && points.some((p) => p.at === pinned) ? x(pinned) : null);
</script>

<div class="relative select-none" bind:clientWidth={width}>
  <svg
    bind:this={svg}
    data-history-chart
    role="slider"
    tabindex="0"
    aria-label={m.dashboard_resources_historyChart()}
    aria-valuemin={from}
    aria-valuemax={to}
    aria-valuenow={pinned ?? to}
    aria-valuetext={pinned === null ? m.dashboard_resources_historyNow() : historyTime(pinned, span)}
    width="100%"
    height={HEIGHT}
    class="block cursor-crosshair rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-lerd-red/40"
    onpointermove={(e) => (hoverAt = nearest(e.clientX)?.at ?? null)}
    onpointerleave={() => (hoverAt = null)}
    {onclick}
    onkeydown={onkey}
  >
    {#each ticks as t (t)}
      <line x1={PAD.left} x2={PAD.left + plotW} y1={y(t)} y2={y(t)} class="stroke-gray-200 dark:stroke-white/10" stroke-width="1" />
      <text x={PAD.left - 6} y={y(t)} dy="0.32em" text-anchor="end" class="fill-gray-500 dark:fill-gray-400 text-[10px] tabular-nums">{axisLabel(t, metric, ticks[1])}</text>
    {/each}

    {#each gaps as g, i (i)}
      <rect data-history-gap x={g.x} y={PAD.top} width={g.w} height={plotH} class="fill-gray-100 dark:fill-white/5" />
      {#if g.w > 72}
        <text x={g.x + g.w / 2} y={PAD.top + plotH / 2} dy="0.32em" text-anchor="middle" class="fill-gray-500 dark:fill-gray-400 text-[10px]">{m.dashboard_resources_notRunning()}</text>
      {/if}
    {/each}

    {#each layers as l, i (i)}
      <g data-history-layer={l.kind} class={KIND_INKS[l.kind]}>
        <path d={l.area} fill="currentColor" fill-opacity="0.7" />
        <path d={l.line} fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
      </g>
    {/each}

    {#if pinnedX !== null}
      <line data-history-pin x1={pinnedX} x2={pinnedX} y1={PAD.top} y2={PAD.top + plotH} class="stroke-gray-700 dark:stroke-gray-200" stroke-width="1.5" stroke-dasharray="4 3" />
    {/if}
    {#if hover}
      <line x1={x(hover.at)} x2={x(hover.at)} y1={PAD.top} y2={PAD.top + plotH} class="stroke-gray-400 dark:stroke-gray-500" stroke-width="1" />
    {/if}

    {#each xTicks as t, i (i)}
      <text
        x={xt(t)}
        y={HEIGHT - 4}
        text-anchor={i === 0 ? 'start' : i === xTicks.length - 1 ? 'end' : 'middle'}
        class="fill-gray-500 dark:fill-gray-400 text-[10px] tabular-nums"
      >{historyTime(t, span)}</text>
    {/each}
  </svg>

  {#if hover}
    {const hx = $derived(x(hover.at))}
    <div
      data-history-tooltip
      class="pointer-events-none absolute top-1 z-10 min-w-36 rounded-md border border-gray-200 dark:border-lerd-border bg-white/95 dark:bg-lerd-card/95 px-2.5 py-1.5 text-xs shadow-lg"
      style={hx > (width || 480) / 2 ? `right: ${(width || 480) - hx + 8}px` : `left: ${hx + 8}px`}
    >
      <div class="mb-1 text-[10px] text-gray-500 dark:text-gray-400">{historyTime(hover.at, span)}</div>
      {#each kinds as k (k)}
        <div class="flex items-center gap-2">
          <span class="shrink-0 w-2.5 h-2.5 rounded-sm bg-current {KIND_INKS[k]}"></span>
          <span class="flex-1 text-gray-600 dark:text-gray-300">{label(k)}</span>
          <span class="font-mono tabular-nums text-gray-800 dark:text-gray-100">{value(hover.totals[k])}</span>
        </div>
      {/each}
    </div>
  {/if}

  {#if kinds.length > 1}
    <div class="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 pl-11 text-[10px] text-gray-500 dark:text-gray-400">
      {#each kinds as k (k)}
        <span class="inline-flex items-center gap-1"><span class="w-2 h-2 rounded-sm bg-current {KIND_INKS[k]}"></span>{label(k)}</span>
      {/each}
    </div>
  {/if}
</div>
