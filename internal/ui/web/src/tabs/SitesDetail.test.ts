import { render, waitFor } from '@testing-library/svelte';
import { it, expect, beforeEach, vi } from 'vitest';
import SitesDetail from './SitesDetail.svelte';
import { plugins } from '$stores/plugins';
import { routeRest } from '$stores/route';
import { sites, type Site } from '$stores/sites';

beforeEach(() => {
  globalThis.fetch = vi.fn(
    async (url: string) => new Response(String(url).includes('git-status') ? '{"checkouts":[]}' : '{}')
  ) as unknown as typeof fetch;
  plugins.set([{ name: 'sync', site_tab: { title: 'Sync', url: '/plugins/sync/ui/tab.html' } }]);
  sites.set([
    { name: 'shop', domain: 'shop.test', path: '/srv/shop', services: [], branch: 'main', worktrees: [{ branch: 'fix/cart', domain: 'fix-cart.shop.test' }] }
  ] as unknown as Site[]);
});

// A worktree has a domain of its own, so a link names it the way one names a site.
it('opens a link to a worktree on that worktree, with what it points at', async () => {
  routeRest.set('fix-cart.shop.test/plugin:sync/42');
  const { container, getAllByText } = render(SitesDetail);
  const opened = () => {
    const q = new URL(container.querySelector('iframe')!.src).searchParams;
    return [q.get('domain'), q.get('branch'), q.get('open')];
  };
  await waitFor(() => expect(opened()).toEqual(['fix-cart.shop.test', 'fix/cart', '42']));

  // The sites poll brings the same worktrees again and must not undo a pick.
  getAllByText('main')[0].closest('button')!.click();
  await waitFor(() => expect(opened()).toEqual(['shop.test', '', null]));
  sites.update((all) => all.map((s) => ({ ...s, worktrees: [...(s.worktrees ?? [])] })));
  await waitFor(() => expect(location.hash).toBe('#sites/shop.test/plugin:sync'));
  expect(opened()).toEqual(['shop.test', '', null]);
});

const opened = (container: HTMLElement) => {
  const q = new URL(container.querySelector('iframe')!.src).searchParams;
  return [q.get('branch'), q.get('open')];
};

// The hash of a plugin's tab names the checkout it shows, so a link to the main
// site is never mistaken for the tab click that left the same hash behind.
it('follows a link back to the main site, and keeps a picked worktree through tab clicks', async () => {
  plugins.set([
    { name: 'sync', site_tab: { title: 'Sync', url: '/plugins/sync/ui/tab.html' } },
    { name: 'agents', site_tab: { title: 'Agents', url: '/plugins/agents/ui/tab.html' } }
  ]);
  routeRest.set('fix-cart.shop.test/plugin:sync/42');
  const { container, getAllByText, findByRole, findByTitle } = render(SitesDetail);
  await waitFor(() => expect(opened(container)).toEqual(['fix/cart', '42']));
  routeRest.set('shop.test/plugin:sync');
  await waitFor(() => expect(opened(container)).toEqual(['', null]));

  getAllByText('fix/cart')[0].closest('button')!.click();
  await waitFor(() => expect(location.hash).toBe('#sites/fix-cart.shop.test/plugin:sync'));
  (await findByRole('tab', { name: 'Agents' })).click();
  await findByTitle('Agents');
  await waitFor(() => expect(location.hash).toBe('#sites/fix-cart.shop.test/plugin:agents'));
  expect(opened(container)).toEqual(['fix/cart', null]);
});

it('stays on the site when the worktree its hash names is removed', async () => {
  routeRest.set('fix-cart.shop.test/plugin:sync');
  const { container } = render(SitesDetail);
  await waitFor(() => expect(opened(container)).toEqual(['fix/cart', null]));
  sites.update((all) => all.map((s) => ({ ...s, worktrees: [] })));
  await waitFor(() => expect(opened(container)).toEqual(['', null]));
});

// A link escapes what a hash cannot hold; a stray percent sign is not an escape.
it('hands the page the id as it was before the link escaped it', async () => {
  routeRest.set('shop.test/plugin:sync/' + encodeURIComponent('my file/ä'));
  const { container } = render(SitesDetail);
  await waitFor(() => expect(opened(container)).toEqual(['', 'my file/ä']));
  routeRest.set('shop.test/plugin:sync/100%');
  await waitFor(() => expect(opened(container)).toEqual(['', '100%']));
});
