<script lang="ts">
  import DetailButton from '$components/DetailButton.svelte';
  import Icon from '$components/Icon.svelte';
  import { m } from '../paraglide/messages.js';

  // The values the root .lerd.yaml gives one app, edited as rows and saved whole.
  interface Props {
    values: Record<string, string>;
    disabled?: boolean;
    onsave: (values: Record<string, string>) => void;
    oncancel: () => void;
  }
  let { values, disabled = false, onsave, oncancel }: Props = $props();

  // Seeded once when the editor opens; a save replaces the app's values whole.
  const seed = () =>
    Object.keys(values)
      .sort()
      .map((key) => ({ key, value: values[key] }));
  let rows = $state(seed());

  const inputCls =
    'min-w-0 text-sm font-mono bg-transparent border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1 text-gray-700 dark:text-gray-300 placeholder-gray-400 dark:placeholder-gray-600 focus:outline-hidden focus:border-lerd-red/50';

  function save() {
    const out: Record<string, string> = {};
    for (const r of rows) if (r.key.trim()) out[r.key.trim()] = r.value;
    onsave(out);
  }
</script>

<div class="mt-1 mb-2 ml-6 space-y-1.5">
  {#each rows as row, i (i)}
    <div class="flex items-center gap-1.5">
      <input bind:value={row.key} placeholder={m.group_projectValueKey()} aria-label={m.group_projectValueKey()} {disabled} class="{inputCls} w-40" />
      <span class="text-gray-400">=</span>
      <input bind:value={row.value} placeholder={m.group_projectValueValue()} aria-label={m.group_projectValueValue()} {disabled} class="{inputCls} flex-1" />
      <button
        type="button"
        onclick={() => (rows = rows.filter((_, j) => j !== i))}
        {disabled}
        class="shrink-0 text-gray-400 hover:text-red-500 transition-colors disabled:opacity-50"
        title={m.common_remove()}
        aria-label="{m.common_remove()} {row.key}"
      >
        <Icon name="trash" class="w-3.5 h-3.5" />
      </button>
    </div>
  {/each}
  <button
    type="button"
    onclick={() => (rows = [...rows, { key: '', value: '' }])}
    {disabled}
    class="flex items-center gap-1 text-xs text-gray-500 hover:text-lerd-red transition-colors disabled:opacity-50"
  >
    <Icon name="plus" class="w-3 h-3" />{m.group_projectAddValue()}
  </button>
  <p class="text-xs text-gray-500 dark:text-gray-400">
    {m.group_projectValuesHint()}
    <span class="font-mono text-gray-700 dark:text-gray-300">{'{{web.url}}'}</span>,
    <span class="font-mono text-gray-700 dark:text-gray-300">{'{{server.eu.domain}}'}</span>
  </p>
  <div class="flex justify-end gap-2">
    <DetailButton onclick={oncancel} {disabled}>{m.common_cancel()}</DetailButton>
    <DetailButton tone="primary" onclick={save} {disabled}>{m.common_save()}</DetailButton>
  </div>
</div>
