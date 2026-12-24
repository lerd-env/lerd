import { describe, it, expect, afterEach } from 'vitest';
import { flushSync } from 'svelte';
import { tooltip } from './tooltip';

function tip() {
  return document.querySelector('[role="tooltip"]') as HTMLElement | null;
}

afterEach(() => {
  document.body.innerHTML = '';
});

describe('tooltip attachment', () => {
  it('updates the open tooltip in place when the label changes, and hides it on teardown', () => {
    const btn = document.createElement('button');
    document.body.appendChild(btn);
    let label = $state('Copy');
    const destroy = $effect.root(() => {
      $effect(() => tooltip(() => label)(btn));
    });
    flushSync();

    btn.dispatchEvent(new MouseEvent('mouseenter'));
    expect(tip()?.textContent).toBe('Copy');

    label = 'Copied';
    flushSync();
    expect(tip()?.textContent).toBe('Copied');
    expect(tip()?.style.opacity).toBe('1');

    destroy();
    expect(tip()?.style.opacity).toBe('0');
  });
});
