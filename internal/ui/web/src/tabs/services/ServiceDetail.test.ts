import { render } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import { tick } from 'svelte';

// The children perform I/O on mount; replace them with stubs so these tests
// stay focused on tab visibility.
import { vi } from 'vitest';
vi.mock('./ServiceHeader.svelte', () => import('./ServiceDetail.stub.svelte'));
vi.mock('./PresetSuggestionBanner.svelte', () => import('./ServiceDetail.stub.svelte'));
vi.mock('./ServiceDatabasesTab.svelte', () => import('./ServiceDetail.stub.svelte'));
vi.mock('./ServiceEntitiesTab.svelte', () => import('./ServiceDetail.stub.svelte'));
vi.mock('./ServiceSnapshotsTab.svelte', () => import('./ServiceDetail.stub.svelte'));
vi.mock('$components/LogViewer.svelte', () => import('./ServiceDetail.stub.svelte'));

import ServiceDetail from './ServiceDetail.svelte';
import { accessMode } from '$stores/accessMode';
import { routeRest } from '$stores/route';
import type { Service } from '$stores/services';

function dbService(): Service {
  return {
    name: 'mysql',
    status: 'active',
    site_count: 0,
    preset_owned: true,
    is_database: true
  } as Service;
}

describe('ServiceDetail databases tab', () => {
  beforeEach(() => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true }));

  it('shows the Databases tab with dashboard-control authority', () => {
    const { getByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(getByRole('tab', { name: 'Databases' })).toBeInTheDocument();
  });

  it('hides the Databases tab without dashboard-control authority', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    const { queryByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(queryByRole('tab', { name: 'Databases' })).toBeNull();
  });

  // Snapshots belong to the databases the engine holds, so the tab follows the
  // same authority and the same is_database guard.
  it('shows an external server no logs, env, config or ports', () => {
    const svc = { ...dbService(), external: 'host.containers.internal:3306', tunable: true, env_vars: { DB_HOST: 'x' } };
    const { queryByRole, getByRole } = render(ServiceDetail, { props: { svc } });
    expect(getByRole('tab', { name: 'Databases' })).toBeTruthy();
    for (const name of ['Logs', 'Env', 'Config', 'Ports']) expect(queryByRole('tab', { name })).toBeNull();
  });

  // Nothing of it runs here, so there are no logs to stream, only its address.
  it('shows a server that is not a database its address, never logs', () => {
    const svc = { name: 'cache', status: 'active', site_count: 0, external: 'cache.lan:6379' } as Service;
    const { getByText, queryAllByTestId } = render(ServiceDetail, { props: { svc } });
    expect(getByText('Server: cache.lan:6379')).toBeTruthy();
    // The header and banner stubs only: no log viewer.
    expect(queryAllByTestId('child-stub')).toHaveLength(2);
  });

  it('shows the Snapshots tab beside Databases', () => {
    const { getByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(getByRole('tab', { name: 'Snapshots' })).toBeInTheDocument();
  });

  it('hides the Snapshots tab on a service that holds no databases', () => {
    const svc = { ...dbService(), is_database: false };
    const { queryByRole } = render(ServiceDetail, { props: { svc } });
    expect(queryByRole('tab', { name: 'Snapshots' })).toBeNull();
  });
});

describe('ServiceDetail deep link', () => {
  beforeEach(() => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true }));

  // A database engine lands on Databases by default; a link naming the
  // Snapshots tab must win over that on the first render.
  it('opens on the tab the route names', () => {
    routeRest.set('mysql/snapshots/shop');
    const { getByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(getByRole('tab', { name: 'Snapshots' })).toHaveAttribute('aria-selected', 'true');
    routeRest.set('');
  });

  // Hash navigation keeps the panel mounted while the service stays the same.
  it('follows a route that names a tab while the service stays open', async () => {
    routeRest.set('mysql');
    const { getByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(getByRole('tab', { name: 'Databases' })).toHaveAttribute('aria-selected', 'true');
    routeRest.set('mysql/snapshots/shop');
    await tick();
    expect(getByRole('tab', { name: 'Snapshots' })).toHaveAttribute('aria-selected', 'true');
    routeRest.set('');
  });

  it('opens on the default tab without one', () => {
    routeRest.set('mysql');
    const { getByRole } = render(ServiceDetail, { props: { svc: dbService() } });
    expect(getByRole('tab', { name: 'Databases' })).toHaveAttribute('aria-selected', 'true');
    routeRest.set('');
  });
});

describe('ServiceDetail entities tab', () => {
  beforeEach(() => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true }));

  function entityService(): Service {
    return {
      name: 'rustfs',
      status: 'active',
      site_count: 0,
      preset_owned: true,
      entity_kinds: ['buckets']
    } as Service;
  }

  // What the service holds is the primary thing to look at, so an
  // entity-declaring service lands on its entity tab, not on logs.
  it('opens on the entity tab, named after the declared kind', () => {
    const { getByRole } = render(ServiceDetail, { props: { svc: entityService() } });
    const tab = getByRole('tab', { name: 'Buckets' });
    expect(tab.className).toContain('border-lerd-red');
  });

  it('hides the entity tab without dashboard-control authority', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    const { queryByRole } = render(ServiceDetail, { props: { svc: entityService() } });
    expect(queryByRole('tab', { name: 'Buckets' })).toBeNull();
  });
});

describe('ServiceDetail logs tab', () => {
  beforeEach(() => accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true }));
  const redis = (over: Partial<Service> = {}) =>
    ({ name: 'redis', status: 'active', site_count: 0, ...over }) as Service;

  it('streams the logs of a running service', () => {
    const { getAllByTestId, queryByText } = render(ServiceDetail, { props: { svc: redis() } });
    expect(getAllByTestId('child-stub')).toHaveLength(3); // header, banner, log viewer
    expect(queryByText(/no logs to stream/)).toBeNull();
  });

  it('opens no stream for a stopped service', () => {
    const { getAllByTestId, getByText } = render(ServiceDetail, { props: { svc: redis({ status: 'inactive' }) } });
    expect(getAllByTestId('child-stub')).toHaveLength(2);
    expect(getByText(/Not running, so there are no logs to stream/)).toBeInTheDocument();
  });

  it('opens no stream for a sleeping service', () => {
    const { getAllByTestId, getByText } = render(ServiceDetail, {
      props: { svc: redis({ status: 'inactive', idle_suspended: true }) }
    });
    expect(getAllByTestId('child-stub')).toHaveLength(2);
    expect(getByText(/Asleep, so there are no logs to stream/)).toBeInTheDocument();
  });
});

