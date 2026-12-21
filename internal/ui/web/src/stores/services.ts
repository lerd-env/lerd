import type { IdleFreed } from '$lib/idleFreed';
import { m } from '../paraglide/messages.js';
import { writable, derived, get } from 'svelte/store';
import { apiJson, apiFetch } from '$lib/api';
import { wsMessage } from '$lib/ws';
import { pullSize } from '$lib/bytes';
import { confirmDownload } from './downloadConfirm';
import { sites } from './sites';
import { groupByCategory, type CategoryGroup } from '$lib/presetCategories';
import { announce, serviceStatusChanges } from '$lib/announce';
import { readNDJSON } from '$lib/ndjson';
import { definitionLabels } from '$lib/serviceLabels.svelte';
import { fetchBackupList, fetchBackupText } from '$lib/backups';

// One published port of a service: its container-internal port, its preset
// default host port, and the current host override (0/undefined = on default).
export interface ServicePortMapping {
  container: number;
  default: number;
  published?: number;
}

export interface Service {
  name: string;
  external?: string;
  external_tools?: string;
  family?: string;
  // The name the service is shown under, from its definition.
  label?: string;
  status: string;
  version?: string;
  env_vars?: Record<string, string>;
  dashboard?: string;
  dashboard_external?: boolean;
  connection_url?: string;
  // Host (published) port the service is exposed on; reflects a moved port.
  port?: number;
  // Hostname nginx serves the service on, when it has one.
  domain?: string;
  // Published-port override (0/undefined = default), the preset default host
  // port, and the extra published mappings — read by the ports modal.
  published_port?: number;
  default_port?: number;
  extra_ports?: string[];
  // Published mappings past the primary (a multi-port service like mailpit or
  // rustfs): container-internal port, preset-default host port, current override.
  secondary_ports?: ServicePortMapping[];
  custom?: boolean;
  is_default?: boolean;
  // True when lerd ships this service as a bundled preset (default-stack or
  // optional). Drives the ports modal's extra-ports affordance.
  preset_owned?: boolean;
  // The plugin it was installed from; removing that plugin removes it.
  plugin?: string;
  tunable?: boolean;
  // True for a database engine (mysql/mariadb/postgres/mongo), so the detail
  // view shows its Databases tab.
  is_database?: boolean;
  // Non-database entity kinds the service's preset declares (buckets,
  // keyspaces…), so the detail view shows the generic overview tab.
  entity_kinds?: string[];
  site_count: number;
  site_domains?: string[];
  pinned?: boolean;
  // The pinned sites keeping it from sleeping.
  kept_awake_by?: string[];
  paused?: boolean;
  // Stopped by idle-suspend; it wakes on the next request or dashboard visit.
  idle_suspended?: boolean;
  // What it held when idle-suspend put it to sleep.
  idle_freed?: IdleFreed;
  depends_on?: string[];
  // Resolved from the service's preset YAML, so a service predating these
  // fields still renders with the right category, icon and brand colour.
  category?: string;
  icon?: string;
  color?: string;
  admin_for?: string[];
  admin_rank?: number;
  // The preset this service came from ("mariadb" for "mariadb-11-8"), matched
  // against another preset's admin_for to find the UI that administers it.
  preset?: string;
  queue_site?: string;
  stripe_listener_site?: string;
  schedule_worker_site?: string;
  reverb_site?: string;
  horizon_site?: string;
  worker_site?: string;
  worker_name?: string;
  worker_label?: string;
  worker_worktree?: string;
  worker_worktree_domain?: string;
  // <plugin>/<process> for a plugin's long-lived process.
  plugin_process?: string;
  update_strategy?: string;
  update_available?: boolean;
  latest_version?: string;
  upgrade_version?: string;
  previous_version?: string;
  migration_supported?: boolean;
  can_rollback?: boolean;
  port_conflicts?: PortConflict[];
  // Client tools this service exposes as host shims (mysqldump, pg_dump…), each
  // with whether the host already has the tool and the user's current decision.
  client_shims?: ClientShimInfo[];
}

