<script lang="ts">
  // The live tail and the error of a runtime switch, shared by the PHP and
  // container runtime pickers' confirm dialogs.
  interface Props {
    progress: string[];
    error: string;
  }
  let { progress, error }: Props = $props();
</script>

{#if progress.length > 0}
  <pre class="mt-3 max-h-40 overflow-y-auto rounded-lg bg-gray-50 dark:bg-white/5 p-2 text-[11px] leading-relaxed text-gray-600 dark:text-gray-400 whitespace-pre-wrap">{progress.join('\n')}</pre>
{/if}
{#if error}
  <p class="mt-2 text-sm text-red-600 dark:text-red-400">{error}</p>
{/if}
