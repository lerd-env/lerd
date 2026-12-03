<script lang="ts">
  import BuildLog from '$components/BuildLog.svelte';
  import type { SiteBuild } from '$lib/siteBuild';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    build: SiteBuild;
  }
  let { build }: Props = $props();

  const title = $derived(
    build.state === 'failed'
      ? m.sites_build_failed()
      : build.state === 'building'
        ? build.built
          ? m.sites_build_rebuilding()
          : m.sites_build_compiling()
        : m.sites_build_lastBuild()
  );
</script>

<div class="flex-1 min-h-0 flex flex-col p-4 gap-2.5" data-testid="site-build">
  <h3 class="text-[11px] font-semibold uppercase tracking-wider {build.state === 'failed' ? 'text-red-500' : 'text-gray-500 dark:text-gray-400'}">
    {title}
  </h3>
  <div class="flex-1 min-h-0 [&>div]:max-h-none [&>div]:h-full">
    <BuildLog logs={build.lines} />
  </div>
</div>
