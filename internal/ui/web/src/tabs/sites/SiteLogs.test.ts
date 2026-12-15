import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, afterEach, vi } from 'vitest';
import { tick } from 'svelte';
import SiteLogs from './SiteLogs.svelte';
import { routeRest } from '$stores/route';
import type { Site } from '$stores/sites';

function site(over: Partial<Site> = {}): Site {
  return { domain: 'app.test', name: 'app', uses_php: true, ...over } as Site;
}

describe('SiteLogs tabs', () => {
  afterEach(() => routeRest.set(''));

  it('keeps a stopped worker tab so its logs stay readable', () => {
    const { getByText } = render(SiteLogs, {
      props: {
        site: site({
          has_queue_worker: true,
          queue_running: false,
          framework_workers: [{ name: 'vite', label: 'Vite', running: false }]
        })
      }
    });
    expect(getByText('Queue')).toBeTruthy();
    expect(getByText('Vite')).toBeTruthy();
  });

  it('keeps a stopped plugin process tab, as its worker control links to it', () => {
    const { getByText } = render(SiteLogs, {
      props: {
        site: site({
          plugin_processes: [{ name: 'plugin-relay-tunnel', label: 'relay/tunnel', running: false }]
        })
      }
    });
    expect(getByText('relay/tunnel')).toBeTruthy();
  });

  it('marks a failing worker so it stands out from a stopped one', () => {
    const { getByText } = render(SiteLogs, {
      props: {
        site: site({
          has_queue_worker: true,
          queue_failing: true,
          framework_workers: [{ name: 'vite', label: 'Vite', running: false }]
        })
      }
    });
    expect(getByText('Queue !')).toBeTruthy();
  });

  it('offers no worker tab for a site that has none', () => {
    const { queryByText } = render(SiteLogs, { props: { site: site() } });
    expect(queryByText('Queue')).toBeNull();
    expect(queryByText('Vite')).toBeNull();
  });
});

describe('SiteLogs source deep link', () => {
  afterEach(() => routeRest.set(''));

  it('opens the source the route names, so a worker toggle can link at it', () => {
    routeRest.set('app.test/logs/worker:vite');
    const { getByText } = render(SiteLogs, {
      props: {
        site: site({
          has_queue_worker: true,
          framework_workers: [{ name: 'vite', label: 'Vite', running: true }]
        })
      }
    });
    expect(getByText('Vite').className).toContain('text-lerd-red');
    expect(getByText('Queue').className).not.toContain('text-lerd-red');
  });

  it('mirrors a tab click into the hash so the link stays live', async () => {
    routeRest.set('app.test/logs/worker:vite');
    const { getByText } = render(SiteLogs, {
      props: {
        site: site({
          has_queue_worker: true,
          framework_workers: [{ name: 'vite', label: 'Vite', running: true }]
        })
      }
    });
    await fireEvent.click(getByText('Queue'));
    expect(location.hash).toBe('#sites/app.test/logs/queue');
  });
});

describe('SiteLogs on an app with instances', () => {
  const urls: string[] = [];
  class StubEventSource {
    constructor(url: string) {
      urls.push(url);
    }
    addEventListener() {}
    close() {}
  }
  afterEach(() => {
    routeRest.set('');
    urls.length = 0;
    vi.unstubAllGlobals();
  });

  const withInstances = site({
    has_queue_worker: true,
    queue_running: true,
    framework_workers: [{ name: 'vite', label: 'Vite' }],
    instances: [
      { name: 'eu', domain: 'eu.app.test', workers: [{ name: 'queue', label: 'Queue Worker', running: true }] },
      { name: 'us', domain: 'us.app.test', workers: [{ name: 'queue', label: 'Queue Worker' }] }
    ]
  });

  // One Queue tab however many instances run it, streaming the picked one's unit.
  it("keeps one tab per worker and streams the picked instance's copy", async () => {
    vi.stubGlobal('EventSource', StubEventSource);
    routeRest.set('app.test/logs/queue');
    const { getAllByText, rerender } = render(SiteLogs, { props: { site: withInstances, instance: 'eu' } });
    expect(getAllByText(/Queue/)).toHaveLength(1);
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app\/queue\/eu\/logs$/);

    await rerender({ site: withInstances, instance: 'us' });
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app\/queue\/us\/logs$/);
  });

  // A worker run once, such as Vite, is the main's: an instance's logs list only
  // the instance's own copies, as its workers bar does.
  it("lists a worker run once on the main only", async () => {
    vi.stubGlobal('EventSource', StubEventSource);
    const { queryByText, rerender } = render(SiteLogs, { props: { site: withInstances, instance: 'eu' } });
    expect(queryByText('Vite')).toBeNull();
    await rerender({ site: withInstances, instance: '' });
    expect(queryByText('Vite')).not.toBeNull();
  });

  it("streams a worker run once, and a worktree's own unit, without the instance", async () => {
    vi.stubGlobal('EventSource', StubEventSource);
    routeRest.set('app.test/logs/worker:vite');
    const { rerender } = render(SiteLogs, { props: { site: withInstances } });
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app\/vite\/logs$/);

    const wt = site({ ...withInstances, worktrees: [{ branch: 'feat', domain: 'feat.app.test', path: '/home/u/app-feat', unit_slug: 'app-feat', framework_workers: [{ name: 'queue', running: true }] }] });
    await rerender({ site: wt, activeWorktreeBranch: 'feat' });
    routeRest.set('feat.app.test/logs/worker:queue');
    await tick();
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app-app-feat\/queue\/logs$/);
  });

  it("streams the picked instance's worktree copy, and drops a worker it does not run", async () => {
    vi.stubGlobal('EventSource', StubEventSource);
    routeRest.set('app.test/logs/worker:queue');
    const wt = site({
      ...withInstances,
      worktrees: [
        {
          branch: 'feat',
          domain: 'feat.app.test',
          path: '/home/u/app-feat',
          unit_slug: 'app-feat',
          framework_workers: [{ name: 'queue' }, { name: 'schedule' }],
          instance_workers: { eu: [{ name: 'queue', running: true }, { name: 'schedule' }], us: [{ name: 'queue' }] }
        }
      ]
    });
    const { queryByText } = render(SiteLogs, { props: { site: wt, instance: 'us', activeWorktreeBranch: 'feat' } });
    await tick();
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app\/queue\/us\/app-feat\/logs$/);
    expect(queryByText('schedule')).toBeNull();
  });

  // A dotted folder (acme.com-feat) names its units with dashes, which is what the route takes.
  it('names a dotted worktree folder by its unit slug', async () => {
    vi.stubGlobal('EventSource', StubEventSource);
    routeRest.set('app.test/logs/worker:queue');
    const wt = site({
      ...withInstances,
      worktrees: [
        {
          branch: 'feat',
          domain: 'feat.app.test',
          path: '/home/u/acme.com-feat',
          unit_slug: 'acme-com-feat',
          framework_workers: [{ name: 'queue' }],
          instance_workers: { eu: [{ name: 'queue', running: true }] }
        }
      ]
    });
    render(SiteLogs, { props: { site: wt, instance: 'eu', activeWorktreeBranch: 'feat' } });
    await tick();
    expect(urls.at(-1)).toMatch(/\/api\/worker\/app\/queue\/eu\/acme-com-feat\/logs$/);
  });
});
