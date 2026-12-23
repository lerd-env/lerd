import type { IdleFreed } from '$lib/idleFreed';
import { m } from '../paraglide/messages.js';
import { writable, derived, get } from 'svelte/store';
import { apiJson, apiFetch, postAction } from '$lib/api';
import { wsMessage } from '$lib/ws';
import { fetchBackupList, fetchBackupText } from '$lib/backups';

export interface FrameworkWorker {
  name: string;
  label?: string;
  running?: boolean;
  failing?: boolean;
  // Process is up but its server isn't accepting connections. Distinct from
  // failing (systemd failed); rendered as its own state, not folded into it.
  unreachable?: boolean;
}

// One value a worker's framework definition lets a project change, with the
// value committed to .lerd.yaml and the default the definition itself runs.
export interface WorkerOption {
  name: string;
  value?: string;
  default?: string;
}

// A service a site's packages suggest, with why and which package asked.
export interface ServiceSuggestion {
  name: string;
  reason?: string;
  package?: string;
}

// suggestionWhy is the sentence explaining a suggestion, naming its package.
export function suggestionWhy(s: ServiceSuggestion): string {
  return s.package
    ? m.sites_suggestedService_why({ package: s.package, reason: s.reason || '' })
    : s.reason || '';
}

export interface Site {
  name?: string;
  // Display-only grouping; a group secondary reports its main's workspace.
  workspace?: string;
  app_name?: string;
  domain: string;
  domains?: string[];
  conflicting_domains?: Array<{ domain: string; owned_by?: string }>;
  path?: string;
  branch?: string;
  php_version?: string;
  php_min?: string;
  php_max?: string;
  uses_php?: boolean;
  node_version?: string;
  js_runtime?: string;
  runtime?: string;
  php_log_unit?: string;
  runtime_worker?: boolean;
  tls?: boolean;
  // The port in the site's address, set only when nginx is off 80 and 443.
  url_port?: number;
  fpm_running?: boolean;
  framework?: string;
  framework_label?: string;
  framework_version?: string;
  has_favicon?: boolean;
  has_env?: boolean;
  paused?: boolean;
  pinned?: boolean;
  hidden_while_streaming?: boolean;
  idle_suspended?: boolean;
  idle?: boolean;
  idle_suspended_workers?: string[];
  // What those workers held when they went to sleep.
  idle_freed?: IdleFreed;
  services?: string[];
  external_db?: string;
  // Plugins whose card the Overview shows; it arrives with every live update.
  overview_cards?: string[];
  hidden_tabs?: string[];
  has_database?: boolean;
  // A server holds the main's database, so an instance can start on a copy.
  has_server_database?: boolean;
  databases?: { service: string; database: string }[];
  declared_services?: string[];
  suggested_services?: ServiceSuggestion[];
  db_database?: string;
  custom_container?: boolean;
  container_image?: string;
  container_build_failed?: boolean;
  container_port?: number;
  host_proxy?: boolean;
  host_port?: number;
  host_has_dev_server?: boolean;
  // False when no doctor check can apply (a host-proxy Python/Ruby/Go site with
  // no framework and no composer/package manifest), so the button stays hidden.
  doctor_applicable?: boolean;
  // False when SPX can't profile the site's requests: no PHP, or PHP served by
  // something other than FPM (FrankenPHP, a custom container, a host proxy).
  can_profile?: boolean;
  group?: string;
  group_subdomain?: string;
  group_main_domain?: string;
  group_shared_db?: boolean;
  project?: string;
  multi_tenant?: boolean;
  worktrees?: Array<{
    branch?: string;
    git_branch?: string;
    domain?: string;
    path?: string;
    php_version?: string;
    php_min?: string;
    php_max?: string;
    node_version?: string;
    php_version_override?: boolean;
    node_version_override?: boolean;
    framework_version?: string;
    framework_label?: string;
    db_isolated?: boolean;
    has_database?: boolean;
    db_database?: string;
    lan_port?: number;
    lan_share_url?: string;
    public_shared?: boolean;
    public_share_url?: string;
    tunnel_url?: string;
    tunnel_tool?: string;
    tunnel_external?: boolean;
    framework_workers?: FrameworkWorker[];
    // Each instance's worktree copy of the workers the worktree runs per instance.
    instance_workers?: Record<string, FrameworkWorker[]>;
    // The checkout folder as worker unit names spell it.
    unit_slug?: string;
    // The worktree serves none of the site's instances.
    instances_left_out?: boolean;
    idle_suspended_workers?: string[];
    idle_freed?: IdleFreed;
  }>;
  // How each instance is shared, by its share key.
  instance_shares?: Record<string, ShareState>;
  // The instances the site runs as, each on its own domain with its own
  // database and its own copies of the site's workers.
  instances?: Array<{
    name: string;
    domain: string;
    // Every domain it answers on, sent when there is more than one.
    domains?: string[];
    database?: string;
    workers?: FrameworkWorker[];
  }>;
  has_queue_worker?: boolean;
  has_schedule_worker?: boolean;
  has_horizon?: boolean;
  has_reverb?: boolean;
  has_app_logs?: boolean;
  is_laravel?: boolean;
  queue_running?: boolean;
  queue_failing?: boolean;
  horizon_running?: boolean;
  horizon_failing?: boolean;
  horizon_reload?: boolean;
  horizon_reload_ready?: boolean;
  octane_reload?: boolean;
  octane_reload_ready?: boolean;
  stripe_running?: boolean;
  stripe_secret_set?: boolean;
  stripe_webhook_path?: string;
  stripe_secret_env_key?: string;
  stripe_project_name?: string;
  stripe_thin_events?: string[];
  stripe_thin_path?: string;
  schedule_running?: boolean;
  schedule_failing?: boolean;
  reverb_running?: boolean;
  reverb_failing?: boolean;
  lan_port?: number;
  lan_share_url?: string;
  public_shared?: boolean;
  public_share_url?: string;
  tunnel_url?: string;
  tunnel_tool?: string;
  tunnel_external?: boolean;
  framework_workers?: FrameworkWorker[];
  // Plugin processes run for the site, switched on and off like its workers.
  plugin_processes?: FrameworkWorker[];
  worker_options?: Record<string, WorkerOption[]>;
  // Workers the project added in .lerd.yaml, keyed by name.
  custom_workers?: Record<string, CustomWorker>;
  last_request_at?: number;
  request_count?: number;
  [k: string]: unknown;
}

