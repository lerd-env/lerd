<script lang="ts">
  import { m } from '../paraglide/messages.js';
  import {
    loadCommands,
    launchCommand,
    setCommandPinned,
    runningName,
    commandIconPath,
    type Command
  } from '$stores/commands';
  import { openErrorModal } from '$stores/modals';
  import { tooltip } from '$lib/tooltip';

  interface Props {
    domain: string;
    branch?: string;
    // The picked instance, which every command runs as; empty is the main.
    instance?: string;
  }
  let { domain, branch = '', instance = '' }: Props = $props();

  let commands: Command[] = $state([]);
  let menuOpen = $state(false);
  let triggerEl: HTMLButtonElement | null = $state(null);
  let menuPos = $state({ top: 0, left: 0, width: 288 });

  async function refresh() {
    if (!domain) return;
    try {
      commands = await loadCommands(domain, branch);
    } catch {
      commands = [];
    }
  }

  // Initial load on mount, plus a refresh whenever the domain or branch prop changes.
  $effect(() => {
    void domain;
    void branch;
    void refresh();
  });

  function toggleMenu() {
    if (menuOpen) {
      menuOpen = false;
      return;
    }
    if (!triggerEl) return;
    // Refresh in the background so external edits (MCP command_add, manual
    // .lerd.yaml edits since mount) show up the moment the menu opens.
    // Fire-and-forget; the menu opens with whatever's cached and updates
    // when the fetch resolves.
    void refresh();
    const r = triggerEl.getBoundingClientRect();
    const margin = 8;
    // On narrow viewports the 288px desktop width would overflow; cap to
    // the viewport minus margins. Otherwise use the preferred width and
    // right-clamp if anchoring at the trigger would overflow.
    const desired = 288;
    const maxWidth = Math.min(desired, window.innerWidth - margin * 2);
    let left = r.left;
    if (left + maxWidth + margin > window.innerWidth) {
      left = Math.max(margin, window.innerWidth - maxWidth - margin);
    }
    menuPos = { top: r.bottom + 4, left, width: maxWidth };
    menuOpen = true;
  }

  // The commands a project runs constantly sit on the row itself as their own
  // buttons; the cap matches the server's, which is what actually enforces it.
  const MAX_PINNED = 2;
  const pinned = $derived(commands.filter((c) => c.pinned));
  const rowFull = $derived(pinned.length >= MAX_PINNED);

  async function togglePin(cmd: Command) {
    const res = await setCommandPinned(domain, cmd.name, !cmd.pinned);
    if (!res.ok) {
      openErrorModal(res.error || '');
      return;
    }
    await refresh();
  }

  function pick(cmd: Command) {
    menuOpen = false;
    launchCommand(domain, cmd, { branch, instance });
  }

  function handleDocClick(e: MouseEvent) {
    if (!menuOpen) return;
    const t = e.target as Node;
    if (triggerEl && (triggerEl === t || triggerEl.contains(t))) return;
    const menu = document.getElementById('cmds-dropdown-menu');
    if (menu && menu.contains(t)) return;
    menuOpen = false;
  }

  function handleScroll(e: Event) {
    if (!menuOpen) return;
    // Wheel-scrolling inside the menu (overflow-y-auto on a long command
    // list) bubbles up through capture and would otherwise close the menu
    // on the first tick. Only close when the surrounding page or an
    // ancestor scrolls — that's the case the close-on-scroll exists for,
    // since the menu is position:fixed and would detach from the trigger.
    const t = e.target as Node | null;
    const menu = document.getElementById('cmds-dropdown-menu');
    if (menu && t && menu.contains(t)) return;
    menuOpen = false;
  }

  function handleKey(e: KeyboardEvent) {
    if (e.key === 'Escape' && menuOpen) {
      e.preventDefault();
      menuOpen = false;
    }
  }

  $effect(() => {
    document.addEventListener('click', handleDocClick);
    window.addEventListener('scroll', handleScroll, true);
    window.addEventListener('resize', handleScroll);
    window.addEventListener('keydown', handleKey);
    return () => {
      document.removeEventListener('click', handleDocClick);
      window.removeEventListener('scroll', handleScroll, true);
      window.removeEventListener('resize', handleScroll);
      window.removeEventListener('keydown', handleKey);
    };
  });

  const hasCommands = $derived(commands.length > 0);
</script>

