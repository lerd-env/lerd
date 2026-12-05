import { describe, it, expect, vi } from 'vitest';
import { render, fireEvent } from '@testing-library/svelte';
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
