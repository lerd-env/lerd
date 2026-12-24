<script lang="ts">
  import CardCloseButton from '$components/CardCloseButton.svelte';
  import ServiceCardShell from '$components/ServiceCardShell.svelte';
  import ServiceDashboardButton from '$components/ServiceDashboardButton.svelte';
  import ServiceIcon from '$components/ServiceIcon.svelte';
  import ServiceStatusDot from '$components/ServiceStatusDot.svelte';
  import Icon from '$components/Icon.svelte';
  import { tooltip } from '$lib/tooltip';
  import { apiFetch, decodeJSONResult } from '$lib/api';
  import { loadSites } from '$stores/sites';
  import { notifyLocalFailure } from '$lib/notify';
  import { services, serviceLabel } from '$stores/services';
  import { databaseAdminFor, openDatabaseAdmin } from '$stores/dashboard';
  import { goToTab } from '$stores/route';
  import { accessMode } from '$stores/accessMode';
  import { machineStoppedByChoice } from '$stores/status';
  import { openServiceInstallModal, openSiteServiceRemoveModal } from '$stores/modals';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    name: string;
    database?: string;
    domain?: string;
    // Listed in .lerd.yaml, so it can be removed. One the site only reaches
    // through its env file is offered into .lerd.yaml instead.
    declared?: boolean;
    // The site's name, which snapshots record and the snapshots list filters by.
    site?: string;
  }
  let { name, database = '', domain = '', declared = false, site = '' }: Props = $props();

  const svc = $derived($services.find((s) => s.name === name));
  const installed = $derived(Boolean(svc));
  const active = $derived(svc?.status === 'active');

  // For a database engine whose admin tool is installed, the card opens that
  // admin straight to this site's database instead of the tool's root.
  const dbAdmin = $derived.by(() => {
    void $services;
    if (!svc?.is_database || !database) return null;
    return databaseAdminFor(name);
  });

  // Snapshots live on the engine's Services page, which needs the same
  // authority to show them.
  const hasSnapshots = $derived(
    Boolean(svc?.is_database && database && site && $accessMode.localControl)
  );

  // A service listed in .lerd.yaml but absent from the installed set was never
  // installed. Offer to install it rather than routing to a Services tab entry
  // that isn't there.
  function open() {
    if (installed) goToTab('services', name);
    else if (!$machineStoppedByChoice) openServiceInstallModal(name);
  }

  let declaring = $state(false);

  // No site event follows a .lerd.yaml write, so the list is reloaded to redraw
  // the card as declared.
  async function declare() {
    declaring = true;
    try {
      const res = await apiFetch(
        `/api/sites/${encodeURIComponent(domain)}/service:declare?name=${encodeURIComponent(name)}`,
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
      declaring = false;
    }
  }

  const status = $derived(
    !installed
      ? m.services_notInstalled()
      : active
        ? m.common_running()
        : svc?.idle_suspended
          ? m.services_sleeping()
          : m.common_stopped()
  );
</script>

<ServiceCardShell compact>
  <button
    type="button"
    onclick={open}
    title={installed ? 'Open ' + serviceLabel(name) : m.services_install_tooltip({ name: serviceLabel(name) })}
    class="flex min-w-0 flex-1 items-center gap-2.5 text-left"
  >
    <ServiceIcon {name} compact />
    <span class="min-w-0 flex-1">
      <span class="block text-xs font-semibold text-gray-800 dark:text-gray-100 truncate">{serviceLabel(name)}</span>
      <span class="flex items-center gap-1 text-[10px] text-gray-500 dark:text-gray-400">
        {#if installed}
          <ServiceStatusDot {svc} size="xs" />
        {:else}
          <span class="w-1.5 h-1.5 rounded-full bg-amber-500"></span>
        {/if}
        {status}
      </span>
    </span>
  </button>
  {#if hasSnapshots}
    <button
      type="button"
      {@attach tooltip(() => m.snapshots_title())}
      aria-label={m.snapshots_title()}
      onclick={() => goToTab('services', `${name}/snapshots/${encodeURIComponent(site)}`)}
      class="shrink-0 flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
    >
      <Icon name="camera" class="w-3.5 h-3.5" />
    </button>
  {/if}
  {#if dbAdmin}
    <button
      type="button"
      {@attach tooltip(() => m.databases_openIn({ name: serviceLabel(dbAdmin.name) }))}
      aria-label={m.databases_openIn({ name: serviceLabel(dbAdmin.name) })}
      onclick={() => openDatabaseAdmin(name, database)}
      class="shrink-0 flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
    >
      <Icon name="database" class="w-3.5 h-3.5" />
    </button>
  {:else if installed}
    <ServiceDashboardButton {name} />
  {:else if !$machineStoppedByChoice}
    <button
      type="button"
      onclick={() => openServiceInstallModal(name)}
      {@attach tooltip(() => m.services_install_tooltip({ name: serviceLabel(name) }))}
      aria-label={m.services_install_tooltip({ name: serviceLabel(name) })}
      class="shrink-0 flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors"
    >
      <Icon name="plus" class="w-3.5 h-3.5" />
    </button>
  {/if}
  {#if installed && domain && !declared}
    <button
      type="button"
      disabled={declaring}
      onclick={declare}
      {@attach tooltip(() => m.sites_declareService_tooltip({ name: serviceLabel(name) }))}
      aria-label={m.sites_declareService_tooltip({ name: serviceLabel(name) })}
      class="shrink-0 flex items-center justify-center w-7 h-7 rounded-md text-gray-500 dark:text-gray-400 hover:text-lerd-red hover:bg-gray-100 dark:hover:bg-white/5 transition-colors disabled:opacity-50"
    >
      <Icon name={declaring ? 'spinner' : 'plus'} class="w-3.5 h-3.5 {declaring ? 'animate-spin' : ''}" />
    </button>
  {/if}
  {#if declared}
    <CardCloseButton
      label={m.sites_removeService_tooltip({ name: serviceLabel(name) })}
      onclick={() => openSiteServiceRemoveModal({ domain, name })}
    />
  {/if}
</ServiceCardShell>
