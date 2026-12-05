import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import SystemTab from '../SystemTab.svelte';
import LanguageRuntimeDetail from './LanguageRuntimeDetail.svelte';
import { runtimes, setRuntimeDefault, type RuntimeInfo } from '$stores/runtimes';
import { statusLoaded } from '$stores/status';
import { accessMode } from '$stores/accessMode';
import { executeRuntimeRemove } from '$stores/commands';

vi.mock('$stores/commands', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/commands')>();
  return { ...actual, executeRuntimeRemove: vi.fn() };
});

vi.mock('$stores/runtimes', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/runtimes')>();
  return { ...actual, loadRuntimes: vi.fn(), setRuntimeDefault: vi.fn(async () => true) };
});

const rust: RuntimeInfo = { tool: 'rust@latest', name: 'rust', label: 'Rust', installed: false, frameworks: ['Rocket', 'Axum'] };

describe('language runtimes', () => {
  beforeEach(() => {
    statusLoaded.set(true);
    accessMode.set({ localControl: true } as never);
    runtimes.set([rust]);
  });

  it('lists each declared runtime in the sidebar and opens its page', async () => {
    const { getByRole } = render(SystemTab);
    await fireEvent.click(getByRole('button', { name: 'Rust' }));
    expect(location.hash).toBe('#system/runtimes/rust@latest');
  });

  it('offers the install only while the runtime is missing', () => {
    const missing = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(missing.getByText('Rocket, Axum')).toBeTruthy();
    expect(missing.queryByRole('button', { name: 'Install Rust' })).toBeTruthy();
    missing.unmount();

    runtimes.set([{ ...rust, installed: true }]);
    const installed = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(installed.queryByRole('button', { name: 'Install Rust' })).toBeNull();
  });

  it('offers an update only when mise installed it and has a newer one', () => {
    runtimes.set([{ ...rust, installed: true, version: '1.81.0', latest: '1.82.0', update_available: true }]);
    const outdated = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(outdated.getByText('1.81.0')).toBeTruthy();
    expect(outdated.getByRole('button', { name: 'Update' })).toBeTruthy();
    outdated.unmount();

    // Installed some other way: lerd says so and leaves the update alone.
    runtimes.set([{ ...rust, installed: true }]);
    const external = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(external.queryByRole('button', { name: 'Update' })).toBeNull();
    expect(external.getByText(/Installed outside lerd/)).toBeTruthy();
  });

  // The mise spec means nothing to most people; only a pinned version is worth saying.
  it('names a pinned version and leaves latest unsaid', () => {
    runtimes.set([{ ...rust, tool: 'rust@1.80', installed: true }]);
    const pinned = render(LanguageRuntimeDetail, { tool: 'rust@1.80' });
    expect(pinned.getByText('pinned to 1.80')).toBeTruthy();
    expect(pinned.queryByText('rust@1.80')).toBeNull();
    pinned.unmount();

    runtimes.set([{ ...rust, installed: true }]);
    const latest = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(latest.queryByText(/pinned/)).toBeNull();
    expect(latest.queryByText('rust@latest')).toBeNull();
  });

  // Only what lerd's mise installed has a newer release lerd can fetch.
  it('offers Check for updates only for a runtime mise installed', () => {
    runtimes.set([{ ...rust, installed: true, version: '1.81.0', latest: '1.81.0' }]);
    const managed = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(managed.getByRole('button', { name: /Check for updates/ })).toBeTruthy();
    managed.unmount();

    runtimes.set([{ ...rust, installed: true }]);
    const external = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(external.queryByRole('button', { name: /Check for updates/ })).toBeNull();
  });

  it('lists the sites that run on the runtime', async () => {
    runtimes.set([{ ...rust, installed: true, sites: ['api.test', 'blog.test'] }]);
    const used = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(used.getByRole('button', { name: '2 sites' })).toBeTruthy();
    used.unmount();

    runtimes.set([{ ...rust, installed: true, sites: [] }]);
    const unused = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(unused.queryByRole('button', { name: /sites?$/ })).toBeNull();
  });

  // Only what lerd's mise installed is lerd's to remove, and never while a site runs on it.
  it('removes a runtime mise installed once no site runs on it, after a confirm', async () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', sites: ['api.test'] }]);
    const used = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect((used.getByRole('button', { name: 'Cannot remove, sites run on this runtime' }) as HTMLButtonElement).disabled).toBe(true);
    used.unmount();

    runtimes.set([{ ...rust, installed: true, sites: [] }]);
    const external = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect((external.getByRole('button', { name: 'Installed outside lerd, so lerd leaves it alone' }) as HTMLButtonElement).disabled).toBe(true);
    external.unmount();

    runtimes.set([{ ...rust, installed: true, version: '1.82.0', sites: [] }]);
    const free = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    await fireEvent.click(free.getByRole('button', { name: 'Remove Rust' }));
    expect(executeRuntimeRemove).not.toHaveBeenCalled();
    const confirm = free.getAllByRole('button', { name: 'Remove Rust' }).at(-1)!;
    await fireEvent.click(confirm);
    expect(executeRuntimeRemove).toHaveBeenCalledWith('rust@latest', 'Remove Rust');
  });

  it('offers no remove for a runtime that is not installed', () => {
    const missing = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(missing.queryByRole('button', { name: /Remove Rust|Cannot remove|outside lerd/ })).toBeNull();
  });

  // Each version mise holds gets its own row, and a radio makes it the default.
  it('lists every version mise holds and switches the default', async () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', other_versions: ['1.80.1'] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    const radios = page.getAllByRole('radio');
    expect(radios).toHaveLength(2);
    expect(radios[0].getAttribute('aria-checked')).toBe('true');
    expect(page.getByText('1.80.1')).toBeTruthy();
    await fireEvent.click(radios[1]);
    expect(setRuntimeDefault).toHaveBeenCalledWith('rust@latest', '1.80.1');
  });

  it('shows no radio while mise holds a single version', () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', other_versions: [] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.queryAllByRole('radio')).toHaveLength(0);
  });
});
