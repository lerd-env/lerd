<script lang="ts">
  import { m } from '../paraglide/messages.js';

  // Picks a runtime version as the default, the same control on every runtime page.
  let {
    checked,
    label,
    disabled = false,
    title = m.system_php_setDefault(),
    onpick
  }: { checked: boolean; label: string; disabled?: boolean; title?: string; onpick: () => void } = $props();
</script>

<button
  type="button"
  role="radio"
  aria-checked={checked}
  aria-label={label}
  {title}
  onclick={onpick}
  {disabled}
  class="relative w-4 h-4 rounded-full border-2 shrink-0 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed
    {checked ? 'border-lerd-red' : 'border-gray-400 dark:border-gray-500 hover:border-gray-500 dark:hover:border-gray-400'}"
>
  {#if checked}<span class="absolute inset-[2px] rounded-full bg-lerd-red"></span>{/if}
</button>
