<script lang="ts">
  import Modal from '$components/Modal.svelte';
  import type { ShareOptionState } from '$stores/sites';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    open: boolean;
    label: string;
    options: ShareOptionState[];
    error?: string;
    busy?: boolean;
    onclose: () => void;
    // Only what changed is sent, so an untouched secret stays stored.
    onsubmit: (changes: Record<string, string>) => void;
  }
  let { open, label, options, error = '', busy = false, onclose, onsubmit }: Props = $props();

  let values = $state<Record<string, string>>({});
  let cleared = $state<Record<string, boolean>>({});

  $effect(() => {
    if (open) {
      values = Object.fromEntries(options.map((o) => [o.key, o.type === 'secret' ? '' : (o.value ?? '')]));
      cleared = {};
    }
  });

  const changes = $derived.by(() => {
    const out: Record<string, string> = {};
    for (const o of options) {
      const v = (values[o.key] ?? '').trim();
      if (o.type === 'secret') {
        if (v) out[o.key] = v;
        else if (cleared[o.key]) out[o.key] = '';
      } else if (v !== (o.value ?? '')) {
        out[o.key] = v;
      }
    }
    return out;
  });
  const dirty = $derived(Object.keys(changes).length > 0);
  const btnBase = 'px-3 py-1.5 text-xs font-medium rounded-md transition-colors disabled:opacity-50';
  const inputClass =
    'w-full px-2.5 py-1.5 text-sm font-mono rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-bg text-gray-800 dark:text-gray-200 focus:outline-none focus:border-lerd-red';
</script>

<Modal {open} title={m.shareOptions_title({ tool: label })} {onclose} size="md">
  <div class="px-5 py-4 space-y-3">
    {#each options as o (o.key)}
      <div>
        <label for="share-option-{o.key}" class="block text-xs font-medium text-gray-500 dark:text-gray-400 mb-1">
          {o.label}
        </label>
        <div class="flex gap-2">
          <input
            id="share-option-{o.key}"
            type={o.type === 'secret' ? 'password' : 'text'}
            bind:value={values[o.key]}
            onkeydown={(e) => e.key === 'Enter' && dirty && !busy && onsubmit(changes)}
            placeholder={o.type === 'secret' && o.set && !cleared[o.key] ? m.shareOptions_secretSet() : ''}
            autocomplete="off"
            spellcheck="false"
            data-testid="share-option-{o.key}"
            class={inputClass}
          />
          {#if o.type === 'secret' && o.set && !cleared[o.key]}
            <button
              type="button"
              onclick={() => ((cleared[o.key] = true), (values[o.key] = ''))}
              data-testid="share-option-clear-{o.key}"
              class="{btnBase} border border-gray-200 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5"
              >{m.shareToken_clear()}</button
            >
          {/if}
        </div>
        {#if o.description}
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{o.description}</p>
        {/if}
      </div>
    {/each}

    {#if error}
      <p class="text-xs text-red-600 dark:text-red-400 break-words">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    <button
      type="button"
      disabled={busy}
      onclick={onclose}
      class="{btnBase} border border-gray-200 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5"
      >{m.common_cancel()}</button
    >
    <button
      type="button"
      disabled={busy || !dirty}
      onclick={() => onsubmit(changes)}
      class="{btnBase} bg-lerd-red hover:bg-lerd-redhov text-lerd-onred">{m.common_save()}</button
    >
  {/snippet}
</Modal>
