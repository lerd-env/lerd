import { render, screen, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import Harness from './ButtonMenu.test.svelte';
import type { ButtonMenuAction } from './ButtonMenu.svelte';

function action(over: Partial<ButtonMenuAction> = {}): ButtonMenuAction {
  return { id: 'x', label: 'X', onclick: () => {}, ...over };
}

describe('ButtonMenu', () => {
  // The divider tone went on every side of the caret, so it wore a lighter
  // outline than the button it is joined to.
  it('tints only the divider on the caret, not its whole outline', () => {
    const { container } = render(Harness, {
      props: { actions: [action({ id: 'a', label: 'Open' }), action({ id: 'b', label: 'Other' })] }
    });
    const caret = container.querySelector('button.rounded-r-lg')!;
    expect(caret.className).toContain('dark:border-l-white/10');
    expect(caret.className).not.toMatch(/(^|\s)dark:border-white\/10/);
  });

  // The same on an icon button kept in the group, like a service's pin.
  it('tints only the divider on an inline button, not its whole outline', () => {
    render(Harness, {
      props: {
        actions: [action({ id: 'a', label: 'Open' }), action({ id: 'b', label: 'Other' })],
        inline: action({ id: 'pin', label: 'Pin' })
      }
    });
    const pin = screen.getByTestId('button-menu-inline-pin');
    expect(pin.className).toContain('dark:border-l-white/10');
    expect(pin.className).not.toMatch(/(^|\s)dark:border-white\/10/);
  });

  it('renders nothing when actions is empty', () => {
    const { container } = render(Harness, { props: { actions: [] } });
    expect(container.querySelector('button')).toBeNull();
    expect(container.querySelector('a')).toBeNull();
  });

  it('renders a single button without a caret toggle when given one action', () => {
    render(Harness, { props: { actions: [action({ id: 'a', label: 'Solo' })] } });
    expect(screen.getByText('Solo')).toBeInTheDocument();
    expect(screen.queryByTestId('button-menu-toggle')).not.toBeInTheDocument();
  });

  it('renders an anchor when the only action has an href', () => {
    render(Harness, {
      props: { actions: [action({ id: 'a', label: 'Open', href: 'https://example.com' })] }
    });
    const link = screen.getByText('Open').closest('a');
    expect(link).toBeInTheDocument();
    expect(link?.getAttribute('href')).toBe('https://example.com');
  });

  it('fires onclick for the primary button in a split-button', () => {
    const fn = vi.fn();
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary', onclick: fn }),
          action({ id: 's', label: 'Second' })
        ]
      }
    });
    screen.getByText('Primary').click();
    expect(fn).toHaveBeenCalledOnce();
  });

  it('toggles the menu when the caret is clicked', async () => {
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary' }),
          action({ id: 's', label: 'Second' })
        ]
      }
    });
    expect(screen.queryByTestId('button-menu-list')).not.toBeInTheDocument();
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    expect(screen.getByTestId('button-menu-list')).toBeInTheDocument();
    expect(screen.getByText('Second')).toBeInTheDocument();
  });

  it('does not show the primary action inside the dropdown', async () => {
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'PrimaryOnly' }),
          action({ id: 's', label: 'OtherItem' })
        ]
      }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    const list = screen.getByTestId('button-menu-list');
    expect(list.textContent).toContain('OtherItem');
    expect(list.textContent).not.toContain('PrimaryOnly');
  });

  it('runs a menu item onclick and closes the menu', async () => {
    const fn = vi.fn();
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary' }),
          action({ id: 's', label: 'Second', onclick: fn })
        ]
      }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    await fireEvent.click(screen.getByText('Second'));
    expect(fn).toHaveBeenCalledOnce();
    expect(screen.queryByTestId('button-menu-list')).not.toBeInTheDocument();
  });

  it('closes the menu when Escape is pressed', async () => {
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary' }),
          action({ id: 's', label: 'Second' })
        ]
      }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    expect(screen.getByTestId('button-menu-list')).toBeInTheDocument();
    await fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('button-menu-list')).not.toBeInTheDocument();
  });

  // A scrolling ancestor (the PHP version list) clipped an absolute menu, so it
  // is a fixed layer under the caret and closes once the page moves under it.
  it('opens as a fixed layer under the group and closes on scroll', async () => {
    render(Harness, {
      props: { actions: [action({ id: 'p', label: 'Primary' }), action({ id: 's', label: 'Second' })] }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    const list = screen.getByTestId('button-menu-list');
    expect(list.className).toContain('fixed');
    expect(list.style.top).not.toBe('');
    await fireEvent.scroll(document.body);
    expect(screen.queryByTestId('button-menu-list')).not.toBeInTheDocument();
  });

  // The PHP page streams logs beside the menu; that pane scrolling is not the menu's.
  it('stays open when a pane that does not hold it scrolls', async () => {
    const pane = document.body.appendChild(document.createElement('div'));
    render(Harness, {
      props: { actions: [action({ id: 'p', label: 'Primary' }), action({ id: 's', label: 'Second' })] }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    await fireEvent.scroll(pane);
    expect(screen.getByTestId('button-menu-list')).toBeInTheDocument();
    pane.remove();
  });

  it('closes the menu on outside mousedown', async () => {
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary' }),
          action({ id: 's', label: 'Second' })
        ]
      }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    expect(screen.getByTestId('button-menu-list')).toBeInTheDocument();
    await fireEvent.mouseDown(document.body);
    expect(screen.queryByTestId('button-menu-list')).not.toBeInTheDocument();
  });

  it('disables the primary button and menu items when busy', async () => {
    const fn = vi.fn();
    render(Harness, {
      props: {
        busy: true,
        actions: [
          action({ id: 'p', label: 'Primary', onclick: fn }),
          action({ id: 's', label: 'Second', onclick: fn })
        ]
      }
    });
    const buttons = screen.getAllByRole('button');
    const primary = buttons[0];
    expect((primary as HTMLButtonElement).disabled).toBe(true);
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    const item = screen.getByText('Second').closest('button') as HTMLButtonElement;
    expect(item.disabled).toBe(true);
  });

  it('respects per-action disabled flag in the menu', async () => {
    render(Harness, {
      props: {
        actions: [
          action({ id: 'p', label: 'Primary' }),
          action({ id: 's', label: 'Second', disabled: true })
        ]
      }
    });
    await fireEvent.click(screen.getByTestId('button-menu-toggle'));
    const item = screen.getByText('Second').closest('button') as HTMLButtonElement;
    expect(item.disabled).toBe(true);
  });

  it('shows a spinner on the primary button when busy', () => {
    const { container } = render(Harness, {
      props: {
        busy: true,
        actions: [action({ id: 'p', label: 'Primary' })]
      }
    });
    expect(container.querySelector('svg.animate-spin')).toBeInTheDocument();
  });

  it('renders no settings cog by default', () => {
    render(Harness, {
      props: {
        actions: [action({ id: 'p', label: 'Primary' }), action({ id: 's', label: 'Second' })]
      }
    });
    expect(screen.queryByTestId('button-menu-settings')).not.toBeInTheDocument();
  });

  it('renders a settings cog in a split-button and fires onSettings', async () => {
    const fn = vi.fn();
    render(Harness, {
      props: {
        onSettings: fn,
        actions: [action({ id: 'p', label: 'Primary' }), action({ id: 's', label: 'Second' })]
      }
    });
    const cog = screen.getByTestId('button-menu-settings');
    expect(cog).toBeInTheDocument();
    await fireEvent.click(cog);
    expect(fn).toHaveBeenCalledOnce();
  });

  it('renders a settings cog next to a lone primary button', () => {
    render(Harness, {
      props: { onSettings: () => {}, actions: [action({ id: 'p', label: 'Solo' })] }
    });
    expect(screen.getByTestId('button-menu-settings')).toHaveClass('rounded-r-lg');
  });

  it('leaves the rounding to the chevron when the cog sits before it', () => {
    render(Harness, {
      props: { onSettings: () => {}, actions: [action({ id: 'p', label: 'One' }), action({ id: 'q', label: 'Two' })] }
    });
    expect(screen.getByTestId('button-menu-settings')).not.toHaveClass('rounded-r-lg');
  });

  it('disables the settings cog when busy', () => {
    render(Harness, {
      props: {
        busy: true,
        onSettings: () => {},
        actions: [action({ id: 'p', label: 'Primary' }), action({ id: 's', label: 'Second' })]
      }
    });
    const cog = screen.getByTestId('button-menu-settings') as HTMLButtonElement;
    expect(cog.disabled).toBe(true);
  });
});
