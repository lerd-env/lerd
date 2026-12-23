import { render, screen, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import CustomWorkerModal from './CustomWorkerModal.svelte';

const ok = () => Promise.resolve({ ok: true });
const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement;

describe('CustomWorkerModal', () => {
  it('adds a worker with what was typed, trimmed', async () => {
    const onsave = vi.fn(ok);
    const onclose = vi.fn();
    render(CustomWorkerModal, { props: { open: true, onclose, onsave } });
    await fireEvent.input(field('Name'), { target: { value: ' long ' } });
    await fireEvent.input(field('Command'), { target: { value: ' php artisan queue:work --queue=long ' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(onsave).toHaveBeenCalledWith('long', { label: '', command: 'php artisan queue:work --queue=long' });
    await vi.waitFor(() => expect(onclose).toHaveBeenCalled());
  });

  it('cannot add without a command', async () => {
    render(CustomWorkerModal, { props: { open: true, onclose: () => {}, onsave: ok } });
    await fireEvent.input(field('Name'), { target: { value: 'long' } });
    expect(screen.getByRole('button', { name: 'Add' })).toBeDisabled();
  });

  it('shows why lerd refused and stays open', async () => {
    const onclose = vi.fn();
    const onsave = () => Promise.resolve({ ok: false, error: 'site shop already has a worker named "queue"' });
    render(CustomWorkerModal, { props: { open: true, onclose, onsave } });
    await fireEvent.input(field('Name'), { target: { value: 'queue' } });
    await fireEvent.input(field('Command'), { target: { value: 'php artisan queue:work' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('already has a worker named "queue"');
    expect(onclose).not.toHaveBeenCalled();
  });

  it('edits a worker under its fixed name and asks twice before removing', async () => {
    const onremove = vi.fn(ok);
    render(CustomWorkerModal, {
      props: {
        open: true,
        name: 'long',
        worker: { label: 'Long queue', command: 'php artisan queue:work --queue=long' },
        onclose: () => {},
        onsave: ok,
        onremove
      }
    });
    expect(field('Name')).toBeDisabled();
    expect(field('Command').value).toBe('php artisan queue:work --queue=long');
    await fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(onremove).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByRole('button', { name: 'Click again to remove' }));
    expect(onremove).toHaveBeenCalled();
  });
});
