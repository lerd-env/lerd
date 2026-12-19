import { render, screen, fireEvent, waitFor, within } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import GroupModal from './GroupModal.svelte';
import { sites, type Site } from '$stores/sites';
import { accessMode } from '$stores/accessMode';
import { modal } from '$stores/modals';
import { loadWizardState } from '$lib/wizardState';
import { get } from 'svelte/store';

const loadProject = vi.fn();
const removeProjectApp = vi.fn();
const setProjectEntry = vi.fn();
const setProjectValues = vi.fn();
vi.mock('$stores/projects', () => ({
  loadProject: (...a: unknown[]) => loadProject(...a),
  removeProjectApp: (...a: unknown[]) => removeProjectApp(...a),
  setProjectEntry: (...a: unknown[]) => setProjectEntry(...a),
  setProjectValues: (...a: unknown[]) => setProjectValues(...a)
}));
const projectQuestions = vi.fn();
vi.mock('$stores/wizard', () => ({ projectQuestions: (...a: unknown[]) => projectQuestions(...a) }));
const browseDir = vi.fn();
vi.mock('$stores/browse', () => ({ browseDir: (...a: unknown[]) => browseDir(...a) }));
// A folder tree the browser walks, each folder listing '..' and its children.
const tree: Record<string, string[]> = {
  '/home/u/acme': ['apps'],
  '/home/u/acme/apps': ['api', 'edge', 'server'],
  '/home/u/storefront': ['apps'],
  '/home/u/storefront/apps': ['admin', 'api']
};
const walkTree = async (dir: string) => ({
  current: dir,
  dirs: [
    { name: '..', path: dir.slice(0, dir.lastIndexOf('/')) },
    ...(tree[dir] ?? []).map((name) => ({ name, path: `${dir}/${name}` }))
  ]
});
vi.mock('$stores/sites', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/sites')>();
  return { ...actual, loadSites: vi.fn() };
});

const edge = { name: 'acme-edge', domain: 'acme.test', group: 'acme-edge', project: 'acme' } as unknown as Site;
const server = { name: 'acme-server', domain: 'server.acme.test', path: '/home/u/acme/apps/server', group: 'acme-edge', group_subdomain: 'server', project: 'acme' } as unknown as Site;
const project = {
  project: 'acme',
  root: '/home/u/acme/.lerd.yaml',
  dir: '/home/u/acme',
  apps: [
    { name: 'edge', site: 'acme-edge', path: 'apps/edge', entry: true, values: { WEB: '{{server.url}}' } },
    { name: 'server', site: 'acme-server', path: 'apps/server' }
  ]
};
const ok = async () => ({ ok: true });
// The confirm's own button, in the dialog opened over the project dialog.
const confirmButton = (name: string) => within(screen.getAllByRole('dialog').at(-1)!).getByRole('button', { name });

// With full control the project dialog edits the root .lerd.yaml: it names the
// main, and each change goes through lerd link at the root.
describe('the project dialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    sites.set([server, edge]);
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    loadProject.mockResolvedValue(project);
    browseDir.mockImplementation(walkTree);
    projectQuestions.mockResolvedValue({ database: 'sqlite' });
    for (const f of [removeProjectApp, setProjectEntry, setProjectValues]) f.mockImplementation(ok);
  });

  it('names the main and lists the apps as plain rows', async () => {
    render(GroupModal, { props: { site: server } });
    await screen.findByText('apps/server');
    // The root's path is shown where its values are edited, the Shared overrides modal.
    expect(screen.queryByText('/home/u/acme/.lerd.yaml')).toBeNull();
    // The site the dialog was opened from is marked as the current one.
    expect(screen.getByText('server.acme.test').closest('li')).toHaveAttribute('aria-current', 'true');
    expect(screen.getByText('acme.test').closest('li')).not.toHaveAttribute('aria-current');
    // Only the radio picks; a row is not a link to its site.
    expect(screen.getByText('server.acme.test').closest('button')).toBeNull();
    // The main is the checked radio, the control that picks the default PHP version.
    expect(screen.getByRole('radio', { name: 'edge' })).toHaveAttribute('aria-checked', 'true');
    expect(screen.queryByText('entry')).toBeNull();
    expect(screen.getByText('apps/server')).toBeInTheDocument();
    expect(screen.queryByText(/To change these/)).toBeNull();
  });

  it('adds an app, makes another the entry and removes one after asking', async () => {
    render(GroupModal, { props: { site: server } });
    await screen.findByText('apps/server');
    await fireEvent.click(screen.getByRole('button', { name: 'Add app' }));
    await fireEvent.click(await screen.findByText('apps'));
    await fireEvent.click(await screen.findByText('api'));
    await screen.findByText('apps/api');
    await fireEvent.click(screen.getByRole('button', { name: 'Add app' }));
    // The app is asked about in the site wizard, which then adds it to the project.
    expect(get(modal).kind).toBe('link');
    expect(loadWizardState()).toMatchObject({ step: 'questions', dir: '/home/u/acme/apps/api', projectAdd: { entryDir: '/home/u/acme/apps/server', name: 'api', path: 'apps/api' } });
    modal.set({ kind: 'group', site: server });

    // A new main moves every address, so it is confirmed first.
    const other = screen.getByRole('radio', { name: 'server' });
    expect(other).toHaveAttribute('aria-checked', 'false');
    await fireEvent.click(other);
    expect(await screen.findByText(/server takes acme\.test and every other app moves under it/)).toBeInTheDocument();
    expect(setProjectEntry).not.toHaveBeenCalled();
    await fireEvent.click(confirmButton('Make main'));
    await waitFor(() => expect(setProjectEntry).toHaveBeenCalledWith(server, 'server', expect.any(Function)));

    // The entry cannot be removed; the other app can, once confirmed.
    expect(screen.queryByLabelText('Remove edge')).toBeNull();
    await fireEvent.click(screen.getByLabelText('Remove server'));
    expect(removeProjectApp).not.toHaveBeenCalled();
    await fireEvent.click(await screen.findByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(removeProjectApp).toHaveBeenCalledWith(server, 'server', expect.any(Function)));
  });

  // Only the app being added has a database choice on screen while it is added.
  it("hides this app's own sharing while another app is added", async () => {
    render(GroupModal, { props: { site: server } });
    const own = "Share the main's database";
    expect(await screen.findByRole('checkbox', { name: own })).toBeInTheDocument();
    await fireEvent.click(await screen.findByRole('button', { name: 'Add app' }));
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: own })).toBeNull());
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(await screen.findByRole('checkbox', { name: own })).toBeInTheDocument();
  });

  it('shows the apps without edit controls when the session lacks full control', async () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(GroupModal, { props: { site: server } });
    expect(await screen.findByText('apps/server')).toBeInTheDocument();
    expect(screen.queryByText('Add app')).toBeNull();
    expect(screen.getByRole('radio', { name: 'server' })).toBeDisabled();
    expect(screen.getByText(/To change these/)).toBeInTheDocument();
  });

  it('shows the error a refused change returns', async () => {
    setProjectEntry.mockResolvedValue({ ok: false, error: 'the entry of project "acme" is set in .lerd.local.yaml too; change it there' });
    render(GroupModal, { props: { site: server } });
    await screen.findByText('apps/server');
    await fireEvent.click(screen.getByRole('radio', { name: 'server' }));
    await screen.findByText(/server takes acme\.test/);
    await fireEvent.click(confirmButton('Make main'));
    expect(await screen.findByText(/is set in \.lerd\.local\.yaml too; change it there/)).toBeInTheDocument();
  });
});

