<script lang="ts">
  import SiteHeader from './SiteHeader.svelte';
  import type { Site } from '$stores/sites';

  interface Props {
    site: Site;
    withTabs?: boolean;
    activeWorktreeBranch?: string;
    instance?: string;
    onInstanceChange?: (name: string) => void;
  }
  let { site, withTabs = true, activeWorktreeBranch = '', instance = '', onInstanceChange }: Props = $props();
</script>

{#snippet tabs()}
  <button type="button">Overview</button>
  <button type="button">Env</button>
{/snippet}

<SiteHeader {site} {activeWorktreeBranch} {instance} {onInstanceChange} tabs={withTabs ? tabs : undefined} />
