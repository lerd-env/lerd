import { render, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import Harness from './SiteHeader.test.svelte';
import type { Site } from '$stores/sites';
import { frameworkMarks } from '$stores/frameworkMarks';
import { accessMode } from '$stores/accessMode';
import { editors } from '$stores/editors';
import { status } from '$stores/status';
import { status as dumpsStatus } from '$stores/dumps';
import { sidePanelHidden } from '$stores/sidePanel';
import { noRepoBySite } from '$lib/gitStatus';
import { idleEnabled } from '$stores/idle';

const unpinSite = vi.fn();
vi.mock('$stores/sites', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/sites')>();
  return { ...actual, unpinSite: (...args: unknown[]) => unpinSite(...args) };
});

const site = {
  domain: 'app.test',
  domains: ['app.test'],
  path: '/home/u/Code/app',
  php_version: '8.3',
  worktrees: []
} as unknown as Site;

const worktreeSite = {
  ...site,
  branch: 'main',
  worktrees: [{ branch: 'feat', domain: 'feat.app.test', path: '/home/u/Code/app-feat' }]
} as unknown as Site;

const hostProxySite = {
  ...site,
  php_version: '',
  host_proxy: true,
  host_port: 5173,
  host_has_dev_server: true
} as unknown as Site;

describe('SiteHeader', () => {
  it('offers a restart action for a host-proxy site running a dev server', () => {
    const { getByLabelText } = render(Harness, { props: { site: hostProxySite } });

    expect(getByLabelText('Restart dev server')).toBeInTheDocument();
  });

  it('has no dev-server restart action for a proxy-only site', () => {
    const proxyOnly = { ...hostProxySite, host_has_dev_server: false } as unknown as Site;
    const { queryByLabelText } = render(Harness, { props: { site: proxyOnly } });

    expect(queryByLabelText('Restart dev server')).not.toBeInTheDocument();
  });

  it('has no dev-server restart action on a plain PHP site', () => {
    const { queryByLabelText } = render(Harness, { props: { site } });

    expect(queryByLabelText('Restart dev server')).not.toBeInTheDocument();
  });

  it('puts the path on the tab row, to the right of the tabs', () => {
    const { getByText } = render(Harness, { props: { site } });

    const tabRow = getByText('Overview').parentElement?.parentElement;
    expect(tabRow).toContainElement(getByText('/home/u/Code/app'));
  });

  it('shows the path once when the site also has worktree tabs', () => {
    const { getAllByText, getByText } = render(Harness, {
      props: { site: worktreeSite }
    });

    expect(getAllByText('/home/u/Code/app')).toHaveLength(1);
    const tabRow = getByText('Overview').parentElement?.parentElement;
    expect(tabRow).toContainElement(getByText('/home/u/Code/app'));
  });

  it('shows the active worktree path rather than the parent path', () => {
    const { getByText, queryByText } = render(Harness, {
      props: { site: worktreeSite, activeWorktreeBranch: 'feat' }
    });

    expect(getByText('/home/u/Code/app-feat')).toBeInTheDocument();
    expect(queryByText('/home/u/Code/app')).not.toBeInTheDocument();
  });

  it('still shows the path when the site has no tabs', () => {
    const { getByText } = render(Harness, { props: { site, withTabs: false } });

    expect(getByText('/home/u/Code/app')).toBeInTheDocument();
  });

  // The framework pill wears its own brand colour, so two sites on different
  // frameworks are told apart by the badge rather than only by its text.
  it('paints the framework badge in the framework brand colour', () => {
    frameworkMarks.set({ laravel: { svg: '<svg></svg>', color: '#ff2d20' } });
    const { getByText } = render(Harness, {
      props: { site: { ...site, framework: 'laravel', framework_label: 'Laravel' } as unknown as Site }
    });

    const badge = getByText(/Laravel/).closest('span[class*="rounded-full"]') as HTMLElement;
    expect(badge.className).toContain('mark-tint');
    expect(badge.getAttribute('style')).toContain('--mark-tint');
  });

  it('leaves the framework badge its default tone when the framework declares no colour', () => {
    frameworkMarks.set({});
    const { getByText } = render(Harness, {
      props: { site: { ...site, framework: 'slim', framework_label: 'Slim' } as unknown as Site }
    });

    const badge = getByText(/Slim/).closest('span[class*="rounded-full"]') as HTMLElement;
    expect(badge.className).toContain('text-lerd-red');
  });

  // A narrow header keeps only the mark; the name moves to a tooltip under it.
  it('names the framework on its compact mark', () => {
    frameworkMarks.set({});
    const { getByRole } = render(Harness, {
      props: { site: { ...site, framework: 'laravel', framework_label: 'Laravel 12' } as unknown as Site }
    });
    expect(getByRole('img', { name: 'Laravel 12' })).toBeInTheDocument();
  });

  // Nothing else on the page said a site was served by FrankenPHP rather than
  // the shared PHP-FPM, so the header carries it.
  it('shows the FrankenPHP runtime', () => {
    const { getByText } = render(Harness, {
      props: { site: { ...site, runtime: 'frankenphp' } as unknown as Site }
    });
    const badge = getByText(/FrankenPHP/).closest('span[class*="rounded-full"]') as HTMLElement;
    expect(badge.className).toContain('text-orange-700');
    expect(badge.textContent).not.toContain('worker');
  });

  it('names worker mode on the FrankenPHP badge', () => {
    const { getByText } = render(Harness, {
      props: { site: { ...site, runtime: 'frankenphp', runtime_worker: true } as unknown as Site }
    });
    expect(getByText(/FrankenPHP/).textContent).toContain('worker');
  });

  it('shows no runtime badge for a PHP-FPM site', () => {
    const { queryByText } = render(Harness, { props: { site } });
    expect(queryByText(/FrankenPHP/)).not.toBeInTheDocument();
  });

  // Workspace is a set-once choice, so it lives only in the overflow menu;
  // group joins it there on a narrow header.
  it('offers group and workspace in the overflow menu', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    status.update((s) => ({ ...s, workspaces: ['client-a'] }));
    const { getByLabelText, getByRole, queryByLabelText } = render(Harness, { props: { site: { ...site, name: 'app' } as unknown as Site } });
    expect(queryByLabelText('Workspace')).toBeNull();

    await fireEvent.click(getByLabelText('More actions'));
    const menu = getByRole('menu');
    expect(menu).toHaveTextContent('Group with another site');
    expect(menu).toHaveTextContent('client-a');
  });

  it('offers grouping on a host-proxy site too', async () => {
    const { getByLabelText, getByRole } = render(Harness, { props: { site: { ...hostProxySite, name: 'app' } as unknown as Site } });

    expect(getByLabelText('Manage group')).toBeInTheDocument();
    await fireEvent.click(getByLabelText('More actions'));
    expect(getByRole('menu')).toHaveTextContent('Group with another site');
  });

  // The editor opens on the host's desktop, so a remote session never sees it,
  // even one with full access.
  it('offers the editor only on the lerd host itself', () => {
    editors.set({ editors: [], global: 'phpstorm' });
    accessMode.set({ localControl: true, local: false, lanExposed: true, checked: true });
    const remote = render(Harness, { props: { site } });
    expect(remote.queryByLabelText('Open in editor')).not.toBeInTheDocument();
    remote.unmount();

    accessMode.set({ localControl: true, local: true, lanExposed: true, checked: true });
    const { getByLabelText } = render(Harness, { props: { site } });
    expect(getByLabelText('Open in editor')).toBeInTheDocument();
  });

  describe('without git', () => {
    afterEach(() => {
      vi.unstubAllGlobals();
      noRepoBySite.set({});
    });
    const stubCheckouts = (checkouts: unknown[]) => {
      const fetchMock = vi.fn(async (url: string) =>
        new Response(JSON.stringify(url.includes('git-status') ? { checkouts } : { ok: true }))
      );
      vi.stubGlobal('fetch', fetchMock);
      return fetchMock;
    };

    it('offers to initialize git where the tabs would be', async () => {
      const fetchMock = stubCheckouts([]);
      const { findByText } = render(Harness, { props: { site } });

      await fireEvent.click(await findByText('Initialize git'));
      await waitFor(() =>
        expect(fetchMock.mock.calls.some(([u]) => String(u).endsWith('/api/sites/app.test/git:init'))).toBe(true)
      );
    });

    // With the list hidden the header strips its first child's left padding,
    // which would leave the button's icon against its edge.
    it('keeps the button off the header strip first slot', async () => {
      stubCheckouts([]);
      const { findByText } = render(Harness, { props: { site } });
      const button = (await findByText('Initialize git')).closest('button');
      expect(button?.closest('.page-header')?.firstElementChild).not.toBe(button);
    });

    // The sites list replaces the site object all the time; an update that
    // changes nothing about the repository neither asks again nor hides the button.
    it('does not ask again when a list refresh changes nothing about the repository', async () => {
      stubCheckouts([]);
      const { findByText, queryByText, rerender } = render(Harness, { props: { site } });
      await findByText('Initialize git');

      const pending = vi.fn(() => new Promise(() => {}));
      vi.stubGlobal('fetch', pending);
      await rerender({ site: { ...site, php_version: '8.4' } as unknown as Site });
      expect(pending).not.toHaveBeenCalled();
      expect(queryByText('Initialize git')).toBeInTheDocument();
    });

    // A parent repository added or removed while the header is open is noticed
    // on the next periodic read, and the answer shown meanwhile stays up.
    it('re-asks on window focus and shows the new answer', async () => {
      stubCheckouts([]);
      const { findByText, queryByText } = render(Harness, { props: { site } });
      await findByText('Initialize git');

      stubCheckouts([{ branch: 'main', path: '/home/u/Code', main: true }]);
      const focused = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
      window.dispatchEvent(new Event('focus'));
      await waitFor(() => expect(queryByText('Initialize git')).not.toBeInTheDocument());
      focused.mockRestore();
    });

    it('shows the last answer at once when the site is opened again', async () => {
      stubCheckouts([]);
      const first = render(Harness, { props: { site } });
      await first.findByText('Initialize git');
      first.unmount();

      vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
      const { queryByText } = render(Harness, { props: { site } });
      expect(queryByText('Initialize git')).toBeInTheDocument();
    });

    // A subfolder of a larger repo has no branch of its own but is already under git.
    it('stays hidden inside a parent repository', async () => {
      const fetchMock = stubCheckouts([{ branch: 'main', path: '/home/u/Code', main: true }]);
      const { queryByText } = render(Harness, { props: { site } });

      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      await Promise.resolve();
      expect(queryByText('Initialize git')).not.toBeInTheDocument();
    });
  });

  // Git actions run with the host user's credentials and run installs and
  // migrations, so a remote dashboard without host authority never sees them.
  describe('git actions', () => {
    afterEach(() => vi.unstubAllGlobals());
    const tracking = [{ branch: 'main', path: '/home/u/Code/app', main: true, staged: 0, modified: 0, untracked: 0, conflicted: 0, ahead: 0, behind: 1, upstream: true }];

    it('offers sync and branch switching to the local dashboard', async () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(JSON.stringify({ checkouts: tracking })))));
      const { findByRole, getByRole } = render(Harness, { props: { site: worktreeSite } });
      expect(await findByRole('button', { name: 'Pull from upstream' })).toBeInTheDocument();
      expect(getByRole('button', { name: 'Switch branch' })).toBeInTheDocument();
    });

    it('offers to publish a branch that has no upstream', async () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      const untracked = [{ ...tracking[0], behind: 0, upstream: false, publishable: true }];
      vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(JSON.stringify({ checkouts: untracked })))));
      const { findByRole, queryByRole } = render(Harness, { props: { site: worktreeSite } });
      expect(await findByRole('button', { name: 'Publish to origin' })).toBeEnabled();
      expect(queryByRole('button', { name: 'Pull from upstream' })).toBeNull();
    });

    // A branch with no remote has no sync buttons, but its uncommitted work still has a diff.
    it('offers the diff only when the checkout has uncommitted work', async () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      const local = [{ ...tracking[0], behind: 0, upstream: false, publishable: false, untracked: 1 }];
      vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(JSON.stringify({ checkouts: local })))));
      const { findByRole, queryByRole } = render(Harness, { props: { site: worktreeSite } });
      expect(await findByRole('button', { name: 'Show uncommitted changes' })).toBeInTheDocument();
      expect(queryByRole('button', { name: 'Publish to origin' })).toBeNull();
    });

    it('has no diff for a clean checkout', async () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(JSON.stringify({ checkouts: tracking })))));
      const { findByRole, queryByRole } = render(Harness, { props: { site: worktreeSite } });
      expect(await findByRole('button', { name: 'Pull from upstream' })).toBeInTheDocument();
      expect(queryByRole('button', { name: 'Show uncommitted changes' })).toBeNull();
    });

    it('hides them from a remote session without host actions', async () => {
      accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
      const fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify({ checkouts: [{ ...tracking[0], modified: 1 }] }))));
      vi.stubGlobal('fetch', fetchMock);
      const { queryByRole } = render(Harness, { props: { site: worktreeSite } });
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      await Promise.resolve();
      expect(queryByRole('button', { name: 'Pull from upstream' })).toBeNull();
      expect(queryByRole('button', { name: 'Switch branch' })).toBeNull();
      expect(queryByRole('button', { name: 'Show uncommitted changes' })).toBeNull();
    });
  });

  // The sites store hands the header a fresh site object on every refresh, which
  // reruns the git poll; the marker must survive the gap until the answer lands.
  describe('git marker', () => {
    afterEach(() => vi.unstubAllGlobals());
    const dirtyMain = [{ branch: 'main', path: '/home/u/Code/app', main: true, staged: 0, modified: 1, untracked: 0, conflicted: 0, ahead: 0, behind: 0 }];

    it('keeps the last state while the next one is loading', async () => {
      let first = true;
      vi.stubGlobal(
        'fetch',
        vi.fn(() => {
          if (!first) return new Promise(() => {});
          first = false;
          return Promise.resolve(new Response(JSON.stringify({ checkouts: dirtyMain })));
        })
      );
      const { findByText, getByText, rerender } = render(Harness, { props: { site: worktreeSite } });
      await findByText('*');

      await rerender({ site: { ...worktreeSite } as Site });
      expect(getByText('*')).toBeInTheDocument();
    });

    // The marquee is motion; the tooltip is how a clipped name reads without it.
    it('names the full branch in the tab tooltip', async () => {
      vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
      const { getByText } = render(Harness, { props: { site: worktreeSite } });
      await fireEvent.mouseEnter(getByText('feat').closest('button')!);
      expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('feat · feat.app.test');
    });

    // Branch is the subdomain-safe name; the tooltip promises the branch as git has it.
    it('names the git branch, not its subdomain form, in the tab tooltip', async () => {
      vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
      const wt = { ...worktreeSite.worktrees![0], branch: 'feature-x', git_branch: 'feature/x', domain: 'feature-x.app.test' };
      const { getByText } = render(Harness, { props: { site: { ...worktreeSite, worktrees: [wt] } as Site } });
      await fireEvent.mouseEnter(getByText('feature-x').closest('button')!);
      expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('feature/x · feature-x.app.test');
    });

    it("never shows another site's state", async () => {
      let first = true;
      vi.stubGlobal(
        'fetch',
        vi.fn(() => {
          if (!first) return new Promise(() => {});
          first = false;
          return Promise.resolve(new Response(JSON.stringify({ checkouts: dirtyMain })));
        })
      );
      const { findByText, queryByText, rerender } = render(Harness, { props: { site: worktreeSite } });
      await findByText('*');

      await rerender({ site: { ...worktreeSite, domain: 'other.test' } as Site });
      expect(queryByText('*')).not.toBeInTheDocument();
    });
  });

  describe('browser logs toggle', () => {
    afterEach(() => dumpsStatus.set(null));
    const debug = (enabled: boolean) =>
      dumpsStatus.set({ enabled, passthrough: false, listening: true, addr: '', count: 0, subscribers: 0, last_ts: '' });

    it('shows while debug capture is on', () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      debug(true);
      const { getByRole } = render(Harness, { props: { site } });
      expect(getByRole('button', { name: 'Browser' })).toBeInTheDocument();
    });

    it('hides while debug capture is off, since no page carries the script then', () => {
      accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
      debug(false);
      const { queryByRole } = render(Harness, { props: { site } });
      expect(queryByRole('button', { name: 'Browser' })).not.toBeInTheDocument();
    });
  });

  // The debug bridge and profiler switches live in the site list's header, so
  // hiding the list must not take them away.
  describe('debug switches with the list hidden', () => {
    afterEach(() => sidePanelHidden.set(false));
    const local = () => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });

    it('shows the debug bridge and profiler switches in the header', () => {
      local();
      sidePanelHidden.set(true);
      const { getByRole } = render(Harness, { props: { site } });
      expect(getByRole('button', { name: /^Debug bridge is/ })).toBeInTheDocument();
      expect(getByRole('button', { name: /^Profiler is/ })).toBeInTheDocument();
    });

    it('leaves them to the list while it shows', () => {
      local();
      sidePanelHidden.set(false);
      const { queryByRole } = render(Harness, { props: { site } });
      expect(queryByRole('button', { name: /^Debug bridge is/ })).not.toBeInTheDocument();
      expect(queryByRole('button', { name: /^Profiler is/ })).not.toBeInTheDocument();
    });

    it('offers no switches to a remote viewer', () => {
      accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
      sidePanelHidden.set(true);
      const { queryByRole } = render(Harness, { props: { site } });
      expect(queryByRole('button', { name: /^Profiler is/ })).not.toBeInTheDocument();
    });
  });

  // A paused site has no worktree strip, and the list's restore button pins
  // itself to that strip, so with the list hidden it would sit on the address row.
  it('keeps a header strip for the restore button on a paused site', async () => {
    sidePanelHidden.set(true);
    const paused = { ...worktreeSite, paused: true } as unknown as Site;
    const { container } = render(Harness, { props: { site: paused } });
    expect(container.querySelector('.page-header')).not.toBeNull();
    sidePanelHidden.set(false);
  });

  it('adds no empty strip on a paused site while the list shows', () => {
    sidePanelHidden.set(false);
    const paused = { ...worktreeSite, paused: true } as unknown as Site;
    const { container } = render(Harness, { props: { site: paused } });
    expect(container.querySelector('.page-header')).toBeNull();
  });

  // Pinning stays in the overflow menu; once pinned, the cup in the header
  // shows it and takes the pin off in one click.
  it('shows a cup on a pinned site that unpins it', async () => {
    idleEnabled.set(true);
    const pinned = { ...site, pinned: true } as unknown as Site;
    const { getByLabelText } = render(Harness, { props: { site: pinned } });
    await fireEvent.click(getByLabelText('Unpin'));
    expect(unpinSite).toHaveBeenCalledWith('app.test');
  });

  it('shows no cup while idle-suspend is off or the site is not pinned', () => {
    idleEnabled.set(false);
    const pinned = { ...site, pinned: true } as unknown as Site;
    expect(render(Harness, { props: { site: pinned } }).queryByLabelText('Unpin')).toBeNull();
    idleEnabled.set(true);
    const { container } = render(Harness, { props: { site } });
    expect(container.querySelector('[aria-label="Unpin"]')).toBeNull();
  });
});

