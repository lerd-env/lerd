<script lang="ts">
  import { onMount } from 'svelte';
  import SettingsPage from '$components/SettingsPage.svelte';
  import SettingsList from '$components/SettingsList.svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import Toggle from '$components/Toggle.svelte';
  import DetailPanel from '$components/DetailPanel.svelte';
  import DetailHeader from '$components/DetailHeader.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import {
    notifyPrefs,
    setNotifyPref,
    setNotifyMaster,
    enableNotifications,
    forgetCurrentBrowser,
    permissionState,
    autoSubscribeDisabled,
    detectBrowserFamily,
    notifyDelivery,
    notifyNativeKinds,
    ALL_KINDS,
    notifyLocalFailure,
    type NotifyKind
  } from '$lib/notify';
  import { apiFetch } from '$lib/api';
  import { managedPlugins, loadManagedPlugins, setPluginNotifications } from '$stores/plugins';
  import { m } from '../../paraglide/messages.js';

  interface Device {
    endpoint: string;
    ua: string;
    added_at: number;
    enabled: boolean;
    enabled_kinds?: string[];
  }

  let devices = $state<Device[]>([]);
  let testing = $state(false);
  let testSent = $state(false);
  let recheckAttempted = $state(false);
  let toggling = $state(false);
  let deliveryTarget = $state<'browser' | 'native'>('browser');
  let nativeSupported = $state(false);
  let nativeKinds = $state<Record<string, boolean>>({});

  const browserFamily = $derived(
    typeof navigator !== 'undefined' ? detectBrowserFamily(navigator.userAgent) : 'other'
  );
  const pageOrigin = $derived(typeof location !== 'undefined' ? location.origin : '');
  const effectiveEnabled = $derived(
    $permissionState === 'granted' && !$autoSubscribeDisabled && $notifyPrefs.enabled
  );
  // Native delivery has no browser permission to gate on; the daemon fires
  // regardless, so the test button is always available in native mode.
  const canTest = $derived(deliveryTarget === 'native' ? true : effectiveEnabled);

  async function loadDevices() {
    try {
      const r = await apiFetch('/api/push/devices');
      if (r.ok) devices = (await r.json()) as Device[];
    } catch {
      devices = [];
    }
  }

  async function loadDelivery() {
    try {
      const r = await apiFetch('/api/notifications/target');
      if (r.ok) {
        const d = (await r.json()) as {
          target: string;
          native_supported: boolean;
          kinds: Record<string, boolean>;
        };
        deliveryTarget = d.target === 'native' ? 'native' : 'browser';
        nativeSupported = !!d.native_supported;
        nativeKinds = d.kinds ?? {};
        notifyDelivery.set(deliveryTarget);
        notifyNativeKinds.set(nativeKinds);
      }
    } catch {
      /* keep browser default */
    }
  }

  async function setNativeKind(kind: string, enabled: boolean) {
    const prev = nativeKinds[kind];
    nativeKinds = { ...nativeKinds, [kind]: enabled };
    try {
      const r = await apiFetch('/api/notifications/kinds', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ kind, enabled })
      });
      if (r.ok) {
        const d = (await r.json()) as { kinds: Record<string, boolean> };
        nativeKinds = d.kinds ?? nativeKinds;
      } else {
        nativeKinds = { ...nativeKinds, [kind]: prev };
      }
    } catch {
      nativeKinds = { ...nativeKinds, [kind]: prev };
    }
    notifyNativeKinds.set(nativeKinds);
  }

  async function setDelivery(target: 'browser' | 'native') {
    if (target === deliveryTarget) return;
    if (target === 'native' && !nativeSupported) return;
    const prev = deliveryTarget;
    deliveryTarget = target;
    notifyDelivery.set(target);
    try {
      const r = await apiFetch('/api/notifications/target', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ target })
      });
      if (!r.ok) {
        deliveryTarget = prev;
        notifyDelivery.set(prev);
      }
    } catch {
      deliveryTarget = prev;
      notifyDelivery.set(prev);
    }
  }

  async function toggleMaster() {
    if (toggling) return;
    toggling = true;
    try {
      if ($permissionState === 'default') {
        await enableNotifications();
        await loadDevices();
        return;
      }
      if ($permissionState === 'granted' && $autoSubscribeDisabled) {
        await enableNotifications();
        await loadDevices();
        if (!$notifyPrefs.enabled) setNotifyMaster(true);
        return;
      }
      setNotifyMaster(!$notifyPrefs.enabled);
    } finally {
      toggling = false;
    }
  }

  async function recheckPermission() {
    recheckAttempted = true;
    await enableNotifications();
  }

  async function forget(endpoint: string) {
    // Browser-side unsubscribe first so we don't race against initNotify
    // re-registering the same endpoint between the server delete and the
    // flag flip. forgetCurrentBrowser is a no-op for foreign endpoints.
    await forgetCurrentBrowser(endpoint);
    await apiFetch('/api/push/unsubscribe', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint })
    });
    await loadDevices();
  }

  async function sendTest() {
    testing = true;
    try {
      await apiFetch('/api/push/test', { method: 'POST' });
      testSent = true;
      setTimeout(() => (testSent = false), 2000);
    } finally {
      testing = false;
    }
  }

  function uaShort(ua: string): string {
    if (!ua) return 'Unknown browser';
    const match = ua.match(/(Edg|OPR|Brave|Chrome|Firefox|Safari)\/(\d+)/);
    if (match) return match[1] + ' ' + match[2];
    return ua.slice(0, 32);
  }

  function whenShort(unix: number): string {
    if (!unix) return '';
    const d = new Date(unix * 1000);
    return d.toLocaleDateString() + ' ' + d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }

  // Each plugin that sends notifications has its own switch under Plugin
  // messages, so one that is too loud is silenced without the rest.
  async function switchPlugin(name: string, allowed: boolean) {
    const err = await setPluginNotifications(name, allowed).catch((e) => String(e));
    if (err) notifyLocalFailure('plugin_notifications', m.system_plugins_notifications(), err);
  }
  const notifyingPlugins = $derived($managedPlugins.filter((p) => p.notifications && p.notifications !== 'none'));

  const kindLabel: Record<NotifyKind, string> = {
    mail: m.notify_settings_category_mail(),
    message: m.notify_settings_category_message(),
    worker_failed: m.notify_settings_category_worker_failed(),
    plugin_failed: m.notify_settings_category_plugin_failed(),
    plugin_message: m.notify_settings_category_plugin_message(),
    job_failed: m.notify_settings_category_job_failed(),
    op_done: m.notify_settings_category_op_done(),
    snapshot: m.notify_settings_category_snapshot(),
    update_available: m.notify_settings_category_update_available(),
    nplusone: m.notify_settings_category_nplusone(),
    slow_route: m.notify_settings_category_slow_route(),
    dump: m.notify_settings_category_dump()
  };
  const kindHint: Record<NotifyKind, string> = {
    mail: m.notify_settings_category_mail_hint(),
    message: m.notify_settings_category_message_hint(),
    worker_failed: m.notify_settings_category_worker_failed_hint(),
    plugin_failed: m.notify_settings_category_plugin_failed_hint(),
    plugin_message: m.notify_settings_category_plugin_message_hint(),
    job_failed: m.notify_settings_category_job_failed_hint(),
    op_done: m.notify_settings_category_op_done_hint(),
    snapshot: m.notify_settings_category_snapshot_hint(),
    update_available: m.notify_settings_category_update_available_hint(),
    nplusone: m.notify_settings_category_nplusone_hint(),
    slow_route: m.notify_settings_category_slow_route_hint(),
    dump: m.notify_settings_category_dump_hint()
  };

  onMount(() => { void loadManagedPlugins(); });
  onMount(() => {
    loadDevices();
    loadDelivery();
  });
