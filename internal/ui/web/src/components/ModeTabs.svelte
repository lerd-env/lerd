<script lang="ts" generics="T extends string">
  import { tablist } from '$lib/tablist';

  interface Props {
    options: { id: T; label: string }[];
    value: T;
    onchange: (id: T) => void;
  }
  let { options, value, onchange }: Props = $props();
</script>

<div {@attach tablist} role="tablist" class="flex gap-1.5">
  {#each options as opt (opt.id)}
    <button
      type="button"
      role="tab"
      aria-selected={value === opt.id}
      tabindex={value === opt.id ? 0 : -1}
      onclick={() => onchange(opt.id)}
      class="flex-1 text-xs font-medium px-3 py-1.5 rounded-sm border transition-colors {value === opt.id
        ? 'border-lerd-red/40 bg-lerd-red/10 text-lerd-red'
        : 'border-gray-200 dark:border-lerd-border text-gray-600 dark:text-gray-400 hover:border-lerd-red/30'}"
    >
      {opt.label}
    </button>
  {/each}
</div>
