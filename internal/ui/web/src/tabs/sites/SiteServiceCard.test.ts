import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import SiteServiceCard from './SiteServiceCard.svelte';
import { services } from '$stores/services';
import { accessMode } from '$stores/accessMode';
import { status } from '$stores/status';

const openServiceDashboard = vi.fn();
vi.mock('$stores/dashboard', () => ({
  openServiceDashboard: (s: unknown) => openServiceDashboard(s),
  databaseAdminFor: () => null,
  openDatabaseAdmin: vi.fn()
}));

const openServiceInstallModal = vi.fn();
const openSiteServiceRemoveModal = vi.fn();
vi.mock('$stores/modals', () => ({
  openServiceInstallModal: (n: string) => openServiceInstallModal(n),
  openSiteServiceRemoveModal: (t: unknown) => openSiteServiceRemoveModal(t)
}));

const apiFetch = vi.fn();
vi.mock('$lib/api', async (orig) => ({
  ...(await orig<typeof import('$lib/api')>()),
  apiFetch: (...args: unknown[]) => apiFetch(...args)
}));

const { loadSites } = vi.hoisted(() => ({ loadSites: vi.fn() }));
vi.mock('$stores/sites', async (importOriginal) => ({
  ...(await importOriginal<typeof import('$stores/sites')>()),
  loadSites
}));

const phpmyadmin = {
  name: 'phpmyadmin',
  status: 'active',
  dashboard: 'http://localhost:8080',
  admin_for: ['mysql', 'mariadb']
};

