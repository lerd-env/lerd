<script lang="ts">
  import type { Snippet } from 'svelte';
  import IconButton from '$components/IconButton.svelte';
  import { dialog } from '$lib/dialog';
  import { portal } from '$lib/portal';

  interface Props {
    label: string;
    // 'left' opens beside the trigger (the icon rail), 'right' below and
    // right-aligned (the mobile header).
    align?: 'left' | 'right';
    size?: 'sm' | 'md';
    width?: number;
    onopen?: () => void;
    onclose?: () => void;
    trigger?: Snippet;
    // Replaces the default IconButton wholesale so the trigger can match its
    // surroundings (e.g. the Tinker toolbar's bare icon buttons). Receives
    // (toggle, open) and must wire toggle to its onclick itself.
    triggerButton?: Snippet<[() => void, boolean]>;
    children: Snippet<[() => void]>;
  }
  let {
    label,
    align = 'left',
    size = 'sm',
    width = 320,
    onopen,
    onclose,
    trigger,
    triggerButton,
    children
  }: Props = $props();

  let open = $state(false);
  let triggerEl: HTMLElement | null = $state(null);
  // The panel is a fixed layer measured off the trigger, so an ancestor with
  // overflow hidden (the app shell's main column) cannot clip it.
  let pos = $state({ top: 0, left: 0, width: 0 });

  function place() {
    if (!triggerEl) return;
    const r = triggerEl.getBoundingClientRect();
    const margin = 8;
    const w = Math.min(width, window.innerWidth - margin * 2);
    const left =
      align === 'right'
        ? Math.max(margin, r.right - w)
        : Math.min(r.right + margin, window.innerWidth - w - margin);
    const top =
      align === 'right'
        ? r.bottom + margin
        : Math.max(margin, Math.min(r.bottom, window.innerHeight - margin));
    pos = { top, left, width: w };
  }

  function toggle() {
    if (open) return close();
    open = true;
    place();
    onopen?.();
  }

  function close() {
    if (!open) return;
    open = false;
    onclose?.();
  }

  // Captured, so it reaches an open panel before a modal around it closes too.
  function onKey(e: KeyboardEvent) {
    if (e.key !== 'Escape' || !open) return;
    e.preventDefault();
    e.stopPropagation();
    close();
  }
</script>

<svelte:window onkeydowncapture={onKey} onresize={() => open && place()} />

<div class="relative" bind:this={triggerEl}>
  {#if triggerButton}
    {@render triggerButton(toggle, open)}
  {:else if trigger}
    <IconButton title={label} active={open} onclick={toggle} {size}>
      {@render trigger()}
    </IconButton>
  {/if}

  {#if open}
    <!-- Click-away backdrop; the panel sits above it. -->
    <button {@attach portal} type="button" tabindex="-1" aria-hidden="true" class="fixed inset-0 z-70 cursor-default" onclick={close}
    ></button>
    <!-- The panel sits outside any modal around it, so it keeps keyboard focus itself. -->
    <div
      {@attach portal}
      {@attach dialog}
      tabindex="-1"
      class="z-80 outline-none rounded-xl border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card shadow-2xl"
      style="position: fixed; left: {pos.left}px; width: {pos.width}px; {align === 'right'
        ? `top: ${pos.top}px`
        : `bottom: ${Math.max(8, window.innerHeight - pos.top)}px`}"
    >
      {@render children(close)}
    </div>
  {/if}
</div>
