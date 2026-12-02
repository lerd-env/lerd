import { render, fireEvent } from '@testing-library/svelte';
import { it, expect, vi, beforeEach } from 'vitest';

const report = vi.hoisted(() => ({ value: null as unknown }));
vi.mock('$lib/siteBuild', async (orig) => ({
  ...(await orig<typeof import('$lib/siteBuild')>()),
  watchSiteBuild: (_d: string, _b: string, onUpdate: (b: unknown) => void) => {
    onUpdate(report.value);
    return () => {};
  }
}));

import SiteDetail from './SiteDetail.svelte';
import type { Site } from '$stores/sites';

const site = { name: 'rs', domain: 'rs.test', path: '/srv/rs', services: [], host_proxy: true, host_port: 3000 } as unknown as Site;

beforeEach(() => {
  globalThis.fetch = vi.fn(async () => new Response('[]')) as unknown as typeof fetch;
  localStorage.clear();
});

it('gives a site whose framework builds a Build tab with the output', async () => {
  report.value = { enabled: true, state: 'building', built: false, lines: ['   Compiling axum v0.8'] };
  const { getByRole, findByTestId } = render(SiteDetail, { props: { site } });
  await fireEvent.click(getByRole('tab', { name: 'Build' }));
  expect((await findByTestId('site-build')).textContent).toContain('Compiling axum v0.8');
});

it('gives a dev server that does not build no Build tab', async () => {
  report.value = { enabled: false, state: '', built: false, lines: [] };
  const { queryByRole } = render(SiteDetail, { props: { site } });
  await new Promise((r) => setTimeout(r, 50));
  expect(queryByRole('tab', { name: 'Build' })).toBeNull();
});
