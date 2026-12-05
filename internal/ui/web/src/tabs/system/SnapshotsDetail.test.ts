import { render, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import SnapshotsDetail from './SnapshotsDetail.svelte';
import { autoSnapshot, type AutoSnapshotPolicy } from '$stores/autoSnapshot';
import type { Snapshot } from '$stores/databases';

const policy: AutoSnapshotPolicy = {
  enabled: false,
  every: '24h0m0s',
  keep: 7,
  keep_for: '',
  selection: 'opt_out',
  sites: [
    { site: 'shop', service: 'mysql', database: 'shop_db', mode: '', covered: false },
    { site: 'metrics', service: 'postgres', database: 'metrics', mode: '', covered: false }
  ]
};

const snaps: Snapshot[] = [
  {
    name: 'nightly-20260720-100000',
    created: '2026-07-20T10:00:00Z',
    service: 'mysql',
    database: 'shop_db',
    size_bytes: 2048
  },
  {
    name: 'before-upgrade-20260719-100000',
    created: '2026-07-19T10:00:00Z',
    service: 'postgres',
    database: 'metrics',
    size_bytes: 1024
  }
];

const { loadAutoSnapshot, listAllSnapshots, deleteSnapshot } = vi.hoisted(() => ({
  loadAutoSnapshot: vi.fn(async () => {}),
  listAllSnapshots: vi.fn(async (): Promise<Snapshot[]> => []),
  deleteSnapshot: vi.fn(async () => ({ ok: true }))
}));
vi.mock('$stores/autoSnapshot', async (orig) => {
  const actual = (await orig()) as object;
  return { ...actual, loadAutoSnapshot };
});
vi.mock('$stores/databases', async (orig) => {
  const actual = (await orig()) as object;
  return { ...actual, listAllSnapshots, deleteSnapshot };
});

async function pick(trigger: RegExp, option: string, getByRole: (r: string, o: object) => HTMLElement) {
  await fireEvent.click(getByRole('button', { name: trigger }));
  const menu = await waitFor(() => {
    const el = document.querySelector('[role="listbox"]');
    if (!el) throw new Error('menu did not open');
    return el as HTMLElement;
  });
  const item = [...menu.querySelectorAll('[role="option"]')].find((o) => o.textContent?.includes(option));
  await fireEvent.click(item as HTMLElement);
}

describe('SnapshotsDetail', () => {
  beforeEach(() => {
    listAllSnapshots.mockReset();
    listAllSnapshots.mockResolvedValue(structuredClone(snaps));
    deleteSnapshot.mockClear();
    autoSnapshot.set(structuredClone(policy));
  });

  it('lists the snapshots of every engine with the service each belongs to', async () => {
    const { findByText, getByText, getAllByText } = render(SnapshotsDetail);
    expect(await findByText('nightly')).toBeInTheDocument();
    expect(getByText('before-upgrade')).toBeInTheDocument();
    expect(getByText('Service')).toBeInTheDocument();
    expect(getAllByText('mysql').length).toBeGreaterThan(0);
    expect(getAllByText('postgres').length).toBeGreaterThan(0);
  });

  it('filters by service', async () => {
    const { findByText, queryByText, getByRole } = render(SnapshotsDetail);
    await findByText('nightly');
    await pick(/All services/, 'postgres', getByRole);
    await waitFor(() => expect(queryByText('nightly')).toBeNull());
    expect(queryByText('before-upgrade')).toBeInTheDocument();
  });

  it('acts on the engine the row belongs to and reloads the list', async () => {
    const { findByText, getAllByLabelText, getByRole } = render(SnapshotsDetail);
    await findByText('nightly');
    expect(listAllSnapshots).toHaveBeenCalledTimes(1);
    await fireEvent.click(getAllByLabelText('Delete')[1]);
    await fireEvent.click(getByRole('button', { name: 'Confirm delete' }));
    await waitFor(() =>
      expect(deleteSnapshot).toHaveBeenCalledWith('postgres', 'metrics', 'before-upgrade-20260719-100000')
    );
    await waitFor(() => expect(listAllSnapshots).toHaveBeenCalledTimes(2));
  });

  it('says so when there are no snapshots anywhere', async () => {
    listAllSnapshots.mockResolvedValue([]);
    const { findByText } = render(SnapshotsDetail);
    expect(await findByText('No snapshots yet.')).toBeInTheDocument();
  });

  it('shows the error when the list cannot be read', async () => {
    listAllSnapshots.mockRejectedValue(new Error('daemon unreachable'));
    const { findByText } = render(SnapshotsDetail);
    expect(await findByText(/daemon unreachable/)).toBeInTheDocument();
  });
});