export interface PortConflict {
  port: string;
  label?: string;
}

export interface ClientShimInfo {
  tool: string;
  // The service that actually backs the shim. When it differs from the service
  // being viewed, this row is a same-family duplicate managed elsewhere.
  owner?: string;
  host_has: boolean;
  enabled: boolean;
  decided: boolean;
}

export interface PhaseEvent {
  phase: string;
  image?: string;
  message?: string;
  dep?: string;
  state?: string;
  unit?: string;
  error?: string;
  bytes?: number;
}

export interface UpdateProgress {
  phase: string;
  message: string;
  error?: boolean;
}

export const updateProgress = writable<Record<string, UpdateProgress>>({});

export const services = writable<Service[]>([]);
services.subscribe((list) => {
  definitionLabels.services = Object.fromEntries(list.filter((s) => s.label).map((s) => [s.name, s.label as string]));
});
export const servicesLoaded = writable<boolean>(false);

export async function loadServices() {
  try {
    const list = await apiJson<Service[]>('/api/services');
    services.set(Array.isArray(list) ? list : []);
    servicesLoaded.set(true);
  } catch {
    /* keep previous */
  }
}

export function applyServices(data: unknown) {
  if (!Array.isArray(data)) return;
  const changes = serviceStatusChanges(get(services), data as Service[], isWorker);
  services.set(data as Service[]);
  servicesLoaded.set(true);
  if (changes.length > 0) {
    announce(changes.map((c) => `${serviceLabel(c.name)}: ${c.running ? m.common_running() : m.common_stopped()}`).join('. '));
  }
}

wsMessage.subscribe((msg) => {
  if (msg?.services) applyServices(msg.services);
});

function isWorker(s: Service): boolean {
  return Boolean(
    s.queue_site ||
      s.horizon_site ||
      s.stripe_listener_site ||
      s.schedule_worker_site ||
      s.reverb_site ||
      s.worker_site ||
      s.plugin_process
  );
}

export const coreServices = derived(services, ($s) => $s.filter((x) => !isWorker(x)));

// Plugin processes show on the dashboard's Workers card only: their start and
// stop go through the plugin's own commands, not the service actions.
export const pluginProcesses = derived(services, ($s) => $s.filter((x) => x.plugin_process));

// The core services list bucketed by the service's category (databases, cache,
// messaging…) so the middle panel shows one labelled section per type instead
// of a flat list. Reuses the same taxonomy the discovery grid groups by.
export const coreServiceGroups = derived(
  coreServices,
  ($core): CategoryGroup<Service>[] => groupByCategory($core)
);

export interface WorkerGroup {
  key: string;
  label: string;
  items: Service[];
}

export const workerGroups = derived(services, ($s): WorkerGroup[] => {
  // Horizon double-emits: the backend lists it under horizon_site AND the
  // generic worker_site lens. Drop the worker_site copy here.
  const workers = $s.filter(
    (x) => x.worker_site && !(x.worker_name === 'horizon' || x.name?.startsWith('horizon-'))
  );
  // Bucket store-defined workers (vite, etc.) by worker_name so each worker
  // gets its own group instead of all sharing a generic "Workers" header.
  const byName = new Map<string, { label: string; items: Service[] }>();
  for (const w of workers) {
    const key = w.worker_name || 'workers';
    const label = w.worker_label || w.worker_name || 'Workers';
    const bucket = byName.get(key) || { label, items: [] };
    bucket.items.push(w);
    byName.set(key, bucket);
  }
  const dynamic: WorkerGroup[] = [...byName.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, b]) => ({ key, label: b.label, items: b.items }));

  const groups: WorkerGroup[] = [
    { key: 'queue', label: 'Queues', items: $s.filter((x) => x.queue_site) },
    { key: 'horizon', label: 'Horizon', items: $s.filter((x) => x.horizon_site) },
    { key: 'schedule', label: 'Schedules', items: $s.filter((x) => x.schedule_worker_site) },
    { key: 'reverb', label: 'Reverb', items: $s.filter((x) => x.reverb_site) },
    { key: 'stripe', label: 'Stripe', items: $s.filter((x) => x.stripe_listener_site) },
    ...dynamic
  ];
  return groups.filter((g) => g.items.length > 0);
});

