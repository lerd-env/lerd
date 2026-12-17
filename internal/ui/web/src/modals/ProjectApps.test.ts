import { render, screen, fireEvent, waitFor, within } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import GroupModal from './GroupModal.svelte';
import { sites, type Site } from '$stores/sites';
import { accessMode } from '$stores/accessMode';

const loadProject = vi.fn();
const addProjectApp = vi.fn();
const removeProjectApp = vi.fn();
const setProjectEntry = vi.fn();
const setProjectValues = vi.fn();
vi.mock('$stores/projects', () => ({
  loadProject: (...a: unknown[]) => loadProject(...a),
  addProjectApp: (...a: unknown[]) => addProjectApp(...a),
  removeProjectApp: (...a: unknown[]) => removeProjectApp(...a),
  setProjectEntry: (...a: unknown[]) => setProjectEntry(...a),
  setProjectValues: (...a: unknown[]) => setProjectValues(...a)
}));
vi.mock('$stores/sites', async (importOriginal) => {
  const actual = await importOriginal<typeof import('$stores/sites')>();
  return { ...actual, loadSites: vi.fn() };
});

const edge = { name: 'acme-edge', domain: 'acme.test', group: 'acme-edge', project: 'acme' } as unknown as Site;
const server = { name: 'acme-server', domain: 'server.acme.test', group: 'acme-edge', group_subdomain: 'server', project: 'acme' } as unknown as Site;
const project = {
  project: 'acme',
  root: '/home/u/acme/.lerd.yaml',
  apps: [
    { name: 'edge', site: 'acme-edge', path: 'apps/edge', entry: true, values: { WEB: '{{server.url}}' } },
    { name: 'server', site: 'acme-server', path: 'apps/server' }
  ]
};
const ok = async () => ({ ok: true });
// The confirm's own button, in the dialog opened over the project dialog.
const confirmButton = (name: string) => within(screen.getAllByRole('dialog').at(-1)!).getByRole('button', { name });

// With full control the project dialog edits the root .lerd.yaml: it names the
// entry and the root's path, and each change goes through lerd link at the root.
describe('the project dialog', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    sites.set([server, edge]);
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    loadProject.mockResolvedValue(project);
    for (const f of [addProjectApp, removeProjectApp, setProjectEntry, setProjectValues]) f.mockImplementation(ok);
  });

  it('names the entry and the full path of the root .lerd.yaml', async () => {
    render(GroupModal, { props: { site: server } });
    expect(await screen.findByText('/home/u/acme/.lerd.yaml')).toBeInTheDocument();
    expect(screen.getByText('entry')).toBeInTheDocument();
    expect(screen.getByText('apps/server')).toBeInTheDocument();
    expect(screen.queryByText(/To change these/)).toBeNull();
  });

  it('adds an app, makes another the entry and removes one after asking', async () => {
    render(GroupModal, { props: { site: server } });
    await screen.findByText('/home/u/acme/.lerd.yaml');
    await fireEvent.input(screen.getByLabelText('app name'), { target: { value: 'api' } });
    await fireEvent.input(screen.getByLabelText('path from the root'), { target: { value: 'apps/api' } });
    await fireEvent.click(screen.getByText('Add app'));
    await waitFor(() => expect(addProjectApp).toHaveBeenCalledWith(server, 'api', 'apps/api', expect.any(Function)));

    // A new entry moves every address, so it is confirmed first.
    await fireEvent.click(screen.getByText('Make entry'));
    expect(await screen.findByText(/server takes acme\.test and every other app moves under it/)).toBeInTheDocument();
    expect(setProjectEntry).not.toHaveBeenCalled();
    await fireEvent.click(confirmButton('Make entry'));
    await waitFor(() => expect(setProjectEntry).toHaveBeenCalledWith(server, 'server', expect.any(Function)));

    // The entry cannot be removed; the other app can, once confirmed.
    expect(screen.queryByLabelText('Remove edge')).toBeNull();
    await fireEvent.click(screen.getByLabelText('Remove server'));
    expect(removeProjectApp).not.toHaveBeenCalled();
    await fireEvent.click(await screen.findByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(removeProjectApp).toHaveBeenCalledWith(server, 'server', expect.any(Function)));
  });

  it("edits an app's values and saves them whole", async () => {
    render(GroupModal, { props: { site: server } });
    await screen.findByText('/home/u/acme/.lerd.yaml');
    await fireEvent.click(screen.getByLabelText('Edit values edge'));
    expect((screen.getAllByLabelText('KEY')[0] as HTMLInputElement).value).toBe('WEB');
    await fireEvent.click(screen.getByText('Add value'));
    const keys = screen.getAllByLabelText('KEY');
    const values = screen.getAllByLabelText('value');
    await fireEvent.input(keys[1], { target: { value: 'API' } });
    await fireEvent.input(values[1], { target: { value: '{{server.eu.url}}' } });
    await fireEvent.click(screen.getByText('Save'));
    await waitFor(() =>
      expect(setProjectValues).toHaveBeenCalledWith(server, 'edge', { WEB: '{{server.url}}', API: '{{server.eu.url}}' }, expect.any(Function))
    );
  });

  it('shows the apps without edit controls when the session lacks full control', async () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(GroupModal, { props: { site: server } });
    expect(await screen.findByText('/home/u/acme/.lerd.yaml')).toBeInTheDocument();
    expect(screen.queryByText('Add app')).toBeNull();
    expect(screen.queryByText('Make entry')).toBeNull();
    expect(screen.getByText(/To change these/)).toBeInTheDocument();
  });

  it('shows the error a refused change returns', async () => {
    setProjectEntry.mockResolvedValue({ ok: false, error: 'the entry of project "acme" is set in .lerd.local.yaml too; change it there' });
    render(GroupModal, { props: { site: server } });
    await screen.findByText('/home/u/acme/.lerd.yaml');
    await fireEvent.click(screen.getByText('Make entry'));
    await screen.findByText(/server takes acme\.test/);
    await fireEvent.click(confirmButton('Make entry'));
    expect(await screen.findByText(/is set in \.lerd\.local\.yaml too; change it there/)).toBeInTheDocument();
  });
});

// A site in no project starts one from the group dialog, as lerd project add
// does on the command line, and only with full control.
describe('starting a project', () => {
  const shop = { name: 'shop', domain: 'shop.test' } as unknown as Site;
  beforeEach(() => {
    vi.clearAllMocks();
    sites.set([shop]);
    addProjectApp.mockImplementation(ok);
  });

  it('adds the first app to a site in no project', async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    render(GroupModal, { props: { site: shop } });
    await fireEvent.click(await screen.findByText('Start a project'));
    expect(screen.getByText(/start a project named after shop, with shop\.test as its entry/)).toBeInTheDocument();
    await fireEvent.input(screen.getByLabelText('app name'), { target: { value: 'api' } });
    await fireEvent.input(screen.getByLabelText('path from the root'), { target: { value: 'apps/api' } });
    await fireEvent.click(screen.getByText('Add app'));
    await waitFor(() => expect(addProjectApp).toHaveBeenCalledWith(shop, 'api', 'apps/api', expect.any(Function)));
    expect(loadProject).not.toHaveBeenCalled();
  });

  it('is not offered without full control', async () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(GroupModal, { props: { site: shop } });
    await screen.findByText('Secondary of…');
    expect(screen.queryByText('Start a project')).toBeNull();
  });
});
