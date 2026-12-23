import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, waitFor, fireEvent, screen } from '@testing-library/svelte';
import RuntimeDetail from './RuntimeDetail.svelte';
import { accessMode } from '$stores/accessMode';
import { loadMachineSize, machineSize } from '$stores/machineSize';
import { workerExecMode } from '$stores/workerMode';
import { status } from '$stores/status';
import { phpRuntime } from '$stores/phpRuntime';
import { containerRuntime } from '$stores/containerRuntime';

describe('RuntimeDetail', () => {
  beforeEach(() => vi.resetModules());

  function settings(phpRuntime: string, size: object = {}, extra: object = {}) {
    globalThis.fetch = vi.fn(async (url: string) =>
      String(url).includes('/api/machine/size')
        ? new Response(JSON.stringify(size), { status: 200 })
        : String(url).includes('/api/settings/machine-auto-stop')
          ? new Response(JSON.stringify({ ok: true }), { status: 200 })
          : new Response(
              JSON.stringify({
                php_runtime: phpRuntime,
                php_runtime_applies: true,
                worker_exec_mode: 'exec',
                worker_mode_applies: true,
                ...extra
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

  // Apple's runtime gives each service its own VM, so the Podman VM's memory
  // and auto-stop settings have nothing to act on there.
  it('shows the VM settings only while services run on podman', async () => {
    accessMode.update((a) => ({ ...a, localControl: true }));
    settings('native', smallVM, { container_runtime: 'apple', container_runtime_applies: true });
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).toContain('Container runtime'));
    await waitFor(() => expect(screen.queryByRole('slider', { name: 'VM memory' })).not.toBeInTheDocument());

    containerRuntime.set('podman');
    expect(await screen.findByRole('slider', { name: 'VM memory' })).toBeInTheDocument();
  });

  // Container PHP runs in the Podman VM, which Apple's runtime replaces.
  it('disables container PHP while services run on Apple', async () => {
    settings('native', {}, { container_runtime: 'apple', container_runtime_applies: true });
    containerRuntime.set('apple');
    render(RuntimeDetail);
    expect(await screen.findByRole('button', { name: /^Container$/ })).toBeDisabled();
  });

  // Apple carries services only, so with container PHP there is nothing to move.
  it('offers Apple only with native PHP', async () => {
    settings('container', {}, { container_runtime: 'podman', container_runtime_applies: true });
    containerRuntime.set('podman');
    phpRuntime.set('container');
    render(RuntimeDetail);
    expect(await screen.findByRole('button', { name: /^Apple$/ })).toBeDisabled();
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

  // A failed restart reloads the size, which must not move the size being retried.
  it('keeps the picked size while its restart is open', async () => {
    accessMode.update((a) => ({ ...a, localControl: true }));
    machineSize.set(null);
    settings('native', smallVM);
    render(RuntimeDetail);
    const slider = await screen.findByRole('slider', { name: 'VM memory' });
    await fireEvent.input(slider, { target: { value: '4096' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Restart with 4 GB' }));

    await loadMachineSize();

    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Restart with 4 GB' }).length).toBeGreaterThan(0));
    expect(slider).toHaveValue('4096');
  });

  // The container size depends on the worker mode, so a switch re-reads it.
  it('reads the VM size again when the worker mode changes', async () => {
    settings('container', smallVM);
    render(RuntimeDetail);
    await screen.findByRole('slider');
    const calls = () => (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter((c) => String(c[0]).includes('/api/machine/size')).length;
    const before = calls();

    workerExecMode.set('container');

    await waitFor(() => expect(calls()).toBeGreaterThan(before));
  });

  // Only macOS on native PHP has a VM with nothing to run, so only there is the
  // choice to let it stop offered at all.
  it('offers VM auto-stop where it applies and flips it', async () => {
    accessMode.update((a) => ({ ...a, localControl: true }));
    settings('native', {}, { machine_auto_stop_applies: true, machine_auto_stop: false });
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).toContain('Stop the VM when unused'));

    await fireEvent.click(screen.getByRole('switch', { name: /stop when nothing needs it/i }));

    await waitFor(() => {
      const posts = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter((c) =>
        String(c[0]).includes('/api/settings/machine-auto-stop')
      );
      expect(posts.length).toBe(1);
      expect(JSON.parse(posts[0][1].body)).toEqual({ enabled: true });
    });
  });

  it('hides VM auto-stop where it does not apply', async () => {
    settings('container', {}, { machine_auto_stop_applies: false });
    const { container } = render(RuntimeDetail);
    // The store outlives a render, so wait for this test's answer to land.
    await waitFor(() => expect(container.textContent).not.toContain('Stop the VM when unused'));
    expect(container.textContent).toContain('PHP runtime');
  });

  // Switching PHP to native on this page makes auto-stop apply without a remount.
  it('shows VM auto-stop once the runtime switches to native', async () => {
    settings('container', {}, { machine_auto_stop_applies: false });
    const { container } = render(RuntimeDetail);
    await waitFor(() => expect(container.textContent).toContain('PHP runtime'));
    expect(container.textContent).not.toContain('Stop the VM when unused');

    settings('native', {}, { machine_auto_stop_applies: true, machine_auto_stop: false });
    phpRuntime.set('native');

    await waitFor(() => expect(container.textContent).toContain('Stop the VM when unused'));
  });

  // Container PHP runs in the VM auto-stop holds down, so there is no switch to offer.
  it('hides the runtime switch while the VM is stopped by choice', async () => {
    status.update((s) => ({ ...s, machine_stopped_by_choice: true }));
    try {
      settings('native', {}, { machine_auto_stop_applies: true, machine_auto_stop: true });
      const { container } = render(RuntimeDetail);
      await waitFor(() => expect(container.textContent).toContain('Stop the VM when unused'));
      expect(container.textContent).not.toContain('PHP runtime');
      expect(container.textContent).not.toContain('Worker');
    } finally {
      status.update((s) => ({ ...s, machine_stopped_by_choice: false }));
    }
  });
});
