<script lang="ts">
  import CardCloseButton from '$components/CardCloseButton.svelte';
  import ServiceCardShell from '$components/ServiceCardShell.svelte';
  import ServiceIcon from '$components/ServiceIcon.svelte';
  import Icon from '$components/Icon.svelte';
  import { tooltip } from '$lib/tooltip';
  import { apiFetch, decodeJSONResult } from '$lib/api';
  import { openSiteServiceAddModal } from '$stores/modals';
  import { presets, presetsLoaded, loadPresets, hasVariantChoice } from '$stores/presets';
  import { get } from 'svelte/store';
  import { notifyLocalFailure } from '$lib/notify';
  import { serviceLabel } from '$stores/services';
  import { confirmDownload } from '$stores/downloadConfirm';
  import { loadSites, suggestionWhy, type ServiceSuggestion } from '$stores/sites';
  import { machineStoppedByChoice } from '$stores/status';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    suggestion: ServiceSuggestion;
    domain: string;
  }
  let { suggestion, domain }: Props = $props();

  const name = $derived(suggestion.name);
  const why = $derived(suggestionWhy(suggestion));

  let busy = $state(false);

  // Either action changes the site; no site event follows a .lerd.yaml or
  // sites.yaml write, so the list is reloaded to redraw the overview.
  async function act(action: 'service:add' | 'service:dismiss') {
    // Another preset or version to choose from opens the picker first.
    if (action === 'service:add') {
      if (!get(presetsLoaded)) await loadPresets();
      // Without the list there is no telling whether a choice exists, so the
      // default is not added in its place.
      if (!get(presetsLoaded)) {
        notifyLocalFailure('site_service', m.sites_suggestedService_failed({ name: serviceLabel(name) }), m.common_requestFailed());
        return;
      }
      if (hasVariantChoice(get(presets), name)) {
        openSiteServiceAddModal({ domain, name });
        return;
      }
    }
    if (action === 'service:add' && !(await confirmDownload(serviceLabel(name), { service: name, action: 'add' }))) {
      return;
    }
    busy = true;
    try {
      const res = await apiFetch(
        `/api/sites/${encodeURIComponent(domain)}/${action}?name=${encodeURIComponent(name)}`,
        { method: 'POST' }
      );
      const out = await decodeJSONResult<{ ok?: boolean; error?: string }>(res);
      if (!out.ok) throw new Error(out.error || m.common_requestFailed());
      await loadSites();
    } catch (e) {
      notifyLocalFailure(
        'site_service',
        m.sites_suggestedService_failed({ name: serviceLabel(name) }),
        e instanceof Error ? e.message : String(e)
      );
    } finally {
      busy = false;
    }
  }
</script>

<ServiceCardShell compact suggested>
  <!-- Faded and grey until hovered, so a suggestion never reads as a service the
       site already has; the actions stay at full strength to read as clickable. -->
  <span
    class="flex min-w-0 flex-1 items-center gap-2.5 opacity-60 grayscale group-hover:opacity-100 group-hover:grayscale-0 transition"
    data-testid="suggested-identity"
    {@attach tooltip(() => why)}
  >
    <ServiceIcon {name} compact />
    <span class="min-w-0 flex-1">
      <span class="block text-xs font-semibold text-gray-800 dark:text-gray-100 truncate">{serviceLabel(name)}</span>
      <span class="block text-[10px] text-gray-500 dark:text-gray-400 truncate">
        {m.sites_suggestedService_status()}{#if suggestion.reason}: {suggestion.reason}{/if}
      </span>
    </span>
  </span>
  <!-- Adding installs a container, which needs the VM auto-stop holds down. -->
  {#if !$machineStoppedByChoice}
  <button
    type="button"
    disabled={busy}
    {@attach tooltip(() => m.sites_suggestedService_add({ name: serviceLabel(name) }))}
    aria-label={m.sites_suggestedService_add({ name: serviceLabel(name) })}
    onclick={() => act('service:add')}
    class="shrink-0 flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors disabled:opacity-50"
  >
    <Icon name={busy ? 'spinner' : 'plus'} class="w-3.5 h-3.5 {busy ? 'animate-spin' : ''}" />
  </button>
  {/if}
  <CardCloseButton
    label={m.sites_suggestedService_dismiss({ name: serviceLabel(name) })}
    disabled={busy}
    onclick={() => act('service:dismiss')}
  />
</ServiceCardShell>