export const sites = writable<Site[]>([]);
export const sitesLoaded = writable<boolean>(false);

// Nothing polls the sites list on a timer, so a load that fails before the
// first success leaves the dashboard empty until some unrelated mutation
// publishes a sites payload over the websocket, which on an idle machine can
// be minutes. Retry until we have a list to show, backing off as we go.
const sitesRetryDelays = [500, 1500, 4000];

export async function loadSites(attempt = 0): Promise<boolean> {
  try {
    const list = await apiJson<Site[]>('/api/sites');
    sites.set(Array.isArray(list) ? list : []);
    sitesLoaded.set(true);
    return true;
  } catch {
    // A later failure keeps whatever is already on screen; only the cold case
    // is worth chasing, since there the alternative is showing nothing.
    if (get(sitesLoaded) || attempt >= sitesRetryDelays.length) return false;
    setTimeout(() => loadSites(attempt + 1), sitesRetryDelays[attempt]);
    return false;
  }
}

export function applySites(data: unknown) {
  if (!Array.isArray(data)) return;
  sites.set(data as Site[]);
  sitesLoaded.set(true);
}

wsMessage.subscribe((msg) => {
  if (msg?.sites) applySites(msg.sites);
});

// A paused site is served by a landing page, so it holds no PHP or Node version.
export const sitesByPhp = derived(sites, ($s) => {
  const counts = new Map<string, number>();
  for (const site of $s) {
    if (site.php_version && !site.paused) counts.set(site.php_version, (counts.get(site.php_version) ?? 0) + 1);
  }
  return counts;
});

export const sitesByNode = derived(sites, ($s) => {
  const counts = new Map<string, number>();
  for (const site of $s) {
    if (site.node_version && !site.paused) counts.set(site.node_version, (counts.get(site.node_version) ?? 0) + 1);
  }
  return counts;
});

export function phpSiteCount(v: string): number {
  return get(sitesByPhp).get(v) ?? 0;
}
export function nodeSiteCount(v: string): number {
  return get(sitesByNode).get(v) ?? 0;
}

export function findSite(domain: string): Site | undefined {
  return get(sites).find((s) => s.domain === domain);
}

// siteDomainForName resolves a registered site name to the domain the hash
// router keys sites by, mirroring siteDomainForRoute on the backend. Returns
// '' when nothing matches, so callers can fall back to plain text instead of
// linking to a route that doesn't exist.
export function siteDomainForName(list: Site[], name: string): string {
  if (!name) return '';
  return list.find((s) => s.name === name)?.domain ?? '';
}

export function isGroupSecondary(s: Site): boolean {
  return Boolean(s.group) && Boolean(s.group_subdomain);
}

export function siteWorkerFailing(s: Site): boolean {
  return Boolean(
    s.queue_failing ||
      s.horizon_failing ||
      s.schedule_failing ||
      s.reverb_failing ||
      (s.framework_workers || []).some((w) => w.failing) ||
      (s.plugin_processes || []).some((w) => w.failing)
  );
}

// siteHasLogSources reports whether a site exposes any streamable log tab: app
// logs, a PHP-FPM/container runtime, a host dev server, or any running/failing
// worker (queue, horizon, stripe, schedule, reverb, or a framework worker).
// Kept in sync with the tab list SiteLogs builds so the Logs tab is offered iff
// SiteLogs has something to show; a proxy-only host site whose sole source is a
// stripe listener would otherwise never get the tab.
export function siteHasLogSources(s: Site): boolean {
  return Boolean(
    s.has_app_logs ||
      s.uses_php ||
      s.custom_container ||
      s.host_has_dev_server ||
      s.queue_running ||
      s.horizon_running ||
      s.stripe_running ||
      s.schedule_running ||
      s.reverb_running ||
      (s.framework_workers || []).some((w) => w.running) ||
      (s.plugin_processes || []).some((w) => w.running) ||
      siteWorkerFailing(s)
  );
}

export type SiteDotColor = 'green' | 'amber' | 'gray';

// The state a site is actually in, in the colors the dashboard tile already
// gives it: serving, paused, or stopped. An unknown domain reads as stopped
// rather than inventing a state for a site the store has never seen.
export function siteDotColor(s: Site | undefined): SiteDotColor {
  if (!s) return 'gray';
  if (s.paused) return 'amber';
  return s.fpm_running ? 'green' : 'gray';
}

// The host-proxy dev server's worker name (config.HostProxyWorkerName), the only
// request-serving process idle-suspend stops; sleeping workers leave PHP serving.
const hostProxyWorker = 'app';

