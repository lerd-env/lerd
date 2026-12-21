// The demo's git answers: what a checkout changed, its commits, and the plans the
// switch and pull dialogs review. The counts match gitCheckouts in stubs.ts.
import { streamed } from './projects';

const file = (path: string, status: string, added: number, removed: number) => ({ path, status, added, removed });
const ORDER = 'app/Http/Controllers/OrderController.php';
const changes = {
  staged: [file('routes/web.php', 'M', 2, 0)],
  unstaged: [file(ORDER, 'M', 1, 1), file('app/Models/Order.php', 'M', 1, 1), file('resources/js/app.ts', 'M', 1, 1)],
  untracked: [file('tests/Feature/OrderTest.php', '?', 1, 0)]
};
const now = Math.floor(Date.now() / 1000);
const commits: Record<string, unknown[]> = {
  incoming: [{ hash: 'a1b2c3d4', subject: 'Queue the order confirmation mail', time: now - 7200 }],
  outgoing: [
    { hash: 'b2c3d4e5', subject: 'Show the order total with tax', time: now - 3600 },
    { hash: 'c3d4e5f6', subject: 'Load orders with their customer', time: now - 5400 }
  ]
};
const versions = {
  original: "<?php\n\nreturn Order::latest()->get();\n",
  modified: "<?php\n\nreturn Order::with('customer')->latest()->get();\n",
  binary: false, too_large: false, unreadable: false
};

const plan = (extra: object) => ({
  ahead: 2, behind: 1, files: 1, migrations_added: 0, migrations_missing: 0,
  composer: { label: 'composer install', needed: false },
  js: { label: 'npm ci', needed: false },
  ...extra
});

function diff(qs: URLSearchParams): unknown {
  if (qs.has('file')) return versions;
  if (qs.has('commits')) return { commits: commits[qs.get('commits')!] ?? [], more: false };
  if (qs.has('commit') || qs.has('upto') || qs.has('outgoing')) return [file(ORDER, 'M', 1, 1)];
  return changes;
}

// answerGit answers a git request about a site, and null for any other.
export function answerGit(sites: Array<Record<string, unknown>>, path: string, qs: URLSearchParams): Response | null {
  const site = sites.find((s) => s.domain === qs.get('domain'));
  switch (path) {
    case '/api/sites/git-diff':
      return Response.json(diff(qs));
    case '/api/sites/branch-plan':
      return Response.json(plan({ target: 'a1b2c3d4' }));
    case '/api/sites/pull-plan':
      return Response.json(plan({ branch: qs.get('branch') || site?.branch, head: 'b2c3d4e5', target: 'a1b2c3d4' }));
    case '/api/sites/branch-switch':
      if (site) site.branch = qs.get('branch') || site.branch;
      return streamed([`Switched to branch '${qs.get('branch')}'`]);
    case '/api/sites/pull':
      return streamed(['Updating b2c3d4e5..a1b2c3d4', 'Fast-forward'], { ok: true, moved: true });
    case '/api/sites/pull-undo':
      return streamed(['HEAD is now at b2c3d4e5']);
  }
  return null;
}
