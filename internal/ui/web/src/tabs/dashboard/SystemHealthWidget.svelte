<script lang="ts">
  import { phpRuntime, loadPHPRuntime } from '$stores/phpRuntime';
  import { containerRuntime, containerRuntimeApplies, loadContainerRuntime } from '$stores/containerRuntime';
  import { onMount } from 'svelte';
  import DashboardCard from './DashboardCard.svelte';
  import StatusPill from '$components/StatusPill.svelte';
  import StatusDot from '$components/StatusDot.svelte';
  import DumpBridgeToggle from '$components/DumpBridgeToggle.svelte';
  import ProfilerToggle from '$components/ProfilerToggle.svelte';
  import NotificationsToggle from '$components/NotificationsToggle.svelte';
  import { accessMode } from '$stores/accessMode';
  import { profilerEnabled } from '$stores/profiler';
  import { notifyPrefs } from '$lib/notify';
  import ToolsUpdateModal from '$components/ToolsUpdateModal.svelte';
  import PhpUpdateModal from '$components/PhpUpdateModal.svelte';
  import NodeUpdateModal from '$components/NodeUpdateModal.svelte';
  import { nodeVersionStatuses, type NodeVersionStatus } from '$stores/nodeVersions';
  import { status, lerdStatusColor, dnsState, type ToolStatus } from '$stores/status';
  import { updatesLabel } from '$stores/services';
  import { sitesByPhp, sitesByNode } from '$stores/sites';
  import { goToTab } from '$stores/route';
  import { runtimes } from '$stores/runtimes';
  import { m } from '../../paraglide/messages.js';
  import { status as dumpsStatus } from '$stores/dumps';

  const dumpsBuffered = $derived($dumpsStatus?.count ?? 0);
  const dumpsOn = $derived(Boolean($dumpsStatus?.enabled));

  const nodeVersions = $derived.by(() => {
    const entries = [...$sitesByNode.entries()].sort((a, b) => a[0].localeCompare(b[0]));
    return entries;
  });

  const headerTone = $derived.by(() => {
    switch ($lerdStatusColor) {
      case 'green': return { tone: 'ok' as const, label: m.dashboard_health_healthy() };
      case 'yellow': return { tone: 'warn' as const, label: m.dashboard_health_attention() };
      case 'red': return { tone: 'error' as const, label: m.dashboard_health_problem() };
      default: return { tone: 'muted' as const, label: m.dashboard_health_loading() };
    }
  });

  const outdatedTools = $derived(($status.tools ?? []).filter((t) => t.update_available));
  const outdatedPhp = $derived($status.php_fpms.filter((f) => f.update_available).map((f) => f.version));
  const outdatedNode = $derived($nodeVersionStatuses.filter((s) => s.update_available));
  const outdatedRuntimes = $derived($runtimes.filter((r) => r.update_available));
  // What was outdated when the dialog opened, null while it is closed.
  let nodeBatch = $state<NodeVersionStatus[] | null>(null);
  let toolBatch = $state<ToolStatus[] | null>(null);
  let phpBatch = $state<string[] | null>(null);

  const cardTone = $derived(
    $lerdStatusColor === 'red' ? 'critical' : outdatedTools.length + outdatedPhp.length + outdatedNode.length + outdatedRuntimes.length > 0 ? 'warn' : 'default'
  );
  onMount(() => {
    loadPHPRuntime();
    loadContainerRuntime();
  });
</script>

