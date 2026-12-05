<script lang="ts">
  import SettingRow from '$components/SettingRow.svelte';
  import Dropdown from '$components/Dropdown.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import { m } from '../paraglide/messages.js';

  // The release lines a runtime offers (24, 22 or 1.27, 1.26), one picked and
  // installed at its newest release; shared by Node's page and the runtime pages.
  interface Props {
    lines: string[];
    held: string[];
    prefix: string;
    manager: string;
    busy?: boolean;
    disabled?: boolean;
    disabledTitle?: string;
    oninstall: (line: string) => void;
  }
  let { lines, held, prefix, manager, busy = false, disabled = false, disabledTitle = '', oninstall }: Props = $props();

  // A line is installed once any version held is that line or within it.
  const offered = $derived(lines.filter((l) => !held.some((v) => v === l || v.startsWith(l + '.'))));
  let picked = $state('');
  // The pick belongs to one runtime: another page's lines start empty again.
  $effect(() => {
    void prefix;
    void lines;
    picked = '';
  });
  const pickable = $derived(offered.includes(picked));
</script>

{#if offered.length > 0}
  <SettingRow title={m.system_node_installNewTitle()} description={m.system_runtimes_installLineHint({ manager })}>
    {#snippet control()}
      <Dropdown
        value={picked}
        options={offered.map((l) => ({ value: l, label: prefix + ' ' + l }))}
        disabled={busy || disabled}
        title={disabled ? disabledTitle : ''}
        onchange={(v) => (picked = v)}
      />
      <DetailButton
        tone="primary"
        onclick={() => {
          oninstall(picked);
          picked = '';
        }}
        disabled={busy || disabled || !pickable}
        loading={busy}
      >{m.common_install()}</DetailButton>
    {/snippet}
  </SettingRow>
{/if}