export type ServiceAction = 'start' | 'stop' | 'restart' | 'pin' | 'unpin' | 'remove';

export async function serviceAction(
  name: string,
  action: ServiceAction,
  opts: { removeData?: boolean } = {}
): Promise<boolean> {
  // A first start fetches the image, so it asks like every other download.
  if (action === 'start' && !(await confirmDownload(serviceLabel(name), { service: name, action }))) {
    return false;
  }
  try {
    const params = new URLSearchParams();
    if (action === 'remove' && opts.removeData) params.set('removeData', 'true');
    const url =
      '/api/services/' +
      encodeURIComponent(name) +
      '/' +
      action +
      (params.toString() ? '?' + params.toString() : '');
    const res = await apiFetch(url, { method: 'POST' });
    if (res.ok) await loadServices();
    return res.ok;
  } catch {
    return false;
  }
}

// setServicePorts sends the primary published-port override (null = reset to
// default), any secondary-port overrides keyed by container port, and the full
// extra-ports set in one request, routed through the shared serviceops layer
// server-side. Returns {ok, error} so the modal can surface a validation failure
// (e.g. a port already in use).
export async function setServicePorts(
  name: string,
  body: {
    published_port: number | null;
    published_ports?: Record<string, number>;
    extra_ports: string[];
  }
): Promise<{ ok: boolean; error?: string }> {
  try {
    const res = await apiFetch('/api/services/' + encodeURIComponent(name) + '/ports', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    });
    const data = (await res.json().catch(() => ({}))) as { ok?: boolean; error?: string };
    if (res.ok && data.ok) {
      await loadServices();
      return { ok: true };
    }
    return { ok: false, error: data.error || m.common_failed() };
  } catch (e) {
    return { ok: false, error: String(e) };
  }
}

export async function setServiceShim(
  name: string,
  body: { tool: string; enabled: boolean }
): Promise<{ ok: boolean; error?: string }> {
  try {
    const res = await apiFetch('/api/services/' + encodeURIComponent(name) + '/shims', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    });
    const data = (await res.json().catch(() => ({}))) as { ok?: boolean; error?: string };
    if (res.ok && data.ok) {
      await loadServices();
      return { ok: true };
    }
    // A toggle usually fails because the shim dir no longer holds what the
    // dashboard is showing, so refresh on the way out as well: the control ends
    // up where the server says it belongs, beside the reason it did not move.
    await loadServices();
    return { ok: false, error: data.error || m.common_failed() };
  } catch (e) {
    return { ok: false, error: String(e) };
  }
}

export interface UpdateAvailability {
  service: string;
  current_image?: string;
  current_tag?: string;
  latest_tag?: string;
  latest_image?: string;
  available: boolean;
  strategy?: string;
  upgrade_tag?: string;
  upgrade_image?: string;
  previous_image?: string;
  can_rollback?: boolean;
}

export async function checkServiceUpdates(
  name: string
): Promise<{ ok: boolean; avail?: UpdateAvailability; error?: string }> {
  try {
    const url = '/api/services/' + encodeURIComponent(name) + '/updates';
    const res = await apiFetch(url, { method: 'POST' });
    if (!res.ok) {
      const text = await res.text().catch(() => '');
      return { ok: false, error: text || res.statusText };
    }
    const avail = (await res.json()) as UpdateAvailability;
    await loadServices();
    // Optimistic patch — the server's snapshot rebuild runs in a background
    // goroutine, so loadServices above can race and return the pre-rebuild
    // snapshot. Patch the relevant fields locally so the badge reflects the
    // freshly-resolved availability immediately; the next WS push reconciles.
    services.update((list) =>
      list.map((s) => {
        if (s.name !== name) return s;
        return {
          ...s,
          update_available: Boolean(avail.available && avail.latest_tag),
          latest_version: avail.latest_tag || '',
          upgrade_version: avail.upgrade_tag || ''
        };
      })
    );
    return { ok: true, avail };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : 'request failed' };
  }
}

