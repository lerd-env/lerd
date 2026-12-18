import { render, fireEvent, waitFor, within } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { tick } from 'svelte';
import ResourcesListModal from './ResourcesListModal.svelte';
import type { ContainerStat } from '$stores/stats';
import type { StatsHistory } from '$stores/statsHistory';

const loadStatsHistory = vi.fn();
vi.mock('$stores/statsHistory', () => ({ loadStatsHistory: (r: string) => loadStatsHistory(r) }));

const MIN = 60_000;
const row = (name: string, over: Partial<ContainerStat>): ContainerStat => ({
  name,
  cpu_percent: 0,
  mem_bytes: 0,
  mem_limit_bytes: 0,
  mem_percent: 0,
  ...over
});
const live = [row('lerd-mysql', { kind: 'service', mem_bytes: 300 }), row('lerd-ui', { kind: 'lerd', mem_bytes: 50 })];

// Two runs an hour apart, the later one with a worker that is not running now.
function history(range = '1h'): StatsHistory {
  const now = Date.now();
  const at = (minsAgo: number) => Math.floor((now - minsAgo * MIN) / MIN) * MIN;
  return {
    range: range as StatsHistory['range'],
    step_ms: MIN,
    series: [
      { name: 'lerd-mysql', kind: 'service' },
      { name: 'lerd-queue-acme', kind: 'worker', site: 'acme', worker: 'queue' }
    ],
    points: [
      { at: at(50), host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 200, cpu_percent: 1 }] },
      { at: at(49), host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 210, cpu_percent: 1 }] },
      { at: at(5), host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 400, cpu_percent: 2 }, { s: 1, mem_bytes: 90, cpu_percent: 3 }] },
      { at: at(4), host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 410, cpu_percent: 2 }, { s: 1, mem_bytes: 95, cpu_percent: 3 }] }
    ]
  };
}

const listed = () =>
  [...document.querySelectorAll('[role="dialog"] [data-resources-list] [data-resource-row]')].map((r) => r.getAttribute('data-resource-row'));

function open(props: Partial<{ open: boolean; rows: ContainerStat[]; kind: 'all' | 'sites' }> = {}) {
  return render(ResourcesListModal, {
    open: true,
    rows: live,
    kinds: ['services', 'lerd'],
    kind: 'all',
    onkind: () => {},
    onclose: () => {},
    ...props
  });
}

