import { describe, it, expect, vi } from 'vitest';
import { render, fireEvent, waitFor } from '@testing-library/svelte';
import { get } from 'svelte/store';
import { modal } from '$stores/modals';
import { runtimes, setSiteRuntimeVersion } from '$stores/runtimes';

vi.mock('$stores/runtimes', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/runtimes')>();
  return { ...actual, loadRuntimes: vi.fn(), setSiteRuntimeVersion: vi.fn(async () => ({ ok: true })) };
});
import SiteControls from './SiteControls.svelte';
import type { Site } from '$stores/sites';

const site = (over: Partial<Site> = {}): Site =>
  ({ domain: 'app.test', name: 'app', custom_container: true, container_port: 80, ...over }) as Site;

describe('SiteControls build badge', () => {
  it('names a failed image build', () => {
    const { getByText } = render(SiteControls, { props: { site: site({ container_build_failed: true }) } });
    expect(getByText('build failed').getAttribute('title')).toContain('previous image');
  });

  it('stays out of the way otherwise', () => {
    const { queryByText } = render(SiteControls, { props: { site: site() } });
    expect(queryByText('build failed')).toBeNull();
  });
});

describe('SiteControls proxy badge', () => {
  const proxy = (over: Partial<Site> = {}) => site({ custom_container: false, host_proxy: true, host_port: 3000, ...over });
  const build = (state: string, built: boolean) => ({ enabled: true, state, built, lines: ['   Compiling x'] });

  it('shows a small compiling spinner while the first build runs, and no build output', () => {
    const { getByTestId } = render(SiteControls, { props: { site: proxy(), build: build('building', false) } });
    const badge = getByTestId('proxy-badge');
    expect(badge.textContent).toMatch(/Proxy :3000\s*Compiling/);
    expect(badge.querySelector('.animate-spin')).not.toBeNull();
    expect(badge.textContent).not.toContain('Compiling x');
  });

  it('says rebuilding after a first build, and failed when it broke', () => {
    expect(render(SiteControls, { props: { site: proxy(), build: build('building', true) } }).getByTestId('proxy-badge').textContent).toMatch(/Rebuilding/);
    expect(render(SiteControls, { props: { site: proxy(), build: build('failed', true) } }).getAllByTestId('proxy-badge')[1].textContent).toMatch(/failed/i);
  });

  it('is the plain badge between builds', () => {
    const badge = render(SiteControls, { props: { site: proxy(), build: build('built', true) } }).getByTestId('proxy-badge');
    expect(badge.textContent?.trim()).toBe('Proxy :3000');
  });
});

// Like Node's: a site picks one of the versions mise holds for each runtime it runs.
describe('SiteControls runtime version', () => {
  const rust = {
    tool: 'rust@latest', name: 'rust', label: 'Rust', installed: true, frameworks: ['Axum'],
    version: '1.82.0', other_versions: ['1.80.1'], sites: ['app.test'], sites_by_version: { '1.82.0': ['app.test'] }
  };

  it('shows the default and pins another version for the site', async () => {
    runtimes.set([rust]);
    const page = render(SiteControls, { props: { site: site({ custom_container: false, host_proxy: true, host_port: 3000 }) } });
    await fireEvent.click(page.getByRole('button', { name: /Rust 1\.82\.0 \(default\)/ }));
    await fireEvent.click(page.getByRole('option', { name: 'Rust 1.80.1' }));
    expect(setSiteRuntimeVersion).toHaveBeenCalledWith('rust@latest', 'app.test', '1.80.1');
  });

  it('is not there for a site that does not run the runtime', () => {
    runtimes.set([{ ...rust, sites: ['other.test'], sites_by_version: { '1.82.0': ['other.test'] } }]);
    const page = render(SiteControls, { props: { site: site({ custom_container: false, host_proxy: true, host_port: 3000 }) } });
    expect(page.queryByRole('button', { name: /Rust/ })).toBeNull();
  });

  // A pin that equals the default still reads as a pin, so it can be dropped.
  it('shows a pin to the default version as a pin and drops it', async () => {
    vi.mocked(setSiteRuntimeVersion).mockClear();
    runtimes.set([{ ...rust, site_pins: { 'app.test': '1.82.0' } }]);
    const page = render(SiteControls, { props: { site: site({ custom_container: false, host_proxy: true, host_port: 3000 }) } });
    await fireEvent.click(page.getByRole('button', { name: /^Rust 1\.82\.0$/ }));
    await fireEvent.click(page.getByRole('option', { name: /Rust 1\.82\.0 \(default\)/ }));
    expect(setSiteRuntimeVersion).toHaveBeenCalledWith('rust@latest', 'app.test', '');
  });

  // The default appears once, as the default, unless the site pins that very version.
  it('lists the default version once', async () => {
    runtimes.set([rust]);
    const page = render(SiteControls, { props: { site: site({ custom_container: false, host_proxy: true, host_port: 3000 }) } });
    await fireEvent.click(page.getByRole('button', { name: /Rust 1\.82\.0 \(default\)/ }));
    expect(page.getAllByRole('option', { name: /Rust 1\.82\.0/ })).toHaveLength(1);
    expect(page.getByRole('option', { name: 'Rust 1.80.1' })).toBeTruthy();
  });
});