// Every websocket snapshot replaces the site object. Rerunning the git poll on
// each one read git status for every checkout every couple of seconds while a
// worker was crash looping, instead of once per poll interval.
describe('SiteHeader git status poll', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('does not read git again when a snapshot only replaces the site object', async () => {
    const fetchMock = vi.fn(async (url: string) =>
      new Response(JSON.stringify(String(url).includes('git-status') ? { checkouts: [] } : { ok: true }))
    );
    vi.stubGlobal('fetch', fetchMock);
    const gitReads = () => fetchMock.mock.calls.filter(([u]) => String(u).includes('git-status')).length;
    const { rerender } = render(Harness, { props: { site: worktreeSite } });
    await waitFor(() => expect(gitReads()).toBeGreaterThan(0));
    const before = gitReads();
    await rerender({ site: { ...worktreeSite, php_version: '8.4' } as unknown as Site });
    await rerender({ site: { ...worktreeSite, php_version: '8.5' } as unknown as Site });
    expect(gitReads()).toBe(before);
  });
});

describe('SiteHeader instances', () => {
  beforeEach(() => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true }));

  const instanceSite = {
    ...worktreeSite,
    name: 'app',
    tls: true,
    instances: [
      { name: 'eu', domain: 'eu.app.test' },
      { name: 'us', domain: 'us.app.test' }
    ]
  } as unknown as Site;

  // The branch chip is the checkout's main instance: lit with none picked, on
  // the site's own URL, and clicking it again drops a picked instance.
  it('picks the main through its branch chip, on its own URL', async () => {
    const onInstanceChange = vi.fn();
    const { getByRole, getByLabelText, rerender } = render(Harness, { props: { site: instanceSite, instance: '', onInstanceChange } });
    expect(getByRole('button', { pressed: true }).textContent).toContain('main');
    expect(getByLabelText('Manage domains').textContent?.replace(/\s/g, '')).toBe('https://app.test');
    await rerender({ site: instanceSite, instance: 'eu', onInstanceChange });
    expect(getByRole('button', { pressed: true }).textContent?.trim()).toBe('eu');
    await fireEvent.click(getByRole('button', { pressed: false, name: /main/ }));
    expect(onInstanceChange).toHaveBeenCalledWith('');
  });

  // The active checkout's tab holds its instances; the URL follows the picked one.
  it("shows the instances in the main tab and the picked one's URL", async () => {
    const onInstanceChange = vi.fn();
    const { getByRole, getAllByRole, getByLabelText } = render(Harness, {
      props: { site: instanceSite, instance: 'eu', onInstanceChange }
    });
    const chips = getAllByRole('button', { pressed: true }).concat(getAllByRole('button', { pressed: false }));
    expect(chips.filter((c) => !c.textContent?.includes('main')).map((c) => c.textContent?.trim()).sort()).toEqual(['eu', 'us']);
    expect(getByRole('button', { pressed: true }).textContent?.trim()).toBe('eu');
    expect(getByLabelText('Manage domains').textContent?.replace(/\s/g, '')).toBe('https://eu.app.test');

    await fireEvent.click(getByRole('button', { name: 'us' }));
    expect(onInstanceChange).toHaveBeenCalledWith('us');
  });

  it("serves the picked instance under the worktree's label, and only the main tab adds one", () => {
    const { container, getByText, queryByLabelText } = render(Harness, {
      props: { site: instanceSite, instance: 'us', activeWorktreeBranch: 'feat' }
    });
    expect(container.textContent).toContain('feat.us.app.test');
    expect(getByText('us').closest('button')?.getAttribute('aria-pressed')).toBe('true');
    expect(queryByLabelText('Add an instance')).toBeNull();
  });

  // Adding an instance lives in Manage Domains alone, so the picker carries no +.
  it('offers no + beside the instances', () => {
    const noGit = { ...instanceSite, branch: '', worktrees: [] } as unknown as Site;
    for (const site of [instanceSite, noGit]) {
      const { getAllByRole, queryByLabelText, unmount } = render(Harness, { props: { site, instance: 'eu' } });
      expect(getAllByRole('group', { name: 'Instances' })).toHaveLength(1);
      expect(queryByLabelText('Add an instance')).toBeNull();
      unmount();
    }
  });

  // A worktree left out of the instances serves none, so it reads as a site without them.
  it('shows no instance strip in a worktree left out of the instances, and its own URL', () => {
    const leftOut = {
      ...instanceSite,
      worktrees: [{ branch: 'feat', domain: 'feat.app.test', path: '/home/u/Code/app-feat', instances_left_out: true }]
    } as unknown as Site;
    const { queryByRole, container } = render(Harness, { props: { site: leftOut, activeWorktreeBranch: 'feat' } });
    expect(queryByRole('group', { name: 'Instances' })).toBeNull();
    expect(container.textContent).toContain('feat.app.test');
    expect(container.textContent).not.toContain('feat.eu.app.test');
    // The main tab still holds them.
    expect(render(Harness, { props: { site: leftOut, instance: 'eu' } }).getAllByRole('group', { name: 'Instances' })).toHaveLength(1);
  });

  // A project without git has no checkout tabs, yet its instances still need a picker.
  it('shows the instance picker on a site without a git branch', async () => {
    const onInstanceChange = vi.fn();
    const noGit = { ...instanceSite, branch: '', worktrees: [] } as unknown as Site;
    const { getByRole } = render(Harness, { props: { site: noGit, instance: 'eu', onInstanceChange } });
    expect(getByRole('group', { name: 'Instances' })).toBeTruthy();
    await fireEvent.click(getByRole('button', { name: 'us' }));
    expect(onInstanceChange).toHaveBeenCalledWith('us');
  });

  it('shows no instance strip on a site without instances', () => {
    const { queryByRole } = render(Harness, { props: { site: worktreeSite } });
    expect(queryByRole('group', { name: 'Instances' })).toBeNull();
  });
});
