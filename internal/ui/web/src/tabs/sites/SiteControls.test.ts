import { describe, it, expect } from 'vitest';
import { render } from '@testing-library/svelte';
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
