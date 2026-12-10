<script lang="ts">
  import { untrack } from 'svelte';
  import Modal from '$components/Modal.svelte';
  import type { StripeSettings } from '$stores/sites';
  import { m } from '../../paraglide/messages.js';

  // Edits the project's Stripe listener settings (persisted to .lerd.yaml),
  // prefilled with the current values each time it opens.
  interface Props {
    open: boolean;
    settings: StripeSettings;
    onclose: () => void;
    onsave: (settings: StripeSettings) => Promise<{ ok: boolean; error?: string }>;
  }
  let { open, settings, onclose, onsave }: Props = $props();

  let form = $state<StripeSettings>(untrack(() => ({ ...settings })));
  let error = $state('');
  // Bumped on every open, so a save answered after a close and reopen is ignored.
  let opening = 0;

  // Seed only on the open transition (settings read untracked), so a live sites
  // push that updates them mid-edit doesn't overwrite what the user is typing.
  $effect(() => {
    if (!open) return;
    opening++;
    error = '';
    form = untrack(() => ({ ...settings }));
  });

  const withSlash = (path: string) => (!path || path.startsWith('/') ? path : '/' + path);

  async function save() {
    const path = form.path.trim();
    if (!path) return onclose();
    const thinEvents = form.thinEvents.trim();
    const started = opening;
    const r = await onsave({
      path: withSlash(path),
      secretEnvKey: form.secretEnvKey.trim(),
      projectName: form.projectName.trim(),
      thinEvents,
      // Its field is hidden without events, so a leftover value must not be sent.
      thinPath: thinEvents ? withSlash(form.thinPath.trim()) : ''
    });
    if (started !== opening || !open) return;
    if (!r.ok) {
      error = r.error || m.common_requestFailed();
      return;
    }
    onclose();
  }
</script>

{#snippet field(key: keyof StripeSettings, id: string, label: string, hint: string, cell: string, placeholder = '')}
  <div class="space-y-1.5 {cell}">
    <label class="block text-sm text-gray-600 dark:text-gray-400" for={id}>{label}</label>
    <input
      {id}
      type="text"
      bind:value={form[key]}
      {placeholder}
      spellcheck="false"
      autocomplete="off"
      onkeydown={(e) => e.key === 'Enter' && save()}
      class="w-full text-sm font-mono px-2.5 py-1.5 rounded-sm border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card text-gray-800 dark:text-gray-100 focus:outline-none focus:ring-1 focus:ring-lerd-red"
    />
    <p class="text-[11px] text-gray-500 dark:text-gray-400">{hint}</p>
  </div>
{/snippet}

<Modal {open} {onclose} title={m.sites_controls_stripeConfigTitle()} size="lg">
  <div class="px-5 py-4 space-y-4">
    <!-- Where events go on the left, how the listener signs in on the right. -->
    <div class="grid gap-x-5 gap-y-4 sm:grid-cols-2">
      {@render field('path', 'stripe-path', m.sites_controls_stripePathLabel(), m.sites_controls_stripePathHint(), 'sm:col-start-1 sm:row-start-1')}
      {@render field('thinEvents', 'stripe-thin-events', m.sites_controls_stripeThinEventsLabel(), m.sites_controls_stripeThinEventsHint(), 'sm:col-start-1 sm:row-start-2', 'v2.core.account.updated')}
      {#if form.thinEvents.trim()}
        {@render field('thinPath', 'stripe-thin-path', m.sites_controls_stripeThinPathLabel(), m.sites_controls_stripeThinPathHint(), 'sm:col-start-1 sm:row-start-3', '/stripe/thin')}
      {/if}
      {@render field('secretEnvKey', 'stripe-secret-key', m.sites_controls_stripeSecretKeyLabel(), m.sites_controls_stripeSecretKeyHint(), 'sm:col-start-2 sm:row-start-1')}
      {@render field('projectName', 'stripe-project', m.sites_controls_stripeProjectLabel(), m.sites_controls_stripeProjectHint(), 'sm:col-start-2 sm:row-start-2')}
    </div>
    {#if error}
      <pre class="text-[11px] text-red-600 dark:text-red-400 whitespace-pre-wrap break-words bg-red-50 dark:bg-red-900/15 rounded-sm px-2 py-1.5 max-h-32 overflow-y-auto">{error}</pre>
    {/if}
  </div>
  {#snippet footer()}
    <button
      type="button"
      onclick={onclose}
      class="text-xs px-3 py-1.5 rounded-sm border border-gray-200 dark:border-lerd-border text-gray-600 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors"
    >{m.common_cancel()}</button>
    <button
      type="button"
      onclick={save}
      class="text-xs px-3 py-1.5 rounded-sm bg-lerd-red hover:bg-lerd-redhov text-lerd-onred transition-colors"
    >{m.common_save()}</button>
  {/snippet}
</Modal>