export type UpdateAction = 'update' | 'migrate' | 'rollback' | 'reinstall';

function setProgress(name: string, p: UpdateProgress | null) {
  updateProgress.update((m) => {
    const next = { ...m };
    if (p === null) delete next[name];
    else next[name] = p;
    return next;
  });
}

function phaseLabel(phase: string): string {
  switch (phase) {
    case 'checking_registry':
      return 'Checking registry…';
    case 'pulling_image':
      return 'Pulling image…';
    case 'writing_quadlet':
      return 'Writing unit…';
    case 'restarting_unit':
      return 'Restarting…';
    case 'waiting_ready':
      return 'Waiting for ready…';
    case 'dumping_data':
      return 'Dumping data…';
    case 'restoring_data':
      return 'Restoring data…';
    case 'restore_warnings':
      return 'Restored with errors';
    case 'swapping_data_dir':
      return 'Swapping data dir…';
    case 'starting_deps':
      return 'Starting dependencies…';
    case 'reinstall_starting':
      return 'Reinstalling…';
    case 'stopping_unit':
      return 'Stopping…';
    case 'removing_container':
      return 'Removing container…';
    case 'removing_data':
      return 'Renaming data dir aside…';
    case 'removing_quadlet':
      return 'Removing unit…';
    case 'removing_config':
      return 'Removing config…';
    case 'regenerating_consumers':
      return 'Refreshing consumers…';
    case 'reprovisioning_sites':
      return 'Reprovisioning linked sites…';
    case 'reprovisioning_site':
      return 'Reprovisioning…';
    case 'reprovisioning_skipped':
      return 'Reprovisioning skipped';
    case 'reprovisioning_failed':
      return 'Reprovisioning failed';
    case 'domain_adopted':
      return 'Serving on its own domain…';
    case 'starting_unit':
      return 'Starting…';
    case 'installing_config':
      return 'Writing config…';
    case 'done':
      return 'Done';
    default:
      return phase || 'Working…';
  }
}

export async function streamServiceAction(
  name: string,
  action: UpdateAction,
  opts: { tag?: string; resetData?: boolean; confirmed?: boolean } = {}
): Promise<{ ok: boolean; error?: string }> {
  // Every service action that can pull goes through here, so one confirmation
  // covers update, migrate, rollback and reinstall.
  if (!opts.confirmed && !(await confirmDownload(serviceLabel(name), { service: name, action, tag: opts.tag || '' }))) {
    return { ok: false };
  }

  const params = new URLSearchParams();
  if (opts.tag) params.set('tag', opts.tag);
  if (action === 'reinstall' && opts.resetData) params.set('resetData', 'true');
  const url = '/api/services/' + encodeURIComponent(name) + '/' + action + (params.toString() ? '?' + params.toString() : '');

  const initialPhase = action === 'reinstall' ? 'reinstall_starting' : 'checking_registry';
  setProgress(name, { phase: initialPhase, message: phaseLabel(initialPhase) });
  try {
    const res = await apiFetch(url, { method: 'POST' });
    if (!res.body) {
      setProgress(name, null);
      return { ok: false, error: 'streaming not supported' };
    }
    let finalError: string | undefined;
    // A restore the engine complained about is the last thing worth reading, so
    // it outlives the phase that follows it instead of being wiped on success.
    let finalWarning: string | undefined;
    await readNDJSON<PhaseEvent>(res.body, (evt) => {
      if (evt.phase === 'error') {
        finalError = evt.error || m.common_failed();
        setProgress(name, { phase: 'error', message: finalError, error: true });
        return;
      }
      if (evt.phase === 'done') return;
      if (evt.phase === 'restore_warnings') finalWarning = evt.message || phaseLabel(evt.phase);
      const message =
        evt.phase === 'pulling_image' && evt.image
          ? 'Pulling ' + evt.image + pullSize(evt.bytes)
          : evt.message || phaseLabel(evt.phase);
      setProgress(name, { phase: evt.phase, message });
    });
    if (finalError) {
      setTimeout(() => setProgress(name, null), 5000);
    } else if (finalWarning) {
      setProgress(name, { phase: 'restore_warnings', message: finalWarning, error: true });
      setTimeout(() => setProgress(name, null), 15000);
    } else {
      setProgress(name, null);
    }
    await loadServices();
    // Optimistic patch on success. The server's snapshot rebuild is async
    // (runs in the eventbus subscriber goroutine), so loadServices above
    // can race in and return the pre-rebuild snapshot — leaving the
    // "update available" badge and the latest_version pointer stuck on
    // the values we just resolved. Patch the relevant fields locally so
    // the badge disappears immediately; the next WS push will reconcile
    // with authoritative state (including the new version label).
    if (!finalError) {
      const tagApplied = opts.tag || '';
      services.update((list) =>
        list.map((s) => {
          if (s.name !== name) return s;
          if (action === 'update' || action === 'migrate') {
            return {
              ...s,
              update_available: false,
              latest_version: '',
              upgrade_version: action === 'migrate' ? '' : s.upgrade_version,
              version: tagApplied ? 'v' + tagApplied : s.version
            };
          }
          if (action === 'rollback') {
            // rollback target is the previous_version image; leave update_available
            // alone since the server may flip it back true on the next check.
            return { ...s, previous_version: '', can_rollback: false };
          }
          return s;
        })
      );
    }
    return { ok: !finalError, error: finalError };
  } catch (e) {
    setProgress(name, null);
    return { ok: false, error: e instanceof Error ? e.message : 'request failed' };
  }
}

