<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { fly, slide } from 'svelte/transition';
  import { cubicOut } from 'svelte/easing';
  import Icon from '$components/Icon.svelte';
  import Modal from '$components/Modal.svelte';
  import DetailButton from '$components/DetailButton.svelte';
  import BuildLog from '$components/BuildLog.svelte';
  import WizardStart from './wizard/WizardStart.svelte';
  import WizardBrowse from './wizard/WizardBrowse.svelte';
  import { finishProjectName } from '$lib/projectName';
  import WizardCreate from './wizard/WizardCreate.svelte';
  import WizardQuestions from './wizard/WizardQuestions.svelte';
  import { setGroupSharedDB } from '$stores/grouping';
  import WizardSetup from './wizard/WizardSetup.svelte';
  import WizardBusy from './wizard/WizardBusy.svelte';
  import { closeModal } from '$stores/modals';
  import { sites, loadSites, openSiteInBrowser } from '$stores/sites';
  import { goToTab } from '$stores/route';
  import {
    projectQuestions,
    saveProjectAnswers,
    setupSteps,
    startRun,
    streamRun,
    runsForDir,
    refreshActiveRun,
    watchActiveRun,
    type ProjectAnswers,
    type ProjectQuestions,
    type RunRequest,
    type SetupStep
  } from '$stores/wizard';
  import { clearWizardState, lastSitesFolder, loadWizardState, saveWizardState, setSitesFolder } from '$lib/wizardState';
  import { m } from '../paraglide/messages.js';
  import { getLocale } from '../paraglide/runtime.js';

  type Step = 'start' | 'browse' | 'parent' | 'create' | 'monorepo' | 'questions' | 'setup' | 'done';

  let step = $state<Step>('start');
  let dir = $state('');
  let parent = $state('');
  let sitesFolder = $state(lastSitesFolder());
  let rememberFolder = $state(lastSitesFolder() !== '');
  let name = $state('');
  let framework = $state('');
  let runtimeMissing = $state(false);
  let frameworkVersion = $state('');
  let starter = $state('');

  let questions = $state<ProjectQuestions | null>(null);
  let answers = $state<ProjectAnswers | null>(null);
  let steps = $state<SetupStep[]>([]);
  let selectedSteps = $state<string[]>([]);
  let queue = $state<string[]>([]);
  let finishedSteps = $state<Array<{ label: string; ok: boolean; error?: string }>>([]);
  let currentStep = $state('');

  let running = $state(false);
  let runTitle = $state('');
  // The run this wizard is attached to. Held here rather than only written at
  // the start, so every save keeps pointing at it: closing the modal mid-run
  // used to drop the pointer, and reopening then started the work again.
  let runId = $state('');
  let runKind = $state('');
  // Closing the modal ends this component's part in the flow. The run on the
  // host carries on, but the queue behind it stops here: a destroyed modal that
  // kept starting steps would race the one that reopens to resume them.
  let alive = true;
  let logs = $state<string[]>([]);
  let busy = $state(false);
  let resuming = $state(true);
  let error = $state('');
  let warning = $state('');
  // A project's root is no site: its entry app, the group main beneath it, stands in.
  // The project dir is the root of, as the questions endpoint names it; only
  // then does the project's entry app, the group main beneath it, stand in.
  let rootProject = $state('');
  // The apps under a dir linked with nothing to serve, as lerd link names them.
  let monorepoApps = $state<string[]>([]);
  // A monorepo's app picked as its main links under the folder it was picked
  // from, so storefront/apps/api answers on storefront.test, not api.test.
  let linkAs = $state<{ dir: string; name: string } | null>(null);
  let projectAdd = $state<{ dir: string; entryDir: string; name: string; path: string; share?: boolean } | null>(null);
  // The entry an added app may share a database with: its name and database.
  let entryDb = $state<{ name: string; database: string } | null>(null);
  const site = $derived(
    $sites.find((s) => s.path === dir) ??
      (rootProject
        ? $sites.find((s) => s.project === rootProject && !s.group_subdomain && s.path?.startsWith(dir + '/'))
        : undefined)
  );
  const domain = $derived(site?.domain ?? '');

  // Directories that are already sites, so the browser can mark them and the
  // wizard can offer the site instead of linking it a second time.
  const linkedPaths = $derived(
    Object.fromEntries($sites.filter((s) => s.path).map((s) => [s.path as string, s.domain]))
  );

  // The project the wizard is on, for the steps that are about one directory.
  const project = $derived(dir.split('/').filter(Boolean).pop() ?? dir);

  // The header says where in the flow you are rather than how you got here: by
  // the setup step the project exists, so "Create a project" is no longer true.
  // While something runs, the header is what is running.
  const title = $derived.by(() => {
    if (running) return runTitle;
    switch (step) {
      case 'browse':
        return m.siteWizard_titleBrowse();
      case 'parent':
        return m.siteWizard_titleParent();
      case 'create':
        return m.siteWizard_createTitle();
      case 'monorepo':
        return m.siteWizard_titleMonorepo();
      case 'questions':
        return m.siteWizard_titleConfigure({ project });
      case 'setup':
        return m.siteWizard_titleSetup({ project });
      case 'done':
        return m.siteWizard_readyTitle();
      default:
        return m.siteWizard_title();
    }
  });

  function persist() {
    saveWizardState({
      step,
      dir,
      parent,
      name,
      framework,
      frameworkVersion,
      starter,
      queue,
      runId: runId || undefined,
      runKind: runKind || undefined,
      rootProject: rootProject || undefined,
      monorepoApps: monorepoApps.length ? monorepoApps : undefined,
      linkAs: linkAs ?? undefined,
      projectAdd: projectAdd ?? undefined
    });
  }

  function fail(message: string) {
    error = message;
    running = false;
    busy = false;
  }

  function joinPath(base: string, child: string): string {
    return base.endsWith('/') ? base + child : base + '/' + child;
  }

  // runAndWait starts a run on the host and follows it to its end. The run is
  // registered in lerd-ui before this returns, so closing the modal or
  // reloading the page leaves the work going and only drops this view of it.
  async function runAndWait(req: RunRequest, heading: string): Promise<boolean> {
    running = true;
    runTitle = heading;
    logs = [];
    error = '';
    try {
      const started = await startRun(req);
      runId = started.id;
      runKind = req.kind;
      persist();
      // The button that reopens this modal spins on the same signal, so it
      // starts spinning the moment the work does, not on the next poll.
      watchActiveRun();
      const ok = await follow(started.id);
      // A run that succeeded has been acted on by the caller that follows this
      // line, so it is no longer what a resume should reattach to. A failed one
      // stays, so reopening shows why it failed rather than a blank step.
      if (ok) {
        runId = '';
        runKind = '';
      }
      return ok;
    } catch (e) {
      fail(e instanceof Error ? e.message : m.common_failed());
      return false;
    }
  }

  // follow attaches to a run, replaying what it already printed. Reattaching is
  // what a reloaded page does with a scaffold that is still going.
  async function follow(id: string): Promise<boolean> {
    let ok = false;
    let failure = '';
    await streamRun(id, (ev) => {
      if (ev.done) {
        ok = Boolean(ev.ok);
        failure = ev.error ?? '';
        return;
      }
      if (ev.line !== undefined) logs = [...logs, ev.line];
    });
    running = false;
    void refreshActiveRun();
    if (!ok) error = failure || m.common_failed();
    return ok;
  }

  // A monorepo's root stops on its apps first, unless the user linked it anyway.
  async function loadQuestions(linkRoot = false) {
    busy = true;
    try {
      const q = await projectQuestions(dir);
      // A project's root asks nothing: lerd link there links every app.
      rootProject = q.project ?? '';
      if (q.project) {
        busy = false;
        await linkProjectRoot();
        return;
      }
      questions = q;
      answers = {
        kind: q.kind,
        php_version: q.php_version,
        node_version: q.node_version,
        secured: q.secured,
        database: q.database,
        services: q.services ?? [],
        frankenphp: q.frankenphp,
        frankenphp_worker: q.frankenphp_worker,
        workers: q.workers ?? [],
        proxy_command: q.proxy_command,
        proxy_port: q.proxy_port,
        container_port: q.container_port,
        containerfile: q.containerfile
      };
      monorepoApps = q.monorepo_apps ?? [];
      entryDb = null;
      if (projectAdd?.dir === dir) {
        const entry = await projectQuestions(projectAdd.entryDir).catch(() => null);
        const name = $sites.find((s) => s.path === projectAdd?.entryDir)?.name ?? '';
        // A file database cannot be shared, as lerd group refuses a SQLite main.
        if (entry?.database && entry.database !== 'sqlite' && name) entryDb = { name, database: entry.database };
        if (projectAdd.share && entryDb) answers = { ...answers, database: entryDb.database };
      }
      step = monorepoApps.length > 0 && !linkRoot ? 'monorepo' : 'questions';
      persist();
    } catch (e) {
      fail(e instanceof Error ? e.message : m.common_failed());
    } finally {
      busy = false;
    }
  }

  async function loadSetupSteps() {
    try {
      steps = await setupSteps(dir);
      selectedSteps = steps.filter((s) => s.enabled).map((s) => s.label);
    } catch (e) {
      // A project whose steps cannot be planned still ends on a linked site.
      steps = [];
      selectedSteps = [];
      warning = e instanceof Error ? e.message : m.common_failed();
    }
    step = 'setup';
    persist();
  }

  async function scaffold() {
    if (!finishProjectName(name)) return;
    // The target is known before the run starts, and persisting it now is what
    // lets a resume carry on into the questions even after the finished run has
    // aged out of the registry.
    dir = joinPath(parent, finishProjectName(name));
    const ok = await runAndWait(
      { kind: 'scaffold', dir: parent, name: finishProjectName(name), framework, framework_version: frameworkVersion, starter },
      m.siteWizard_scaffolding()
    );
    if (!ok) return;
    await afterRun('scaffold');
  }

  // configure saves the answers as .lerd.yaml and takes the project through the
  // same link and environment setup the terminal runs, ending on the step list.
  async function configure() {
    if (!answers) return;
    busy = true;
    try {
      await saveProjectAnswers(dir, answers);
    } catch (e) {
      fail(e instanceof Error ? e.message : m.common_failed());
      return;
    } finally {
      busy = false;
    }

    const named = linkAs?.dir === dir ? { name: linkAs.name } : {};
    // An app joining a project is linked by the add, at the project's root.
    const req: RunRequest =
      projectAdd?.dir === dir
        ? { kind: 'project-add', dir: projectAdd.entryDir, name: projectAdd.name, path: projectAdd.path }
        : { kind: 'link', dir, ...named };
    if (!(await runAndWait(req, m.siteWizard_linking()))) return;
    if (!alive) return;

    // The site is linked either way, so an environment that did not finish is a
    // warning to read rather than an error that stops the wizard.
    await afterRun(req.kind);
  }

  // linkProjectRoot links a project's root as lerd link does there, then ends on
  // its entry app; the setup steps are each app's, run in that app.
  async function linkProjectRoot() {
    if (!(await runAndWait({ kind: 'link', dir }, m.siteWizard_linking()))) return;
    if (!alive) return;
    await afterRun('link');
  }

  // linkedSite refreshes the site list the link just added to, so the wizard can
  // end on the new site, then moves on to its steps.
  async function linkedSite() {
    await loadSites();
    await loadSetupSteps();
  }

  // afterRun is what a finished run owes the flow. The wizard calls it when the
  // run finishes in front of you, and resume calls it for a run that finished
  // while the modal was closed, so both paths continue the same way.
  async function afterRun(kind: string) {
    switch (kind) {
      case 'scaffold':
        dir = joinPath(parent, name);
        await loadQuestions();
        return;
      case 'link':
      case 'project-add': {
        await loadSites();
        if (kind === 'project-add' && projectAdd?.share) await shareEntryDb();
        // A wizard reopened after the run has not asked yet whether dir is a root,
        // and only the linked dir says whether it is a monorepo's root.
        const linked = await projectQuestions(dir).catch(() => null);
        if (!rootProject) rootProject = linked?.project ?? '';
        monorepoApps = linked?.monorepo_apps ?? [];
        if (site && site.path !== dir) {
          step = 'done';
          persist();
          return;
        }
        const envOk = await runAndWait({ kind: 'env', dir }, m.siteWizard_configuringEnv());
        if (!alive) return;
        if (!envOk) {
          warning = error || m.link_envWarning();
          error = '';
        }
        // A monorepo's root has nothing to set up, as lerd link skips its setup prompt.
        if (monorepoApps.length > 0) {
          await loadSites();
          step = 'done';
          persist();
          return;
        }
        await linkedSite();
        return;
      }
      case 'env':
        await linkedSite();
        return;
      case 'setup':
        // The step that just finished is the head of the saved queue.
        if (queue.length > 0) {
          const label = queue[0];
          finishedSteps = [...finishedSteps, { label, ok: true }];
          queue = queue.slice(1);
        }
        await drainQueue();
    }
  }

  // The added app takes the entry's database, as Share the main's database does.
  async function shareEntryDb() {
    const added = $sites.find((s) => s.path === dir);
    const res = added ? await setGroupSharedDB(added, true) : { ok: false, error: m.common_failed() };
    if (!res.ok) warning = res.error || m.common_failed();
  }

  async function runSetup() {
    queue = steps.filter((s) => selectedSteps.includes(s.label)).map((s) => s.label);
    finishedSteps = [];
    await drainQueue();
  }

  async function drainQueue() {
    while (alive && queue.length > 0) {
      const label = queue[0];
      currentStep = label;
      const optional = steps.find((s) => s.label === label)?.optional ?? false;
      const ok = await runAndWait({ kind: 'setup', dir, steps: [label] }, label);
      if (!alive) return;
      finishedSteps = [...finishedSteps, { label, ok, error: ok ? '' : error }];
      queue = queue.slice(1);
      if (!ok && !optional) {
        // Stop where it broke: the rest of the steps usually depend on it, and
        // the site is linked already, so the wizard can still end on it.
        currentStep = '';
        return;
      }
      error = '';
    }
    currentStep = '';
    step = 'done';
    persist();
  }

  async function finish() {
    // A flow that was resumed may never have refreshed the site list in this
    // tab, and the wizard is not much use if it cannot end on the site.
    if (!domain) await loadSites();
    const target = domain;
    clearWizardState();
    closeModal();
    if (target) goToTab('sites', target);
  }

  // Opened inside the click, before finish awaits anything, so the browser keeps
  // it a tab the user asked for rather than blocking it as a popup.
  function openInBrowser() {
    if (site) openSiteInBrowser(site);
    finish();
  }

  function cancel() {
    clearWizardState();
    closeModal();
  }

  // Closing the modal parks the wizard rather than cancelling it: whatever is
  // running on the host keeps going, and reopening picks it back up.
  function park() {
    persist();
    closeModal();
  }

  // A directory that is already served has nothing left to ask: the wizard
  // hands over to the site rather than walking the questions again.
  function openExisting() {
    const target = domain;
    clearWizardState();
    closeModal();
    if (target) goToTab('sites', target);
  }

  // A linked project is remembered by the folder holding it, so the next add
  // opens beside it with its siblings in view.
  function saveSitesFolder(folder: string) {
    setSitesFolder(rememberFolder ? folder : '');
  }

  // A remembered folder that was moved or deleted would leave an empty browser
  // with nothing to pick, so it is forgotten and the browser reopens at home.
  function browseFailed(msg: string) {
    const current = step === 'parent' ? parent : dir;
    if (sitesFolder && !current) {
      setSitesFolder('');
      rememberFolder = false;
      sitesFolder = '';
      return;
    }
    error = msg;
  }

  function folderOf(path: string): string {
    const cut = path.replace(/\/+$/, '').lastIndexOf('/');
    return cut > 0 ? path.slice(0, cut) : '/';
  }

  // Opening one of a monorepo's apps moves the picker into it, as browsing does.
  // The site name a folder links under, as lerd link derives it from the folder.
  const folderSiteName = (d: string) =>
    (d.replace(/\/+$/, '').split('/').pop() ?? '').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '');

  function openMonorepoApp(app: string) {
    const root = folderSiteName(dir);
    dir = joinPath(dir, app);
    linkAs = root ? { dir, name: root } : null;
    monorepoApps = [];
    step = 'browse';
    persist();
  }

  function chooseMode(next: 'link' | 'create') {
    step = next === 'create' ? 'parent' : 'browse';
    persist();
  }

  // resume picks the wizard back up where it was left: reattached to a run that
  // is still going, or carrying on from one that finished while the modal was
  // closed. Sending a run to the background is a pause, not a cancellation.
  async function resume() {
    try {
      const saved = loadWizardState();
      if (!saved) return;
      step = (saved.step as Step) ?? 'start';
      dir = saved.dir ?? '';
      parent = saved.parent ?? '';
      name = saved.name ?? '';
      framework = saved.framework ?? '';
      frameworkVersion = saved.frameworkVersion ?? '';
      starter = saved.starter ?? '';
      queue = saved.queue ?? [];
      runId = saved.runId ?? '';
      runKind = saved.runKind ?? '';
      rootProject = saved.rootProject ?? '';
      linkAs = saved.linkAs ?? null;
      projectAdd = saved.projectAdd ?? null;
      monorepoApps = saved.monorepoApps ?? [];

      // A run this wizard started, still in the registry: following it replays
      // what it printed, and returns straight away when it has already ended.
      const known = saved.runId
        ? (await runsForDir(saved.runKind === 'scaffold' ? parent : saved.runKind === 'project-add' ? (projectAdd?.entryDir ?? dir) : dir)).find(
            (r) => r.id === saved.runId
          )
        : undefined;

      if (known) {
        running = true;
        runTitle = known.label || m.siteWizard_scaffolding();
        logs = [];
        // The queue that continues after a setup run reads each step's optional
        // flag off the plan, which a reopened modal has not loaded yet; without
        // it every remaining step counts as required and one optional failure
        // stops the rest.
        if (runKind === 'setup' && dir) {
          try {
            steps = await setupSteps(dir);
          } catch {
            steps = [];
          }
        }
        // The run panel takes the body from here: following a run that is still
        // going does not return until it ends, and holding the loader up for
        // that long is what hid the output the user came back to watch.
        resuming = false;
        if (await follow(known.id)) {
          runId = '';
          runKind = '';
          await afterRun(saved.runKind ?? '');
        }
        return;
      }

      // Nothing left to reattach to: rebuild the step from the project on disk.
      if (!dir) return;
      resuming = false;
      // A scaffold whose run has aged out of the registry left its project on
      // disk; the questions are what comes after it, same as afterRun.
      if (step === 'create') await loadQuestions();
      if (step === 'monorepo') await loadQuestions();
      if (step === 'questions') await loadQuestions(true);
      if (step === 'setup') await loadSetupSteps();
    } finally {
      resuming = false;
    }
  }

  onMount(() => {
    void resume();
  });

  onDestroy(() => {
    alive = false;
  });