describe('SiteServiceCard', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiFetch.mockResolvedValue(new Response(JSON.stringify({ ok: true }), { headers: { 'Content-Type': 'application/json' } }));
    services.set([]);
  });

  it('renders the service label', () => {
    const { getByText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(getByText('MySQL')).toBeTruthy();
  });

  it('shows running when the service is active', () => {
    services.set([{ name: 'mysql', status: 'active' } as never]);
    const { getByText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(getByText('Running')).toBeTruthy();
  });

  it('shows stopped when the service is not active', () => {
    services.set([{ name: 'mysql', status: 'inactive' } as never]);
    const { getByText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(getByText('Stopped')).toBeTruthy();
  });

  it('marks a service that is not installed as such rather than stopped', () => {
    const { getByText, queryByText } = render(SiteServiceCard, { props: { name: 'mongo' } });
    expect(getByText('Not installed')).toBeTruthy();
    expect(queryByText('Stopped')).toBeNull();
  });

  it('opens the install modal when an uninstalled service card is clicked', () => {
    const { getByText } = render(SiteServiceCard, { props: { name: 'mongo' } });
    getByText('MongoDB').click();
    expect(openServiceInstallModal).toHaveBeenCalledWith('mongo');
  });

  it('offers a dashboard button when an active service has one', () => {
    services.set([{ name: 'mailpit', status: 'active', dashboard: 'http://localhost:8025' } as never]);
    const { getByLabelText } = render(SiteServiceCard, { props: { name: 'mailpit' } });
    expect(getByLabelText('Dashboard')).toBeTruthy();
  });

  it('hides the dashboard button when the service has no dashboard', () => {
    services.set([{ name: 'mysql', status: 'active' } as never]);
    const { queryByLabelText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(queryByLabelText('Dashboard')).toBeNull();
  });

  it('hides the dashboard button while the service is stopped', () => {
    services.set([{ name: 'mailpit', status: 'inactive', dashboard: 'http://localhost:8025' } as never]);
    const { queryByLabelText } = render(SiteServiceCard, { props: { name: 'mailpit' } });
    expect(queryByLabelText('Dashboard')).toBeNull();
  });

  it('opens a service that owns its dashboard', () => {
    services.set([{ name: 'mailpit', status: 'active', dashboard: 'http://localhost:8025' } as never]);
    const { getByLabelText } = render(SiteServiceCard, { props: { name: 'mailpit' } });
    getByLabelText('Dashboard').click();
    expect(openServiceDashboard).toHaveBeenCalledWith(expect.objectContaining({ name: 'mailpit' }));
  });

  // mysql declares no dashboard of its own, so reaching phpMyAdmin used to mean
  // leaving the site page for the service page.
  it('falls back to the suggested admin tool when the service has none', () => {
    services.set([{ name: 'mysql', status: 'active' }, phpmyadmin] as never);
    const { getByLabelText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    getByLabelText('Open phpMyAdmin').click();
    expect(openServiceDashboard).toHaveBeenCalledWith(expect.objectContaining({ name: 'phpmyadmin' }));
  });

  // A versioned MariaDB reaches phpMyAdmin because phpMyAdmin declares
  // admin_for mariadb, matched against the preset the service came from.
  it('resolves the admin tool through the preset a versioned service came from', () => {
    services.set([
      { name: 'mariadb-11-8', status: 'active', preset: 'mariadb' },
      phpmyadmin
    ] as never);
    const { getByLabelText } = render(SiteServiceCard, { props: { name: 'mariadb-11-8' } });
    expect(getByLabelText('Open phpMyAdmin')).toBeTruthy();
  });

  // The opener starts a stopped tool, so the card must still offer it.
  it('offers an installed but stopped admin tool', () => {
    services.set([{ name: 'mysql', status: 'active' }, { ...phpmyadmin, status: 'inactive' }] as never);
    const { getByLabelText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(getByLabelText('Open phpMyAdmin')).toBeTruthy();
  });

  it('hides the button when the suggested admin tool is not installed', () => {
    services.set([{ name: 'mysql', status: 'active' }] as never);
    const { queryByLabelText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(queryByLabelText('Open phpMyAdmin')).toBeNull();
  });

  it('hides the admin button while the service itself is stopped', () => {
    services.set([{ name: 'mysql', status: 'inactive' }, phpmyadmin] as never);
    const { queryByLabelText } = render(SiteServiceCard, { props: { name: 'mysql' } });
    expect(queryByLabelText('Open phpMyAdmin')).toBeNull();
  });

  it('offers a + install action when the site lists a service that is not installed', async () => {
    const { getByRole } = render(SiteServiceCard, { props: { name: 'phpmyadmin' } });
    const btn = getByRole('button', { name: 'Install phpMyAdmin' });
    expect(btn.querySelector('svg')).toBeTruthy();
    await fireEvent.click(btn);
    expect(openServiceInstallModal).toHaveBeenCalledWith('phpmyadmin');
  });

  it('asks before removing a service the site declares', async () => {
    services.set([{ name: 'redis', status: 'active' } as never]);
    const { getByRole } = render(SiteServiceCard, { props: { name: 'redis', domain: 'acme.test', declared: true } });
    await fireEvent.click(getByRole('button', { name: 'Remove Redis from this site' }));
    expect(openSiteServiceRemoveModal).toHaveBeenCalledWith({ domain: 'acme.test', name: 'redis' });
  });

  // A service the site reaches only through its env file is offered into
  // .lerd.yaml first; remove is for declared services.
  it('offers to declare a service the site only reaches through its env file', async () => {
    services.set([{ name: 'redis', status: 'active' } as never]);
    const { getByRole, queryByRole } = render(SiteServiceCard, { props: { name: 'redis', domain: 'acme.test' } });
    expect(queryByRole('button', { name: 'Remove Redis from this site' })).toBeNull();
    await fireEvent.click(getByRole('button', { name: 'Add Redis to .lerd.yaml' }));
    expect(apiFetch).toHaveBeenCalledWith('/api/sites/acme.test/service:declare?name=redis', { method: 'POST' });
    await vi.waitFor(() => expect(loadSites).toHaveBeenCalled());
  });
  // Snapshots live on the engine's Services page; the card is the way there
  // from the site, already narrowed to it.
  it("opens the engine's snapshots filtered to this site", async () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    services.set([{ name: 'mysql', status: 'active', is_database: true } as never]);
    const { getByRole } = render(SiteServiceCard, {
      props: { name: 'mysql', database: 'shop_db', domain: 'shop.test', site: 'shop' }
    });
    await fireEvent.click(getByRole('button', { name: 'Snapshots' }));
    expect(location.hash).toBe('#services/mysql/snapshots/shop');
  });

  it('offers no snapshots button without dashboard-control authority', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    services.set([{ name: 'mysql', status: 'active', is_database: true } as never]);
    const { queryByRole } = render(SiteServiceCard, {
      props: { name: 'mysql', database: 'shop_db', domain: 'shop.test', site: 'shop' }
    });
    expect(queryByRole('button', { name: 'Snapshots' })).toBeNull();
  });

  it('offers no snapshots button on a service that holds no databases', () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    services.set([{ name: 'redis', status: 'active' } as never]);
    const { queryByRole } = render(SiteServiceCard, {
      props: { name: 'redis', database: 'shop_db', domain: 'shop.test', site: 'shop' }
    });
    expect(queryByRole('button', { name: 'Snapshots' })).toBeNull();
  });

  it('offers no install for a missing service while the VM is stopped by choice', async () => {
    status.update((s) => ({ ...s, machine_stopped_by_choice: true }));
    try {
      const { queryByRole, getByText } = render(SiteServiceCard, { props: { name: 'phpmyadmin' } });
      expect(queryByRole('button', { name: 'Install phpMyAdmin' })).toBeNull();
      getByText('phpMyAdmin').click();
      expect(openServiceInstallModal).not.toHaveBeenCalled();
    } finally {
      status.update((s) => ({ ...s, machine_stopped_by_choice: false }));
    }
  });
});
