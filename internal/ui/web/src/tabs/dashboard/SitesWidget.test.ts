import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import SitesWidget from './SitesWidget.svelte';
import { sites, sitesLoaded, type Site } from '$stores/sites';
import { accessMode } from '$stores/accessMode';
import { sitesSort } from '$stores/sitesSort';
import { status } from '$stores/status';
import { workspaceCollapse } from '$stores/workspaces';

function site(over: Partial<Site> = {}): Site {
  return { domain: 'app.test', name: 'app', fpm_running: true, ...over } as Site;
}

// The tile's own title, told apart from the card title by its darker ink.
function tileTitles(container: HTMLElement): string[] {
  return [...container.querySelectorAll('.font-semibold.text-gray-900')].map(
    (n) => n.textContent?.trim() ?? ''
  );
}

describe('SitesWidget', () => {
  beforeEach(() => {
    sites.set([]);
    sitesLoaded.set(true);
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    sitesSort.set('manual');
    workspaceCollapse.set([]);
    status.update((s) => ({ ...s, workspaces: [] }));
  });

  it('points at lerd park when no site is linked', () => {
    const { getByText } = render(SitesWidget);
    expect(getByText('lerd park')).toBeTruthy();
  });

  // The widget owns the selection, not the markup: every row is the same tile
  // the Sites tab draws.
  it('renders one compact site card per site', () => {
    sites.set([site(), site({ domain: 'blog.test', name: 'blog' })]);
    const { container } = render(SitesWidget);
    expect(container.querySelectorAll('.rounded-lg.p-2\\.5')).toHaveLength(2);
    expect(tileTitles(container)).toEqual(['app.test', 'blog.test']);
  });

  it('carries the app name and the framework subline the tile builds', () => {
    sites.set([site({ app_name: 'My Shop', framework_label: 'Laravel', php_version: '8.4' })]);
    const { getByText } = render(SitesWidget);
    expect(getByText('My Shop')).toBeTruthy();
    expect(getByText('app.test · Laravel · PHP 8.4')).toBeTruthy();
  });

  it('keeps registry order and drops paused sites in manual mode', () => {
    sites.set([
      site({ domain: 'one.test', name: 'one' }),
      site({ domain: 'two.test', name: 'two', paused: true }),
      site({ domain: 'three.test', name: 'three' })
    ]);
    const { container } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['one.test', 'three.test']);
  });

  it('follows the sort mode the Sites tab is set to', () => {
    sitesSort.set('alpha');
    sites.set([
      site({ domain: 'two.test', name: 'two' }),
      site({ domain: 'one.test', name: 'one' })
    ]);
    const { container } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['one.test', 'two.test']);
  });

  it('leads with the newest linked project in newest mode', () => {
    sitesSort.set('newest');
    sites.set([
      site({ domain: 'one.test', name: 'one' }),
      site({ domain: 'three.test', name: 'three' })
    ]);
    const { container } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['three.test', 'one.test']);
  });

  it('leaves the store order alone while sorting its own view', () => {
    sitesSort.set('newest');
    const rows = [site({ domain: 'one.test' }), site({ domain: 'two.test' })];
    sites.set(rows);
    render(SitesWidget);
    expect(rows.map((s) => s.domain)).toEqual(['one.test', 'two.test']);
  });

  it('keeps the failing worker dot the hand rolled row used to draw', () => {
    sites.set([site({ queue_failing: true })]);
    const { container } = render(SitesWidget);
    expect(container.querySelector('.bg-red-500')).toBeTruthy();
  });

  it('turns the card critical while a worker is failing', () => {
    sites.set([site({ queue_failing: true })]);
    const { container } = render(SitesWidget);
    expect((container.firstElementChild as HTMLElement).className).toContain('border-l-red-500');
  });

  it('counts running sites in the summary pill', () => {
    sites.set([site(), site({ domain: 'blog.test', fpm_running: false })]);
    const { getByText } = render(SitesWidget);
    expect(getByText('1/2 running')).toBeTruthy();
  });

  it('turns the summary pill yellow while a site cannot be served', () => {
    sites.set([site(), site({ domain: 'blog.test', uses_php: true, fpm_running: false })]);
    const { getByText } = render(SitesWidget);
    expect(getByText('1/2 running').parentElement!.className).toContain('bg-yellow-100');
  });

  it('keeps the summary pill green with a paused site', () => {
    sites.set([site(), site({ domain: 'blog.test', uses_php: true, fpm_running: false, paused: true })]);
    const { getByText } = render(SitesWidget);
    expect(getByText('1/2 running').parentElement!.className).toContain('bg-emerald-100');
  });

  it('hides the link button without local control', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: false, checked: true });
    sites.set([site()]);
    const { queryByText, getByText } = render(SitesWidget);
    expect(queryByText('Link site')).toBeNull();
    expect(getByText('Open sites →')).toBeTruthy();
  });

  // The card mirrors the Sites tab: workspaces in config order, ungrouped last.
  it('groups sites under their workspace headers in the Sites tab order', () => {
    status.update((s) => ({ ...s, workspaces: ['Client Work', 'Side Projects'] }));
    sites.set([
      site({ domain: 'side.test', name: 'side', workspace: 'Side Projects' }),
      site({ domain: 'loose.test', name: 'loose' }),
      site({ domain: 'acme.test', name: 'acme', workspace: 'Client Work' }),
      site({ domain: 'shop.test', name: 'shop', workspace: 'Client Work' })
    ]);
    const { container, getByText } = render(SitesWidget);
    expect(getByText('Client Work')).toBeTruthy();
    expect(getByText('Side Projects')).toBeTruthy();
    expect(tileTitles(container)).toEqual(['acme.test', 'shop.test', 'side.test', 'loose.test']);
  });

  it('keeps a subdomain under its main when sorting', () => {
    sitesSort.set('alpha');
    sites.set([
      site({ domain: 'zeta.test', name: 'zeta', group: 'zeta' }),
      site({ domain: 'api.zeta.test', name: 'api', group: 'zeta', group_subdomain: 'api' }),
      site({ domain: 'beta.test', name: 'beta' })
    ]);
    const { container } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['beta.test', 'zeta.test', 'api.zeta.test']);
  });

  it('shares the collapsed state with the Sites tab', async () => {
    status.update((s) => ({ ...s, workspaces: ['Work'] }));
    workspaceCollapse.set(['Work']);
    sites.set([site({ domain: 'a.test', name: 'a', workspace: 'Work' }), site({ domain: 'b.test', name: 'b' })]);
    const { container, getByText } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['b.test']);
    await fireEvent.click(getByText('Work'));
    expect(tileTitles(container)).toEqual(['a.test', 'b.test']);
  });

  it('leaves an empty workspace off the card', () => {
    status.update((s) => ({ ...s, workspaces: ['Empty'] }));
    sites.set([site()]);
    const { queryByText } = render(SitesWidget);
    expect(queryByText('Empty')).toBeNull();
  });

  it('still shows a subdomain whose main is paused', () => {
    sites.set([
      site({ domain: 'main.test', name: 'main', group: 'g', paused: true }),
      site({ domain: 'api.main.test', name: 'api', group: 'g', group_subdomain: 'api' })
    ]);
    const { container } = render(SitesWidget);
    expect(tileTitles(container)).toEqual(['api.main.test']);
  });

  it('offers the hide toggle only with local control, like the Sites tab', () => {
    status.update((s) => ({ ...s, workspaces: ['Work'], streaming_enabled: true }));
    sites.set([site({ workspace: 'Work' })]);
    accessMode.set({ localControl: false, local: false, lanExposed: false, checked: true });
    const { queryByLabelText } = render(SitesWidget);
    expect(queryByLabelText('Hide while streaming')).toBeNull();
  });
});