{#snippet sectionHeader(title: string, kind: string, outdated: number, update: () => void)}
  <div class="flex items-center justify-between gap-2 mb-2">
    <div class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase tracking-wide">{title}</div>
    {#if outdated > 0}
      <StatusPill
        size="sm"
        tone="warn"
        label={updatesLabel(outdated)}
        title={kind + ' · ' + updatesLabel(outdated)}
        onclick={$accessMode.localControl ? update : undefined}
      />
    {/if}
  </div>
{/snippet}

<DashboardCard title={m.dashboard_health_title()} tone={cardTone}>
  {#snippet badge()}
    <div class="flex flex-wrap items-center justify-end gap-1.5 min-w-0">
      <StatusPill size="sm" tone={headerTone.tone} label={headerTone.label} />
      <!-- Runtimes have no section below, so each gets a pill here, opening its page, where Update fetches it. -->
      {#each outdatedRuntimes as r (r.tool)}
        <StatusPill
          size="sm"
          tone="warn"
          label={r.label + ' · ' + updatesLabel(1)}
          onclick={() => goToTab('system', 'runtimes/' + r.tool)}
        />
      {/each}
    </div>
  {/snippet}

  {#if $status.dns?.enabled !== false}
    {const dns = $derived(dnsState($status))}
    <div class="flex items-center justify-between text-sm">
      <span class="text-gray-600 dark:text-gray-300">{m.dashboard_health_dns({ tld: $status.dns.tld })}</span>
      <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
        <StatusDot color={dns === 'ok' ? 'green' : dns === 'degraded' ? 'yellow' : 'red'} />
      </span>
    </div>
  {/if}

  <div class="flex items-center justify-between text-sm">
    <span class="text-gray-600 dark:text-gray-300">{m.dashboard_health_nginx()}</span>
    <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
      <StatusDot color={$status.nginx.running ? 'green' : 'red'} />
    </span>
  </div>

  {#if $containerRuntimeApplies}
    <div class="flex items-center justify-between text-sm">
      <span class="text-gray-600 dark:text-gray-300">{m.system_containerRuntime_title()}</span>
      <span class="text-xs font-mono text-gray-600 dark:text-gray-300">
        {$containerRuntime === 'apple' ? m.system_containerRuntime_apple_title() : m.system_containerRuntime_podman_title()}
      </span>
    </div>
  {/if}

  <div class="flex items-center justify-between text-sm">
    <span class="text-gray-600 dark:text-gray-300">{m.dashboard_health_watcher()}</span>
    <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
      <StatusDot color={$status.watcher_running ? 'green' : 'red'} />
    </span>
  </div>

  <div class="flex items-center justify-between text-sm">
    <span class="text-gray-600 dark:text-gray-300">{m.dashboard_health_dumpBridge()}</span>
    <span class="flex items-center gap-1.5">
      {#if dumpsOn && dumpsBuffered > 0}
        <span class="text-[10px] font-mono text-gray-500 dark:text-gray-400">{dumpsBuffered}</span>
      {/if}
      {#if $accessMode.localControl}
        <DumpBridgeToggle />
      {:else}
        <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
          <StatusDot color={dumpsOn ? 'green' : 'gray'} />
        </span>
      {/if}
    </span>
  </div>


  <div class="flex items-center justify-between text-sm">
    <span class="text-gray-600 dark:text-gray-300">{m.dashboard_health_profiler()}</span>
    {#if $accessMode.localControl}
      <ProfilerToggle />
    {:else}
      <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
        <StatusDot color={$profilerEnabled ? 'green' : 'gray'} />
      </span>
    {/if}
  </div>

  <div class="flex items-center justify-between text-sm">
    <span class="text-gray-600 dark:text-gray-300">{m.notify_settings_title()}</span>
    {#if $accessMode.localControl}
      <NotificationsToggle />
    {:else}
      <span class="inline-flex w-6 h-6 items-center justify-center shrink-0">
        <StatusDot color={$notifyPrefs.enabled ? 'green' : 'gray'} />
      </span>
    {/if}
  </div>

  {#if $status.php_fpms.length > 0}
    <div class="pt-2 border-t border-gray-100 dark:border-lerd-border">
      {@render sectionHeader(
        $phpRuntime === 'native' ? m.dashboard_health_phpNative() : m.dashboard_health_php(),
        'PHP',
        outdatedPhp.length,
        () => (phpBatch = [...outdatedPhp])
      )}
      <div class="flex flex-wrap gap-2">
        {#each $status.php_fpms as fpm (fpm.version)}
          {const count = $derived($sitesByPhp.get(fpm.version) ?? 0)}
          <span class="inline-flex items-center gap-1.5 text-xs font-mono px-2 py-0.5 rounded-sm bg-gray-100 dark:bg-white/5 text-gray-600 dark:text-gray-300">
            <StatusDot color={fpm.running ? 'green' : 'gray'} size="xs" />
            {fpm.version}
            {#if count > 0}
              <span class="text-gray-500 dark:text-gray-400">· {count}</span>
            {/if}
            {#if fpm.update_available}
              <span role="img" class="text-yellow-600 dark:text-yellow-400" aria-label={m.system_php_baseUpdate()}>↑</span>
            {/if}
          </span>
        {/each}
      </div>
    </div>
  {/if}

  {#if nodeVersions.length > 0 || $status.bun_available || outdatedNode.length > 0}
    <div class="pt-2 border-t border-gray-100 dark:border-lerd-border">
      {@render sectionHeader(
        $status.using_system_bun ? m.dashboard_health_jsRuntime() : m.dashboard_health_node(),
        m.system_nodeJs(),
        outdatedNode.length,
        () => (nodeBatch = [...outdatedNode])
      )}
      <div class="flex flex-wrap gap-2">
        {#if !$status.using_system_bun}
          {#each nodeVersions as [version, count] (version)}
            <span class="inline-flex items-center gap-1.5 text-xs font-mono px-2 py-0.5 rounded-sm bg-gray-100 dark:bg-white/5 text-gray-600 dark:text-gray-300">
              <StatusDot color={version === $status.node_default ? 'emerald' : 'gray'} size="xs" />
              {version}
              <span class="text-gray-500 dark:text-gray-400">· {count}</span>
            </span>
          {/each}
        {/if}
        {#if $status.bun_available}
          <span
            class="inline-flex items-center gap-1 text-xs font-mono px-2 py-0.5 rounded-sm
              {$status.using_system_bun
                ? 'bg-amber-50 dark:bg-amber-500/10 text-amber-700 dark:text-amber-300'
                : 'bg-gray-100 dark:bg-white/5 text-gray-600 dark:text-gray-300'}"
            title={$status.using_system_bun ? m.system_node_usingBunHint() : ''}
          >🥟 bun {$status.bun_version}</span>
        {/if}
      </div>
    </div>
  {/if}

  {#if ($status.tools ?? []).some((t) => t.present)}
    <div class="pt-2 border-t border-gray-100 dark:border-lerd-border">
      {@render sectionHeader(
        m.system_tools_title(),
        m.system_tools_title(),
        outdatedTools.length,
        () => (toolBatch = [...outdatedTools])
      )}
      <div class="flex flex-wrap gap-2">
        {#each ($status.tools ?? []).filter((t) => t.present) as tool (tool.name)}
          <span
            class="inline-flex items-center gap-1.5 text-xs font-mono px-2 py-0.5 rounded-sm bg-gray-100 dark:bg-white/5 text-gray-600 dark:text-gray-300"
            title={tool.update_available ? m.system_tools_updateAvailable({ version: tool.pinned }) : ''}
          >
            <StatusDot color={tool.update_available ? 'yellow' : tool.installed ? 'green' : 'gray'} size="xs" />
            {tool.name}
            {#if tool.installed}
              <span class="text-gray-500 dark:text-gray-400">{tool.installed}</span>
            {/if}
          </span>
        {/each}
      </div>
    </div>
  {/if}

  {#snippet footer()}
    <button
      onclick={() => goToTab('system', 'lerd')}
      class="text-xs font-medium text-lerd-red hover:text-lerd-redhov"
    >{m.dashboard_health_open()}</button>
  {/snippet}
</DashboardCard>

{#if toolBatch}
  <ToolsUpdateModal tools={toolBatch} onclose={() => (toolBatch = null)} />
{/if}
{#if phpBatch}
  <PhpUpdateModal versions={phpBatch} onclose={() => (phpBatch = null)} />
{/if}

{#if nodeBatch}
  <NodeUpdateModal versions={nodeBatch} onclose={() => (nodeBatch = null)} />
{/if}