export interface ServiceUpdateResult {
  name: string;
  ok: boolean;
  error?: string;
}

// updateServices applies the safe update to each service one at a time, since
// parallel pulls fight over bandwidth. The caller has already confirmed the batch.
export async function updateServices(
  names: string[],
  onresult?: (result: ServiceUpdateResult) => void
): Promise<ServiceUpdateResult[]> {
  const results: ServiceUpdateResult[] = [];
  for (const name of names) {
    const { ok, error } = await streamServiceAction(name, 'update', { confirmed: true });
    const result = ok ? { name, ok } : { name, ok, error };
    results.push(result);
    onresult?.(result);
  }
  return results;
}

export interface ServiceConfig {
  supported: boolean;
  target: string;
  content: string;
  exists: boolean;
}

export interface ServiceTuningBackup {
  name: string;
  mtime_unix: number;
}

export interface SaveTuningResult {
  ok: boolean;
  error?: string;
  backupName?: string;
  /** Canonical content after the operation, populated on both success
   *  and the auto-rollback path so the editor can refresh its
   *  `original` baseline without an extra GET. */
  content?: string;
  exists?: boolean;
  /** True when the restart failed and the handler restored the prior
   *  bytes; the editor uses this to clear the dirty indicator instead
   *  of staying perpetually dirty against bytes that never landed. */
  rolledBack?: boolean;
}

export interface RestoreTuningResult {
  ok: boolean;
  error?: string;
  restored?: string;
  content?: string;
  /** True when the restored bytes themselves crashed the service and
   *  the handler auto-reverted to the pre-restore content. The modal
   *  uses this to render "restore reverted, prior config restored"
   *  instead of a bare "service did not become ready" that reads as
   *  if the service is still broken. */
  rolledBack?: boolean;
}

export interface ResetTuningResult {
  ok: boolean;
  error?: string;
  /** True when the template restart failed and the handler restored
   *  the pre-reset content. */
  rolledBack?: boolean;
  /** Name of the implicit recovery backup the reset always stages of
   *  the pre-reset content. Lets the modal tell the user "your
   *  previous config is kept as <name>, you can restore it any time"
   *  even when they never ticked the explicit backup checkbox. */
  autoBackupName?: string;
  content?: string;
  exists?: boolean;
}