// siteBroken flags sites lerd should serve but cannot, excluding paused sites
// and sleeping host-proxy servers. nginx serves static sites itself; host-proxy
// servers belong to the user unless lerd runs them.
export function siteBroken(s: Site): boolean {
  if (s.paused) return false;
  if (s.host_proxy && s.idle_suspended_workers?.includes(hostProxyWorker)) return false;
  if (s.container_build_failed) return true;
  if (s.fpm_running) return false;
  if (s.host_proxy) return Boolean(s.host_has_dev_server);
  return Boolean(s.uses_php || s.custom_container);
}

export const brokenSites = derived(sites, ($s) => $s.filter(siteBroken));

export type WorkerDotColor = 'amber' | 'violet' | 'emerald' | 'sky' | 'indigo';

export interface WorkerDot {
  color: WorkerDotColor;
  label: string;
}

const builtinWorkerLabels: Record<string, () => string> = {
  queue: () => m.services_labels_queueWorker(),
  horizon: () => m.services_labels_horizon(),
  stripe: () => m.services_labels_stripeListener(),
  schedule: () => m.services_labels_scheduler(),
  reverb: () => m.services_labels_reverb()
};

function workerColorByName(name: string): WorkerDotColor {
  if (name === 'queue' || name === 'horizon') return 'amber';
  if (name === 'stripe') return 'violet';
  if (name === 'schedule') return 'emerald';
  if (name === 'reverb') return 'sky';
  return 'indigo';
}

function workerDot(s: Site, name: string): WorkerDot {
  const fw = [...(s.framework_workers || []), ...(s.plugin_processes || [])].find((w) => w.name === name);
  const label = builtinWorkerLabels[name]?.() ?? (fw?.label || name);
  return { color: workerColorByName(name), label };
}

// Dots for each running worker, used as little status dots in list rows and
// dashboard tiles. Kept here so the row and tile views never drift apart.
export function runningWorkerDots(s: Site): WorkerDot[] {
  const names: string[] = [];
  if (s.queue_running) names.push('queue');
  if (s.horizon_running) names.push('horizon');
  if (s.stripe_running) names.push('stripe');
  if (s.schedule_running) names.push('schedule');
  if (s.reverb_running) names.push('reverb');
  for (const w of s.framework_workers || []) if (w.running) names.push(w.name);
  for (const w of s.plugin_processes || []) if (w.running) names.push(w.name);
  return names.map((n) => workerDot(s, n));
}

// idleWorkerDots returns the dots to show while a site sleeps: the workers the
// engine suspended (so they keep their dots, dimmed, instead of disappearing),
// falling back to whatever is still running during the brief suspend transition.
export function idleWorkerDots(s: Site): WorkerDot[] {
  const dots = (s.idle_suspended_workers || []).map((n) => workerDot(s, n));
  return dots.length > 0 ? dots : runningWorkerDots(s);
}

// siteHasWorkers reports whether a site has any background worker at all (queue,
// schedule, horizon, reverb, a stripe listener, or a framework worker). Sites
// with none never sleep, so the dashboard must not show them the idle moon.
export function siteHasWorkers(s: Site): boolean {
  return Boolean(
    s.has_queue_worker ||
      s.has_schedule_worker ||
      s.has_horizon ||
      s.has_reverb ||
      s.stripe_running ||
      s.stripe_secret_set ||
      (s.framework_workers && s.framework_workers.length > 0) ||
      (s.plugin_processes && s.plugin_processes.length > 0) ||
      (s.idle_suspended_workers && s.idle_suspended_workers.length > 0)
  );
}

// siteURL is the address a domain of the site opens at: its own, or one of its
// worktrees' or instances'.
export function siteURL(s: Pick<Site, 'tls' | 'url_port'>, domain: string): string {
  return `${s.tls ? 'https' : 'http'}://${domain}${s.url_port ? `:${s.url_port}` : ''}`;
}

export function openSiteInBrowser(s: Site, branch: string = '', urlOverride?: string) {
  const target = activeWorktreeDomain(s, branch);
  // urlOverride carries the LAN share URL when a remote dashboard viewer opens
  // the site: the .test domain only resolves on the host, so off-host we open
  // http://<lan-ip>:<port> instead.
  const url = urlOverride || siteURL(s, target);
  // Opening the site loads it, which wakes it via the activity feed. Clear the
  // idle marker optimistically so the sleep indicator drops immediately rather
  // than lingering until the next poll confirms the activity.
  sites.update((list) =>
    list.map((x) => (x.name === s.name ? { ...x, idle: false, idle_suspended: false } : x))
  );
  window.open(url, '_blank', 'noopener');
}

// siteOfDomain finds the site a link names, by its own domain or a worktree's.
// A removed worktree's domain still ends in its site's, the longest that fits.
export function siteOfDomain(all: Site[], domain: string): Site | undefined {
  return (
    all.find((s) => s.domain === domain) ??
    all.find((s) => s.worktrees?.some((w) => w.domain === domain)) ??
    all.find((s) => checkoutOfDomain(s, domain).instance) ??
    all.filter((s) => domain.endsWith('.' + s.domain)).sort((a, b) => b.domain.length - a.domain.length)[0]
  );
}

// The instances the checkout on branch serves: none in a worktree left out of
// them, which then reads as a site without instances.
export function checkoutInstances(s: Site, branch: string): NonNullable<Site['instances']> {
  if (branch && (s.worktrees || []).find((w) => w.branch === branch)?.instances_left_out) return [];
  return s.instances ?? [];
}

