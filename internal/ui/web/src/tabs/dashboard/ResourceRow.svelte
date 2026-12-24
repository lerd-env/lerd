<script lang="ts" module>
  export function shortName(n: string): string {
    return n.startsWith('lerd-') ? n.slice(5) : n;
  }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from '$components/Icon.svelte';
  import ServiceIcon from '$components/ServiceIcon.svelte';
  import WorkerIcon from '$components/WorkerIcon.svelte';
  import { formatBytes, type ContainerStat } from '$stores/stats';
  import { sites } from '$stores/sites';
  import { tooltip } from '$lib/tooltip';
  import { goToTab, type TabId } from '$stores/route';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    c: ContainerStat;
    /** False for a row that leads nowhere even when lerd could place it, like an orphan. */
    linked?: boolean;
    /** Shown on the name, for a row whose name needs explaining. */
    hint?: string;
    onnavigate?: () => void;
    trailing?: Snippet;
    /** Listed under a header naming its site, so a worker row names the worker instead. */
    underSite?: boolean;
  }
  let { c, linked = true, hint, onnavigate, trailing, underSite = false }: Props = $props();

  // The page that manages what a row is, or null for a row lerd cannot place.
  const LERD_PAGES: Record<string, string> = { nginx: 'nginx', watcher: 'watcher', dns: 'dns' };
  function rowTarget(c: ContainerStat): [TabId, string] | null {
    const name = shortName(c.name);
    const domain = c.site ? $sites.find((s) => s.name === c.site)?.domain : undefined;
    if (domain && (c.kind === 'worker' || c.kind === 'site_runtime')) return ['sites', domain];
    if (c.kind === 'service' || c.kind === 'orphaned') return ['services', name];
    if (c.kind === 'lerd') return ['system', LERD_PAGES[name] ?? 'lerd'];
    if (c.kind === 'vm') return ['system', 'runtime'];
    // A shared FPM container is lerd-php85-fpm and a native pool lerd-native-php85, both PHP 8.5.
    const fpm = /^php(\d)(\d+)-fpm$/.exec(name);
    const native = /^native-php(\d)(\d+)$/.exec(name);
    const php = (c.kind === 'site_runtime' && fpm) || (c.kind === 'native_php' && native);
    if (php) return ['system', `php-${php[1]}.${php[2]}`];
    return null;
  }
  const target = $derived(linked ? rowTarget(c) : null);

  // A worker's icon already says which worker it is, so its row names only the
  // site (and worktree) it runs for; the worker's name moves to the tooltip.
  const label = $derived.by(() => {
    if (!c.worker || !c.site) return shortName(c.name);
    const runsFor = [c.worktree, c.instance].filter(Boolean);
    if (underSite) return runsFor.length ? `${c.worker} (${runsFor.join(', ')})` : c.worker;
    return [c.site, ...runsFor].join('-');
  });

  // The row is a button, so its name has to carry the figures it holds too.
  const name = $derived(
    `${shortName(c.name)}, ${m.dashboard_resources_memory()} ${formatBytes(c.mem_bytes)}, ${m.dashboard_resources_cpu()} ${c.cpu_percent.toFixed(2)}%`
  );

  // The worker's tooltip hangs off the focusable row but points at its icon.
  let iconEl = $state<HTMLElement>();

  function open() {
    if (!target) return;
    goToTab(...target);
    onnavigate?.();
  }
</script>

<svelte:element
  this={target ? 'button' : 'div'}
  type={target ? 'button' : undefined}
  role={target ? 'button' : undefined}
  data-resource-row={shortName(c.name)}
  aria-label={target ? name : undefined}
  {@attach tooltip(() => c.worker && !underSite ? { label: c.worker, anchor: iconEl } : null)}
  onclick={target ? open : undefined}
  class="w-full flex items-center gap-2 px-3 py-1 text-xs text-left odd:bg-gray-50/50 dark:odd:bg-white/[0.015] hover:bg-gray-100 dark:hover:bg-white/[0.06] transition-colors {target ? 'cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-lerd-red/40' : ''}"
>
  <span data-resource-icon class="shrink-0 inline-flex gap-1" bind:this={iconEl}>
    {#if c.kind === 'service' || c.kind === 'orphaned'}
      <ServiceIcon name={shortName(c.name)} heading />
    {:else if c.kind === 'worker'}
      <WorkerIcon worker={c.worker ?? ''} framework={$sites.find((s) => s.name === c.site)?.framework} heading />
      {#if c.worktree}
        <span data-worktree class="shrink-0 inline-flex items-center justify-center w-5 h-5 rounded-md bg-gray-100 dark:bg-white/5 text-gray-500 dark:text-gray-400">
          <Icon name="branch" class="w-3 h-3" />
        </span>
      {/if}
    {:else}
      <!-- lerd's own units and the PHP runtimes ship no mark of their own -->
      <span class="shrink-0 inline-flex items-center justify-center w-5 h-5 rounded-md bg-gray-100 dark:bg-white/5 text-gray-500 dark:text-gray-400">
        <Icon name={c.kind === 'lerd' ? 'system' : c.kind === 'vm' ? 'monitor' : 'cube'} class="w-3 h-3" />
      </span>
    {/if}
  </span>
  <span class="flex-1 truncate text-gray-600 dark:text-gray-300" title={hint}>{label}</span>
  <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400 w-16 text-right">{formatBytes(c.mem_bytes)}</span>
  <span class="shrink-0 font-mono tabular-nums text-gray-500 dark:text-gray-400 w-14 text-right">{c.cpu_percent.toFixed(2)}%</span>
  {@render trailing?.()}
</svelte:element>
