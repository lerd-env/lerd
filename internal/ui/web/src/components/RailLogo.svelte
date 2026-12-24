<script lang="ts">
  import BrandLogo from './BrandLogo.svelte';
  import { version } from '$stores/version';
  import { goToTab } from '$stores/route';
  import { m } from '../paraglide/messages.js';
  import { tooltip } from '$lib/tooltip';

  const label = $derived(
    $version.hasUpdate ? m.system_lerd_updateAvailable() : m.nav_dashboard()
  );
</script>

<button
  class="w-10 h-10 shrink-0 flex items-center justify-center relative rounded-xl transition-colors hover:bg-gray-100 dark:hover:bg-white/5"
  aria-label={label}
  {@attach tooltip(() => ({ label, placement: 'right' }))}
  onclick={() => goToTab('dashboard')}
>
  <BrandLogo class="w-7 h-7" />
  {#if $version.hasUpdate}
    <span
      class="absolute -top-0.5 -right-0.5 w-2.5 h-2.5 rounded-full bg-yellow-400 ring-2 ring-white dark:ring-lerd-card"
    ></span>
  {/if}
</button>