</script>

{#snippet trailing()}
  <div class="flex items-center gap-2">
    {#if deliveryTarget === 'native'}
      <StatusPill tone="ok" label={m.notify_settings_delivery_native()} />
    {:else}
      {#if $permissionState === 'denied'}
        <StatusPill tone="error" label={m.common_disabled()} />
      {:else if effectiveEnabled}
        <StatusPill tone="ok" label={m.common_enabled()} />
      {:else}
        <StatusPill tone="muted" label={m.common_disabled()} />
      {/if}
      {#if $permissionState !== 'denied'}
        <DetailButton
          tone={effectiveEnabled ? 'secondary' : 'success'}
          disabled={toggling}
          loading={toggling}
          onclick={toggleMaster}
        >
          {effectiveEnabled ? m.common_disable() : m.common_enable()}
        </DetailButton>
      {/if}
    {/if}
  </div>
{/snippet}

<DetailPanel>
  <DetailHeader title={m.notify_settings_title()} {trailing} />

  <SettingsPage>
    <SettingsList>
      {#if nativeSupported}
        <SettingRow
          title={m.notify_settings_delivery_label()}
          description={deliveryTarget === 'native'
            ? m.notify_settings_delivery_native_hint()
            : m.notify_settings_delivery_browser_hint()}
        >
          {#snippet control()}
            <div class="flex rounded-md border border-gray-200 dark:border-lerd-border overflow-hidden text-xs">
              <button
                class="px-3 py-1.5 font-medium transition-colors {deliveryTarget === 'browser'
                  ? 'bg-gray-200 dark:bg-white/10 text-gray-900 dark:text-white'
                  : 'text-gray-500 dark:text-gray-400 hover:bg-gray-100 dark:hover:bg-white/5'}"
                onclick={() => setDelivery('browser')}
              >
                {m.notify_settings_delivery_browser()}
              </button>
              <button
                class="px-3 py-1.5 font-medium transition-colors {deliveryTarget === 'native'
                  ? 'bg-gray-200 dark:bg-white/10 text-gray-900 dark:text-white'
                  : 'text-gray-500 dark:text-gray-400 hover:bg-gray-100 dark:hover:bg-white/5'}"
                onclick={() => setDelivery('native')}
              >
                {m.notify_settings_delivery_native()}
              </button>
            </div>
          {/snippet}
        </SettingRow>
      {/if}
      <div class="px-4 py-3">
        <button
          onclick={sendTest}
          disabled={testing || !canTest}
          class="text-xs font-medium border border-gray-200 dark:border-lerd-border hover:border-gray-300 dark:hover:border-lerd-muted rounded-sm px-3 py-1.5 transition-colors disabled:opacity-50"
        >
          {testSent ? m.notify_settings_test_sent() : m.notify_settings_test()}
        </button>
      </div>
    </SettingsList>

    {#if deliveryTarget === 'browser' && $permissionState === 'default'}
      <div class="rounded-md border border-sky-300 dark:border-sky-500/40 bg-sky-50 dark:bg-sky-900/20 p-3 text-xs text-sky-900 dark:text-sky-200">
        {m.notify_banner_subtitle()}
      </div>
    {:else if deliveryTarget === 'browser' && $permissionState === 'denied'}
      <div class="rounded-md border border-red-300 dark:border-red-500/40 bg-red-50 dark:bg-red-900/20 p-3 text-xs text-red-900 dark:text-red-200">
        <p class="font-medium mb-1">{m.notify_settings_denied_title()}</p>
        <p class="mb-2">{m.notify_settings_denied_body()}</p>
        {#if pageOrigin}
          <p class="mb-2 font-mono text-[11px] break-all">
            {m.notify_settings_denied_origin({ origin: pageOrigin })}
          </p>
        {/if}
        <p class="mb-3">
          {#if browserFamily === 'chromium'}
            {m.notify_settings_denied_chromium()}
          {:else if browserFamily === 'firefox'}
            {m.notify_settings_denied_firefox()}
          {:else if browserFamily === 'safari'}
            {m.notify_settings_denied_safari()}
          {:else}
            {m.notify_settings_denied_generic()}
          {/if}
        </p>
        <button
          onclick={recheckPermission}
          class="inline-flex items-center text-xs font-medium bg-red-600 hover:bg-red-700 text-white rounded-sm px-3 py-1.5 transition-colors"
        >{m.notify_settings_denied_recheck()}</button>
        {#if recheckAttempted}
          <p class="mt-2 text-[11px]">{m.notify_settings_denied_still_blocked()}</p>
        {/if}
      </div>
    {:else if deliveryTarget === 'browser' && $permissionState === 'granted' && $autoSubscribeDisabled}
      <div class="rounded-md border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-900/20 p-3 text-xs text-amber-900 dark:text-amber-200">
        <p class="font-medium mb-1">{m.notify_settings_unsubscribed_title()}</p>
        <p>{m.notify_settings_unsubscribed_body()}</p>
      </div>
    {/if}

    {#if deliveryTarget === 'native'}
      <SettingsList>
        {#each ALL_KINDS as kind (kind)}
          <SettingRow title={kindLabel[kind]} description={kindHint[kind]}>
            {#snippet control()}<Toggle
              on={nativeKinds[kind] ?? false}
              onclick={() => setNativeKind(kind, !(nativeKinds[kind] ?? false))}
              tone="accent"
            />{/snippet}
          </SettingRow>
          {#if kind === 'plugin_message'}{@render pluginRows()}{/if}
        {/each}
      </SettingsList>
    {:else}
      <SettingsList>
        {#each ALL_KINDS as kind (kind)}
          <SettingRow title={kindLabel[kind]} description={kindHint[kind]}>
            {#snippet control()}<Toggle
              on={$notifyPrefs.kinds[kind] && $notifyPrefs.enabled}
              disabled={!$notifyPrefs.enabled}
              onclick={() => setNotifyPref(kind, !$notifyPrefs.kinds[kind])}
              tone="accent"
            />{/snippet}
          </SettingRow>
          {#if kind === 'plugin_message'}{@render pluginRows()}{/if}
        {/each}
      </SettingsList>
    {/if}


    {#if deliveryTarget === 'browser'}
      <h3 class="text-sm font-medium text-gray-900 dark:text-white pt-5">
        {m.notify_settings_devices_title()}
      </h3>

      {#if devices.length === 0}
        <p class="text-xs text-gray-500 dark:text-gray-400">
          {m.notify_settings_devices_none()}
        </p>
      {:else}
        <SettingsList>
          {#each devices as d (d.endpoint)}
            <div class="flex items-center justify-between gap-3 px-4 py-2.5">
              <div class="min-w-0">
                <p class="text-xs text-gray-900 dark:text-white truncate">{uaShort(d.ua)}</p>
                <p class="text-[10px] text-gray-500 dark:text-gray-400">{whenShort(d.added_at)}</p>
              </div>
              <button
                onclick={() => forget(d.endpoint)}
                class="text-[11px] text-gray-500 hover:text-red-600 dark:text-gray-400 dark:hover:text-red-400 transition-colors"
              >{m.notify_settings_devices_forget()}</button>
            </div>
          {/each}
        </SettingsList>
      {/if}
    {/if}
  </SettingsPage>
</DetailPanel>

{#snippet pluginRows()}
  {#each notifyingPlugins as p (p.name)}
    <div class="flex items-center justify-between gap-4 py-2 pl-8 pr-4">
      <p class="text-xs text-gray-700 dark:text-gray-300 truncate">{p.name}</p>
      <Toggle on={p.notifications === 'allowed'} title={p.name} onclick={() => switchPlugin(p.name, p.notifications !== 'allowed')} tone="accent" />
    </div>
  {/each}
{/snippet}
