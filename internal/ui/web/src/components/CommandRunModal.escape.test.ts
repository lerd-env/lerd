import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { get } from 'svelte/store';
import { currentRun, closeRun } from '$stores/commands';
import Harness from './CommandRunModal.test.svelte';
import ModalHarness from './Modal.test.svelte';

afterEach(() => closeRun());

describe('CommandRunModal Escape', () => {
  // A run started from inside a dialog (a runtime install from the create step)
  // opens over it: Escape closes the run's output, not the dialog under it too.
  it('takes Escape alone when it opens over a modal', async () => {
    const onclose = vi.fn();
    render(ModalHarness, { open: true, title: 'Create a project', onclose });
    render(Harness);
    currentRun.set({ kind: 'running', domain: '', cmd: { name: 'runtime-install-go', label: 'Install Go', command: 'lerd runtime:install go' }, lines: [], started: Date.now() });
    await new Promise((r) => setTimeout(r, 0));

    await fireEvent.keyDown(window, { key: 'Escape' });

    expect(get(currentRun).kind).toBe('idle');
    expect(onclose).not.toHaveBeenCalled();
  });
});