{#if hasCommands}
<div class="flex items-center gap-2">
  {#each pinned as c (c.name)}
    <button
      type="button"
      onclick={() => launchCommand(domain, c, { branch, instance })}
      disabled={$runningName !== null}
      {@attach tooltip(() => (c.description ?? '') || c.command)}
      class="shrink-0 inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card hover:border-lerd-red hover:text-lerd-red transition-colors text-xs font-medium text-gray-700 dark:text-gray-200 disabled:opacity-40"
    >
      <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
        <path stroke-linecap="round" stroke-linejoin="round" d={commandIconPath(c.icon)} />
      </svg>
      <span>{c.label || c.name}</span>
      {#if c.confirm}
        <span class="shrink-0 w-1.5 h-1.5 rounded-full bg-amber-500" title={m.cmd_asksBeforeRunning()}></span>
      {/if}
    </button>
  {/each}

  <div class="relative inline-block">
  <button
    bind:this={triggerEl}
    type="button"
    onclick={toggleMenu}
    disabled={$runningName !== null}
    title=""
    class="inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card hover:border-lerd-red hover:text-lerd-red transition-colors text-xs font-medium text-gray-700 dark:text-gray-200 disabled:opacity-40"
  >
    {#if $runningName}
      <svg class="w-3 h-3 animate-spin" fill="none" viewBox="0 0 24 24">
        <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
        <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8H4z" />
      </svg>
      <span>{m.cmd_running()}</span>
    {:else}
      <svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
        <path stroke-linecap="round" stroke-linejoin="round" d="M13 10V3L4 14h7v7l9-11h-7z" />
      </svg>
      <span>{m.cmd_commands()}</span>
      <svg class="w-3 h-3 ml-0.5 transition-transform {menuOpen ? 'rotate-180' : ''}" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
        <path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" />
      </svg>
    {/if}
  </button>

  {#if menuOpen}
    <div
      id="cmds-dropdown-menu"
      style="position: fixed; top: {menuPos.top}px; left: {menuPos.left}px; width: {menuPos.width}px;"
      class="z-50 rounded-lg border border-gray-200 dark:border-lerd-border bg-white dark:bg-lerd-card shadow-xl ring-1 ring-black/5 py-1 max-h-96 overflow-y-auto"
    >
      {#each commands as c (c.name)}
        <div class="group flex items-start hover:bg-gray-50 dark:hover:bg-white/5 transition-colors">
          <button
            type="button"
            onclick={() => pick(c)}
            title={(c.description ?? '') + (c.description ? '\n\n' : '') + '$ ' + c.command}
            class="flex-1 min-w-0 flex items-start gap-2.5 pl-3 py-2 text-left"
          >
            <span class="shrink-0 mt-0.5 w-5 h-5 rounded bg-gray-100 dark:bg-white/5 flex items-center justify-center text-gray-500 dark:text-gray-400 group-hover:text-lerd-red">
              <svg class="w-3 h-3" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
                <path stroke-linecap="round" stroke-linejoin="round" d={commandIconPath(c.icon)} />
              </svg>
            </span>
            <span class="flex-1 min-w-0">
              <span class="flex items-center gap-1.5">
                <span class="text-xs font-medium text-gray-900 dark:text-gray-100">{c.label || c.name}</span>
                {#if c.confirm}
                  <span class="shrink-0 w-1.5 h-1.5 rounded-full bg-amber-500" title={m.cmd_asksBeforeRunning()}></span>
                {/if}
              </span>
              <span class="block text-[10px] text-gray-500 dark:text-gray-400 font-mono truncate">{c.command}</span>
            </span>
          </button>
          <button
            type="button"
            onclick={() => togglePin(c)}
            disabled={!c.pinned && rowFull}
            aria-pressed={Boolean(c.pinned)}
            aria-label={c.pinned ? m.cmd_unpin() : m.cmd_pin()}
            title={c.pinned ? m.cmd_unpin() : rowFull ? m.cmd_pinRowFull({ count: MAX_PINNED }) : m.cmd_pin()}
            class="shrink-0 self-stretch px-2.5 flex items-center transition-colors {c.pinned
              ? 'text-lerd-red'
              : 'text-gray-300 dark:text-gray-600 hover:text-gray-500 dark:hover:text-gray-400'} disabled:opacity-40 disabled:hover:text-gray-300 dark:disabled:hover:text-gray-600"
          >
            <svg class="w-3.5 h-3.5" fill={c.pinned ? 'currentColor' : 'none'} stroke="currentColor" stroke-width="2" viewBox="0 0 24 24">
              <path stroke-linecap="round" stroke-linejoin="round" d="M9 4h6l-1 5.5 3 3V15H7v-2.5l3-3L9 4z" />
              <path stroke-linecap="round" d="M12 15v5" />
            </svg>
          </button>
        </div>
      {/each}
    </div>
  {/if}
  </div>
</div>
{/if}
