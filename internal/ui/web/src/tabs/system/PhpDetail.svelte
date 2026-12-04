<script lang="ts">
  import DetailTabs, { type TabItem } from '$components/DetailTabs.svelte';
  import LogViewer from '$components/LogViewer.svelte';
  import { logHighlight } from '$lib/logHighlight';
  import PhpIniTab from './PhpIniTab.svelte';
  import PhpPortsTab from './PhpPortsTab.svelte';
  import PhpExtensionsTab from './PhpExtensionsTab.svelte';
  import { status } from '$stores/status';
  import { phpRuntime, loadPHPRuntime } from '$stores/phpRuntime';
  import { onMount } from 'svelte';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    version: string;
  }
  let { version }: Props = $props();

  // The side panel that loads this on desktop is not mounted on mobile, where
  // an unloaded store reads as the container runtime and offers image actions
  // to an install that has no images.
  onMount(loadPHPRuntime);

  const fpm = $derived($status.php_fpms.find((f) => f.version === version));
  const running = $derived(Boolean(fpm?.running));
  const container = $derived('lerd-php' + version.replace('.', '') + '-fpm');
  // Under the native runtime the version's output comes from the launchd pool
  // on the host. Streaming the container instead reported it as not running,
  // which is true and useless: nothing has served from it since the switch.
  const logUnit = $derived(
    $phpRuntime === 'native' ? 'lerd-native-php' + version.replace('.', '') : container
  );
  const native = $derived($phpRuntime === 'native');

  type TabId = 'logs' | 'config' | 'ports' | 'extensions';
  let active = $state<TabId>('logs');
  const tabs = $derived<TabItem<TabId>[]>([
    { id: 'logs', label: m.services_tabs_logs(), hidden: !running },
    { id: 'config', label: m.system_php_iniTab() },
    // The ports are published on the FPM container's quadlet. A host pool
    // listens on the port its version owns and there is nothing to map, so the
    // tab would offer a setting that changes nothing.
    { id: 'ports', label: m.system_php_portsTab(), hidden: native },
    { id: 'extensions', label: m.system_php_extensionsTab() }
  ]);

  $effect(() => {
    if (active === 'ports' && native) active = 'config';
    if (active === 'logs' && !running) active = 'config';
  });
</script>

<DetailTabs {tabs} {active} onchange={(id) => (active = id)} />
{#if active === 'logs' && running}
  <LogViewer path={'/api/logs/' + logUnit} highlight={logHighlight} />
{:else if active === 'config'}
  <PhpIniTab {version} />
{:else if active === 'ports'}
  <PhpPortsTab {version} />
{:else if active === 'extensions'}
  <PhpExtensionsTab {version} />
{/if}