/** loadServiceTuningBackups returns either the list or an explicit
 *  failure. A real server error (500) and a genuinely empty backup
 *  directory used to be indistinguishable from each other; the new
 *  shape lets the UI surface the failure inline. */
export interface LoadTuningBackupsResult {
  ok: boolean;
  list: ServiceTuningBackup[];
  error?: string;
}

const tuningURL = (name: string) =>
  '/api/services/' + encodeURIComponent(name) + '/config';

export async function getServiceConfig(name: string): Promise<ServiceConfig> {
  return apiJson<ServiceConfig>(tuningURL(name));
}

async function readPlainTextError(res: Response): Promise<string> {
  // Read the body once as text and fall back to status text if empty.
  // Used by save/restore/reset to surface non-2xx plain-text bodies
  // (404 not-installed, 400 unsupported-family, 500 MaterializeService
  // Tuning failures) without trying to JSON.parse them.
  const body = await res.text().catch(() => '');
  return body.trim() || `${res.status} ${res.statusText}`;
}

export async function saveServiceConfig(
  name: string,
  content: string,
  backup: boolean = false
): Promise<SaveTuningResult> {
  try {
    const res = await apiFetch(tuningURL(name), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content, backup })
    });
    // Any non-2xx response from this endpoint is plain text (the
    // handler uses http.Error for the install / family / IO failure
    // branches). Surface the body verbatim so the modal shows the
    // actual server reason instead of "Unexpected token <...> in
    // JSON" from a failed res.json() against plain text.
    if (!res.ok) {
      return { ok: false, error: await readPlainTextError(res) };
    }
    const data = (await res.json()) as {
      ok?: boolean;
      error?: string;
      backup_name?: string;
      content?: string;
      exists?: boolean;
      rolled_back?: boolean;
    };
    return {
      ok: Boolean(data.ok),
      error: data.error,
      backupName: data.backup_name,
      content: data.content,
      exists: data.exists,
      rolledBack: data.rolled_back
    };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
  // No finally { loadServices() } — the publishAfter middleware on
  // the services route already broadcasts a sites/services WS frame
  // when the handler returns, which the frontend's wsMessage
  // subscriber turns into the same refresh. Calling here would
  // double-fetch /api/services on every save.
}

export async function loadServiceTuningBackups(name: string): Promise<LoadTuningBackupsResult> {
  return fetchBackupList<ServiceTuningBackup>(tuningURL(name) + '/backups');
}

export async function loadServiceTuningBackupContent(name: string, backupName: string): Promise<string> {
  return fetchBackupText(tuningURL(name) + '/backups/' + encodeURIComponent(backupName));
}

export async function restoreServiceTuning(
  name: string,
  backupName: string = ''
): Promise<RestoreTuningResult> {
  try {
    const res = await apiFetch(tuningURL(name) + '/restore', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: backupName })
    });
    if (!res.ok) {
      return { ok: false, error: await readPlainTextError(res) };
    }
    const data = (await res.json()) as {
      ok?: boolean;
      error?: string;
      restored?: string;
      content?: string;
      rolled_back?: boolean;
    };
    return {
      ok: Boolean(data.ok),
      error: data.error,
      restored: data.restored,
      content: data.content,
      rolledBack: data.rolled_back
    };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
  // No finally { loadServices() } — the publishAfter(KindServices)
  // middleware on /api/services/ already triggers a WS broadcast that
  // the frontend's wsMessage subscriber turns into a sites/services
  // refresh, so adding an explicit loadServices() here just double-
  // fetches against /api/services for every restore.
}

