// The demo's projects, instances and wizard runs: what lerd-ui keeps in .lerd.yaml
// files and its run registry, held in memory so a change made on screen sticks.
type Row = Record<string, any>;
interface App {
  name: string;
  site: string;
  path: string;
  entry?: boolean;
  values?: Record<string, string>;
}

const projects: Record<string, { root: string; domain: string; apps: App[] }> = {
  orbit: {
    root: '/home/dev/code/orbit',
    domain: 'orbit.test',
    apps: [
      { name: 'orbit', site: 'orbit', path: '.', entry: true, values: { ADMIN_URL: '{{admin.url}}' } },
      { name: 'admin', site: 'orbit-admin', path: 'apps/admin', values: { SITE_URL: '{{orbit.url}}' } },
      { name: 'blog', site: 'orbit-blog', path: 'apps/blog' }
    ]
  }
};
const envOverrides: Record<string, Record<string, string>> = { acme: { APP_REGION: 'global' } };
const folders: Record<string, string[]> = {
  '/home/dev/code': ['acme', 'orbit'],
  '/home/dev/code/acme': ['app', 'apps', 'public', 'resources'],
  '/home/dev/code/acme/apps': ['api', 'docs'],
  '/home/dev/code/orbit': ['apps', 'web'],
  '/home/dev/code/orbit/apps': ['admin', 'api', 'blog']
};
const runs: Row[] = [];

const json = (body: unknown) => Response.json(body);

// The stream lerd-ui answers a long action with: its output lines, then the result.
export function streamed(lines: string[], result: Row = { ok: true }): Response {
  const body = lines.map((l) => `data: ${l}\n\n`).join('') + `event: done\ndata: ${JSON.stringify(result)}\n\n`;
  return new Response(body, { headers: { 'content-type': 'text/event-stream' } });
}

function moveSite(site: Row, domain: string) {
  const old = site.domain as string;
  const moved = (d: string) => (d === old || d.endsWith('.' + old) ? d.slice(0, -old.length) + domain : d);
  site.domain = domain;
  site.domains = (site.domains ?? [old]).map(moved);
  for (const child of [...(site.worktrees ?? []), ...(site.instances ?? [])]) child.domain = moved(child.domain);
}

// The entry answers the project's domain and every other app its name under it.
function layOut(name: string, sites: Row[]) {
  const { domain, apps } = projects[name];
  for (const app of apps) {
    const site = sites.find((s) => s.name === app.site);
    if (!site) continue;
    moveSite(site, app.entry ? domain : `${app.name}.${domain}`);
    Object.assign(site, { project: name, group: name, group_main_domain: domain });
    if (app.entry) {
      delete site.group_subdomain;
      delete site.group_shared_db;
    } else site.group_subdomain = app.name;
  }
}

function newSite(sites: Row[], name: string, path: string): Row {
  const site: Row = {
    name, domain: `${name}.test`, domains: [`${name}.test`], path,
    php_version: '8.4', uses_php: true, node_version: '22', tls: true, fpm_running: true,
    framework: 'laravel', framework_label: 'Laravel 12', is_laravel: true,
    has_env: true, has_queue_worker: true, has_schedule_worker: true,
    services: ['mysql', 'redis'], worktrees: [], branch: 'main'
  };
  sites.push(site);
  return site;
}

function addApp(sites: Row[], entryDir: string, name: string, path: string) {
  const entry = sites.find((s) => s.path === entryDir);
  if (!entry) return;
  const key = (entry.project ||= entry.name) as string;
  projects[key] ??= {
    root: entry.path,
    domain: entry.domain,
    apps: [{ name: entry.name, site: entry.name, path: '.', entry: true }]
  };
  const p = projects[key];
  const site = newSite(sites, `${key}-${name}`, `${p.root}/${path}`);
  site.workspace = entry.workspace;
  p.apps.push({ name, site: site.name, path });
  layOut(key, sites);
}

function removeApp(sites: Row[], key: string, name: string) {
  const p = projects[key];
  const app = p.apps.find((a) => a.name === name);
  if (!app) return;
  p.apps = p.apps.filter((a) => a !== app);
  const site = sites.find((s) => s.name === app.site);
  if (!site) return;
  for (const k of ['project', 'group', 'group_subdomain', 'group_main_domain', 'group_shared_db']) delete site[k];
  moveSite(site, `${app.site}.test`);
}

