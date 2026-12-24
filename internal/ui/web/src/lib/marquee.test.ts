import { describe, it, expect, afterEach } from 'vitest';
import { marquee } from './marquee';

// jsdom has no layout, so the widths a browser would measure are set by hand.
function mount(scrollWidth: number, clientWidth: number) {
  const host = document.createElement('button');
  const text = document.createElement('span');
  host.appendChild(text);
  document.body.appendChild(host);
  Object.defineProperty(text, 'scrollWidth', { value: scrollWidth });
  Object.defineProperty(text, 'clientWidth', { value: clientWidth });
  const destroy = marquee()(text);
  return { host, text, destroy };
}

afterEach(() => {
  document.body.innerHTML = '';
});

describe('marquee action', () => {
  it('scrolls a clipped text by its overflow while its parent is hovered', () => {
    const { host, text } = mount(300, 180);
    host.dispatchEvent(new MouseEvent('mouseenter'));
    expect(text.classList.contains('lerd-marquee')).toBe(true);
    expect(text.style.getPropertyValue('--marquee-shift')).toBe('-120px');
  });

  it('stops and resets on mouseleave', () => {
    const { host, text } = mount(300, 180);
    host.dispatchEvent(new MouseEvent('mouseenter'));
    host.dispatchEvent(new MouseEvent('mouseleave'));
    expect(text.classList.contains('lerd-marquee')).toBe(false);
  });

  it('scrolls while keyboard focus is inside the parent too', () => {
    const { host, text } = mount(300, 180);
    host.dispatchEvent(new FocusEvent('focusin'));
    expect(text.classList.contains('lerd-marquee')).toBe(true);
    host.dispatchEvent(new FocusEvent('focusout'));
    expect(text.classList.contains('lerd-marquee')).toBe(false);
  });

  it('leaves a text that fits alone', () => {
    const { host, text } = mount(120, 180);
    host.dispatchEvent(new MouseEvent('mouseenter'));
    expect(text.classList.contains('lerd-marquee')).toBe(false);
  });

  // A card's description sits a few spans deep, but the whole card is what gets hovered.
  it('takes the nearest ancestor matching a selector as the trigger', () => {
    const card = document.createElement('button');
    const row = document.createElement('span');
    const text = document.createElement('span');
    row.appendChild(text);
    card.appendChild(row);
    document.body.appendChild(card);
    Object.defineProperty(text, 'scrollWidth', { value: 300 });
    Object.defineProperty(text, 'clientWidth', { value: 180 });
    marquee('button')(text);
    card.dispatchEvent(new MouseEvent('mouseenter'));
    expect(text.classList.contains('lerd-marquee')).toBe(true);
  });

  it('stops listening once destroyed', () => {
    const { host, text, destroy } = mount(300, 180);
    destroy();
    host.dispatchEvent(new MouseEvent('mouseenter'));
    expect(text.classList.contains('lerd-marquee')).toBe(false);
  });
});