</script>

{#snippet monorepoHint()}
  {monorepoApps.length === 1
    ? m.siteWizard_monorepoHint_one({ app: monorepoApps[0] })
    : m.siteWizard_monorepoHint({ apps: new Intl.ListFormat(getLocale(), { type: 'conjunction' }).format(monorepoApps) })}
  <code class="font-mono text-gray-800 dark:text-gray-200">lerd project add &lt;app&gt; &lt;path&gt;</code>.
{/snippet}

{#snippet finishButtons()}
  {#if site && !site.paused}
    <DetailButton onclick={openInBrowser}>{m.sites_openInBrowser()}</DetailButton>
  {/if}
  <DetailButton tone="primary" onclick={finish}>{m.siteWizard_finish()}</DetailButton>
{/snippet}

<Modal open {title} onclose={running ? park : cancel} size={step === 'questions' ? 'xl' : 'lg'}>
  <!-- The browse steps show their own directory. -->
  {#if step !== 'start' && step !== 'browse' && step !== 'parent' && dir}
    <div class="px-5 py-3 border-b border-gray-100 dark:border-lerd-border" transition:slide={{ duration: 160 }}>
      <div class="text-xs text-gray-400 mb-1">{m.link_directory()}</div>
      <div class="text-sm font-mono text-gray-700 dark:text-gray-300 truncate">{dir}</div>
    </div>
  {/if}

  {#key running ? 'run:' + runTitle : step}
    <div in:fly={{ y: 6, duration: 200, easing: cubicOut }}>
    {#if resuming || (busy && step !== 'questions')}
      <WizardBusy label={m.common_loading()} />
    {:else if running}
      <div class="px-5 py-3 space-y-2">
        <div class="flex items-center gap-2 text-xs font-medium text-gray-500 dark:text-gray-400">
          <Icon name="spinner" class="w-3.5 h-3.5 animate-spin" />
          {runTitle}
        </div>
        <BuildLog {logs} />
      </div>
    {:else if step === 'start'}
      <WizardStart onchoose={chooseMode} />
    {:else if step === 'browse' || step === 'parent'}
      <div class="px-5 py-3 border-b border-gray-100 dark:border-lerd-border">
        <div class="text-xs text-gray-400 mb-1">
          {step === 'parent' ? m.siteWizard_chooseParent() : m.link_directory()}
        </div>
        <div class="text-sm font-mono text-gray-700 dark:text-gray-300 truncate">
          {(step === 'parent' ? parent : dir) || '...'}
        </div>
      </div>
      {#key sitesFolder}
        <WizardBrowse
          dir={(step === 'parent' ? parent : dir) || sitesFolder}
          onnavigate={(d) => (step === 'parent' ? (parent = d) : (dir = d))}
          onerror={browseFailed}
        />
      {/key}
      <label class="flex items-center gap-2 px-5 py-2 text-xs text-gray-600 dark:text-gray-400 border-t border-gray-100 dark:border-lerd-border">
        <input type="checkbox" bind:checked={rememberFolder} class="rounded-sm border-gray-300 dark:border-lerd-border" />
        {m.siteWizard_rememberFolder()}
      </label>
    {:else if step === 'create'}
      <WizardCreate
        {parent}
        {name}
        {framework}
        {frameworkVersion}
        {starter}
        onchange={(v) => {
          name = v.name;
          framework = v.framework;
          frameworkVersion = v.frameworkVersion;
          starter = v.starter;
        }}
        onerror={(msg) => (error = msg)}
        onruntime={(missing) => (runtimeMissing = missing)}
      />
    {:else if step === 'monorepo'}
      <div class="px-5 py-4 space-y-3">
        <p class="text-sm text-gray-700 dark:text-gray-300">{@render monorepoHint()}</p>
        <p class="text-xs text-gray-500 dark:text-gray-400">{m.siteWizard_monorepoPick()}</p>
        <div class="space-y-2">
          {#each monorepoApps as app (app)}
            <button
              onclick={() => openMonorepoApp(app)}
              class="w-full flex items-center gap-3 p-3 text-left rounded-lg border border-gray-200 dark:border-lerd-border hover:border-lerd-red/50 hover:bg-gray-50 dark:hover:bg-white/5 transition-colors"
            >
              <Icon name="sites" class="w-4 h-4 shrink-0 text-gray-400" />
              <span class="text-sm font-mono text-gray-900 dark:text-white truncate">{app}</span>
            </button>
          {/each}
        </div>
      </div>
    {:else if step === 'questions' && questions && answers}
      <!-- Sharing the entry's database was chosen in the group dialog, so there is none to pick. -->
      <WizardQuestions
        questions={projectAdd?.share && entryDb ? { ...questions, database_options: [] } : questions}
        {answers}
        onchange={(a) => (answers = a)}
      />
    {:else if step === 'setup'}
      <WizardSetup
        {steps}
        selected={selectedSteps}
        finished={finishedSteps}
        current={currentStep}
        onchange={(s) => (selectedSteps = s)}
      />
    {:else if step === 'done'}
      <div class="px-5 py-4">
        <p class="text-sm text-gray-700 dark:text-gray-300">{m.siteWizard_ready()}</p>
        {#if monorepoApps.length > 0}
          <p class="mt-2 text-sm text-gray-600 dark:text-gray-400">{@render monorepoHint()}</p>
        {/if}
      </div>
    {/if}
    </div>
  {/key}

  {#if error}
    <div class="px-5 py-2" transition:slide={{ duration: 160 }}>
      <p class="text-xs text-red-500 break-words">{error}</p>
    </div>
  {/if}

  {#if warning}
    <div class="px-5 py-2" transition:slide={{ duration: 160 }}>
      <p class="text-xs text-amber-600 dark:text-amber-500 break-words">{warning}</p>
    </div>
  {/if}

  {#snippet footer()}
    {#if resuming}
      <DetailButton onclick={cancel}>{m.common_cancel()}</DetailButton>
    {:else if running}
      <DetailButton onclick={park}>{m.siteWizard_hide()}</DetailButton>
    {:else if step === 'start'}
      <DetailButton onclick={cancel}>{m.common_cancel()}</DetailButton>
    {:else if step === 'browse'}
      <DetailButton onclick={cancel}>{m.common_cancel()}</DetailButton>
      {#if domain}
        <DetailButton tone="primary" onclick={openExisting}>
          {m.siteWizard_openExisting({ domain })}
        </DetailButton>
      {:else}
        <DetailButton
          tone="primary"
          onclick={() => {
            saveSitesFolder(folderOf(dir));
            void loadQuestions();
          }}
          disabled={!dir || busy}
          loading={busy}
        >
          {m.link_linkThisDir()}
        </DetailButton>
      {/if}
    {:else if step === 'parent'}
      <DetailButton onclick={cancel}>{m.common_cancel()}</DetailButton>
      <DetailButton
        tone="primary"
        onclick={() => {
          saveSitesFolder(parent);
          step = 'create';
          persist();
        }}
        disabled={!parent}
      >
        {m.siteWizard_useThisFolder()}
      </DetailButton>
    {:else if step === 'create'}
      <DetailButton
        onclick={() => {
          step = 'parent';
          persist();
        }}
      >
        {m.siteWizard_back()}
      </DetailButton>
      <DetailButton tone="primary" onclick={scaffold} disabled={!finishProjectName(name) || !framework || runtimeMissing}>
        {m.siteWizard_create()}
      </DetailButton>
    {:else if step === 'monorepo'}
      <DetailButton
        onclick={() => {
          step = 'browse';
          persist();
        }}
      >
        {m.siteWizard_back()}
      </DetailButton>
      <DetailButton
        onclick={() => {
          // Named, since lerd link without a name stops at a monorepo's root.
          const name = folderSiteName(dir);
          linkAs = name ? { dir, name } : null;
          step = 'questions';
          persist();
        }}
      >
        {m.siteWizard_linkRootAnyway()}
      </DetailButton>
    {:else if step === 'questions'}
      <DetailButton onclick={cancel}>{m.common_cancel()}</DetailButton>
      <DetailButton tone="primary" onclick={configure} disabled={busy} loading={busy}>
        {m.siteWizard_continue()}
      </DetailButton>
    {:else if step === 'setup'}
      {#if finishedSteps.length > 0 || selectedSteps.length === 0}
        {@render finishButtons()}
      {:else}
        <DetailButton onclick={finish}>{m.siteWizard_skipSetup()}</DetailButton>
        <DetailButton tone="primary" onclick={runSetup}>
          {m.siteWizard_runSetup()}
        </DetailButton>
      {/if}
    {:else if step === 'done'}
      {@render finishButtons()}
    {/if}
  {/snippet}
</Modal>
