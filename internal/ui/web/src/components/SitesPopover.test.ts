import { render, screen, fireEvent, within } from '@testing-library/svelte';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import SitesPopover from './SitesPopover.svelte';
import { sites } from '$stores/sites';
import { frameworkMarks } from '$stores/frameworkMarks';

describe('SitesPopover', () => {
  beforeEach(() => {
    sites.set([
      { domain: 'running.test', fpm_running: true, framework: 'laravel' },
      { domain: 'paused.test', fpm_running: true, paused: true },
      { domain: 'stopped.test' }
    ]);
    frameworkMarks.set({
      laravel: { svg: '<svg viewBox="0 0 24 24"><path d="M3 3h18v18H3z"/></svg>', color: '#f05340' }
    });
    location.hash = '';
  });

  it('renders nothing when no site uses the thing', () => {
    const { container } = render(SitesPopover, { props: { domains: [] } });
    expect(container.textContent).toBe('');
  });

  it('collapses the sites into one control carrying the count', () => {
    render(SitesPopover, { props: { domains: ['running.test', 'stopped.test'] } });
    expect(screen.getByLabelText('2 sites')).toBeInTheDocument();
    expect(screen.queryByText('running.test')).not.toBeInTheDocument();
  });

  it('gives every row the state the sites store reports', async () => {
    render(SitesPopover, {
      props: { domains: ['running.test', 'paused.test', 'stopped.test', 'gone.test'] }
    });
    await fireEvent.click(screen.getByLabelText('4 sites'));

    const dot = (domain: string) =>
      screen.getByText(domain).previousElementSibling!.className;
    expect(dot('running.test')).toContain('bg-emerald-500');
    expect(dot('paused.test')).toContain('bg-amber-400');
    expect(dot('stopped.test')).toContain('bg-gray-300');
    expect(dot('gone.test')).toContain('bg-gray-300');
  });

  it('closes each row with the mark of the framework that site runs', async () => {
    render(SitesPopover, { props: { domains: ['running.test', 'stopped.test'] } });
    await fireEvent.click(screen.getByLabelText('2 sites'));

    const row = (domain: string) => screen.getByText(domain).closest('button')!;
    expect(row('running.test').querySelector('.mark-ink path')).not.toBeNull();
    expect(row('stopped.test').querySelector('.mark-ink')).toBeNull();
  });

  it('opens the site a row names and closes behind itself', async () => {
    render(SitesPopover, { props: { domains: ['running.test'] } });
    await fireEvent.click(screen.getByLabelText('1 sites'));
    await fireEvent.click(screen.getByText('running.test'));

    expect(location.hash).toBe('#sites/running.test');
    expect(screen.queryByText('running.test')).not.toBeInTheDocument();
  });

  // A pinned site keeps the service awake, so the control says so and the
  // list points at which site does it.
  it('marks the pinned sites when asked to', async () => {
    sites.set([{ domain: 'pinned.test', pinned: true }, { domain: 'plain.test' }]);
    const { container } = render(SitesPopover, { props: { domains: ['pinned.test', 'plain.test'], showPinned: true } });
    expect(container.querySelector('[data-testid="sites-coffee"]')).toBeTruthy();
    await fireEvent.click(screen.getByLabelText('2 sites'));
    const cups = screen.getAllByRole('img', { name: 'Pinned, never idle-suspended' });
    expect(cups).toHaveLength(1);
    expect(screen.getByText('pinned.test').parentElement).toContainElement(cups[0]);
  });

  // The same cup the site's own page shows: green, gray once paused, and
  // explained by lerd's tooltip on hover.
  it('draws the pinned cup the way the site page does', async () => {
    sites.set([{ domain: 'pinned.test', pinned: true }, { domain: 'asleep.test', pinned: true, paused: true }]);
    render(SitesPopover, { props: { domains: ['pinned.test', 'asleep.test'], showPinned: true } });
    await fireEvent.click(screen.getByLabelText('2 sites'));
    const cup = (domain: string) => within(screen.getByText(domain).parentElement!).getByRole('img');
    expect(cup('pinned.test')).not.toHaveAttribute('title');
    expect(cup('pinned.test')).toHaveClass('text-emerald-500');
    expect(cup('asleep.test')).toHaveClass('text-gray-400');
    cup('pinned.test').dispatchEvent(new MouseEvent('mouseenter'));
    expect(document.querySelector('[role="tooltip"]')?.textContent).toBe('Pinned, never idle-suspended');
    cup('pinned.test').dispatchEvent(new MouseEvent('mouseleave'));
  });

  it('leaves pins unmarked by default', () => {
    sites.set([{ domain: 'pinned.test', pinned: true }]);
    const { container } = render(SitesPopover, { props: { domains: ['pinned.test'] } });
    expect(container.querySelector('[data-testid="sites-coffee"]')).toBeNull();
  });

  it('joins an add button to the count, and keeps it with no sites yet', async () => {
    const onadd = vi.fn();
    const { rerender } = render(SitesPopover, { props: { domains: ['running.test'], onadd, addLabel: 'Use on a site' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Use on a site' }));
    expect(onadd).toHaveBeenCalledOnce();
    await rerender({ domains: [], onadd, addLabel: 'Use on a site' });
    expect(screen.getByRole('button', { name: 'Use on a site' })).toBeTruthy();
    expect(screen.queryByText('0')).toBeNull();
  });
});