export async function resetServiceTuning(name: string): Promise<ResetTuningResult> {
  try {
    const res = await apiFetch(tuningURL(name) + '/reset', { method: 'POST' });
    if (res.status === 404 || res.status === 400) {
      return { ok: false, error: await readPlainTextError(res) };
    }
    const data = (await res.json()) as {
      ok?: boolean;
      error?: string;
      rolled_back?: boolean;
      auto_backup_name?: string;
      content?: string;
      exists?: boolean;
    };
    return {
      ok: Boolean(data.ok),
      error: data.error,
      rolledBack: data.rolled_back,
      autoBackupName: data.auto_backup_name,
      content: data.content,
      exists: data.exists
    };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
}

export function findService(name: string): Service | undefined {
  return get(services).find((s) => s.name === name);
}

// serviceOpenable reports whether a service's dashboard can be opened: it is
// running, or idle-suspend put it to sleep and opening the dashboard wakes it.
export function serviceOpenable(svc: Service): boolean {
  return svc.status === 'active' || !!svc.idle_suspended;
}

// Names for presets whose definition may not carry a label yet: a store cache
// fetched before labels existed, or a lerd ahead of the store it reads.
const labelFallbacks: Record<string, string> = {
  phpmyadmin: 'phpMyAdmin',
  pgadmin: 'pgAdmin',
  mysql: 'MySQL',
  postgres: 'PostgreSQL',
  'postgres-pgvector': 'PostgreSQL + pgvector',
  'postgres-postgis': 'PostgreSQL + PostGIS',
  meilisearch: 'Meilisearch',
  mailpit: 'Mailpit',
  rustfs: 'RustFS',
  mongo: 'MongoDB',
  'mongo-express': 'Mongo Express',
  'stripe-mock': 'Stripe Mock',
  elasticsearch: 'Elasticsearch',
  elasticvue: 'Elasticvue',
  memcached: 'Memcached',
  rabbitmq: 'RabbitMQ',
  valkey: 'Valkey',
  typesense: 'Typesense',
  'typesense-dashboard': 'Typesense Dashboard'
};

// serviceLabel is the name lerd shows a service under: the label its definition
// carries, else a known name, else its name capitalized, with a versioned
// instance (mysql-5-7) named after its family.
export function serviceLabel(name: string): string {
  const label = definitionLabels.services[name] || definitionLabels.presets[name];
  if (label) return label;
  const m = name.match(/^([a-z][a-z0-9]*?)-(\d[\w-]*)$/);
  const family = m ? m[1] : name;
  return labelFallbacks[name] || labelFallbacks[family] || capitalize(family);
}

// "1 update" or "3 updates": the one/many pair is how these messages pluralise.
export function updatesLabel(count: number): string {
  return count === 1 ? m.dashboard_services_update({ count }) : m.dashboard_services_updates({ count });
}

function capitalize(s: string): string {
  return s
    .split('-')
    .map((w) => (w.length ? w[0].toUpperCase() + w.slice(1) : w))
    .join(' ');
}

export function workerSiteName(s: Service): string {
  const base =
    s.queue_site ||
    s.horizon_site ||
    s.schedule_worker_site ||
    s.reverb_site ||
    s.stripe_listener_site ||
    s.worker_site ||
    s.plugin_process ||
    s.name;
  return s.worker_worktree ? base + '/' + s.worker_worktree : base;
}

export function parentSiteDomain(s: Service): string | null {
  if (s.worker_worktree_domain) return s.worker_worktree_domain;
  const n =
    s.queue_site ||
    s.horizon_site ||
    s.schedule_worker_site ||
    s.reverb_site ||
    s.stripe_listener_site ||
    s.worker_site;
  if (!n) return null;
  // Use the actual registered domain from the sites store rather than
  // constructing <name>.test, which silently breaks for sites with custom
  // TLDs or non-default subdomains.
  const site = get(sites).find((x) => x.name === n);
  if (site && site.domain) return site.domain;
  return null;
}

export function detailLabel(s: Service): string {
  if (s.plugin_process) return 'Plugin process';
  if (s.queue_site) return 'Queue worker';
  if (s.horizon_site) return 'Horizon';
  if (s.stripe_listener_site) return 'Stripe listener';
  if (s.schedule_worker_site) return 'Scheduler';
  if (s.reverb_site) return 'Reverb';
  if (s.worker_site && s.worker_name === 'vite') return 'Vite';
  if (s.worker_site && s.worker_name) return s.worker_name + ' worker';
  return serviceLabel(s.name);
}

export function isServiceWorker(s: Service): boolean {
  return isWorker(s);
}
