// Fixed menus: a scrolling ancestor such as the PHP version list clips an
// absolute one. The menu's right edge lines up under the anchor.
export function anchorBelow(el: HTMLElement, gap: number): string {
  const r = el.getBoundingClientRect();
  return `top:${r.bottom + gap}px;right:${window.innerWidth - r.right}px`;
}

// A fixed menu stays put while its anchor scrolls away, so it closes when
// something holding the anchor scrolls. A streaming log pane beside it does not.
export function closeOnAnchorScroll(el: HTMLElement, close: () => void): () => void {
  const onScroll = (e: Event) => {
    const t = e.target;
    if (t === document || (t instanceof Node && t.contains(el))) close();
  };
  window.addEventListener('scroll', onScroll, true);
  return () => window.removeEventListener('scroll', onScroll, true);
}