describe('Everything running history', () => {
  beforeEach(() => {
    // The chart measures its width, which jsdom has no observer for.
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
    loadStatsHistory.mockReset();
    loadStatsHistory.mockImplementation(async (r: string) => history(r));
  });

  // A week of history is the costliest read lerd-ui serves, so the card's poll
  // handing the dialog fresh rows must not fetch it again.
  it('fetches as it opens and on a new range, never on a poll', async () => {
    const view = open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    expect(loadStatsHistory).toHaveBeenCalledTimes(1);
    expect(loadStatsHistory).toHaveBeenLastCalledWith('1h');

    await view.rerender({ rows: [...live] });
    await tick();
    expect(loadStatsHistory).toHaveBeenCalledTimes(1);

    await fireEvent.click(view.getByRole('button', { name: '24h' }));
    expect(loadStatsHistory).toHaveBeenCalledTimes(2);
    expect(loadStatsHistory).toHaveBeenLastCalledWith('24h');

    await fireEvent.click(within(view.getByRole('group', { name: 'Chart shows' })).getByRole('button', { name: 'CPU' }));
    expect(loadStatsHistory).toHaveBeenCalledTimes(2);
  });

  it('stacks the chart by the card kinds and leaves the time lerd was off as a gap', async () => {
    open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    expect([...document.querySelectorAll('[data-history-layer]')].map((l) => l.getAttribute('data-history-layer'))).toEqual(['services', 'services', 'sites']);
    expect(document.querySelectorAll('[data-history-gap]')).toHaveLength(1);
  });

  // Pinning a minute swaps the live list for what ran then, the stopped worker included.
  it('lists what was running at a pinned minute until it is let go', async () => {
    const view = open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    expect(listed()).toEqual(['mysql', 'ui']);

    await fireEvent.keyDown(document.querySelector('[data-history-chart]')!, { key: 'ArrowLeft' });
    expect(document.querySelector('[data-history-pin]')).not.toBeNull();
    expect(document.querySelector('[data-history-pinned]')?.textContent).toContain('Pinned');
    expect(listed()).toEqual(['mysql', 'queue-acme']);
    expect(view.getByRole('button', { name: 'Sites' })).toBeTruthy();

    await fireEvent.click(document.querySelector('[data-history-unpin]')!);
    expect(listed()).toEqual(['mysql', 'ui']);
    expect(document.querySelector('[data-history-pin]')).toBeNull();
  });

  it('shows each kind at the hovered minute', async () => {
    open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    const chart = document.querySelector('[data-history-chart]')!;
    // jsdom lays nothing out, so the chart draws at its 480px fallback with now at
    // its right edge, which puts the newest bucket's middle at about 444 to 451.
    await fireEvent.pointerMove(chart, { clientX: 449 });
    const tip = document.querySelector('[data-history-tooltip]')?.textContent?.replace(/\s+/g, ' ') ?? '';
    expect(tip).toContain('Services 410 B');
    expect(tip).toContain('Sites 95 B');
  });

  // The history holds no container rows on the Mac, so its vm kind is the whole
  // machine there, not what it holds beyond the containers as on the card.
  it('names the vm kind as the whole machine, not its overhead', async () => {
    const at = Math.floor((Date.now() - 4 * MIN) / MIN) * MIN;
    loadStatsHistory.mockImplementation(async () => ({
      range: '1h',
      step_ms: MIN,
      series: [{ name: 'podman-machine-default', kind: 'vm' }, { name: 'lerd-ui', kind: 'lerd' }],
      points: [{ at, host_mem_bytes: 0, rows: [{ s: 0, mem_bytes: 7000, cpu_percent: 2 }, { s: 1, mem_bytes: 50, cpu_percent: 1 }] }]
    }));
    open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.pointerMove(document.querySelector('[data-history-chart]')!, { clientX: 449 });
    const tip = document.querySelector('[data-history-tooltip]')?.textContent?.replace(/\s+/g, ' ') ?? '';
    expect(tip).toContain('Podman VM');
    expect(document.querySelector('[role="dialog"]')?.textContent).not.toContain('VM overhead');
  });

  // An older load answering after a newer one for the same range, here a failure
  // arriving late, must not replace the chart the newer one drew.
  it('keeps the latest load when an older one answers late', async () => {
    let failFirst!: (e: Error) => void;
    loadStatsHistory.mockImplementationOnce(() => new Promise((_, reject) => (failFirst = reject)));
    const view = open();
    await fireEvent.click(view.getByRole('button', { name: '24h' }));
    await fireEvent.click(view.getByRole('button', { name: '1h' }));
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    failFirst(new Error('late'));
    await new Promise((r) => setTimeout(r, 0));
    await tick();
    expect(document.querySelector('[data-history-chart]')).not.toBeNull();
    expect(document.querySelector('[data-history-empty]')).toBeNull();
  });

  // The points carry the server's time, so a browser whose clock is off must
  // still draw them where they fall in the window, not squeezed to one edge.
  it('ends the window at the server time, not the browser clock', async () => {
    const h = history();
    const serverNow = Date.now();
    loadStatsHistory.mockImplementation(async () => ({ ...h, now: serverNow }));
    vi.spyOn(Date, 'now').mockReturnValue(serverNow + 30 * MIN);
    try {
      open();
      await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
      await fireEvent.pointerMove(document.querySelector('[data-history-chart]')!, { clientX: 449 });
      const tip = document.querySelector('[data-history-tooltip]')?.textContent?.replace(/\s+/g, ' ') ?? '';
      expect(tip).toContain('Services 410 B');
    } finally {
      vi.restoreAllMocks();
    }
  });

  // A tap brings no pointer move before its click, so the click alone must pin.
  it('pins from a click with no hover before it', async () => {
    open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.click(document.querySelector('[data-history-chart]')!, { clientX: 449 });
    expect(listed()).toEqual(['mysql', 'queue-acme']);
  });

  it('lets go of a kind filter once its kind is gone', async () => {
    const onkind = vi.fn();
    render(ResourcesListModal, { open: true, rows: live, kinds: ['services', 'lerd'], kind: 'sites', onkind, onclose: () => {} });
    await waitFor(() => expect(onkind).toHaveBeenCalledWith('all'));
  });

  // The old range's chart would read as the one now selected.
  it('drops the old chart when a new range fails to load', async () => {
    const view = open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    loadStatsHistory.mockRejectedValueOnce(new Error('boom'));
    await fireEvent.click(view.getByRole('button', { name: '7d' }));
    await waitFor(() => expect(document.querySelector('[data-history-empty]')?.textContent).toContain('unavailable'));
    expect(document.querySelector('[data-history-chart]')).toBeNull();
  });

  // A wider range's bucket starts earlier, which must not move the moment picked.
  it('keeps a pinned minute through a wider range and back', async () => {
    const fine = history('1h');
    const coarse = { ...history('7d'), step_ms: 85 * MIN, points: [{ ...fine.points[3], at: fine.points[3].at - 60 * MIN }] };
    loadStatsHistory.mockImplementation(async (r: string) => (r === '7d' ? coarse : fine));
    const view = open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.keyDown(document.querySelector('[data-history-chart]')!, { key: 'End' });
    const label = () => document.querySelector('[data-history-pinned]')?.textContent;
    const first = label();
    await fireEvent.click(view.getByRole('button', { name: '7d' }));
    await waitFor(() => expect(label()).not.toBe(first));
    await fireEvent.click(view.getByRole('button', { name: '1h' }));
    await waitFor(() => expect(label()).toBe(first));
  });

  // Hovering keeps the moment, so switching metric re-reads its totals.
  it('reads the hovered totals in the metric now shown', async () => {
    const view = open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.pointerMove(document.querySelector('[data-history-chart]')!, { clientX: 449 });
    await fireEvent.click(within(view.getByRole('group', { name: 'Chart shows' })).getByRole('button', { name: 'CPU' }));
    const tip = document.querySelector('[data-history-tooltip]')?.textContent?.replace(/\s+/g, ' ') ?? '';
    expect(tip).toContain('Services 2.00%');
    expect(tip).toContain('Sites 3.00%');
  });

  it('sorts the list by the metric picked on the chart until a header is clicked', async () => {
    const rows = [row('lerd-mysql', { kind: 'service', mem_bytes: 300, cpu_percent: 1 }), row('lerd-ui', { kind: 'lerd', mem_bytes: 50, cpu_percent: 9 })];
    const view = open({ rows });
    const metric = within(view.getByRole('group', { name: 'Chart shows' }));
    expect(listed()).toEqual(['mysql', 'ui']);
    await fireEvent.click(metric.getByRole('button', { name: 'CPU' }));
    expect(listed()).toEqual(['ui', 'mysql']);
    await fireEvent.click(document.querySelector('[data-resources-sort="memory"]')!);
    expect(listed()).toEqual(['mysql', 'ui']);
    await fireEvent.click(metric.getByRole('button', { name: 'Memory' }));
    await fireEvent.click(metric.getByRole('button', { name: 'CPU' }));
    expect(listed()).toEqual(['ui', 'mysql']);
  });

  it('lists a minute that holds one name in two series', async () => {
    const h = history();
    h.series.push({ name: 'lerd-mysql', kind: 'service', site: 'acme' });
    h.points[3].rows.push({ s: 2, mem_bytes: 5, cpu_percent: 0 });
    loadStatsHistory.mockResolvedValue(h);
    open();
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.keyDown(document.querySelector('[data-history-chart]')!, { key: 'End' });
    expect(listed()).toEqual(['mysql', 'queue-acme']);
  });

  it('says so when nothing has been recorded yet', async () => {
    loadStatsHistory.mockResolvedValue({ range: '1h', step_ms: MIN, series: [], points: [] });
    open();
    await waitFor(() => expect(document.querySelector('[data-history-empty]')?.textContent).toContain('No history yet'));
  });
});