// The domain the checkout on branch answers on, as the picked instance when one
// is named: a worktree serves each instance under its own label.
export function activeWorktreeDomain(s: Site, branch: string, instance: string = ''): string {
  const inst = instance ? s.instances?.find((i) => i.name === instance) : undefined;
  if (inst) return branch ? `${branch}.${inst.domain}` : inst.domain;
  if (!branch) return s.domain;
  const wt = (s.worktrees || []).find((w) => w.branch === branch);
  return wt?.domain || s.domain;
}

// The checkout and instance one of the site's domains names, the main checkout
// as no instance when it names neither.
export function checkoutOfDomain(s: Site, domain: string): { branch: string; instance: string } {
  for (const branch of ['', ...(s.worktrees ?? []).map((w) => w.branch ?? '')]) {
    if (branch && activeWorktreeDomain(s, branch) === domain) return { branch, instance: '' };
    const inst = checkoutInstances(s, branch).find((i) => activeWorktreeDomain(s, branch, i.name) === domain);
    if (inst) return { branch, instance: inst.name };
  }
  return { branch: '', instance: '' };
}

// The picked instance's copy of worker in a checkout's tab; perInstance says the
// worker runs once per instance. The main, no instance, shows the checkout's own unit.
export function instanceWorker(
  s: Site,
  branch: string,
  instance: string,
  worker: string
): { perInstance: boolean; copy?: FrameworkWorker } {
  const byInstance: Record<string, FrameworkWorker[]> = branch
    ? ((s.worktrees || []).find((w) => w.branch === branch)?.instance_workers ?? {})
    : Object.fromEntries((s.instances || []).map((i) => [i.name, i.workers || []]));
  // The main, no instance, runs the checkout's own unit of every worker.
  if (!instance) return { perInstance: false };
  const perInstance = Object.values(byInstance).some((ws) => ws.some((w) => w.name === worker));
  return { perInstance, copy: byInstance[instance]?.find((w) => w.name === worker) };
}

function site(path: string, action: string): string {
  return `/api/sites/${encodeURIComponent(path)}/${action}`;
}

function envQS(branch: string, file?: string): string {
  const params = new URLSearchParams();
  if (branch) params.set('branch', branch);
  if (file) params.set('file', file);
  const s = params.toString();
  return s ? '?' + s : '';
}

// An empty list is a real answer: the framework has no editable dotenv, or the
// one it declares isn't on disk yet. Don't invent a .env the framework never
// reads; the caller decides what to show.
export async function loadSiteEnvFiles(domain: string, branch: string = ''): Promise<string[]> {
  try {
    const res = await apiFetch(site(domain, 'env') + '/files' + envQS(branch));
    if (!res.ok) return [];
    const list = (await res.json()) as string[] | null;
    return Array.isArray(list) ? list : [];
  } catch {
    return [];
  }
}

export async function loadSiteEnv(domain: string, branch: string = '', file: string = ''): Promise<string> {
  const res = await apiFetch(site(domain, 'env') + envQS(branch, file));
  if (!res.ok) throw new Error(m.sites_fileLoadFailed({ file, status: res.status }));
  return await res.text();
}

export interface SaveEnvResult {
  ok: boolean;
  error?: string;
  backupPath?: string;
}

export interface EnvProposeEntry {
  key: string;
  value: string;
  required: boolean;
}

export interface SiteEnvProposal {
  file: string;
  current: string;
  merged: string;
  added: string[];
  addedLines: number[];
  required: string[];
  optional: string[];
  entries: EnvProposeEntry[];
}

// proposeSiteEnv asks the server for a proposed env file that inserts the keys
// the site's env is missing from .env.example, each placed beside its
// neighbours. includeOptional pulls in the keys the app reads with a code
// default too; by default only the required ones are proposed. Passing an
// explicit keys list stages exactly those keys and ignores includeOptional, so
// the review modal can add just the ones the user ticked.
export async function proposeSiteEnv(
  domain: string,
  branch: string = '',
  includeOptional: boolean = false,
  keys?: string[]
): Promise<SiteEnvProposal> {
  const params = new URLSearchParams();
  if (branch) params.set('branch', branch);
  if (keys && keys.length) params.set('keys', keys.join(','));
  else if (includeOptional) params.set('optional', '1');
  const qs = params.toString();
  const res = await apiFetch(site(domain, 'env') + '/propose' + (qs ? '?' + qs : ''));
  if (!res.ok) throw new Error(m.sites_envProposalLoadFailed({ status: res.status }));
  return (await res.json()) as SiteEnvProposal;
}

export interface SiteEnvBackup {
  name: string;
  mtime_unix: number;
}

export async function loadSiteEnvBackups(
  domain: string,
  branch: string = '',
  file: string = ''
): Promise<SiteEnvBackup[]> {
  try {
    const res = await apiFetch(site(domain, 'env') + '/backups' + envQS(branch, file));
    if (!res.ok) return [];
    return (await res.json()) as SiteEnvBackup[];
  } catch {
    return [];
  }
}

export async function loadSiteEnvBackupContent(
  domain: string,
  name: string,
  branch: string = '',
  file: string = ''
): Promise<string> {
  return fetchBackupText(site(domain, 'env') + '/backups/' + encodeURIComponent(name) + envQS(branch, file));
}

export interface RestoreEnvResult {
  ok: boolean;
  error?: string;
  restored?: string;
  content?: string;
}

