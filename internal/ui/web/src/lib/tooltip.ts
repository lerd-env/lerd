import type { Action } from 'svelte/action';
import { fromAction } from 'svelte/attachments';

export type TooltipPlacement = 'bottom' | 'right' | 'top';

export interface TooltipOptions {
  label: string;
  placement?: TooltipPlacement;
  // Wrap at this many pixels, for a sentence rather than a label.
  maxWidth?: number;
  // Measured instead of the trigger, for one that is still moving into place.
  anchor?: HTMLElement;
}

type TooltipParam = string | TooltipOptions | null | undefined;

const GAP = 8;
const MARGIN = 6;
const ARROW = 8;

// One shared, body-level node reused by every trigger. Fixed positioning plus a
// high z-index lets it escape the overflow-x-auto control rows and the panel
// stacking that clip an in-flow tooltip.
let box: HTMLDivElement | null = null;
let arrowEl: HTMLSpanElement | null = null;
let textEl: HTMLSpanElement | null = null;
let owner: HTMLElement | null = null;

function ensure(): HTMLDivElement {
  if (box) {
    if (!box.isConnected) document.body.appendChild(box);
    return box;
  }
  box = document.createElement('div');
  box.setAttribute('role', 'tooltip');
  box.className =
    'pointer-events-none rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card px-2 py-1 text-xs text-gray-800 dark:text-gray-100 shadow-lg transition-opacity duration-100';
  box.style.position = 'fixed';
  box.style.zIndex = '9999';
  box.style.opacity = '0';
  // Short labels stay on one line, since the box is measured at the left edge;
  // only a label wider than the window wraps, anywhere, as a branch has no spaces.
  box.style.overflowWrap = 'anywhere';
  arrowEl = document.createElement('span');
  arrowEl.style.position = 'absolute';
  box.appendChild(arrowEl);
  textEl = document.createElement('span');
  box.appendChild(textEl);
  document.body.appendChild(box);
  return box;
}

function hide(node: HTMLElement) {
  if (owner !== node) return;
  owner = null;
  if (box) box.style.opacity = '0';
}

const ARROW_BORDER: Record<TooltipPlacement, string> = {
  right: 'border-b border-l',
  bottom: 'border-t border-l',
  top: 'border-b border-r'
};

function place(node: HTMLElement, label: string, placement: TooltipPlacement, maxWidth?: number) {
  const b = ensure();
  textEl!.textContent = label;
  arrowEl!.className =
    'h-2 w-2 rotate-45 border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card ' +
    ARROW_BORDER[placement];
  b.style.opacity = '0';
  b.style.left = '0px';
  b.style.top = '0px';
  b.style.maxWidth = Math.min(window.innerWidth - 2 * MARGIN, maxWidth ?? Infinity) + 'px';
  const r = node.getBoundingClientRect();
  const bw = b.offsetWidth;
  const bh = b.offsetHeight;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  if (placement === 'right') {
    const left = r.right + GAP;
    const top = Math.max(MARGIN, Math.min(r.top + r.height / 2 - bh / 2, vh - bh - MARGIN));
    b.style.left = left + 'px';
    b.style.top = top + 'px';
    arrowEl!.style.left = -ARROW / 2 + 'px';
    arrowEl!.style.top = r.top + r.height / 2 - top - ARROW / 2 + 'px';
  } else {
    const left = Math.max(MARGIN, Math.min(r.left + r.width / 2 - bw / 2, vw - bw - MARGIN));
    b.style.left = left + 'px';
    const top = placement === 'top' ? r.top - GAP - bh : r.bottom + GAP;
    b.style.top = top + 'px';
    arrowEl!.style.top = (placement === 'top' ? bh - ARROW / 2 - 1 : -ARROW / 2) + 'px';
    arrowEl!.style.left = r.left + r.width / 2 - left - ARROW / 2 + 'px';
  }
  b.style.opacity = '1';
}

function normalize(p: TooltipParam): TooltipOptions {
  if (p == null) return { label: '' };
  return typeof p === 'string' ? { label: p } : p;
}

export const tooltipAction: Action<HTMLElement, TooltipParam> = (node, param) => {
  let opts = normalize(param);
  const show = () => {
    if (!opts.label) return;
    owner = node;
    place(opts.anchor ?? node, opts.label, opts.placement ?? 'bottom', opts.maxWidth);
  };
  const showOnKeyboardFocus = () => {
    if (node.matches(':focus-visible')) show();
  };
  const leave = () => hide(node);
  node.addEventListener('mouseenter', show);
  node.addEventListener('mouseleave', leave);
  node.addEventListener('click', leave);
  node.addEventListener('focusin', showOnKeyboardFocus);
  node.addEventListener('focusout', leave);
  window.addEventListener('scroll', leave, true);
  window.addEventListener('resize', leave);
  return {
    update(p: TooltipParam) {
      opts = normalize(p);
      if (owner === node) {
        if (opts.label) place(opts.anchor ?? node, opts.label, opts.placement ?? 'bottom', opts.maxWidth);
        else hide(node);
      }
    },
    destroy() {
      node.removeEventListener('mouseenter', show);
      node.removeEventListener('mouseleave', leave);
      node.removeEventListener('click', leave);
      node.removeEventListener('focusin', showOnKeyboardFocus);
      node.removeEventListener('focusout', leave);
      window.removeEventListener('scroll', leave, true);
      window.removeEventListener('resize', leave);
      hide(node);
    }
  };
};

// {@attach tooltip(() => label)}: the getter lets a label change update the open
// tooltip in place instead of tearing it down and rebuilding it.
export const tooltip = (param: () => TooltipParam) => fromAction(tooltipAction, param);
