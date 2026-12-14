import { render, screen, cleanup, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi, afterEach } from 'vitest';

const loadDoctor = vi.fn();
const loadCommands = vi.fn();
const launchCommand = vi.fn();
const executeDoctorFix = vi.fn();
const executeRuntimeInstall = vi.fn();
const runSettled = vi.fn().mockResolvedValue(undefined);

vi.mock('$stores/doctor', () => ({
  loadDoctor: (...a: unknown[]) => loadDoctor(...a)
}));
vi.mock('$stores/commands', () => ({
  loadCommands: (...a: unknown[]) => loadCommands(...a),
  launchCommand: (...a: unknown[]) => launchCommand(...a),
  executeDoctorFix: (...a: unknown[]) => executeDoctorFix(...a),
  executeRuntimeInstall: (...a: unknown[]) => executeRuntimeInstall(...a),
  runSettled: (...a: unknown[]) => runSettled(...a)
}));

import SiteDoctorModal from './SiteDoctorModal.svelte';
import type { Site } from '$stores/sites';

function site(over: Partial<Site> = {}): Site {
  return { domain: 'acme.test', is_laravel: true, ...over } as Site;
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('SiteDoctorModal', () => {
  it('does not run the checks while closed', () => {
    render(SiteDoctorModal, { props: { open: false, site: site(), branch: '', onclose: () => {} } });
    expect(loadDoctor).not.toHaveBeenCalled();
    expect(loadCommands).not.toHaveBeenCalled();
  });

  it('renders each check title and detail when opened, with a Fix button for fixable findings', async () => {
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'app_key', status: 'fail', detail: 'APP_KEY is empty', fix: 'key:generate' },
        { name: 'app_debug', status: 'ok' }
      ],
      failures: 1,
      warnings: 0
    });
    loadCommands.mockResolvedValue([
      { name: 'key:generate', label: 'Generate APP_KEY', command: 'php artisan key:generate' }
    ]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    expect(loadDoctor).toHaveBeenCalled();
    expect(await screen.findByText('Application key')).toBeTruthy();
    expect(screen.getByText('Debug mode')).toBeTruthy();
    expect(screen.getByText('APP_KEY is empty')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Fix' })).toBeTruthy();
  });

  it('copies a prompt for an agent naming the checks that did not pass', async () => {
    const writeText = vi.fn(async (_text: string) => {});
    Object.assign(navigator, { clipboard: { writeText } });
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'app_key', status: 'fail' },
        { name: 'app_debug', status: 'warn' },
        { name: 'migrations', status: 'ok' }
      ],
      failures: 1,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);
    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    (await screen.findByText('Copy for agent')).click();
    await vi.waitFor(() => expect(writeText).toHaveBeenCalled());
    const prompt = writeText.mock.calls[0][0];
    expect(prompt).toContain('app_key, app_debug');
    expect(prompt).not.toContain('migrations');
    expect(prompt).toContain('site "acme.test"');
  });

  it('targets a worktree by its path, since site_doctor reads the checkout it is pointed at', async () => {
    const writeText = vi.fn(async (_text: string) => {});
    Object.assign(navigator, { clipboard: { writeText } });
    loadDoctor.mockResolvedValue({ checks: [{ name: 'app_key', status: 'fail' }], failures: 1, warnings: 0 });
    loadCommands.mockResolvedValue([]);
    const s = site({ worktrees: [{ branch: 'feat-x', domain: 'feat-x.acme.test', path: '/code/acme-feat-x' }] });
    render(SiteDoctorModal, { props: { open: true, site: s, branch: 'feat-x', onclose: () => {} } });

    (await screen.findByText('Copy for agent')).click();
    await vi.waitFor(() => expect(writeText).toHaveBeenCalled());
    expect(writeText.mock.calls[0][0]).toContain('path "/code/acme-feat-x"');
  });

  it('offers no agent prompt when every check passed', async () => {
    loadDoctor.mockResolvedValue({ checks: [{ name: 'app_key', status: 'ok' }], failures: 0, warnings: 0 });
    loadCommands.mockResolvedValue([]);
    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });
    expect(await screen.findByText('All checks passed')).toBeTruthy();
    expect(screen.queryByText('Copy for agent')).toBeNull();
  });

  // The slow container execs must not hold back the findings that are already in.
  it('shows each check as it streams in while the rest are still running', async () => {
    loadDoctor.mockImplementation((_d: string, _b: string, onCheck: (c: unknown) => void) => {
      onCheck({ name: 'app_key', status: 'fail', detail: 'APP_KEY is empty' });
      return new Promise(() => {});
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    expect(await screen.findByText('APP_KEY is empty')).toBeTruthy();
    expect(screen.getByTestId('doctor-pending')).toBeTruthy();
    expect(screen.queryByText('All checks passed')).toBeNull();
  });

  // Reopening mid-run starts a fresh run; the abandoned one finishing later
  // must not write its findings or its verdict into the new report.
  it('ignores a run left behind by closing and reopening the modal', async () => {
    let oldCheck: (c: unknown) => void = () => {};
    let finishOld: (r: unknown) => void = () => {};
    loadDoctor
      .mockImplementationOnce((_d: string, _b: string, onCheck: (c: unknown) => void) => {
        oldCheck = onCheck;
        return new Promise((res) => (finishOld = res));
      })
      .mockImplementationOnce(() => new Promise(() => {}));
    loadCommands.mockResolvedValue([]);

    const props = { open: true, site: site(), branch: '', onclose: () => {} };
    const { rerender } = render(SiteDoctorModal, { props });
    await rerender({ ...props, open: false });
    await rerender({ ...props, open: true });
    expect(loadDoctor).toHaveBeenCalledTimes(2);

    oldCheck({ name: 'app_key', status: 'fail', detail: 'stale finding' });
    finishOld({ checks: [], failures: 0, warnings: 0 });
    await new Promise((r) => setTimeout(r, 0));

    expect(screen.queryByText('stale finding')).toBeNull();
    expect(screen.queryByText('All checks passed')).toBeNull();
  });

  // A fix changes what the checks still in flight are reading, so it waits.
  it('keeps Fix disabled until every check is in', async () => {
    loadDoctor.mockImplementation((_d: string, _b: string, onCheck: (c: unknown) => void) => {
      onCheck({ name: 'composer_deps', status: 'fail', fix: 'composer_install' });
      return new Promise(() => {});
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    const fix = (await screen.findByRole('button', { name: 'Fix' })) as HTMLButtonElement;
    expect(fix.disabled).toBe(true);
  });

  // On a picked instance the checks and their fix act on it, so a migrate fix
  // never reaches the main's database.
  it('checks and fixes the picked instance', async () => {
    loadDoctor.mockResolvedValue({
      checks: [{ name: 'migrations', status: 'fail', detail: 'pending migrations', fix: 'migrate' }],
      failures: 1,
      warnings: 0
    });
    const cmd = { name: 'migrate', label: 'Migrate', command: 'php artisan migrate' };
    loadCommands.mockResolvedValue([cmd]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', instance: 'eu', onclose: () => {} } });
    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(loadDoctor).toHaveBeenCalledWith('acme.test', '', expect.any(Function), 'eu');
    expect(launchCommand).toHaveBeenCalledWith('acme.test', cmd, { branch: '', instance: 'eu' });
  });

  // A fix naming a destructive command (migrate:fresh drops every table) must
  // still go through the confirm gate, so Fix launches rather than executing.
  it('launches the fix command so a confirm: true fix still prompts', async () => {
    loadDoctor.mockResolvedValue({
      checks: [{ name: 'migrations', status: 'fail', detail: 'pending migrations', fix: 'migrate:fresh' }],
      failures: 1,
      warnings: 0
    });
    const cmd = { name: 'migrate:fresh', label: 'Drop and re-migrate', command: 'php artisan migrate:fresh', confirm: true };
    loadCommands.mockResolvedValue([cmd]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: 'feat-x', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(launchCommand).toHaveBeenCalledWith('acme.test', cmd, { branch: 'feat-x', instance: '' });
    expect(runSettled).toHaveBeenCalled();
  });

  // A schema the engine does not hold is created through the doctor fix
  // endpoint: no framework command can make it, and migrations fail without it.
  it('creates a missing database through the fix endpoint', async () => {
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'server_database', label: 'Database', status: 'fail', detail: 'Database "shop" on mysql does not exist.', fix: 'database_create' }
      ],
      failures: 1,
      warnings: 0
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeDoctorFix).toHaveBeenCalledWith('acme.test', 'database_create', 'Create the missing database', '', '');
    expect(launchCommand).not.toHaveBeenCalled();
  });

  // A unit left behind by a worker the definition dropped is removed on the
  // host, not in the site container, so it goes through the fix endpoint like
  // the vhost one rather than looking for a framework command.
  it('removes stale worker units through the fix endpoint', async () => {
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'stale_workers', label: 'Worker Units', status: 'warn', detail: 'unit files are still installed for a worker this site no longer declares (jump)', fix: 'stale_workers_remove' }
      ],
      failures: 0,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeDoctorFix).toHaveBeenCalledWith('acme.test', 'stale_workers_remove', 'Remove the stale worker units', '', '');
    expect(launchCommand).not.toHaveBeenCalled();
  });

  it('installs a missing build tool through the fix endpoint', async () => {
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'build_tool_cargo_watch', label: 'cargo-watch', status: 'warn', detail: 'cargo-watch is not installed.', fix: 'build_tool_install_cargo_watch' }
      ],
      failures: 0,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeDoctorFix).toHaveBeenCalledWith('acme.test', 'build_tool_install_cargo_watch', 'Install cargo-watch', '', '');
    expect(launchCommand).not.toHaveBeenCalled();
  });

  it('adds an unused tool to the user-wide cargo config through the fix endpoint', async () => {
    loadDoctor.mockResolvedValue({
      checks: [{ name: 'build_tool_sccache', label: 'sccache', status: 'warn', detail: 'sccache is installed but the project does not use it.', fix: 'build_tool_snippet_sccache' }],
      failures: 0,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeDoctorFix).toHaveBeenCalledWith('acme.test', 'build_tool_snippet_sccache', 'Turn on sccache for every project', '', '');
  });

  it('installs a missing runtime from its doctor row', async () => {
    loadDoctor.mockResolvedValue({
      checks: [{ name: 'runtime', label: 'Rust', status: 'fail', detail: 'Rust is not installed.', fix: 'runtime_install_rust' }],
      failures: 1,
      warnings: 0
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeRuntimeInstall).toHaveBeenCalledWith('rust', 'Install Rust');
    expect(executeDoctorFix).not.toHaveBeenCalled();
  });

  it('sets a gated worker env value through the fix endpoint', async () => {
    loadDoctor.mockResolvedValue({
      checks: [
        { name: 'worker_env', label: 'Worker Env', status: 'warn', detail: 'horizon needs QUEUE_CONNECTION=redis (currently sync), lerd skips it', fix: 'worker_env_set' }
      ],
      failures: 0,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    await fireEvent.click(await screen.findByRole('button', { name: 'Fix' }));

    expect(executeDoctorFix).toHaveBeenCalledWith('acme.test', 'worker_env_set', 'Set the .env value and start the worker', '', '');
    expect(launchCommand).not.toHaveBeenCalled();
  });

  it('omits the Fix button when no matching command is available', async () => {
    loadDoctor.mockResolvedValue({
      checks: [{ name: 'storage_link', status: 'warn', detail: 'symlink missing', fix: 'storage:link' }],
      failures: 0,
      warnings: 1
    });
    loadCommands.mockResolvedValue([]);

    render(SiteDoctorModal, { props: { open: true, site: site(), branch: '', onclose: () => {} } });

    expect(await screen.findByText('Storage symlink')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Fix' })).toBeNull();
  });
});