export async function restoreSiteEnv(
  domain: string,
  branch: string = '',
  file: string = '',
  name: string = ''
): Promise<RestoreEnvResult> {
  try {
    const res = await apiFetch(site(domain, 'env') + '/restore' + envQS(branch, file), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name })
    });
    const data = (await res.json()) as { ok?: boolean; error?: string; restored?: string; content?: string };
    return { ok: Boolean(data.ok), error: data.error, restored: data.restored, content: data.content };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export async function saveSiteEnv(
  domain: string,
  branch: string,
  content: string,
  backup: boolean,
  file: string = ''
): Promise<SaveEnvResult> {
  try {
    const res = await apiFetch(site(domain, 'env') + envQS(branch, file), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content, backup })
    });
    const data = (await res.json()) as { ok?: boolean; error?: string; backup_path?: string };
    return { ok: Boolean(data.ok), error: data.error, backupPath: data.backup_path };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export interface SiteNginx {
  path: string;
  content: string;
  exists: boolean;
}

export interface SiteNginxBackup {
  name: string;
  mtime_unix: number;
}

export interface SaveNginxResult {
  ok: boolean;
  error?: string;
  backupName?: string;
  validationOutput?: string;
  /** Canonical content after save; populated even on reload-failure so the
   *  client can refresh its `original` baseline (the bytes are on disk
   *  regardless of whether the runtime reload step succeeded). */
  content?: string;
  exists?: boolean;
}

export interface RestoreNginxResult {
  ok: boolean;
  error?: string;
  restored?: string;
  content?: string;
}

/** loadSiteNginxBackups returns either a list or an explicit failure.
 *  The earlier shape collapsed transport errors and 500s into [], so the
 *  UI could not tell "no backups exist" from "the server failed to read
 *  the backup directory" — the Restore button silently disappeared in
 *  both cases. Callers now have to handle the error branch explicitly. */
export interface LoadNginxBackupsResult {
  ok: boolean;
  list: SiteNginxBackup[];
  error?: string;
}

/** NginxScope picks which of a site's two custom.d override files a call
 *  targets: the one included at the end of the server block, or the one
 *  included inside the block that serves the site. Only the latter can
 *  override fastcgi_param and proxy_set_header, which nginx resolves per
 *  location and never inherits once a location declares its own. */
export type NginxScope = 'server' | 'location';

/** Server scope is the default on the backend, so its URL stays unqualified
 *  and every previously bookmarked nginx URL keeps hitting the same file. */
const nginxURL = (domain: string, scope: NginxScope, sub = '') =>
  site(domain, 'nginx') + sub + (scope === 'location' ? '?scope=location' : '');

export async function getSiteNginx(domain: string, scope: NginxScope): Promise<SiteNginx> {
  return apiJson<SiteNginx>(nginxURL(domain, scope));
}

export async function saveSiteNginx(
  domain: string,
  scope: NginxScope,
  content: string,
  backup: boolean = false
): Promise<SaveNginxResult> {
  try {
    const res = await apiFetch(nginxURL(domain, scope), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content, backup })
    });
    const data = (await res.json()) as {
      ok?: boolean;
      error?: string;
      backup_name?: string;
      validation_output?: string;
      content?: string;
      exists?: boolean;
    };
    return {
      ok: Boolean(data.ok),
      error: data.error,
      backupName: data.backup_name,
      validationOutput: data.validation_output,
      content: data.content,
      exists: data.exists
    };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export async function loadSiteNginxBackups(
  domain: string,
  scope: NginxScope
): Promise<LoadNginxBackupsResult> {
  return fetchBackupList<SiteNginxBackup>(nginxURL(domain, scope, '/backups'));
}

export async function loadSiteNginxBackupContent(
  domain: string,
  scope: NginxScope,
  name: string
): Promise<string> {
  return fetchBackupText(nginxURL(domain, scope, '/backups/' + encodeURIComponent(name)));
}

export interface ResetNginxResult {
  ok: boolean;
  error?: string;
}

