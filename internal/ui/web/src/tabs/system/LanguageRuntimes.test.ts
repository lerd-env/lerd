import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import SystemTab from '../SystemTab.svelte';
import LanguageRuntimeDetail from './LanguageRuntimeDetail.svelte';
import { runtimes, setRuntimeDefault, loadRuntimes, type RuntimeInfo } from '$stores/runtimes';
import { statusLoaded } from '$stores/status';
import { accessMode } from '$stores/accessMode';
import { executeRuntimeRemove, executeRuntimeInstall } from '$stores/commands';

vi.mock('$stores/commands', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/commands')>();
  return { ...actual, executeRuntimeRemove: vi.fn(), executeRuntimeInstall: vi.fn() };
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

  // Like Node: each version lists the sites on it, and only they hold its removal back.
  it('lists each version its own sites', async () => {
    runtimes.set([
      {
        ...rust,
        installed: true,
        version: '1.82.0',
        other_versions: ['1.80.1'],
        sites: ['api.test', 'blog.test'],
        sites_by_version: { '1.82.0': ['api.test'], '1.80.1': ['blog.test'] }
      }
    ]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.getAllByRole('button', { name: '1 sites' })).toHaveLength(2);
    expect(page.queryByRole('button', { name: '2 sites' })).toBeNull();
    page.unmount();

    // A version no site runs can go even while others are in use.
    runtimes.set([
      { ...rust, installed: true, version: '1.82.0', other_versions: ['1.80.1'], sites: ['api.test'], sites_by_version: { '1.82.0': ['api.test'] } }
    ]);
    const partly = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect((partly.getByRole('button', { name: 'Remove Rust 1.80.1' }) as HTMLButtonElement).disabled).toBe(false);
    expect((partly.getByRole('button', { name: 'Cannot remove, sites run on this runtime' }) as HTMLButtonElement).disabled).toBe(true);
  });

  // Only what lerd's mise installed is lerd's to remove, and never while a site runs on it.
  it('removes the default runtime once no site runs on it, after a confirm', async () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', sites: ['api.test'] }]);
    const used = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect((used.getByRole('button', { name: 'Cannot remove, sites run on this runtime' }) as HTMLButtonElement).disabled).toBe(true);
    used.unmount();

    // Installed some other way: no version row, nothing for lerd to remove.
    runtimes.set([{ ...rust, installed: true, sites: [] }]);
    const external = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(external.queryByRole('button', { name: /Remove|Cannot remove/ })).toBeNull();
    external.unmount();

    runtimes.set([{ ...rust, installed: true, version: '1.82.0', sites: [] }]);
    const free = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    await fireEvent.click(free.getByRole('button', { name: 'Remove Rust 1.82.0' }));
    expect(executeRuntimeRemove).not.toHaveBeenCalled();
    await fireEvent.click(free.getByRole('button', { name: 'Remove Rust' }));
    expect(executeRuntimeRemove).toHaveBeenCalledWith('rust@latest', 'Remove Rust');
  });

  // Each version has its own trash; one that is not the default goes on its own.
  it('removes just the version its row is for', async () => {
    vi.mocked(executeRuntimeRemove).mockClear();
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', other_versions: ['1.80.1'], sites: [] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    await fireEvent.click(page.getByRole('button', { name: 'Remove Rust 1.80.1' }));
    const confirm = page.getAllByRole('button', { name: 'Remove Rust 1.80.1' }).at(-1)!;
    await fireEvent.click(confirm);
    expect(executeRuntimeRemove).toHaveBeenCalledWith('rust@latest', 'Remove Rust 1.80.1', '1.80.1');
  });

  // A project's pin without lerd's own copy: its row and trash, no title row above.
  it('lists a version mise holds even with no default, under no second heading', () => {
    runtimes.set([{ ...rust, installed: true, other_versions: ['3.4.11'], sites: [] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.getByText('3.4.11')).toBeTruthy();
    expect(page.getByRole('button', { name: 'Remove Rust 3.4.11' })).toBeTruthy();
    expect(page.queryByText(/Installed outside lerd/)).toBeNull();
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

  it('installs a picked release line beside the others', async () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', sites: [], lines: ['1.82', '1.80'] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    await fireEvent.click(page.getByRole('button', { name: /Select/ }));
    await fireEvent.click(page.getByRole('option', { name: 'Rust 1.80' }));
    await fireEvent.click(page.getByRole('button', { name: 'Install' }));
    expect(executeRuntimeInstall).toHaveBeenCalledWith('rust@latest', 'Install Rust 1.80', '1.80');
  });

  // With no version mise holds, the row names the program, never the title again.
  it('names the program found, or the one missing, instead of the runtime twice', () => {
    runtimes.set([{ ...rust, installed: true, binary: 'cargo', path: '/usr/bin/cargo' }]);
    const system = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(system.getByText('/usr/bin/cargo')).toBeTruthy();
    expect(system.getAllByText('Rust')).toHaveLength(1);
    system.unmount();

    runtimes.set([{ ...rust, installed: false, binary: 'cargo', path: '' }]);
    const missing = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(missing.getByText('cargo')).toBeTruthy();
  });

  // A version installed from the terminal shows up as soon as the page opens.
  it('refetches the runtimes when the page opens', () => {
    vi.mocked(loadRuntimes).mockClear();
    render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(loadRuntimes).toHaveBeenCalled();
  });

  // Only someone at the machine can change its default.
  it('disables the default radios for a remote viewer', () => {
    accessMode.set({ localControl: false } as never);
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', other_versions: ['1.80.1'] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.getAllByRole('radio').every((r) => (r as HTMLButtonElement).disabled)).toBe(true);
  });

  // A lone version that is not the default can still be made it.
  it('offers the radio for a single version that is not the default', () => {
    runtimes.set([{ ...rust, installed: true, other_versions: ['1.80.1'] }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.getAllByRole('radio')).toHaveLength(1);
  });

  // A worktree pinning a version holds its trash back like a site does.
  it('keeps a version a worktree pins', () => {
    runtimes.set([{ ...rust, installed: true, version: '1.82.0', other_versions: ['1.80.1'], sites: [], worktrees_by_version: { '1.80.1': ['feat.app.test'] } }]);
    const page = render(LanguageRuntimeDetail, { tool: 'rust@latest' });
    expect(page.queryByRole('button', { name: 'Remove Rust 1.80.1' })).toBeNull();
  });
});
