<script lang="ts">
  import Modal from '$components/Modal.svelte';
  import EnvEditor from '$components/EnvEditor.svelte';
  import { closeModal, modal } from '$stores/modals';
  import { loadSiteEnvOverrides, saveSiteEnvOverrides } from '$stores/envOverrides';
  import { loadProject, setProjectValues, type ProjectApp } from '$stores/projects';
  import { formatOverrides, parseOverrides } from '$lib/envOverrides';
  import { m } from '../paraglide/messages.js';

  // The site's own env_overrides and, for an app of a project, the values the
  // project's root gives it, each edited as dotenv text and saved whole.
  const site = $derived($modal.site!);
  let siteText = $state('');
  let siteOriginal = '';
  let app = $state<ProjectApp | null>(null);
  let root = $state('');
  let projectText = $state('');
  let projectOriginal = '';
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');

  $effect(() => {
    const s = site;
    Promise.all([loadSiteEnvOverrides(s), s.project ? loadProject(s) : Promise.resolve(null)])
      .then(([own, project]) => {
        siteText = siteOriginal = formatOverrides(own);
        app = project?.apps.find((a) => a.site === s.name) ?? null;
        root = project?.root ?? '';
        projectText = projectOriginal = formatOverrides(app?.values);
      })
      .catch((e: unknown) => (error = e instanceof Error ? e.message : String(e)))
      .finally(() => (loading = false));
  });

  function parsed(text: string, label: string): Record<string, string> | null {
    const res = parseOverrides(text);
    if ('error' in res) {
      error = m.envOverrides_badLine({ section: label, line: res.error });
      return null;
    }
    return res.values;
  }

  async function save() {
    error = '';
    const own = parsed(siteText, m.envOverrides_site());
    const fromProject = app ? parsed(projectText, m.envOverrides_project()) : {};
    if (!own || !fromProject) return;
    saving = true;
    // The project first: lerd env on the site then writes both into its .env.
    if (app && projectText !== projectOriginal) {
      const res = await setProjectValues(site, app.name, fromProject, () => {});
      if (!res.ok) return fail(res.error);
    }
    if (siteText !== siteOriginal) {
      const res = await saveSiteEnvOverrides(site, own);
      if (!res.ok) return fail(res.error);
    }
    saving = false;
    $modal.onSuccess?.();
    closeModal();
  }
  function fail(msg?: string) {
    saving = false;
    error = msg || m.common_requestFailed();
  }
</script>

{#snippet saveBar()}
  <div class="flex items-center justify-end gap-2">
    <button type="button" onclick={closeModal} class="text-xs px-2 py-1 rounded-sm border border-gray-300 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5">{m.common_cancel()}</button>
    <button type="button" onclick={save} disabled={loading || saving} class="text-xs px-3 py-1 rounded-sm bg-lerd-red hover:bg-lerd-redhov text-lerd-onred transition-colors disabled:opacity-50">{m.common_save()}</button>
  </div>
{/snippet}

<Modal open title={m.envOverrides_title()} onclose={closeModal} size="xl" footer={saveBar}>
  <div class="px-5 py-4 space-y-4">
    {#if loading}
      <p class="text-sm text-gray-500 dark:text-gray-400">{m.common_loading()}</p>
    {:else}
      <section class="space-y-1.5">
        <p class="text-[10px] font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.envOverrides_site()}</p>
        <p class="text-[10px] font-mono text-gray-400 dark:text-gray-500">{site.path}/.lerd.yaml</p>
        <div class="h-40 border border-gray-200 dark:border-lerd-border rounded-sm overflow-hidden">
          <EnvEditor bind:value={siteText} />
        </div>
      </section>
      {#if app}
        <section class="space-y-1.5">
          <p class="text-[10px] font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">{m.envOverrides_project()}</p>
          <p class="text-[10px] font-mono text-gray-400 dark:text-gray-500">{root}</p>
          <p class="text-xs text-gray-500 dark:text-gray-400">
            {m.group_projectValuesHint()}
            <span class="font-mono text-gray-700 dark:text-gray-300">{'{{web.url}}'}</span>,
            <span class="font-mono text-gray-700 dark:text-gray-300">{'{{server.eu.domain}}'}</span>
          </p>
          <div class="h-40 border border-gray-200 dark:border-lerd-border rounded-sm overflow-hidden">
            <EnvEditor bind:value={projectText} readOnly={app.local} />
          </div>
        </section>
      {/if}
    {/if}
    {#if error}
      <p class="text-xs text-red-500 dark:text-red-400">{error}</p>
    {/if}
  </div>
</Modal>