export async function resetSiteNginx(
  domain: string,
  scope: NginxScope
): Promise<ResetNginxResult> {
  try {
    const res = await apiFetch(nginxURL(domain, scope, '/reset'), { method: 'POST' });
    const data = (await res.json()) as { ok?: boolean; error?: string };
    return { ok: Boolean(data.ok), error: data.error };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export async function restoreSiteNginx(
  domain: string,
  scope: NginxScope,
  name: string = ''
): Promise<RestoreNginxResult> {
  try {
    const res = await apiFetch(nginxURL(domain, scope, '/restore'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name })
    });
    const data = (await res.json()) as { ok?: boolean; error?: string; restored?: string; content?: string };
    return { ok: Boolean(data.ok), error: data.error, restored: data.restored, content: data.content };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export const restartSite = (d: string) => postAction(site(d, 'restart'));
export const initGit = (d: string) => postAction(site(d, 'git:init'));
export type GitRemoteOp = 'fetch' | 'pull' | 'push';
export const gitRemote = (d: string, op: GitRemoteOp, branch: string) =>
  postAction(site(d, 'git:' + op) + (branch ? '?branch=' + encodeURIComponent(branch) : ''));
export const pauseSite = (d: string) => postAction(site(d, 'pause'));
export const resumeSite = (d: string) => postAction(site(d, 'unpause'));
export const pinSite = (d: string) => postAction(site(d, 'pin'));
export const unpinSite = (d: string) => postAction(site(d, 'unpin'));
// unlinkSite unlinks a site and, given the site's name typed back, deletes its directory.
export const unlinkSite = (d: string, deleteDirConfirm?: string) =>
  postAction(
    site(d, 'unlink') +
      (deleteDirConfirm === undefined ? '' : `?delete_dir=1&confirm=${encodeURIComponent(deleteDirConfirm)}`)
  );

// What deleting a site's directory takes with it; refused says why it cannot be.
export interface SiteDirReport {
  path: string;
  inside_worktrees?: string[];
  outside_worktrees?: string[];
  uncommitted?: string[];
  unpushed?: number;
  unchecked?: string[];
  refused?: string;
}
export const previewSiteDirDelete = (d: string) => apiJson<SiteDirReport>(site(d, 'unlink:preview'));
// addSuggestedService takes up a suggestion, as preset at version when the
// picker chose another preset or version for it.
export const addSuggestedService = (d: string, name: string, preset = '', version = '') => {
  const q = new URLSearchParams({ name });
  if (preset) q.set('preset', preset);
  if (version) q.set('version', version);
  return postAction(site(d, 'service:add') + '?' + q.toString());
};
export const linkSiteService = (d: string, name: string) =>
  postAction(site(d, 'service:link') + `?name=${encodeURIComponent(name)}`);
// linkableServices are the installed services the site can still be wired to, and
// whether lerd writes the env file that wires them.
export async function linkableServices(d: string): Promise<{ names: string[]; writesEnv: boolean }> {
  const out = await apiJson<{ services?: string[]; writes_env?: boolean; error?: string }>(site(d, 'service:linkable'));
  if (!out.services) throw new Error(out.error || m.common_requestFailed());
  return { names: out.services, writesEnv: Boolean(out.writes_env) };
}
export const useSiteDatabase = (d: string, name: string) =>
  postAction(site(d, 'db:use') + `?name=${encodeURIComponent(name)}`);
export const removeSiteService = (d: string, name: string) =>
  postAction(site(d, 'service:remove') + `?name=${encodeURIComponent(name)}`);
export const openInEditor = (d: string, branch: string = '') =>
  postAction(site(d, 'editor:open') + (branch ? `?branch=${encodeURIComponent(branch)}` : ''));
export const openTerminal = (d: string, branch: string = '') =>
  postAction(site(d, 'terminal') + (branch ? `?branch=${encodeURIComponent(branch)}` : ''));

export function openFolder(path: string) {
  return apiFetch('/api/open-folder', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path })
  });
}

export function setWorktreeDBIsolated(
  d: string,
  branch: string,
  isolated: boolean,
  source: string = ''
) {
  const params = new URLSearchParams({ branch, isolated: String(isolated) });
  if (isolated && source) params.set('source', source);
  return postAction(site(d, 'db:isolate') + '?' + params.toString());
}

export const toggleTLS = (s: Site) => postAction(site(s.domain, s.tls ? 'unsecure' : 'secure'));
export interface ShareState {
  lan_port?: number;
  lan_share_url?: string;
  public_shared?: boolean;
  public_share_url?: string;
  tunnel_url?: string;
  tunnel_tool?: string;
  tunnel_external?: boolean;
}
// What the share calls take as their branch: a worktree's branch, or with an
// instance "<branch>:<instance>", as git allows no colon in a branch name.
export const shareKey = (branch: string, instance: string = '') => (instance ? `${branch}:${instance}` : branch);
// How the checkout, or the instance, that key names is shared.
export function shareState(s: Site, key: string): ShareState {
  if (!key) return s;
  if (key.includes(':')) return s.instance_shares?.[key] ?? {};
  return (s.worktrees || []).find((w) => w.branch === key) ?? {};
}
export const toggleLANShare = (s: Site, branch: string = '') => {
  const isOn = Boolean(shareState(s, branch).lan_port);
  const action = isOn ? 'lan:unshare' : 'lan:share';
  const qs = branch ? `?branch=${encodeURIComponent(branch)}` : '';
  return postAction(site(s.domain, action) + qs);
};
export interface ShareToolStatus {
  name: string;
  label: string;
  binary: string;
  installed: boolean;
  // The tool has no binary here and runs from a published image instead.
  containerised?: boolean;
  // The image is the only route left, and it needs a token before it can run.
  needs_token?: boolean;
  install_url?: string;
  // Settings a plugin's tool declares. A secret's value is never sent, only set.
  options?: ShareOptionState[];
}
export interface ShareOptionState {
  key: string;
  label: string;
  type: 'text' | 'secret';
  description?: string;
  value?: string;
  set: boolean;
}
export interface ShareToolsInfo {
  tools: ShareToolStatus[];
  auto?: string;
  default?: string;
  base_domain?: string;
  base_domain_answered?: boolean;
  // Whether an ngrok token is stored. The token itself never leaves the host.
  ngrok_token_set?: boolean;
  // Extra flags every ngrok share passes to ngrok. Not a credential, so it is
  // read back for the form to show.
  ngrok_args?: string;
  // Domain a public (reverse-proxy) share is served under, as <site>.<base>.
  public_base_domain?: string;
}
export const loadShareTools = () => apiJson<ShareToolsInfo>('/api/share-tools');
export const startTunnel = (s: Site, tool: string = '', branch: string = '', domain: string = '') => {
  const params = new URLSearchParams();
  if (tool) params.set('tool', tool);
  if (branch) params.set('branch', branch);
  if (domain) params.set('domain', domain);
  const qs = params.toString();
  return postAction(site(s.domain, 'tunnel:start') + (qs ? `?${qs}` : ''));
};
// Records the answer to the base-domain question. remember false forgets it, so
// the share menu asks again next time.
export async function saveShareDomain(
  domain: string,
  remember: boolean
): Promise<{ ok: boolean; error?: string }> {
  return postAction('/api/share-tools', { base_domain: domain, remember });
}
// Stores the ngrok settings: the auth token (cleared when empty) and the extra
// flags every share passes to ngrok. An omitted field leaves the stored value
// alone, and the token is only ever sent, never read back out of the API.
export async function saveShareNgrok(p: {
  token?: string;
  args?: string;
}): Promise<{ ok: boolean; error?: string }> {
  return postAction('/api/share-tools', {
    ...(p.token !== undefined ? { ngrok_token: p.token } : {}),
    ...(p.args !== undefined ? { ngrok_args: p.args } : {})
  });
}
// Stores settings of a plugin's share tool. A key left out keeps its value and
// an empty one clears it.
export const saveShareToolOptions = (tool: string, options: Record<string, string>) =>
  postAction('/api/share-tools', { tool, options });
