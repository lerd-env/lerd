import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import DomainModal from './DomainModal.svelte';
import type { Site } from '$stores/sites';
import { accessMode } from '$stores/accessMode';

const { addInstance, removeInstance, removeDomain } = vi.hoisted(() => ({
  addInstance: vi.fn(async () => ({ ok: true })),
  removeInstance: vi.fn(async () => ({ ok: true })),
  removeDomain: vi.fn(async () => ({ ok: true }))
}));
vi.mock('$stores/domains', async (importOriginal) => ({
  ...(await importOriginal<typeof import('$stores/domains')>()),
  addInstance,
  removeInstance,
  removeDomain
}));
vi.mock('$stores/sites', async (importOriginal) => ({
  ...(await importOriginal<typeof import('$stores/sites')>()),
  loadSites: vi.fn()
}));

const plain = { name: 'acme', domain: 'acme.test', domains: ['acme.test'] } as unknown as Site;
const withInstances = {
  ...plain,
  instances: [
    { name: 'eu', domain: 'eu.acme.test', database: 'acme_eu' },
    { name: 'us', domain: 'us.acme.test', database: 'acme_us' }
  ]
} as unknown as Site;

const instanceKind = () => screen.getByRole('button', { name: 'Instance' });

describe('DomainModal instances', () => {
  beforeEach(() => {
    addInstance.mockClear();
    removeInstance.mockClear();
    removeDomain.mockClear();
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
  });

  // One add row serves both: Domain adds a domain, Instance an instance under
  // the site's domain, with no database field, which lerd names itself.
  it('adds an instance from the one add row once Instance is picked', async () => {
    render(DomainModal, { props: { site: plain } });
    expect(screen.queryByLabelText('database (optional)')).toBeNull();

    await fireEvent.click(instanceKind());
    expect(screen.getByText('.acme.test')).toBeTruthy();
    await fireEvent.input(screen.getByLabelText('Add instance'), { target: { value: ' EU ' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(addInstance).toHaveBeenCalledWith(plain, 'eu', 'empty', expect.any(Function));
  });

  // A copy needs a database server to be made on, so a site without one, such
  // as on SQLite, is not offered what the add would refuse.
  it('offers no database copy on a site without a database server', async () => {
    render(DomainModal, { props: { site: plain } });
    await fireEvent.click(instanceKind());
    expect(screen.getByLabelText('Add instance')).toBeTruthy();
    expect(screen.queryByRole('button', { name: "Copy of the main's" })).toBeNull();
  });

  it("adds an instance on a copy of the main's database when picked", async () => {
    const onServer = { ...plain, has_server_database: true } as unknown as Site;
    render(DomainModal, { props: { site: onServer } });
    expect(screen.queryByRole('button', { name: "Copy of the main's" })).toBeNull();
    await fireEvent.click(instanceKind());
    await fireEvent.click(screen.getByRole('button', { name: "Copy of the main's" }));
    await fireEvent.input(screen.getByLabelText('Add instance'), { target: { value: 'test' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(addInstance).toHaveBeenCalledWith(onServer, 'test', 'clone-main', expect.any(Function));
  });

  // A failed migration warns and the add still succeeds, so its lines stay to read why.
  it('keeps the add\'s log when it warned, and clears it when it did not', async () => {
    addInstance.mockImplementationOnce((async (_s: Site, _n: string, _d: string, onLine: (l: string) => void) => {
      onLine('[WARN] setup failed: php artisan migrate: exit status 1');
      return { ok: true, warnings: ['[WARN] setup failed: php artisan migrate: exit status 1'] };
    }) as never);
    render(DomainModal, { props: { site: plain } });
    await fireEvent.click(instanceKind());
    await fireEvent.input(screen.getByLabelText('Add instance'), { target: { value: 'zz' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    await screen.findByText('Instance added');
    expect(screen.getByText(/setup failed: php artisan migrate/)).toBeTruthy();

    addInstance.mockImplementationOnce((async (_s: Site, _n: string, _d: string, onLine: (l: string) => void) => {
      onLine('migrated eu');
      return { ok: true };
    }) as never);
    await fireEvent.input(screen.getByLabelText('Add instance'), { target: { value: 'eu' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    await waitFor(() => expect(screen.getByLabelText('Add instance')).toHaveProperty('value', ''));
    expect(screen.queryByText('migrated eu')).toBeNull();
  });

  it('lists each instance under the domains with its domain, and removes one', async () => {
    render(DomainModal, { props: { site: withInstances } });
    expect(screen.getByText('us')).toBeTruthy();
    expect(screen.getAllByText('.acme.test').length).toBe(2);
    expect(screen.queryByText('us.acme.test')).toBeNull();

    await fireEvent.click(screen.getByLabelText('Remove us'));
    expect(removeInstance).not.toHaveBeenCalled();
    expect(screen.getByText(/us\.acme\.test stops being served/)).toBeTruthy();
    await fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(removeInstance).toHaveBeenCalledWith(withInstances, 'us'));
  });

  it('asks before it removes a domain, and cancelling keeps it', async () => {
    const twoDomains = { ...plain, domains: ['acme.test', 'shop.test'] } as unknown as Site;
    render(DomainModal, { props: { site: twoDomains } });
    await fireEvent.click(screen.getByLabelText('Remove shop.test'));
    expect(screen.getByText(/shop\.test stops serving this site/)).toBeTruthy();
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(removeDomain).not.toHaveBeenCalled();

    await fireEvent.click(screen.getByLabelText('Remove shop.test'));
    await fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(removeDomain).toHaveBeenCalledWith(twoDomains, 'shop'));
  });

  // Without full control lerd-ui refuses instance add and remove, so they only list.
  it('lists the instances without the Instance switch or remove without full control', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(DomainModal, { props: { site: withInstances } });
    expect(screen.getByText('us')).toBeTruthy();
    expect(screen.getAllByText('.acme.test').length).toBe(2);
    expect(screen.queryByText('us.acme.test')).toBeNull();
    expect(screen.queryByLabelText('Remove us')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Instance' })).toBeNull();
  });
});
