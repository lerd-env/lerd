import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, waitFor, fireEvent, screen } from '@testing-library/svelte';
import RuntimeDetail from './RuntimeDetail.svelte';
import { accessMode } from '$stores/accessMode';

describe('RuntimeDetail', () => {
  beforeEach(() => vi.resetModules());

  function settings(phpRuntime: string, size: object = {}) {
    globalThis.fetch = vi.fn(async (url: string) =>
      String(url).includes('/api/machine/size')
        ? new Response(JSON.stringify(size), { status: 200 })
        : new Response(
            JSON.stringify({
              php_runtime: phpRuntime,
              php_runtime_applies: true,
              worker_exec_mode: 'exec',
              worker_mode_applies: true
            }),
            { status: 200 }
          )
    ) as unknown as typeof fetch;
  }

  const smallVM = { current_mib: 2048, min_mib: 2048, max_mib: 8192, step_mib: 512, container_mib: 3072 };

  it('offers the worker mode in container mode', async () => {
    settings('container');
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).toContain('Worker'));
  });

  it('hides the worker mode under the native runtime', async () => {
    settings('native');
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).not.toContain('Worker'));
    expect(container.textContent).toContain('PHP runtime');
  });

  // Picking container while still saved as native must reveal the worker choice
  // straight away, so both can be set and applied in one go rather than making
  // the user apply, wait, and come back for the second decision.
  it('reveals the worker mode as soon as container is selected', async () => {
    settings('native');
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).not.toContain('Worker'));

    await fireEvent.click(screen.getByRole('button', { name: /^Container/i }));

    await waitFor(() => expect(container.textContent).toContain('Worker'));
  });

  // And picking native back hides it again, without applying anything.
  it('hides the worker mode again when native is reselected', async () => {
    settings('container');
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).toContain('Worker'));

    await fireEvent.click(screen.getByRole('button', { name: /^Native/i }));

    await waitFor(() => expect(container.textContent).not.toContain('Worker'));
  });

  it('sizes the VM with a slider and advises native below the container size', async () => {
    accessMode.update((a) => ({ ...a, localControl: true }));
    settings('native', smallVM);
    const { container } = render(RuntimeDetail);
    const slider = await screen.findByRole('slider', { name: 'VM memory' });
    expect(slider).toHaveAttribute('max', '8192');
    expect(slider).toHaveAttribute('step', '512');
    expect(container.textContent).toContain('Below 3 GB the VM only fits native PHP');

    await fireEvent.input(slider, { target: { value: '4096' } });
    expect(container.textContent).not.toContain('only fits native PHP');
    expect(screen.getByRole('button', { name: 'Restart with 4 GB' })).toBeEnabled();
  });

  it('hides the slider when there is no VM to size', async () => {
    settings('native', { max_mib: 0 });
    render(RuntimeDetail);
    // The size store outlives a render, so wait for this test's answer to land.
    await waitFor(() => expect(screen.queryByRole('slider')).not.toBeInTheDocument());
  });

  it('warns against container PHP on a VM below its size', async () => {
    settings('native', smallVM);
    const { container } = render(RuntimeDetail);
    await screen.findByRole('slider');
    expect(container.textContent).not.toContain('container PHP needs');

    await fireEvent.click(screen.getByRole('button', { name: /^Container/i }));

    await waitFor(() => expect(container.textContent).toContain('The VM has 2 GB, below the 3 GB container PHP needs'));
  });
});
