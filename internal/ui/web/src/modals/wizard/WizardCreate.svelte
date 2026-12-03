<script lang="ts">
  import { onMount } from 'svelte';
  import { slide } from 'svelte/transition';
  import Dropdown from '$components/Dropdown.svelte';
  import FrameworkMark from '$components/FrameworkMark.svelte';
  import WizardField from './WizardField.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import { executeRuntimeInstall } from '$stores/commands';
  import { slugifyProjectName } from '$lib/projectName';
  import { frameworkCatalogue, startersFor, type FrameworkChoice } from '$stores/wizard';
  import { m } from '../../paraglide/messages.js';

  interface Choice {
    name: string;
    framework: string;
    frameworkVersion: string;
    starter: string;
  }

  interface Props extends Choice {
    parent: string;
    onchange: (v: Choice) => void;
    onerror?: (message: string) => void;
    // Told whether the chosen framework still needs a runtime installed.
    onruntime?: (missing: boolean) => void;
  }
  let { parent, name, framework, frameworkVersion, starter, onchange, onerror, onruntime }: Props = $props();

  let catalogue = $state<FrameworkChoice[]>([]);
  let loading = $state(false);

  const chosen = $derived(catalogue.find((f) => f.name === framework));
  // The picked major's runtime; unpinned, the one the definition installed here
  // declares, which the catalogue gives under "" as that is what create reads.
  const runtime = $derived(chosen?.runtimes?.[frameworkVersion]);
  let installing = $state(false);
  $effect(() => onruntime?.(Boolean(runtime)));

  async function installRuntime() {
    const rt = runtime;
    if (!rt) return;
    installing = true;
    try {
      await executeRuntimeInstall(rt.name, m.siteWizard_runtimeInstall({ runtime: rt.label }));
      catalogue = await frameworkCatalogue();
    } catch (e) {
      onerror?.(e instanceof Error ? e.message : m.common_failed());
    } finally {
      installing = false;
    }
  }
  // Latest is the answer unless an older major is picked, so the version list
  // leads with it rather than making the newest project the odd one out.
  const versionOptions = $derived([
    { value: '', label: m.siteWizard_versionLatest() },
    ...(chosen?.versions ?? []).map((v) => ({ value: v, label: v }))
  ]);
  const starters = $derived(startersFor(chosen, frameworkVersion));
  const starterOptions = $derived([
    { value: '', label: m.siteWizard_starterNone() },
    ...starters.map((s) => ({ value: s.name, label: s.label, description: s.description }))
  ]);

  function emit(next: Partial<Choice>) {
    const v = { name, framework, frameworkVersion, starter, ...next };
    // A starter the newly picked major does not support is dropped rather than
    // sent along to be refused.
    const versionChanged = 'frameworkVersion' in next;
    if (versionChanged && v.starter && !startersFor(chosen, v.frameworkVersion).some((s) => s.name === v.starter)) {
      v.starter = '';
    }
    onchange(v);
  }

  onMount(async () => {
    loading = true;
    try {
      catalogue = await frameworkCatalogue();
      const initial = catalogue.find((f) => f.default) ?? catalogue[0];
      if (!framework && initial) emit({ framework: initial.name });
    } catch (e) {
      onerror?.(e instanceof Error ? e.message : m.common_failed());
    } finally {
      loading = false;
    }
  });
</script>

<div class="px-5 py-4 space-y-4">
  <WizardField label={m.siteWizard_parentDirectory()}>
    <div class="text-sm font-mono text-gray-700 dark:text-gray-300 truncate">{parent}</div>
  </WizardField>

  <WizardField label={m.siteWizard_projectName()}>
    <input
      type="text"
      value={name}
      oninput={(e) => {
        const input = e.currentTarget as HTMLInputElement;
        const slug = slugifyProjectName(input.value);
        input.value = slug;
        emit({ name: slug });
      }}
      placeholder={m.siteWizard_projectNamePlaceholder()}
      class="w-full text-sm bg-white dark:bg-lerd-bg border border-gray-200 dark:border-lerd-border rounded-sm px-2 py-1.5 text-gray-700 dark:text-gray-300 focus:outline-hidden focus:border-lerd-red/50"
    />
  </WizardField>

  <WizardField label={m.siteWizard_framework()}>
    <Dropdown
      value={framework}
      width="full"
      disabled={loading || catalogue.length === 0}
      placeholder={loading ? m.common_loading() : ''}
      options={catalogue.map((f) => ({ value: f.name, label: f.label }))}
      onchange={(v) => emit({ framework: v, frameworkVersion: '', starter: '' })}
    >
      {#snippet optionIcon(name)}
        <FrameworkMark {name} size="md" />
      {/snippet}
    </Dropdown>
  </WizardField>

  {#if chosen && runtime}
    <div class="flex items-center justify-between gap-3 text-xs text-gray-600 dark:text-gray-400" data-testid="runtime-missing">
      <span>{m.siteWizard_runtimeMissing({ framework: chosen.label, runtime: runtime.label })}</span>
      <DetailButton tone="primary" onclick={installRuntime} disabled={installing} loading={installing}>
        {m.siteWizard_runtimeInstall({ runtime: runtime.label })}
      </DetailButton>
    </div>
  {/if}

  {#if (chosen?.versions ?? []).length > 0}
    <div transition:slide={{ duration: 160 }}>
      <WizardField label={m.siteWizard_version()}>
        <Dropdown
          value={frameworkVersion}
          width="full"
          options={versionOptions}
          onchange={(v) => emit({ frameworkVersion: v })}
        />
      </WizardField>
    </div>
  {/if}

  {#if starters.length > 0}
    <div transition:slide={{ duration: 160 }}>
      <WizardField label={m.siteWizard_starter()}>
        <Dropdown value={starter} width="full" options={starterOptions} onchange={(v) => emit({ starter: v })} />
      </WizardField>
    </div>
  {/if}
</div>
