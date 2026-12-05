import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import InstallLineRow from './InstallLineRow.svelte';

describe('InstallLineRow', () => {
  it('offers only the lines not installed yet and installs the one picked', async () => {
    const oninstall = vi.fn();
    const row = render(InstallLineRow, { lines: ['1.27', '1.26', '1.25'], held: ['1.26.11'], prefix: 'Go', manager: 'mise', oninstall });
    await fireEvent.click(row.getByRole('button', { name: /Select/ }));
    expect(row.queryByRole('option', { name: 'Go 1.26' })).toBeNull();
    await fireEvent.click(row.getByRole('option', { name: 'Go 1.25' }));
    await fireEvent.click(row.getByRole('button', { name: 'Install' }));
    expect(oninstall).toHaveBeenCalledWith('1.25');
  });

  // Nothing to offer, offline or all installed: no empty row.
  it('is not there when every line is installed or none are known', () => {
    const all = render(InstallLineRow, { lines: ['24'], held: ['24.1.0'], prefix: 'Node', manager: 'mise', oninstall: vi.fn() });
    expect(all.queryByRole('button', { name: 'Install' })).toBeNull();
    all.unmount();
    const none = render(InstallLineRow, { lines: [], held: [], prefix: 'Node', manager: 'mise', oninstall: vi.fn() });
    expect(none.queryByRole('button', { name: 'Install' })).toBeNull();
  });

  // Moving to another runtime's page drops a pick made for the last one.
  it('forgets the pick when the runtime changes', async () => {
    const oninstall = vi.fn();
    const row = render(InstallLineRow, { lines: ['1.27', '1.26'], held: [], prefix: 'Go', manager: 'mise', oninstall });
    await fireEvent.click(row.getByRole('button', { name: /Select/ }));
    await fireEvent.click(row.getByRole('option', { name: 'Go 1.26' }));
    await row.rerender({ lines: ['1.100', '1.99'], held: [], prefix: 'Rust', manager: 'mise', oninstall });
    expect((row.getByRole('button', { name: 'Install' }) as HTMLButtonElement).disabled).toBe(true);
  });
});
