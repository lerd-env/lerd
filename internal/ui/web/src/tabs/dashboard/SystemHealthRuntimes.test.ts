import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import SystemHealthWidget from './SystemHealthWidget.svelte';
import { runtimes } from '$stores/runtimes';

describe('System health runtime updates', () => {
  beforeEach(() => runtimes.set([]));

  it('pills a runtime with a newer release and opens its page', async () => {
    runtimes.set([
      { tool: 'go@latest', name: 'go', label: 'Go', installed: true, frameworks: [], version: '1.25.0', latest: '1.27.4', update_available: true },
      { tool: 'rust@latest', name: 'rust', label: 'Rust', installed: true, frameworks: [], version: '1.100.1', latest: '1.100.1', update_available: false }
    ]);
    const { getByText, queryByText } = render(SystemHealthWidget);
    expect(queryByText(/^Rust ·/)).toBeNull();
    await fireEvent.click(getByText(/^Go · 1 update/));
    expect(location.hash).toBe('#system/runtimes/go@latest');
  });
});
