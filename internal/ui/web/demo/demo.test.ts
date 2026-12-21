import { beforeEach, describe, expect, it, vi } from 'vitest';
import sitesFixture from './fixtures/sites.json';

type Row = Record<string, any>;
let sites: Row[];
let projects: typeof import('./projects');
let git: typeof import('./git');

// The demo keeps its state in the modules, so each test loads them afresh.
beforeEach(async () => {
  vi.resetModules();
  sites = structuredClone(sitesFixture) as Row[];
  projects = await import('./projects');
  git = await import('./git');
});

const site = (name: string) => sites.find((s) => s.name === name)!;

function ask(url: string, method = 'GET', body?: unknown): Response | null {
  const u = new URL(url, 'http://demo.test');
  return projects.answerProjects(sites, u.pathname, method, u.searchParams, body === undefined ? null : JSON.stringify(body));
}
function askGit(url: string): Response | null {
  const u = new URL(url, 'http://demo.test');
  return git.answerGit(sites, u.pathname, u.searchParams);
}
// streamSteps reads a JSON answer as a refusal, so an action has to stream.
async function expectDone(res: Response | null) {
  expect(res!.headers.get('content-type')).toBe('text/event-stream');
  expect(await res!.text()).toMatch(/event: done\ndata: \{"ok":true/);
}

describe('projects', () => {
  it('moves every app when another one becomes the main', async () => {
    await expectDone(ask('/api/sites/orbit.test/project:entry?name=admin', 'POST'));
    expect(site('orbit-admin').domain).toBe('orbit.test');
    expect(site('orbit-admin').worktrees[0].domain).toBe('dev.orbit.test');
    expect(site('orbit').domain).toBe('orbit.orbit.test');
    const { apps } = await ask('/api/sites/orbit.test/project')!.json();
    expect(apps.filter((a: Row) => a.entry).map((a: Row) => a.name)).toEqual(['admin']);
  });

  it('gives a removed app a domain of its own', async () => {
    await expectDone(ask('/api/sites/orbit.test/project:app-remove?name=blog', 'POST'));
    expect(site('orbit-blog')).toMatchObject({ domain: 'orbit-blog.test' });
    expect(site('orbit-blog').project).toBeUndefined();
  });

  it('keeps the values saved for an app', async () => {
    await expectDone(ask('/api/sites/orbit.test/project:values?name=blog', 'POST', { values: { A: '1' } }));
    const { apps } = await ask('/api/sites/orbit.test/project')!.json();
    expect(apps.find((a: Row) => a.name === 'blog').values).toEqual({ A: '1' });
  });

  it('starts a project from a site in none when an app is added to it', async () => {
    const res = ask('/api/runs', 'POST', { kind: 'project-add', dir: site('acme').path, name: 'api', path: 'apps/api' });
    const { run } = await res!.json();
    await expectDone(ask(`/api/runs/${run.id}/stream`));
    expect(site('acme')).toMatchObject({ project: 'acme', domain: 'acme.test' });
    expect(site('acme-api')).toMatchObject({ domain: 'api.acme.test', path: `${site('acme').path}/apps/api` });
  });

  it('answers a site it does not know with an error, and leaves other requests alone', async () => {
    expect(await ask('/api/sites/gone.test/project')!.json()).toEqual({ error: 'site not found' });
    expect(ask('/api/services')).toBeNull();
    expect(ask('/api/sites/metrics.test/project:entry?name=x', 'POST')).toBeNull();
  });
});

describe('instances', () => {
  it("gives a site's first instance its workers, stopped", async () => {
    expect(site('ledger').instances).toBeUndefined();
    await expectDone(ask('/api/sites/ledger.test/instance:add?name=eu', 'POST'));
    const [eu] = site('ledger').instances;
    expect(eu.domain).toBe('eu.ledger.test');
    expect(eu.workers.map((w: Row) => [w.name, w.running])).toEqual([['queue', false], ['schedule', false]]);
  });

  it('removes only the one named', async () => {
    ask('/api/sites/acme.test/instance:remove?name=eu', 'POST');
    expect(site('acme').instances.map((i: Row) => i.name)).toEqual(['us']);
  });
});

it("keeps a site's own overrides", async () => {
  await expectDone(ask('/api/sites/metrics.test/env-overrides', 'POST', { values: { B: '2' } }));
  expect(await ask('/api/sites/metrics.test/env-overrides')!.json()).toEqual({ values: { B: '2' } });
});

describe('git', () => {
  it('plans a switch whose files can be previewed', async () => {
    const plan = await askGit('/api/sites/branch-plan?domain=acme.test&branch=main')!.json();
    expect(plan.target).toBeTruthy();
    const files = await askGit(`/api/sites/git-diff?domain=acme.test&upto=${plan.target}`)!.json();
    expect(files).toHaveLength(plan.files);
  });

  it('checks out the branch switched to', async () => {
    await expectDone(askGit('/api/sites/branch-switch?domain=acme.test&branch=main'));
    expect(site('acme').branch).toBe('main');
  });

  it('lists what each section of the changes holds', async () => {
    const changes = await askGit('/api/sites/git-diff?domain=acme.test&path=/x')!.json();
    expect([changes.staged.length, changes.unstaged.length, changes.untracked.length]).toEqual([1, 3, 1]);
    expect(askGit('/api/sites/unknown?domain=acme.test')).toBeNull();
  });

  it('pulls a branch that is only behind, and undoes it', async () => {
    const main = async () => (await askGit('/api/sites/git-status?domain=acme.test')!.json()).checkouts[0];
    const plan = async () => askGit('/api/sites/pull-plan?domain=acme.test')!.json();
    expect(await main()).toMatchObject({ ahead: 0, behind: 1 });
    expect(await plan()).toMatchObject({ ahead: 0, behind: 1 });

    await expectDone(askGit('/api/sites/pull?domain=acme.test'));
    expect((await main()).behind).toBe(0);
    expect((await plan()).behind).toBe(0);

    await expectDone(askGit('/api/sites/pull-undo?domain=acme.test'));
    expect((await main()).behind).toBe(1);
  });

  it('pulls only the checkout asked for', async () => {
    const row = sites.find((s) => s.worktrees?.length)!;
    const behind = async () => (await askGit(`/api/sites/git-status?domain=${row.domain}`)!.json()).checkouts.map((c: Row) => c.behind);
    const before = await behind();
    await expectDone(askGit(`/api/sites/pull?domain=${row.domain}&branch=${row.worktrees[0].branch}`));
    expect(await behind()).toEqual([before[0], 0, ...before.slice(2)]);
    expect(before.slice(0, 2)).toEqual([1, 1]);
  });
});
