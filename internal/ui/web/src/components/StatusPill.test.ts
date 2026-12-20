import { render, screen, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import StatusPill from './StatusPill.svelte';

describe('StatusPill', () => {
  it('renders label', () => {
    render(StatusPill, { props: { tone: 'ok', label: 'Running' } });
    expect(screen.getByText('Running')).toBeInTheDocument();
  });

  it('renders a static span (no button) without an onclick', () => {
    const { container } = render(StatusPill, { props: { tone: 'ok', label: '3306' } });
    expect(container.querySelector('button')).toBeNull();
  });

  it('renders an interactive button with title and fires onclick when given one', async () => {
    const onclick = vi.fn();
    render(StatusPill, { props: { tone: 'ok', label: '3307', title: 'reachable at 127.0.0.1:3307', onclick } });
    const btn = screen.getByRole('button', { name: 'reachable at 127.0.0.1:3307' });
    expect(btn).toHaveAttribute('title', 'reachable at 127.0.0.1:3307');
    await fireEvent.click(btn);
    expect(onclick).toHaveBeenCalledOnce();
  });

  it('renders the compact size for dense settings rows', () => {
    const { container } = render(StatusPill, { props: { tone: 'ok', label: 'enabled', size: 'sm' } });
    const cls = container.querySelector('span')!.className.split(/\s+/);
    expect(cls).toContain('text-[10px]');
    expect(cls).toContain('px-2');
    expect(cls).toContain('py-0.5');
    expect(cls).not.toContain('text-xs');
  });

  it('applies error tone classes', () => {
    const { container } = render(StatusPill, { props: { tone: 'error', label: 'Down' } });
    expect(container.querySelector('span')!.className).toMatch(/text-red-600|bg-red-100/);
  });

  it('applies warn tone classes', () => {
    const { container } = render(StatusPill, { props: { tone: 'warn', label: 'Stale' } });
    expect(container.querySelector('span')!.className).toMatch(/text-yellow-700|bg-yellow-100/);
  });

  it('leads an asleep pill with the moon instead of a dot', () => {
    const { container, getByText } = render(StatusPill, { props: { tone: 'asleep', label: 'Sleeping' } });
    expect(getByText('Sleeping')).toBeTruthy();
    expect(container.querySelector('svg')).toBeTruthy();
    expect(container.querySelector('.rounded-full.w-1\\.5')).toBeNull();
    expect(container.querySelector('span')!.className).toMatch(/text-sky-700/);
  });

  it('cuts a label too long for its row short rather than overflowing the card', () => {
    const { container, getByText } = render(StatusPill, { props: { tone: 'asleep', label: 'Long label', title: 'Long label' } });
    expect(container.querySelector('span')!.className.split(/\s+/)).toContain('max-w-full');
    expect(getByText('Long label').className.split(/\s+/)).toContain('truncate');
    expect(container.querySelector('span')).toHaveAttribute('title', 'Long label');
  });
});
