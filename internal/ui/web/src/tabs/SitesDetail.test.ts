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