// A site in no project starts one from the group dialog, as lerd project add
// does on the command line, and only with full control.
describe('starting a project', () => {
  const shop = { name: 'shop', domain: 'shop.test', path: '/home/u/storefront/apps/api' } as unknown as Site;
  beforeEach(() => {
    vi.clearAllMocks();
    sites.set([shop]);
    loadProject.mockResolvedValue({ project: '', root: '', dir: '/home/u/storefront', apps: [] });
    browseDir.mockImplementation(walkTree);
    projectQuestions.mockResolvedValue({ database: 'sqlite' });
  });

  it('starts a project named after the site with the folder opened as its first app', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    render(GroupModal, { props: { site: shop } });
    await fireEvent.click(await screen.findByText('Add an app'));
    expect(screen.getByText(/with shop as its main, answering on shop\.test/)).toBeInTheDocument();
    await fireEvent.click(await screen.findByText('apps'));
    await fireEvent.click(await screen.findByText('admin'));
    await screen.findByText('apps/admin');
    await fireEvent.click(screen.getByRole('button', { name: 'Add app' }));
    expect(get(modal).kind).toBe('link');
    expect(loadWizardState()).toMatchObject({ step: 'questions', dir: '/home/u/storefront/apps/admin', projectAdd: { entryDir: '/home/u/storefront/apps/api', name: 'admin', path: 'apps/admin' } });
  });

  it("offers the entry's database next to Add app when it has one to share", async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    projectQuestions.mockResolvedValue({ database: 'mysql' });
    render(GroupModal, { props: { site: shop } });
    await fireEvent.click(await screen.findByText('Add an app'));
    await fireEvent.click(await screen.findByText('apps'));
    await fireEvent.click(await screen.findByText('admin'));
    await fireEvent.click(await screen.findByLabelText("Share shop's database instead of a separate one"));
    await fireEvent.click(screen.getByRole('button', { name: 'Add app' }));
    expect(projectQuestions).toHaveBeenCalledWith('/home/u/storefront/apps/api');
    expect(loadWizardState()).toMatchObject({ projectAdd: { name: 'admin', share: true } });
  });

  it('offers no sharing when the entry is on SQLite', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    render(GroupModal, { props: { site: shop } });
    await fireEvent.click(await screen.findByText('Add an app'));
    await fireEvent.click(await screen.findByText('apps'));
    await screen.findByText('admin');
    expect(screen.queryByLabelText("Share shop's database instead of a separate one")).toBeNull();
  });

  it('does not add the entry folder again', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    sites.set([{ ...shop, path: '/home/u/storefront/apps/api' } as Site]);
    render(GroupModal, { props: { site: { ...shop, path: '/home/u/storefront/apps/api' } as Site } });
    await fireEvent.click(await screen.findByText('Add an app'));
    await fireEvent.click(await screen.findByText('apps'));
    await fireEvent.click(await screen.findByText('api'));
    await screen.findByText('apps/api');
    expect(screen.getByRole('button', { name: 'Add app' })).toBeDisabled();
  });

  it('keeps the browser inside the repository and adds nothing from its root', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    render(GroupModal, { props: { site: shop } });
    await fireEvent.click(await screen.findByText('Add an app'));
    await screen.findByText('apps');
    expect(screen.queryByText('..')).toBeNull();
    expect(screen.getByRole('button', { name: 'Add app' })).toBeDisabled();
    await fireEvent.click(screen.getByText('apps'));
    expect(await screen.findByText('..')).toBeInTheDocument();
    expect(browseDir).not.toHaveBeenCalledWith('/home/u');
  });

  it('is not offered without full control', async () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(GroupModal, { props: { site: shop } });
    await screen.findByText('Secondary of…');
    expect(screen.queryByText('Add an app')).toBeNull();
  });
});
