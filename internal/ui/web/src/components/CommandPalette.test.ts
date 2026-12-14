import { render, screen } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import CommandPalette from './CommandPalette.svelte';
import { paletteOpen } from '$stores/commandPalette';
import { presets } from '$stores/presets';
import { services } from '$stores/services';
import { serviceIcons } from '$stores/serviceIcons';
import { routeRest, tab } from '$stores/route';
import { sites, type Site } from '$stores/sites';
import { m } from '../paraglide/messages.js';
import { accessMode } from '$stores/accessMode';
import { status } from '$stores/status';

const MARK = '<svg viewBox="0 0 24 24"><path d="M3 3h18v18H3z"/></svg>';

describe('CommandPalette service marks', () => {
  const realFetch = globalThis.fetch;

  beforeEach(() => {
    globalThis.fetch = vi.fn(async () => {
      throw new Error('offline');
    }) as unknown as typeof fetch;
    sites.set([]);
    presets.set([]);
    serviceIcons.set({});
    paletteOpen.set(true);
  });

  afterEach(() => {
    globalThis.fetch = realFetch;
    paletteOpen.set(false);
    services.set([]);
    serviceIcons.set({});
  });

  // A service row names the service and its version, the way a site row names
  // its domain and framework, so the mark rides beside the version too.
  it('draws the mark beside a service row', () => {
    serviceIcons.set({ redis: MARK });
    services.set([
      { name: 'redis', status: 'active', site_count: 0, version: '7.4', category: 'cache', color: '#ff4438' }
    ]);
    const { container } = render(CommandPalette);
    expect(screen.getByText('7.4')).toBeInTheDocument();
    expect(container.querySelector('.mark-glyph path')?.getAttribute('d')).toBe('M3 3h18v18H3z');
  });

  // The row it sits in is a line of text, so the mark matches the framework
  // mark a site row carries rather than the icon a card draws.
  it('sizes the mark to the text beside it', () => {
    serviceIcons.set({ redis: MARK });
    services.set([{ name: 'redis', status: 'active', site_count: 0, version: '7.4' }]);
    const { container } = render(CommandPalette);
    expect(container.querySelector('.mark-glyph')?.getAttribute('class')).toContain('w-3.5');
  });

  // The palette goes straight to Plugins, but only where plugins may be
  // installed: a remote dashboard without control would meet a refusal.
  it('offers the Plugins page and the catalog only with control authority', () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    const { unmount } = render(CommandPalette);
    expect(screen.getByText('Plugins')).toBeInTheDocument();
    expect(screen.getByText('Browse plugins')).toBeInTheDocument();
    unmount();
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    render(CommandPalette);
    expect(screen.queryByText('Plugins')).toBeNull();
    expect(screen.queryByText('Browse plugins')).toBeNull();
  });

  it('offers no preset install while the VM is stopped by choice', () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    presets.set([{ name: 'valkey', description: 'Redis-compatible store' } as never]);
    status.update((s) => ({ ...s, machine_stopped_by_choice: true }));
    try {
      render(CommandPalette);
      expect(screen.queryByText('Install Valkey')).toBeNull();
    } finally {
      status.update((s) => ({ ...s, machine_stopped_by_choice: false }));
    }
  });

  it('offers a preset install while the VM is needed', () => {
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
    presets.set([{ name: 'valkey', description: 'Redis-compatible store' } as never]);
    render(CommandPalette);
    expect(screen.getByText('Install Valkey')).toBeInTheDocument();
  });

  it('opens the current site from a worktree link, not one whose domain starts the same', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null);
    sites.set([
      { domain: 'fix.test', name: 'fix' },
      { domain: 'fix.test.shop.test', name: 'shop', worktrees: [{ branch: 'b', domain: 'b.shop.test' }] }
    ] as unknown as Site[]);
    tab.set('sites');
    for (const route of ['fix.test.shop.test/env', 'b.shop.test/plugin:sync']) {
      routeRest.set(route);
      paletteOpen.set(true);
      const { unmount } = render(CommandPalette);
      screen.getByText(m.palette_action_openCurrentSite()).click();
      await vi.waitFor(() => expect(open).toHaveBeenLastCalledWith('http://fix.test.shop.test', '_blank', 'noopener'));
      open.mockClear();
      unmount();
    }
    open.mockRestore();
  });
});