export const stopTunnel = (s: Site, branch: string = '') =>
  postAction(site(s.domain, 'tunnel:stop') + (branch ? `?branch=${encodeURIComponent(branch)}` : ''));
// Starts or stops the public (reverse-proxy) share for the site or a worktree.
export const togglePublicShare = (s: Site, branch: string = '') => {
  const isOn = Boolean(shareState(s, branch).public_shared);
  const action = isOn ? 'public:unshare' : 'public:share';
  const qs = branch ? `?branch=${encodeURIComponent(branch)}` : '';
  return postAction(site(s.domain, action) + qs);
};
// Sets (or clears, when empty) the public-share base domain.
export async function savePublicBase(base: string): Promise<{ ok: boolean; error?: string }> {
  return postAction('/api/share-tools', { public_base_domain: base });
}
export const toggleQueue = (s: Site) =>
  postAction(site(s.domain, s.queue_running ? 'queue:stop' : 'queue:start'));
export const toggleHorizon = (s: Site) =>
  postAction(site(s.domain, s.horizon_running ? 'horizon:stop' : 'horizon:start'));
export const setHorizonReload = (s: Site, enabled: boolean) =>
  postAction(site(s.domain, 'horizon:reload') + `?enabled=${enabled ? 'true' : 'false'}`);
export const installHorizonReloadWatcher = (s: Site) =>
  postAction(site(s.domain, 'horizon:install-watcher'));
export const setOctaneReload = (s: Site, enabled: boolean) =>
  postAction(site(s.domain, 'octane:reload') + `?enabled=${enabled ? 'true' : 'false'}`);
export const installOctaneReloadWatcher = (s: Site) =>
  postAction(site(s.domain, 'octane:install-watcher'));
export const toggleSchedule = (s: Site) =>
  postAction(site(s.domain, s.schedule_running ? 'schedule:stop' : 'schedule:start'));
export const toggleReverb = (s: Site) =>
  postAction(site(s.domain, s.reverb_running ? 'reverb:stop' : 'reverb:start'));
export const toggleStripe = (s: Site) =>
  postAction(site(s.domain, s.stripe_running ? 'stripe:stop' : 'stripe:start'));
// The Stripe listener settings as the dashboard edits them. thinEvents is the
// comma-separated text of the field; the backend splits it.
export interface StripeSettings {
  path: string;
  secretEnvKey: string;
  projectName: string;
  thinEvents: string;
  thinPath: string;
}
export const stripeSettings = (s: Site): StripeSettings => ({
  path: s.stripe_webhook_path || '/stripe/webhook',
  secretEnvKey: s.stripe_secret_env_key || 'STRIPE_SECRET',
  projectName: s.stripe_project_name || '',
  thinEvents: (s.stripe_thin_events || []).join(', '),
  thinPath: s.stripe_thin_path || ''
});
export const setStripeConfig = (s: Site, v: StripeSettings) =>
  postAction(
    site(s.domain, 'stripe:config') +
      '?' +
      new URLSearchParams({
        path: v.path,
        secret_env_key: v.secretEnvKey,
        project_name: v.projectName,
        thin_events: v.thinEvents,
        thin_path: v.thinPath
      })
  );
// Saves the values for a worker's tunable options to the project's .lerd.yaml.
// The backend drops what matches the framework default and restarts the worker
// when it is running, so the new command takes effect without a manual toggle.
export async function saveWorkerOptions(
  s: Site,
  worker: string,
  values: Record<string, string>
): Promise<{ ok: boolean; error?: string }> {
  return postAction(site(s.domain, `worker:${worker}:options`), { values });
}

export interface CustomWorker {
  label?: string;
  command: string;
}
// A worker the project defines itself, kept in .lerd.yaml next to the
// framework's. Add refuses a name the site already has a worker under. Each
// reloads the sites on success so the toggle row shows the change at once.
async function customWorkerAction(path: string, body?: unknown) {
  const r = await postAction(path, body);
  if (r.ok) await loadSites();
  return r;
}
export const addCustomWorker = (s: Site, name: string, w: CustomWorker) =>
  customWorkerAction(site(s.domain, 'worker:add'), { name, ...w });
export const editCustomWorker = (s: Site, name: string, w: CustomWorker) =>
  customWorkerAction(site(s.domain, `worker:${name}:edit`), w);
export const removeCustomWorker = (s: Site, name: string) =>
  customWorkerAction(site(s.domain, `worker:${name}:remove`));

