import { render, screen, fireEvent, within } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import PhpPage from './PhpPage.svelte';

// The version's own tabs fetch and stream; the header is all this is about.
vi.mock('./PhpDetail.svelte', async () => ({ default: (await import('../services/ServiceDetail.stub.svelte')).default }));
import { phpVersions, phpVersionsLoaded } from '$stores/phpVersions';
import { routeRest } from '$stores/route';
import { status } from '$stores/status';
import { accessMode } from '$stores/accessMode';

describe('PhpPage', () => {
  beforeEach(() => {
    globalThis.fetch = (async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    phpVersions.set(['8.4', '8.3']);
    phpVersionsLoaded.set(true);
    status.update((s) => ({ ...s, php_fpms: [] }));
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
  });

  it('hides Update all while every version is current', () => {
    render(PhpPage);
    expect(screen.queryByRole('button', { name: 'Update all' })).toBeNull();
  });

  it('opens the dialog on the versions that have an update', async () => {
    status.update((s) => ({
      ...s,
      php_fpms: [
        { version: '8.4', running: true, update_available: true },
        { version: '8.3', running: true }
      ] as never
    }));
    render(PhpPage);

    await fireEvent.click(screen.getByRole('button', { name: 'Update all' }));

    const dialog = within(screen.getByRole('dialog'));
    expect(dialog.getByText('PHP 8.4')).toBeInTheDocument();
    expect(dialog.queryByText('PHP 8.3')).toBeNull();
  });

  it('checks every version for updates from the header', async () => {
    const calls: string[] = [];
    globalThis.fetch = (async (url: string, init?: RequestInit) => {
      calls.push((init?.method ?? 'GET') + ' ' + url);
      return new Response('{"ok":true}', { status: 200 });
    }) as unknown as typeof fetch;
    render(PhpPage);

    await fireEvent.click(screen.getByRole('button', { name: 'Check for updates' }));

    expect(calls.some((c) => c.startsWith('POST ') && c.endsWith('/api/php-versions/check-updates'))).toBe(true);
  });

  it('leaves Update all to the viewer with control', () => {
    accessMode.set({ localControl: false, local: false, lanExposed: true, checked: true });
    status.update((s) => ({ ...s, php_fpms: [{ version: '8.4', running: true, update_available: true }] as never }));
    render(PhpPage);
    expect(screen.queryByRole('button', { name: 'Update all' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Check for updates' })).toBeNull();
  });

  // Every runtime page lists its versions as rows and installs from the last
  // one, so the header carries only the title.
  it('installs from the last row of the version list, not the header', () => {
    const { container } = render(PhpPage);
    const header = container.querySelector('.page-header')!;
    expect(header.textContent).toContain('PHP');
    const install = screen.getByRole('button', { name: /install php/i });
    expect(header.contains(install)).toBe(false);
    expect(screen.getByRole('button', { name: /PHP 8\.4/ }).compareDocumentPosition(install) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // The controls act on one version, so they ride on the row that is picked.
  // Xdebug is per version, so every row carries its own toggle, not just the picked one.
  it('puts Xdebug on every version row', () => {
    render(PhpPage, { props: { initialVersion: '8.4' } });
    const xdebug = screen.getAllByText('Xdebug');
    expect(xdebug).toHaveLength(2);
    const row = screen.getByRole('button', { name: /PHP 8\.3/ }).parentElement!;
    expect(xdebug.some((x) => row.contains(x))).toBe(true);
  });

  // A notification opens #system/php-8.4 on a fresh page, before the list has
  // arrived; an empty list then is not "nothing installed".
  it('keeps a php deep link while the versions are still loading', async () => {
    phpVersions.set([]);
    phpVersionsLoaded.set(false);
    location.hash = 'system/php-8.4';
    routeRest.set('php-8.4');
    render(PhpPage, { props: { initialVersion: '8.4' } });
    await Promise.resolve();
    expect(location.hash).toBe('#system/php-8.4');
    phpVersions.set(['8.5', '8.4']);
    phpVersionsLoaded.set(true);
    await Promise.resolve();
    expect(location.hash).toBe('#system/php-8.4');
  });
});

describe('PhpPage default version', () => {
  beforeEach(() => {
    phpVersions.set(['8.4', '8.3']);
    phpVersionsLoaded.set(true);
    status.update((s) => ({ ...s, php_fpms: [], php_default: '8.4' }));
    accessMode.set({ localControl: true, local: true, lanExposed: false, checked: true });
  });

  // Picked on the row, the way Node's default is, not from a menu.
  it('saves the default as soon as a version is picked', async () => {
    const calls: string[] = [];
    globalThis.fetch = (async (url: string) => {
      calls.push(String(url));
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;
    render(PhpPage);
    await fireEvent.click(screen.getByRole('radio', { name: 'PHP 8.3' }));
    expect(calls.some((u) => u.includes('8.3') && u.includes('set-default'))).toBe(true);
  });

  it('marks the current default as picked', () => {
    render(PhpPage);
    expect(screen.getByRole('radio', { name: 'PHP 8.4' }).getAttribute('aria-checked')).toBe('true');
    expect(screen.getByRole('radio', { name: 'PHP 8.3' }).getAttribute('aria-checked')).toBe('false');
  });
});
