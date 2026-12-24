<script lang="ts" module>
  // Open modals, oldest first. A dialog opened over another (a commit's diff
  // over the push confirmation) must take Escape alone, not close both.
  const stack: symbol[] = [];

  // joinModalStack lets a dialog drawn without Modal take its turn for Escape.
  export function joinModalStack(): { top: () => boolean; leave: () => void } {
    const me = Symbol();
    stack.push(me);
    return { top: () => stack.at(-1) === me, leave: () => void stack.splice(stack.indexOf(me), 1) };
  }
</script>

<script lang="ts">
  import { onMount, onDestroy, type Snippet } from 'svelte';
  import Icon from './Icon.svelte';
  import { dialog } from '$lib/dialog';
  import { m } from '../paraglide/messages.js';

  interface Props {
    open: boolean;
    title: string;
    onclose: () => void;
    size?: 'sm' | 'md' | 'lg' | 'xl' | '2xl';
    /** A fixed-height panel whose body fills it, for an editor. */
    tall?: boolean;
    /** Fills the window; a tall panel grows into it rather than jumping. */
    fullscreen?: boolean;
    children: Snippet;
    footer?: Snippet;
    actions?: Snippet;
    /** Drawn in place of the plain title, which still names the dialog. */
    heading?: Snippet;
  }
  let { open, title, onclose, size = 'md', tall = false, fullscreen = false, children, footer, actions, heading }: Props = $props();
  const uid = $props.id();
  const titleId = `${uid}-title`;

  const widthClass = $derived(
    size === 'sm'
      ? 'max-w-sm'
      : size === 'lg'
        ? 'max-w-2xl'
        : size === 'xl'
          ? 'max-w-5xl'
          : size === '2xl'
            ? 'max-w-7xl'
            : 'max-w-lg'
  );

  const me = Symbol();
  $effect(() => {
    if (!open) return;
    stack.push(me);
    return () => void stack.splice(stack.indexOf(me), 1);
  });

  // An open modal owns Escape. Marking the event handled lets layers
  // underneath (full-screen editors, hover menus) leave this keypress alone.
  function onKey(e: KeyboardEvent) {
    if (e.key !== 'Escape' || !open || stack.at(-1) !== me) return;
    e.preventDefault();
    onclose();
  }

  onMount(() => window.addEventListener('keydown', onKey));
  onDestroy(() => window.removeEventListener('keydown', onKey));
</script>

{#if open}
  <div class="fixed inset-0 z-50 flex items-center justify-center">
    <button
      class="absolute inset-0 bg-black/50 lerd-fade-in"
      aria-label={m.common_close()}
      onclick={onclose}
    ></button>
    <div
      {@attach dialog}
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      tabindex="-1"
      class="relative flex flex-col outline-none bg-white dark:bg-lerd-card border w-full lerd-panel-in transition-[max-width,height,margin,border-radius] duration-200 ease-out {fullscreen
        ? 'max-w-[100vw] h-dvh mx-0 rounded-none border-transparent'
        : `max-h-[calc(100dvh-2rem)] border-gray-200 dark:border-lerd-border rounded-xl shadow-2xl ${widthClass} mx-4 ${tall ? 'h-[85vh]' : ''}`}"
    >
      <div class="shrink-0 flex items-center justify-between gap-3 px-5 py-4 border-b border-gray-100 dark:border-lerd-border">
        {#if heading}
          <div class="min-w-0 flex-1">{@render heading()}</div>
          <h3 id={titleId} class="sr-only">{title}</h3>
        {:else}
          <h3 id={titleId} class="min-w-0 break-words font-semibold text-gray-900 dark:text-white">{title}</h3>
        {/if}
        {#if actions}
          <div class="ml-auto shrink-0 flex items-center gap-2">{@render actions()}</div>
        {/if}
        <button
          onclick={onclose}
          class="shrink-0 text-gray-400 hover:text-gray-600 dark:hover:text-gray-300 transition-colors"
          title={m.common_close()}
          aria-label={m.common_close()}
        >
          <Icon name="close" class="w-5 h-5" />
        </button>
      </div>
      <!-- A tall body (an editor) fills the panel and scrolls itself. -->
      <div class="min-h-0 {tall || fullscreen ? 'flex-1 flex flex-col' : 'overflow-y-auto'}">{@render children()}</div>
      {#if footer}
        <div class="shrink-0 px-5 py-3 border-t border-gray-100 dark:border-lerd-border flex items-center justify-end gap-2">
          {@render footer()}
        </div>
      {/if}
    </div>
  </div>
{/if}