// An instance names that instance's copy of the worker, as lerd worker -i does;
// main names the main checkout's own unit alone, on an app with instances.
export const toggleWorker = (
  s: Site,
  w: Pick<FrameworkWorker, 'name' | 'running'>,
  branch: string = '',
  instance: string = '',
  main: boolean = false
) =>
  postAction(
    site(s.domain, 'worker:' + w.name + (w.running ? ':stop' : ':start')) +
      query({ branch, instance, main: main ? '1' : '' })
  );

function query(params: Record<string, string>): string {
  const q = new URLSearchParams(Object.entries(params).filter(([, v]) => v)).toString();
  return q ? '?' + q : '';
}

export type TinkerResponse = {
  ok: boolean;
  stdout: string;
  stderr: string;
  exit_code: number;
  duration_ms: number;
  mode: 'tinker' | 'php';
  error?: string;
};

function tinkerURL(domain: string, action: string, branch: string): string {
  const base = site(domain, action);
  return branch ? `${base}?branch=${encodeURIComponent(branch)}` : base;
}

export async function runTinker(
  domain: string,
  code: string,
  branch: string = '',
  instance: string = ''
): Promise<TinkerResponse> {
  // On an app with instances the server needs to know which one to run against.
  const url = tinkerURL(domain, 'tinker', branch);
  const query = instance ? `${url.includes('?') ? '&' : '?'}instance=${encodeURIComponent(instance)}` : '';
  try {
    const res = await apiFetch(url + query, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code })
    });
    const data = (await res.json()) as TinkerResponse;
    return data;
  } catch (e) {
    return {
      ok: false,
      stdout: '',
      stderr: '',
      exit_code: -1,
      duration_ms: 0,
      mode: 'php',
      error: e instanceof Error ? e.message : m.common_requestFailed()
    };
  }
}

export type TinkerSnippet = {
  name: string;
  label: string;
  source: 'project' | 'tinkerwell' | 'global';
  content: string;
};

export async function fetchTinkerSnippets(
  domain: string,
  branch: string = ''
): Promise<TinkerSnippet[]> {
  try {
    const res = await apiFetch(tinkerURL(domain, 'tinker:snippets', branch));
    if (!res.ok) return [];
    return (await res.json()) as TinkerSnippet[];
  } catch {
    return [];
  }
}

export type TinkerSnippetsResult = {
  ok: boolean;
  snippets?: TinkerSnippet[];
  error?: string;
};

// Save and delete answer the refreshed snippet list so the picker can update
// without a second round trip.
export async function saveTinkerSnippet(
  domain: string,
  snippet: { name: string; source: 'project' | 'global'; content: string },
  branch: string = ''
): Promise<TinkerSnippetsResult> {
  try {
    const res = await apiFetch(tinkerURL(domain, 'tinker:snippets', branch), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(snippet)
    });
    if (!res.ok) return { ok: false, error: (await res.text()).trim() };
    return { ok: true, snippets: (await res.json()) as TinkerSnippet[] };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export async function deleteTinkerSnippet(
  domain: string,
  snippet: { name: string; source: string },
  branch: string = ''
): Promise<TinkerSnippetsResult> {
  const base = tinkerURL(domain, 'tinker:snippets', branch);
  const sep = base.includes('?') ? '&' : '?';
  const url = `${base}${sep}source=${encodeURIComponent(snippet.source)}&name=${encodeURIComponent(snippet.name)}`;
  try {
    const res = await apiFetch(url, { method: 'DELETE' });
    if (!res.ok) return { ok: false, error: (await res.text()).trim() };
    return { ok: true, snippets: (await res.json()) as TinkerSnippet[] };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export async function setSiteVersion(
  s: Site,
  type: 'php' | 'node',
  version: string,
  branch: string = ''
) {
  try {
    const params = new URLSearchParams({ version });
    if (branch) params.set('branch', branch);
    const res = await apiFetch(site(s.domain, type) + '?' + params.toString(), {
      method: 'POST'
    });
    const data = (await res.json()) as { ok?: boolean; error?: string };
    return { ok: Boolean(data.ok), error: data.error };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

// Switch a site's PHP between the shared FPM container and a PHP-FPM on the
// host. The daemon does the whole switch (env, vhost, framework cache,
// workers), so this only reports what it said.
export async function setSiteRuntime(s: Site, target: 'native' | 'fpm') {
  try {
    const res = await apiFetch(site(s.domain, 'runtime') + '?target=' + target, {
      method: 'POST'
    });
    const data = (await res.json()) as { ok?: boolean; error?: string };
    return { ok: Boolean(data.ok), error: data.error };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export function fpmContainer(s: Site): string {
  // A native site is served by a process on the host; there is no container to
  // name, and inventing one would send logs and shells at something absent.
  if (s.runtime === 'native') return '';
  if (s.custom_container) return 'lerd-custom-' + (s.name || s.domain);
  if (s.runtime === 'frankenphp') return 'lerd-fp-' + (s.name || s.domain);
  if (s.runtime === 'fpm-custom') return 'lerd-cfpm-' + (s.name || s.domain);
  if (!s.php_version) return '';
  return 'lerd-php' + s.php_version.replace('.', '') + '-fpm';
}

export function fpmTabLabel(s: Site): string {
  if (s.runtime === 'native') return 'PHP';
  if (s.custom_container) return 'Container';
  if (s.runtime === 'frankenphp') return 'FrankenPHP';
  if (s.runtime === 'fpm-custom') return 'Custom FPM';
  return 'PHP-FPM';
}