// A worker the picked instance runs shows and toggles that instance's copy.
describe('SiteControls on an app with instances', () => {
  const app = site({
    custom_container: false,
    has_queue_worker: true,
    queue_running: true,
    framework_workers: [{ name: 'vite', label: 'Vite', running: false }],
    instances: [
      { name: 'eu', domain: 'eu.app.test', workers: [{ name: 'queue', label: 'Queue Worker', running: true }] },
      { name: 'us', domain: 'us.app.test', workers: [{ name: 'queue', label: 'Queue Worker', running: false }] }
    ]
  });
  const queueOn = (instance: string) =>
    render(SiteControls, { props: { site: app, instance } })
      .getAllByRole('button', { name: 'Queue' })
      .at(-1)!
      .className.includes('bg-emerald-50/60');

  it("shows the picked instance's state of a worker it runs", () => {
    expect(queueOn('eu')).toBe(true);
    expect(queueOn('us')).toBe(false);
  });

  it("starts only the picked instance's copy", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    );
    vi.stubGlobal('fetch', fetchMock);
    const page = render(SiteControls, { props: { site: app, instance: 'us' } });
    await fireEvent.click(page.getByRole('button', { name: 'Queue' }));
    const urls = fetchMock.mock.calls.map((c) => String(c[0]));
    expect(urls).toContainEqual(expect.stringMatching(/\/api\/sites\/app\.test\/worker:queue:start\?instance=us$/));
    vi.unstubAllGlobals();
  });

  // A worker run once is the main's, shared by every instance, so it shows on the main alone.
  it('shows a worker run once on the main only', () => {
    const vite = (instance: string) => {
      const { container, unmount } = render(SiteControls, { props: { site: app, instance } });
      const n = [...container.querySelectorAll('button')].filter((b) => b.textContent?.trim() === 'Vite').length;
      unmount();
      return n;
    };
    expect(vite('')).toBe(1);
    expect(vite('us')).toBe(0);
  });

  // stripe listen runs once for the site, so an instance has no copy of its own to toggle.
  it('shows Stripe on the main only', () => {
    const withStripe = site({ ...app, stripe_secret_set: true });
    const stripe = (instance: string) => {
      const { container, unmount } = render(SiteControls, { props: { site: withStripe, instance } });
      const n = [...container.querySelectorAll('button')].filter((b) => b.textContent?.trim() === 'Stripe').length;
      unmount();
      return n;
    };
    expect(stripe('')).toBe(1);
    expect(stripe('us')).toBe(0);
  });

  // The server refuses a start it cannot make, such as an instance that does not run the worker.
  it("shows why the server refused the picked instance's start", async () => {
    vi.stubGlobal('fetch', vi.fn(async () =>
      new Response(JSON.stringify({ ok: false, error: 'instance us does not run queue' }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    ));
    const page = render(SiteControls, { props: { site: app, instance: 'us' } });
    await fireEvent.click(page.getByRole('button', { name: 'Queue' }));
    await waitFor(() => expect(get(modal).error?.message).toBe('instance us does not run queue'));
    modal.set({ kind: null });
    vi.unstubAllGlobals();
  });

  it("hides a worker the picked instance does not run, and toggles a worktree's instance copy", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    );
    vi.stubGlobal('fetch', fetchMock);
    const wt = site({
      ...app,
      has_schedule_worker: true,
      instances: [...(app.instances || []), { name: 'ap', domain: 'ap.app.test', workers: [{ name: 'schedule', label: 'Schedule' }] }],
      worktrees: [
        {
          branch: 'feat',
          domain: 'feat.app.test',
          path: '/home/u/app-feat',
          framework_workers: [{ name: 'queue', label: 'Queue' }],
          instance_workers: { us: [{ name: 'queue', label: 'Queue', running: true }] }
        }
      ]
    });
    expect(render(SiteControls, { props: { site: wt, instance: 'ap' } }).queryAllByRole('button', { name: 'Queue' })).toHaveLength(0);

    const page = render(SiteControls, { props: { site: wt, instance: 'us', activeWorktreeBranch: 'feat' } });
    await fireEvent.click(page.getByRole('button', { name: 'Queue' }));
    expect(fetchMock.mock.calls.map((c) => String(c[0]))).toContainEqual(
      expect.stringMatching(/\/worker:queue:stop\?branch=feat&instance=us$/)
    );
    vi.unstubAllGlobals();
  });
});

// A site plugin process is a worker the plugin brings: a switch like the rest,
// asleep while the site sleeps.
describe('SiteControls plugin processes', () => {
  it('toggles a site plugin process like a worker', async () => {
    const calls: string[] = [];
    vi.stubGlobal('fetch', vi.fn(async (url: string) => { calls.push(String(url)); return new Response('{"ok":true}'); }));
    const page = render(SiteControls, {
      props: {
        site: site({
          custom_container: false,
          plugin_processes: [{ name: 'plugin-relay-tunnel', label: 'relay/tunnel', running: true }]
        })
      }
    });
    const tunnel = page.getAllByRole('button', { name: /relay\/tunnel/ })[0];
    expect(tunnel.hasAttribute('disabled')).toBe(false);
    await fireEvent.click(tunnel);
    expect(calls.some((u) => u.includes('worker:plugin-relay-tunnel:stop'))).toBe(true);
    vi.unstubAllGlobals();
  });

  // A plugin's site process runs once for the site, so an instance has no copy of it.
  it('shows a plugin process on the main and not on a picked instance', () => {
    const withProcess = site({ plugin_processes: [{ name: 'plugin-relay-tunnel', label: 'relay/tunnel', running: true }] });
    const shown = (instance: string) => {
      const { queryAllByRole, unmount } = render(SiteControls, { props: { site: withProcess, instance } });
      const n = queryAllByRole('button', { name: /relay\/tunnel/ }).length;
      unmount();
      return n > 0;
    };
    expect(shown('')).toBe(true);
    expect(shown('us')).toBe(false);
  });
});
