<script lang="ts">
  import DetailPanel from '$components/DetailPanel.svelte';
  import DetailHeader from '$components/DetailHeader.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import PhpDetail from './PhpDetail.svelte';
  import PhpVersionRow from './PhpVersionRow.svelte';
  import PhpVersionActions from './PhpVersionActions.svelte';
  import SettingsList from '$components/SettingsList.svelte';
  import SettingRow from '$components/SettingRow.svelte';
  import PhpUpdateModal from '$components/PhpUpdateModal.svelte';
  import { phpVersions, phpVersionsLoaded, setDefaultPhp, checkAllPhpUpdates } from '$stores/phpVersions';
  import { status, loadStatus } from '$stores/status';
  import { accessMode } from '$stores/accessMode';
  import { sites, sitesByPhp } from '$stores/sites';
  import { routeRest, goToTab } from '$stores/route';
  import { openPhpAddModal } from '$stores/modals';
  import { notifyLocalInfo } from '$lib/notify';
  import { m } from '../../paraglide/messages.js';

  interface Props {
    initialVersion?: string;
  }
  let { initialVersion = '' }: Props = $props();

  const phpDefault = $derived($status.php_default || '');

  // Default version first, then most sites (what you reach for most), then the
  // newest version. Keeps the busiest, most-relevant versions at the front.
  const ordered = $derived.by(() => {
    const counts = $sitesByPhp;
    return [...$phpVersions].sort((a, b) => {
      const ad = a === phpDefault ? 1 : 0;
      const bd = b === phpDefault ? 1 : 0;
      if (ad !== bd) return bd - ad;
      const ca = counts.get(a) ?? 0;
      const cb = counts.get(b) ?? 0;
      if (cb !== ca) return cb - ca;
      return parseFloat(b) - parseFloat(a);
    });
  });

  function pickInitial(): string {
    if (initialVersion && $phpVersions.includes(initialVersion)) return initialVersion;
    if (phpDefault && $phpVersions.includes(phpDefault)) return phpDefault;
    return $phpVersions[0] ?? '';
  }

  let active = $state<string>(pickInitial());

  // Honour deep links like #system/php-8.3 and react when the available
  // versions change (e.g. after removing the currently active one).
  $effect(() => {
    const rest = $routeRest;
    if (rest.startsWith('php-')) {
      const v = rest.slice(4);
      if ($phpVersions.includes(v) && v !== active) active = v;
    }
  });

  // When the active version disappears (Remove action, manual rm, etc.) fall
  // back AND realign the URL — otherwise the hash keeps pointing at the
  // removed version while the page shows the fallback.
  $effect(() => {
    if (!$phpVersionsLoaded) return;
    if (!active || !$phpVersions.includes(active)) {
      const next = pickInitial();
      if (next && next !== active) {
        active = next;
        goToTab('system', 'php-' + next);
      } else if (!next) {
        active = '';
        if ($routeRest.startsWith('php-')) goToTab('system', '');
      }
    }
  });

  function pickVersion(v: string) {
    if (v === active) return;
    active = v;
    goToTab('system', 'php-' + v);
  }

  // Same rule as sitesByPhp: a site counts for the version it pins, paused ones aside.
  const sitesFor = (v: string) => $sites.filter((s) => s.php_version === v && !s.paused).map((s) => s.domain);

  // The pick shows while it saves; the status then says what stuck.
  let defaultBusy = $state<string | null>(null);
  async function pickDefault(v: string) {
    if (v === phpDefault || defaultBusy !== null) return;
    defaultBusy = v;
    try {
      await setDefaultPhp(v);
      await loadStatus();
    } finally {
      defaultBusy = null;
    }
  }

  const fpmFor = (v: string) => $status.php_fpms.find((f) => f.version === v);

  const outdated = $derived($status.php_fpms.filter((f) => f.update_available).map((f) => f.version));
  // What was outdated when the dialog opened, null while it is closed.
  let updateBatch = $state<string[] | null>(null);

  // The answer is a toast; the rows and Update all follow from the new status.
  let checking = $state(false);
  async function checkUpdates() {
    checking = true;
    try {
      if (!(await checkAllPhpUpdates())) {
        notifyLocalInfo('update_check', 'PHP', m.system_php_checkUpdatesFailed());
        return;
      }
      await loadStatus();
      const found = $status.php_fpms.some((f) => f.update_available);
      notifyLocalInfo('update_check', 'PHP', found ? m.system_php_checkUpdatesFound() : m.system_php_checkUpdatesUpToDate());
    } finally {
      checking = false;
    }
  }
</script>

<DetailPanel>
  <DetailHeader title="PHP">
    {#snippet trailing()}
      <div class="flex items-center gap-2">
        {#if $accessMode.localControl}
          <DetailButton onclick={checkUpdates} disabled={checking}>
            {checking ? m.services_checkUpdatesChecking() : m.system_php_checkUpdates()}
          </DetailButton>
        {/if}
        {#if outdated.length > 0 && $accessMode.localControl}
          <DetailButton tone="success" onclick={() => (updateBatch = [...outdated])}>{m.services_updateAll()}</DetailButton>
        {/if}
      </div>
    {/snippet}
  </DetailHeader>

  <!-- The versions are rows like every runtime's; the one picked opens its tabs underneath.
       The list scrolls on its own past 40% of the window, so the tabs stay reachable. -->
  <div class="shrink-0 max-h-[40vh] overflow-y-auto p-3 sm:px-5 sm:pt-5 sm:pb-2">
    <SettingsList>
      {#each ordered as v (v)}
        {#snippet rowControls()}
          <PhpVersionActions version={v} />
        {/snippet}
        <PhpVersionRow
          version={v}
          patch={fpmFor(v)?.patch}
          running={fpmFor(v)?.running ?? false}
          isDefault={v === phpDefault}
          updateAvailable={fpmFor(v)?.update_available ?? false}
          prerelease={($status.prerelease_php_versions || []).includes(v)}
          sites={sitesFor(v)}
          selected={v === active}
          onselect={() => pickVersion(v)}
          defaultBusy={defaultBusy !== null}
          onpickdefault={$accessMode.localControl ? () => pickDefault(v) : undefined}
          controls={rowControls}
        />
      {/each}
      <SettingRow title={m.system_node_installNewTitle()} description={m.system_php_addHint()}>
        {#snippet control()}
          <DetailButton tone="primary" onclick={() => openPhpAddModal()}>{m.system_php_add()}</DetailButton>
        {/snippet}
      </SettingRow>
    </SettingsList>
  </div>

  {#if active}
    <PhpDetail version={active} />
  {/if}
</DetailPanel>

{#if updateBatch}
  <PhpUpdateModal versions={updateBatch} onclose={() => (updateBatch = null)} />
{/if}