describe('Everything running, by site', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
    loadStatsHistory.mockReset();
    loadStatsHistory.mockImplementation(async (r: string) => history(r));
  });

  const siteRows = [
    row('lerd-queue-acme', { kind: 'worker', site: 'acme', worker: 'queue', mem_bytes: 40, cpu_percent: 2.5 }),
    row('lerd-horizon-acme', { kind: 'worker', site: 'acme', worker: 'horizon', mem_bytes: 50, cpu_percent: 0.5 }),
    row('lerd-fp-blog', { kind: 'site_runtime', site: 'blog', mem_bytes: 60, cpu_percent: 5 }),
    row('lerd-native-php85', { kind: 'native_php', mem_bytes: 500, cpu_percent: 9 }),
    ...live
  ];
  const groups = () =>
    [...document.querySelectorAll('[role="dialog"] [data-site-group]')].map((g) => g.textContent?.replace(/\s+/g, ' ').trim());

  it('groups the sites under a total each, with the shared runtimes last', async () => {
    open({ rows: siteRows, kind: 'sites' });
    expect(groups()).toEqual(['acme 90 B 3.00%', 'blog 60 B 5.00%', 'Shared 500 B 9.00%']);
    expect(listed()).toEqual(['horizon-acme', 'queue-acme', 'fp-blog', 'native-php85']);
    expect(document.querySelector('[data-site-total-hint]')).not.toBeNull();
    expect(document.querySelector('[data-resource-row="horizon-acme"]')?.textContent).toContain('horizon');
  });

  it('ranks the sites by CPU with the list', async () => {
    open({ rows: siteRows, kind: 'sites' });
    await fireEvent.click(document.querySelector('[data-resources-sort="cpu"]')!);
    expect(groups()).toEqual(['blog 60 B 5.00%', 'acme 90 B 3.00%', 'Shared 500 B 9.00%']);
    expect(listed()).toEqual(['fp-blog', 'queue-acme', 'horizon-acme', 'native-php85']);
  });

  it('keeps every other filter as a flat list', async () => {
    open({ rows: siteRows, kind: 'all' });
    expect(groups()).toEqual([]);
    expect(document.querySelector('[data-site-total-hint]')).toBeNull();
    expect(listed()).toEqual(['native-php85', 'mysql', 'fp-blog', 'horizon-acme', 'ui', 'queue-acme']);
  });

  it('groups what was running at a pinned minute', async () => {
    open({ rows: siteRows, kind: 'sites' });
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.keyDown(document.querySelector('[data-history-chart]')!, { key: 'End' });
    expect(groups()).toEqual(['acme 95 B 3.00%']);
    expect(listed()).toEqual(['queue-acme']);
  });

  // An instance runs the same workers as its app, so a pinned minute keeps them apart by it.
  it("names an instance's workers at a pinned minute", async () => {
    const h = history();
    h.series.push({ name: 'lerd-queue-acme-staging', kind: 'worker', site: 'acme', worker: 'queue', instance: 'staging' });
    h.points[3].rows.push({ s: 2, mem_bytes: 20, cpu_percent: 1 });
    loadStatsHistory.mockResolvedValue(h);
    open({ rows: siteRows, kind: 'sites' });
    await waitFor(() => expect(document.querySelector('[data-history-chart]')).not.toBeNull());
    await fireEvent.keyDown(document.querySelector('[data-history-chart]')!, { key: 'End' });
    const label = (n: string) => document.querySelector(`[data-resource-row="${n}"]`)?.textContent?.replace(/\s+/g, ' ').trim();
    expect(label('queue-acme')).toMatch(/^queue /);
    expect(label('queue-acme-staging')).toMatch(/^queue \(staging\) /);
  });
});
