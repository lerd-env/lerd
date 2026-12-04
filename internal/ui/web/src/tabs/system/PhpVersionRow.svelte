<script lang="ts">
  import type { Snippet } from 'svelte';
  import VersionRow from '$components/VersionRow.svelte';
  import SitesPopover from '$components/SitesPopover.svelte';
  import DefaultRadio from '$components/DefaultRadio.svelte';
  import { prereleaseStage } from '$stores/phpVersions';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    version: string;
    patch?: string;
    running: boolean;
    isDefault: boolean;
    updateAvailable?: boolean;
    prerelease?: boolean;
    sites?: string[];
    selected: boolean;
    onselect: () => void;
    defaultBusy?: boolean;
    onpickdefault?: () => void;
    // What acts on the version, drawn after its sites.
    controls?: Snippet;
  }
  let {
    version,
    patch,
    running,
    isDefault,
    updateAvailable = false,
    prerelease = false,
    sites = [],
    selected,
    onselect,
    defaultBusy = false,
    onpickdefault,
    controls
  }: Props = $props();

  // A prerelease build ("8.6.0beta2") is too wide to sit next to the stage
  // mark, so the row leaves it to the tooltip.
  const stage = $derived(prereleaseStage(patch ?? ''));
  const build = $derived(prerelease ? '' : patch || '');
  const tooltip = $derived(
    'PHP ' + (patch || version) + ' — ' + (running ? m.common_running() : m.common_stopped()) +
      (isDefault ? ' · ' + m.common_default() : '') +
      (updateAvailable ? ' · ' + m.system_php_baseUpdateHint() : '') +
      (prerelease ? ' · ' + stage : '')
  );
</script>

<VersionRow name={'PHP ' + version} version={build} title={tooltip} {selected} onclick={onselect}>
  {#snippet leading()}
    {#if onpickdefault}
      <DefaultRadio checked={isDefault} label={'PHP ' + version} disabled={defaultBusy} onpick={onpickdefault} />
    {/if}
    <span
      class="w-2 h-2 rounded-full shrink-0 {running ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-gray-600'}"
      role="img"
      aria-label={running ? m.common_running() : m.common_stopped()}
    ></span>
  {/snippet}
  {#snippet badges()}
    {#if isDefault}
      <span class="text-[10px] font-medium text-lerd-red bg-red-50 dark:bg-red-900/20 px-1.5 py-0.5 rounded-sm">{m.common_default()}</span>
    {/if}
    {#if prerelease}
      <span class="shrink-0 text-[9px] font-bold uppercase tracking-wide leading-none rounded px-1 py-0.5 text-amber-700 bg-amber-100 dark:text-amber-300 dark:bg-amber-400/15">
        {stage}
      </span>
    {/if}
    {#if updateAvailable}
      <svg class="w-3.5 h-3.5 shrink-0 text-yellow-600 dark:text-yellow-400" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-label={m.system_php_baseUpdate()}>
        <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M7 16V4m0 0L3 8m4-4l4 4m6 0v12m0 0l4-4m-4 4l-4-4" />
      </svg>
    {/if}
  {/snippet}
  {#snippet actions()}
    <SitesPopover domains={sites} />
    {@render controls?.()}
  {/snippet}
</VersionRow>
