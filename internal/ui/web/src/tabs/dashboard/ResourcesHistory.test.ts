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

function open(props: Partial<{ open: boolean; rows: ContainerStat[] }> = {}) {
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

  it('says so when nothing has been recorded yet', async () => {
    loadStatsHistory.mockResolvedValue({ range: '1h', step_ms: MIN, series: [], points: [] });
    open();
    await waitFor(() => expect(document.querySelector('[data-history-empty]')?.textContent).toContain('No history yet'));
  });
});