// The site's workers that run once per instance; a new instance starts none.
function instanceWorkers(site: Row): Row[] {
  const perInstance = [
    [site.has_queue_worker, 'queue', 'Queue Worker'],
    [site.has_schedule_worker, 'schedule', 'Task Scheduler'],
    [site.has_horizon, 'horizon', 'Horizon']
  ];
  return perInstance.filter(([has]) => has).map(([, name, label]) => ({ name, label, running: false }));
}

function siteAction(sites: Row[], site: Row, action: string, method: string, qs: URLSearchParams, body: Row): Response | null {
  const name = qs.get('name') || '';
  if (action === 'env-overrides') {
    if (method === 'GET') return json({ values: envOverrides[site.name] ?? {} });
    envOverrides[site.name] = body.values ?? {};
    return streamed(['Updated .env']);
  }
  if (action === 'project') {
    const p = projects[site.project];
    if (!p) return json({ project: '', root: '', dir: site.path, apps: [] });
    return json({ project: site.project, root: p.root, dir: p.root, apps: p.apps });
  }
  if (action === 'instance:add') {
    (site.instances ??= []).push({ name, domain: `${name}.${site.domain}`, database: `${site.name}_${name}`, workers: instanceWorkers(site) });
    return streamed([`Serving ${name}.${site.domain}`]);
  }
  if (action === 'instance:remove') {
    site.instances = (site.instances ?? []).filter((i: Row) => i.name !== name);
    return json({ ok: true });
  }
  if (action === 'group:set-db') {
    site.group_shared_db = qs.get('share') === '1';
    return json({ ok: true });
  }
  const p = projects[site.project];
  if (!p) return null;
  if (action === 'project:app-remove') removeApp(sites, site.project, name);
  else if (action === 'project:entry') {
    for (const a of p.apps) a.entry = a.name === name;
    p.apps.sort((a, b) => Number(!!b.entry) - Number(!!a.entry));
    layOut(site.project, sites);
  } else if (action === 'project:values') {
    const app = p.apps.find((a) => a.name === name);
    if (app) app.values = body.values ?? {};
  } else return null;
  return streamed(['Linking the project']);
}

function startRun(sites: Row[], req: Row): Response {
  const run = { id: `demo-${runs.length + 1}`, kind: req.kind, dir: req.dir, label: '', status: 'done', started: Date.now() / 1000 };
  runs.push(run);
  if (req.kind === 'project-add') addApp(sites, req.dir, req.name, req.path);
  if (req.kind === 'link' && !sites.some((s) => s.path === req.dir)) newSite(sites, req.name || req.dir.split('/').pop(), req.dir);
  return json({ run });
}

// answerProjects answers the requests above, and null for any other.
export function answerProjects(sites: Row[], path: string, method: string, qs: URLSearchParams, raw?: BodyInit | null): Response | null {
  const body = (): Row => JSON.parse(String(raw || '{}'));
  if (path === '/api/runs') return method === 'POST' ? startRun(sites, body()) : json({ runs });
  if (/^\/api\/runs\/[^/]+\/stream$/.test(path)) return streamed(['Done']);
  if (path === '/api/project/setup-steps') return json({ steps: [{ label: 'php artisan migrate', enabled: true, optional: false }] });
  if (path === '/api/browse') return browse(qs.get('dir') || '/home/dev/code');
  const m = path.match(/^\/api\/sites\/([^/]+)\/((?:project|instance)(?::[a-z-]+)?|env-overrides|group:set-db)$/);
  if (!m) return null;
  const site = sites.find((s) => s.domain === decodeURIComponent(m[1]));
  return site ? siteAction(sites, site, m[2], method, qs, method === 'GET' ? {} : body()) : json({ error: 'site not found' });
}

function browse(dir: string): Response {
  const dirs = (folders[dir] ?? []).map((name) => ({ name, path: `${dir}/${name}` }));
  return json({ current: dir, dirs: [...dirs, { name: '..', path: dir.slice(0, dir.lastIndexOf('/')) || '/' }] });
}
