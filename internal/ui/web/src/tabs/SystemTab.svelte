<script lang="ts">
  import ListPanel from '$components/ListPanel.svelte';
  import ActionButton from '$components/ActionButton.svelte';
  import Icon from '$components/Icon.svelte';
  import ListRow from '$components/ListRow.svelte';
  import ListGroupHeader from '$components/ListGroupHeader.svelte';
  import StatusDot from '$components/StatusDot.svelte';
  import LoadingRow from '$components/LoadingRow.svelte';
  import { routeRest, goToTab } from '$stores/route';
  import { status, statusLoaded, lerdStatusColor, allCoreRunning } from '$stores/status';
  import { phpVersions } from '$stores/phpVersions';
  import { nodeVersions, nodeVersionStatuses } from '$stores/nodeVersions';
  import { sitesByNode } from '$stores/sites';
  import { version } from '$stores/version';
  import { accessMode } from '$stores/accessMode';
  import { lerdStart, lerdStop, lerdStarting, lerdStopping } from '$stores/lerdLifecycle';
  import { workerExecMode, workerModeApplies, loadWorkerMode } from '$stores/workerMode';
  import { phpRuntime, phpRuntimeApplies, loadPHPRuntime } from '$stores/phpRuntime';
  import { autoSnapshot, loadAutoSnapshot } from '$stores/autoSnapshot';
  import { runtimes } from '$stores/runtimes';
  import { status as dumpsStatusValue, refreshStatus as refreshDumpsStatus } from '$stores/dumps';
  import { notifyPrefs, permissionState, autoSubscribeDisabled, notifyDelivery } from '$lib/notify';
  import { onMount } from 'svelte';
  import { m } from '../paraglide/messages.js';

  onMount(() => {
    loadWorkerMode();
    loadPHPRuntime();
    void refreshDumpsStatus();
    void loadAutoSnapshot();
  });

  const selected = $derived($routeRest || 'lerd');
  // Native delivery is on whenever the sink is native; browser delivery needs a
  // granted permission and an active subscription.
  const notifyEffectiveOn = $derived(
    $notifyDelivery === 'native' ||
      ($permissionState === 'granted' && !$autoSubscribeDisabled && $notifyPrefs.enabled)
  );

  function select(id: string) {
    goToTab('system', id);
  }
</script>

