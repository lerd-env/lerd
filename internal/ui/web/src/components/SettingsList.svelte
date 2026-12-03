<script lang="ts">
  import type { Snippet } from 'svelte';

  // A card of SettingRows split by dividers.
  let { children }: { children: Snippet } = $props();
</script>

<div class="rounded-xl border border-gray-100 dark:border-lerd-border bg-white dark:bg-lerd-card divide-y divide-gray-100 dark:divide-lerd-border">
  {@render children()}
</div>
