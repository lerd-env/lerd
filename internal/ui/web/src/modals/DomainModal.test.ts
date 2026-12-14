import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import DomainModal from './DomainModal.svelte';
import type { Site } from '$stores/sites';
import { accessMode } from '$stores/accessMode';

const { addInstance, removeInstance } = vi.hoisted(() => ({
  addInstance: vi.fn(async () => ({ ok: true })),
  removeInstance: vi.fn(async () => ({ ok: true }))
}));
vi.mock('$stores/domains', async (importOriginal) => ({
  ...(await importOriginal<typeof import('$stores/domains')>()),
  addInstance,
  removeInstance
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

const toggle = () => screen.getByRole('switch', { name: 'Run as separate instances' });

describe('DomainModal instances', () => {
  beforeEach(() => {
    addInstance.mockClear();
    removeInstance.mockClear();
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
  });

  // An advanced feature: a site without instances keeps the section folded.
  it('keeps the instance form behind the toggle on a site without instances', async () => {
    render(DomainModal, { props: { site: plain } });
    expect(toggle().getAttribute('aria-checked')).toBe('false');
    expect(screen.queryByLabelText('name')).toBeNull();

    await fireEvent.click(toggle());
    await fireEvent.input(screen.getByLabelText('name'), { target: { value: ' EU ' } });
    await fireEvent.input(screen.getByLabelText('database (optional)'), { target: { value: 'acme_europe' } });
    await fireEvent.click(screen.getByText('Add instance'));
    expect(addInstance).toHaveBeenCalledWith(plain, 'eu', 'acme_europe', expect.any(Function));
  });

  // A failed migration warns and the add still succeeds, so its lines stay to read why.
  it('keeps the add\'s log when it warned, and clears it when it did not', async () => {
    addInstance.mockImplementationOnce((async (_s: Site, _n: string, _d: string, onLine: (l: string) => void) => {
      onLine('[WARN] setup failed: php artisan migrate: exit status 1');
      return { ok: true, warnings: ['[WARN] setup failed: php artisan migrate: exit status 1'] };
    }) as never);
    render(DomainModal, { props: { site: plain, focusInstances: true } });
    await fireEvent.input(screen.getByLabelText('name'), { target: { value: 'zz' } });
    await fireEvent.click(screen.getByText('Add instance'));
    await screen.findByText('Instance added');
    expect(screen.getByText(/setup failed: php artisan migrate/)).toBeTruthy();

    addInstance.mockImplementationOnce((async (_s: Site, _n: string, _d: string, onLine: (l: string) => void) => {
      onLine('migrated eu');
      return { ok: true };
    }) as never);
    await fireEvent.input(screen.getByLabelText('name'), { target: { value: 'eu' } });
    await fireEvent.click(screen.getByText('Add instance'));
    await waitFor(() => expect(screen.getByLabelText('name')).toHaveProperty('value', ''));
    expect(screen.queryByText('migrated eu')).toBeNull();
  });

  it('lists each instance with its domain and database, and removes one', async () => {
    render(DomainModal, { props: { site: withInstances } });
    expect(toggle().getAttribute('aria-checked')).toBe('true');
    expect(screen.getByText('us.acme.test')).toBeTruthy();
    expect(screen.getByText('acme_eu')).toBeTruthy();

    await fireEvent.click(screen.getByLabelText('Remove us'));
    expect(removeInstance).toHaveBeenCalledWith(withInstances, 'us');
  });

  it('stays on while the site has instances, saying why', async () => {
    render(DomainModal, { props: { site: withInstances } });
    await fireEvent.click(toggle());
    expect(toggle().getAttribute('aria-checked')).toBe('true');
    await waitFor(() => expect(screen.getByText('Remove its instances to turn this off.')).toBeTruthy());
  });

  it('opens on the instance form when the + beside the instances asks for it', () => {
    render(DomainModal, { props: { site: plain, focusInstances: true } });
    expect(document.activeElement).toBe(screen.getByLabelText('name'));
  });

  // Without full control lerd-ui refuses add and remove, so the section only lists.
  it('lists the instances without add or remove controls without full control', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(DomainModal, { props: { site: withInstances } });
    expect(screen.getByText('us.acme.test')).toBeTruthy();
    expect(screen.queryByLabelText('Remove us')).toBeNull();
    expect(screen.queryByLabelText('name')).toBeNull();
    expect(screen.queryByRole('switch', { name: 'Run as separate instances' })).toBeNull();
  });

  it('hides the section without full control on a site without instances', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(DomainModal, { props: { site: plain } });
    expect(screen.queryByText('Run as separate instances')).toBeNull();
  });
});