{#snippet actions()}
  {#if $accessMode.localControl && !$allCoreRunning}
    <ActionButton
      title={m.system_startLerd()}
      tone="success"
      onclick={lerdStart}
      disabled={$lerdStarting || $lerdStopping}
      loading={$lerdStarting}
    >
      <Icon name="play" class="w-3.5 h-3.5" />
    </ActionButton>
  {/if}
  {#if $accessMode.localControl}
    <ActionButton
      title={m.system_stopLerd()}
      onclick={lerdStop}
      disabled={$lerdStarting || $lerdStopping}
      loading={$lerdStopping}
    >
      <Icon name="power" class="w-3.5 h-3.5" />
    </ActionButton>
  {/if}
{/snippet}

<ListPanel title={m.system_title()} {actions}>
  {#if !$statusLoaded}
    <LoadingRow />
  {:else}
    <ListGroupHeader label={m.system_group_general()} divider={false} />
    {#snippet lerdLeading()}<StatusDot color={$lerdStatusColor} />{/snippet}
    {#snippet lerdTrailing()}
      {#if $version.hasUpdate}
        <span class="ml-auto text-xs font-medium text-yellow-600 dark:text-yellow-400">{m.system_lerd_updateTag()}</span>
      {/if}
    {/snippet}
    <ListRow active={selected === 'lerd'} onclick={() => select('lerd')} leading={lerdLeading} trailing={lerdTrailing}>
      {m.system_lerd()}
    </ListRow>
    {#snippet notifyDot()}<StatusDot color={notifyEffectiveOn ? 'green' : 'red'} />{/snippet}
    <ListRow active={selected === 'notifications'} onclick={() => select('notifications')} leading={notifyDot}>
      {m.notify_settings_title()}
    </ListRow>
    {#snippet snapshotsDot()}<StatusDot color={$autoSnapshot.enabled ? 'green' : 'gray'} />{/snippet}
    <ListRow active={selected === 'snapshots'} onclick={() => select('snapshots')} leading={snapshotsDot}>
      {m.snapshots_title()}
    </ListRow>
    <ListGroupHeader label={m.system_group_runtimes()} divider={true} />
    {#if $phpVersions.length > 0}
      {const phpSelected = $derived(selected === 'php' || selected.startsWith('php-'))}
      {const anyFpmRunning = $derived($status.php_fpms.some((f) => f.running))}
      {#snippet phpLeading()}<StatusDot color={anyFpmRunning ? 'green' : 'gray'} />{/snippet}
      {#snippet phpTrailing()}
        {#if $status.php_fpms.some((f) => f.update_available)}
          <span class="ml-auto text-xs font-medium text-yellow-600 dark:text-yellow-400">{m.system_lerd_updateTag()}</span>
        {/if}
        <span class="text-[10px] font-medium tabular-nums shrink-0 {phpSelected ? 'text-lerd-red/70' : 'text-gray-400 dark:text-gray-600'}">{$phpVersions.length}</span>
      {/snippet}
      <ListRow active={phpSelected} onclick={() => select('php')} leading={phpLeading} trailing={phpTrailing}>PHP</ListRow>
    {/if}
    {#snippet nodeLeading()}<StatusDot color={$status.using_system_bun ? 'amber' : $status.node_managed_by_lerd ? 'green' : 'blue'} />{/snippet}
    {#snippet nodeTrailing()}
      {#if $status.using_system_bun}
        <span class="text-[10px] font-medium shrink-0 text-amber-600 dark:text-amber-400">🥟 {$status.bun_version}</span>
      {:else}
        {#if $nodeVersionStatuses.some((s) => s.update_available)}
          <span class="ml-auto text-xs font-medium text-yellow-600 dark:text-yellow-400">{m.system_lerd_updateTag()}</span>
        {/if}
        <span class="text-[10px] font-medium tabular-nums shrink-0 {selected === 'node' ? 'text-lerd-red/70' : 'text-gray-400 dark:text-gray-600'}">{$nodeVersions.length}</span>
      {/if}
    {/snippet}
    <ListRow active={selected === 'node'} onclick={() => select('node')} leading={nodeLeading} trailing={nodeTrailing}>
      {$status.using_system_bun ? m.dashboard_health_jsRuntime() : m.system_nodeJs()}
    </ListRow>
    {#each $runtimes as rt (rt.tool)}
      {#snippet rtDot()}<StatusDot color={rt.installed ? 'green' : 'gray'} />{/snippet}
      <ListRow active={selected === 'runtimes/' + rt.tool} onclick={() => select('runtimes/' + rt.tool)} leading={rtDot}>{rt.label}</ListRow>
    {/each}
    <ListGroupHeader label={m.system_group_stack()} divider={true} />
    {#snippet nginxDot()}<StatusDot color={$status.nginx.running ? 'green' : 'gray'} />{/snippet}
    {#snippet nginxTrailing()}
      {#if $status.nginx.update_available}
        <span class="ml-auto text-xs font-medium text-yellow-600 dark:text-yellow-400">{m.system_lerd_updateTag()}</span>
      {/if}
    {/snippet}
    <ListRow active={selected === 'nginx'} onclick={() => select('nginx')} leading={nginxDot} trailing={nginxTrailing}>{m.system_nginx()}</ListRow>
    {#if $status.dns?.enabled !== false}
      {#snippet dnsDot()}<StatusDot color={$status.dns.ok ? 'green' : 'red'} />{/snippet}
      <ListRow active={selected === 'dns'} onclick={() => select('dns')} leading={dnsDot}>{m.system_dns()}</ListRow>
    {/if}
    {#if $phpRuntimeApplies || $workerModeApplies}
      {#snippet runtimeDot()}<StatusDot color={$phpRuntime === 'native' ? 'emerald' : 'sky'} />{/snippet}
      <ListRow active={selected === 'runtime'} onclick={() => select('runtime')} leading={runtimeDot}>
        {m.system_runtime_listLabel()}
      </ListRow>
    {/if}
    {const toolsAttention = $derived(($status.tools ?? []).some((t) => t.update_available || !t.present))}
    {#snippet toolsDot()}<StatusDot color={toolsAttention ? 'amber' : 'green'} />{/snippet}
    {#snippet toolsTrailing()}
      {#if ($status.tools ?? []).some((t) => t.update_available)}
        <span class="ml-auto text-xs font-medium text-yellow-600 dark:text-yellow-400">{m.system_lerd_updateTag()}</span>
      {/if}
    {/snippet}
    <ListRow active={selected === 'tools'} onclick={() => select('tools')} leading={toolsDot} trailing={toolsTrailing}>
      {m.system_tools_title()}
    </ListRow>
    <ListGroupHeader label={m.system_group_developer()} divider={true} />
    {#snippet dumpBridgeDot()}<StatusDot color={$dumpsStatusValue?.enabled ? 'green' : 'gray'} pulse={Boolean($dumpsStatusValue?.enabled)} />{/snippet}
    {#snippet dumpBridgeTrailing()}
      {#if $dumpsStatusValue?.enabled && ($dumpsStatusValue?.count ?? 0) > 0}
        <span class="text-[10px] font-medium tabular-nums shrink-0 {selected === 'dump-bridge' ? 'text-lerd-red/70' : 'text-gray-400 dark:text-gray-600'}">{$dumpsStatusValue.count}</span>
      {/if}
    {/snippet}
    <ListRow active={selected === 'dump-bridge'} onclick={() => select('dump-bridge')} leading={dumpBridgeDot} trailing={dumpBridgeTrailing}>{m.debug_title()}</ListRow>
    {#snippet watcherDot()}<StatusDot color={$status.watcher_running ? 'green' : 'gray'} />{/snippet}
    <ListRow active={selected === 'watcher'} onclick={() => select('watcher')} leading={watcherDot}>{m.system_watcher()}</ListRow>
  {/if}
</ListPanel>
