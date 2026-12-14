<script lang="ts">
  import Toggle from '$components/Toggle.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import Icon from '$components/Icon.svelte';
  import BuildLog from '$components/BuildLog.svelte';
  import type { SiteAction } from '$lib/siteAction.svelte';
  import type { Site } from '$stores/sites';
  import { addInstance, removeInstance } from '$stores/domains';
  import { accessMode } from '$stores/accessMode';
  import { m } from '../paraglide/messages.js';

  // Instances are an advanced way to serve a site, so they sit behind a toggle
  // that stays on while the site has any. Without full control they only list.
  interface Props {
    site: Site;
    action: SiteAction;
    focus?: boolean;
  }
  let { site, action, focus = false }: Props = $props();

  const instances = $derived(site.instances ?? []);
  let opened = $state(false);
  const on = $derived(opened || focus || instances.length > 0);

  let name = $state('');
  let database = $state('');

  function flip() {
    if (instances.length > 0) {
      action.error = m.domains_instances_removeFirst();
      return;
    }
    opened = !on;
  }

  // The add's setup and migration lines, kept after a failure or a warning,
  // such as a failed migration, which keeps the instance, to read why.
  let logs = $state<string[]>([]);

  async function add() {
    const n = name.trim().toLowerCase();
    if (!n) return;
    logs = [];
    let warned = false;
    await action.run(async () => {
      const r = await addInstance(site, n, database.trim(), (line) => (logs = [...logs, line]));
      warned = (r.warnings?.length ?? 0) > 0;
      return r;
    }, m.domains_instances_flash_added());
    if (!action.error) {
      name = '';
      database = '';
      if (!warned) logs = [];
    }
  }

  function focusOnMount(el: HTMLInputElement) {
    if (focus) el.focus();
  }

  const input =
    'text-sm font-mono bg-transparent border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1.5 text-gray-700 dark:text-gray-300 placeholder-gray-400 dark:placeholder-gray-600 focus:outline-hidden focus:border-lerd-red/50 min-w-0';
</script>

{#if $accessMode.localControl || instances.length > 0}
  <div class="px-5 py-3 border-t border-gray-100 dark:border-lerd-border">
    <div class="flex items-start gap-3">
      <div class="flex-1 min-w-0">
        <p class="text-sm text-gray-700 dark:text-gray-200">{m.domains_instances_title()}</p>
        <p class="text-xs text-gray-500 dark:text-gray-400">{m.domains_instances_hint()}</p>
      </div>
      {#if $accessMode.localControl}
        <span class="pt-1"><Toggle {on} title={m.domains_instances_title()} onclick={flip} /></span>
      {/if}
    </div>

    {#if on}
      {#if instances.length}
        <ul class="mt-3 space-y-1.5">
          {#each instances as inst (inst.name)}
            <li class="flex items-center gap-3">
              <span class="w-16 shrink-0 text-sm font-medium text-gray-800 dark:text-gray-100 truncate">{inst.name}</span>
              <span class="flex-1 min-w-0 text-sm font-mono text-gray-500 dark:text-gray-400 truncate">{inst.domain}</span>
              {#if inst.database}
                <span class="shrink-0 text-xs font-mono text-gray-500 dark:text-gray-400">{inst.database}</span>
              {/if}
              {#if $accessMode.localControl}
                <button
                  type="button"
                  onclick={() => action.run(() => removeInstance(site, inst.name), m.domains_instances_flash_removed())}
                  disabled={action.loading}
                  class="shrink-0 text-gray-400 hover:text-red-500 transition-colors disabled:opacity-50"
                  title={m.common_remove()}
                  aria-label="{m.common_remove()} {inst.name}"
                >
                  <Icon name="trash" class="w-3.5 h-3.5" />
                </button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
      {#if $accessMode.localControl}
        <div class="mt-3 flex items-center gap-2">
          <input
            type="text"
            bind:value={name}
            use:focusOnMount
            placeholder={m.domains_instances_name()}
            aria-label={m.domains_instances_name()}
            onkeydown={(e) => e.key === 'Enter' && add()}
            disabled={action.loading}
            class="w-28 {input}"
          />
          <input
            type="text"
            bind:value={database}
            placeholder={m.domains_instances_database()}
            aria-label={m.domains_instances_database()}
            onkeydown={(e) => e.key === 'Enter' && add()}
            disabled={action.loading}
            class="flex-1 {input}"
          />
          <DetailButton tone="primary" onclick={add} disabled={action.loading || !name.trim()}>{m.domains_instances_add()}</DetailButton>
        </div>
      {/if}
      {#if logs.length > 0}<div class="mt-3"><BuildLog {logs} /></div>{/if}
    {/if}
  </div>
{/if}
