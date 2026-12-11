<script lang="ts">
  import { routeRest } from '$stores/route';
  import { sites, siteOfDomain } from '$stores/sites';
  import SiteDetail from './sites/SiteDetail.svelte';
  import SitesDashboard from './sites/SitesDashboard.svelte';

  // routeRest may be "<domain>" or "<domain>/<subtab>" (e.g. dump notification
  // deep-links into the per-site dumps view). The sub-tab is handled inside
  // SiteDetail, as is the worktree when the domain is one's.
  const parts = $derived($routeRest.split('/'));
  const selected = $derived(parts[0] ?? '');
  const site = $derived(siteOfDomain($sites, selected));
</script>

{#if site}
  {#key site.domain}
    <SiteDetail {site} />
  {/key}
{:else}
  <SitesDashboard />
{/if}
