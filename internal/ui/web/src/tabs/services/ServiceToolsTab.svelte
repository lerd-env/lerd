<script lang="ts">
  import Toggle from '$components/Toggle.svelte';
  import { setServiceShim, type Service } from '$stores/services';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    svc: Service;
  }
  let { svc }: Props = $props();

  const shims = $derived(svc.client_shims ?? []);

  let pending = $state<Record<string, boolean>>({});
  let errors = $state<Record<string, string>>({});

  async function toggle(tool: string, enabled: boolean) {
    pending = { ...pending, [tool]: true };
    errors = { ...errors, [tool]: '' };
    const res = await setServiceShim(svc.name, { tool, enabled });
    pending = { ...pending, [tool]: false };
    // A toggle that could not be carried out says why, rather than springing
    // back with nothing to explain it.
    if (!res.ok) errors = { ...errors, [tool]: res.error || m.common_failed() };
  }
</script>

<div class="p-3 sm:p-5 space-y-3 overflow-y-auto">
  <p class="text-[11px] text-gray-500 dark:text-gray-400">{m.services_tools_hint()}</p>

  {#if shims.length === 0}
    <p class="text-xs text-gray-400">{m.services_tools_none()}</p>
  {:else}
    <div class="flex flex-wrap gap-3">
      {#each shims as shim (shim.tool)}
        {const managedElsewhere = $derived(Boolean(shim.owner && shim.owner !== svc.name))}
        <div
          class="rounded-xl border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card px-4 py-3 min-w-[150px] flex flex-col gap-2"
        >
          <div class="min-w-0">
            <code class="block text-sm font-mono font-semibold text-gray-800 dark:text-gray-100 leading-tight truncate">{shim.tool}</code>
            {#if managedElsewhere}
              <p class="text-[10px] text-gray-500 dark:text-gray-400 mt-0.5">{m.services_tools_providedBy({ service: shim.owner ?? '' })}</p>
            {:else if shim.host_has}
              <p class="text-[10px] text-amber-600 dark:text-amber-400 mt-0.5">{m.services_tools_shadow()}</p>
            {/if}
          </div>
          <div class="flex justify-end">
            <Toggle
              on={shim.enabled}
              tone={shim.host_has ? 'amber' : 'emerald'}
              loading={pending[shim.tool]}
              failing={Boolean(errors[shim.tool])}
              disabled={managedElsewhere}
              title={managedElsewhere ? m.services_tools_providedBy({ service: shim.owner ?? '' }) : shim.tool}
              onclick={() => toggle(shim.tool, !shim.enabled)}
            />
          </div>
          {#if errors[shim.tool]}
            <p
              class="text-[10px] font-medium text-red-500 dark:text-red-400 break-words max-w-[220px]"
              role="status"
              aria-live="polite"
            >
              {errors[shim.tool]}
            </p>
          {/if}
        </div>
      {/each}
    </div>
  {/if}
</div>
