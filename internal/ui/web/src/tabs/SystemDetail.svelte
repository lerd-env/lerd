<script lang="ts">
  import { routeRest } from '$stores/route';
  import DnsDetail from './system/DnsDetail.svelte';
  import NginxDetail from './system/NginxDetail.svelte';
  import WatcherDetail from './system/WatcherDetail.svelte';
  import DumpBridgeDetail from './system/DumpBridgeDetail.svelte';
  import NotificationsDetail from './system/NotificationsDetail.svelte';
  import PhpPage from './system/PhpPage.svelte';
  import NodePage from './system/NodePage.svelte';
  import LerdDetail from './system/LerdDetail.svelte';
  import ToolsDetail from './system/ToolsDetail.svelte';
  import RuntimeDetail from './system/RuntimeDetail.svelte';
  import SnapshotsDetail from './system/SnapshotsDetail.svelte';
  import LanguageRuntimeDetail from './system/LanguageRuntimeDetail.svelte';

  const selected = $derived($routeRest || 'lerd');
  const phpVersion = $derived(selected.startsWith('php-') ? selected.slice(4) : '');
  const showPhp = $derived(selected === 'php' || selected.startsWith('php-'));
</script>

<!-- DNS keeps its panel while off: the list drops the row, but #system/dns still
     shows the disabled pill and how to turn it back on. -->
{#if selected === 'dns'}
  <DnsDetail />
{:else if selected === 'nginx'}
  <NginxDetail />
{:else if selected === 'watcher'}
  <WatcherDetail />
{:else if selected === 'dump-bridge'}
  <DumpBridgeDetail />
{:else if selected === 'notifications'}
  <NotificationsDetail />
{:else if showPhp}
  <PhpPage initialVersion={phpVersion} />
{:else if selected === 'node' || selected === 'node-install' || selected.startsWith('node-')}
  <NodePage />
{:else if selected === 'runtime' || selected === 'phpruntime' || selected === 'workermode'}
  <RuntimeDetail />
{:else if selected === 'snapshots'}
  <SnapshotsDetail />
{:else if selected === 'tools'}
  <ToolsDetail />
{:else if selected.startsWith('runtimes/')}
  <LanguageRuntimeDetail tool={selected.slice('runtimes/'.length)} />
{:else}
  <LerdDetail />
{/if}
