<script lang="ts">
  import type { Snippet } from 'svelte';

  // The scrolling body of a settings page, padded the same on every page.
  let { children }: { children: Snippet } = $props();
</script>

<div class="flex-1 min-h-0 overflow-y-auto p-3 sm:p-5 @container">
  <div class="space-y-3">
    {@render children()}
  </div>
</div>
