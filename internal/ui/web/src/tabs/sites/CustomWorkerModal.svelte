<script lang="ts">
  import { untrack } from 'svelte';
  import Modal from '$components/Modal.svelte';
  import { m } from '../../paraglide/messages.js';
  import type { CustomWorker } from '$stores/sites';
  import type { ActionResult } from '$lib/api';

  // Adds a worker the project defines itself, or edits and removes one: with
  // name set the name is fixed and Remove shows. Saved to .lerd.yaml.
  interface Props {
    open: boolean;
    name?: string;
    worker?: CustomWorker;
    onclose: () => void;
    onsave: (name: string, w: CustomWorker) => Promise<ActionResult>;
    onremove?: () => Promise<ActionResult>;
  }
  let { open, name = '', worker, onclose, onsave, onremove }: Props = $props();

  const editing = $derived(name !== '');
  let fieldName = $state('');
  let label = $state('');
  let command = $state('');
  let error = $state('');
  let busy = $state(false);
  let confirmRemove = $state(false);

  // Seed on the open transition only, so a live sites push doesn't overwrite typing.
  $effect(() => {
    if (!open) return;
    untrack(() => {
      fieldName = name;
      label = worker?.label || '';
      command = worker?.command || '';
    });
    error = '';
    busy = false;
    confirmRemove = false;
  });

  const canSave = $derived(fieldName.trim() !== '' && command.trim() !== '' && !busy);

  async function run(op: () => Promise<ActionResult>) {
    busy = true;
    const r = await op();
    busy = false;
    if (!r.ok) {
      error = r.error || '';
      return;
    }
    onclose();
  }

  const save = () => canSave && run(() => onsave(fieldName.trim(), { label: label.trim(), command: command.trim() }));

  function remove() {
    if (!confirmRemove) {
      confirmRemove = true;
      return;
    }
    if (onremove) run(onremove);
  }

  const input =
    'w-full text-sm px-2.5 py-1.5 rounded-sm border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card text-gray-800 dark:text-gray-100 focus:outline-none focus:ring-1 focus:ring-lerd-red disabled:opacity-60';
</script>

<Modal
  {open}
  {onclose}
  title={editing ? m.sites_customWorker_editTitle({ label: worker?.label || name }) : m.sites_customWorker_addTitle()}
  size="sm"
>
  <div class="px-5 py-4 space-y-3">
    <label class="block text-sm text-gray-600 dark:text-gray-400" for="custom-worker-name">{m.sites_customWorker_name()}</label>
    <input
      id="custom-worker-name"
      type="text"
      bind:value={fieldName}
      disabled={editing}
      placeholder="queue-long"
      spellcheck="false"
      autocomplete="off"
      class="{input} font-mono"
    />
    <label class="block text-sm text-gray-600 dark:text-gray-400" for="custom-worker-label">{m.sites_customWorker_label()}</label>
    <input
      id="custom-worker-label"
      type="text"
      bind:value={label}
      placeholder={m.sites_customWorker_labelPlaceholder()}
      autocomplete="off"
      class={input}
    />
    <label class="block text-sm text-gray-600 dark:text-gray-400" for="custom-worker-command">{m.sites_customWorker_command()}</label>
    <input
      id="custom-worker-command"
      type="text"
      bind:value={command}
      placeholder="php artisan queue:work --queue=long-running --timeout=600"
      spellcheck="false"
      autocomplete="off"
      onkeydown={(e) => e.key === 'Enter' && save()}
      class="{input} font-mono"
    />
    {#if error}
      <p class="text-xs text-red-600 dark:text-red-400" role="alert">{error}</p>
    {/if}
    <p class="text-[11px] text-gray-500 dark:text-gray-400">{m.sites_customWorker_hint()}</p>
  </div>
  {#snippet footer()}
    {#if editing && onremove}
      <button
        type="button"
        onclick={remove}
        disabled={busy}
        class="mr-auto text-xs px-3 py-1.5 rounded-sm text-gray-500 dark:text-gray-400 hover:text-red-600 dark:hover:text-red-400 hover:bg-red-50 dark:hover:bg-red-500/10 transition-colors disabled:opacity-40"
      >{confirmRemove ? m.sites_customWorker_confirmRemove() : m.common_remove()}</button>
    {/if}
    <button
      type="button"
      onclick={onclose}
      class="text-xs px-3 py-1.5 rounded-sm border border-gray-200 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors"
    >{m.common_cancel()}</button>
    <button
      type="button"
      onclick={save}
      disabled={!canSave}
      class="text-xs px-3 py-1.5 rounded-sm bg-lerd-red hover:bg-lerd-redhov text-lerd-onred transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
    >{editing ? m.common_save() : m.sites_customWorker_add()}</button>
  {/snippet}
</Modal>
