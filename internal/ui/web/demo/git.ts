// The demo's git answers: what a checkout changed, its commits, and the plans the
// switch and pull dialogs review.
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
  incoming: [{ hash: 'a1b2c3d4', subject: 'Queue the order confirmation mail', time: now - 7200 }]
};
const versions = {
  original: "<?php\n\nreturn Order::latest()->get();\n",
  modified: "<?php\n\nreturn Order::with('customer')->latest()->get();\n",
  binary: false, too_large: false, unreadable: false
};

const plan = (extra: object) => ({
  ahead: 0, behind: 1, files: 1, migrations_added: 0, migrations_missing: 0,
  composer: { label: 'composer install', needed: false },
  js: { label: 'npm ci', needed: false },
  ...extra
});

type Checkout = { path: string; branch: string; behind: number };

// Paths of the checkouts that were pulled, so their badge and plan stop asking for one.
const pulled = new Set<string>();

// checkouts gives a site's git badges. A branch both ahead and behind cannot be
// pulled, so each one is only behind.
function checkouts(site: Record<string, unknown> | undefined): Checkout[] {
  if (!site) return [];
  const clean = { staged: 0, modified: 1, untracked: 0, conflicted: 0, ahead: 0, upstream: true };
  const behind = (path: string) => (pulled.has(path) ? 0 : 1);
  const root = site.path as string;
  const worktrees = (site.worktrees ?? []) as Array<{ branch: string; path: string }>;
  return [
    { ...clean, staged: 1, modified: 3, untracked: 1, behind: behind(root), branch: (site.branch as string) || 'main', path: root, main: true },
    ...worktrees.map((w) => ({ ...clean, behind: behind(w.path), branch: w.branch, path: w.path, main: false }))
  ];
}

function diff(qs: URLSearchParams): unknown {
  if (qs.has('file')) return versions;
  if (qs.has('commits')) return { commits: commits[qs.get('commits')!] ?? [], more: false };
  if (qs.has('commit') || qs.has('upto') || qs.has('outgoing')) return [file(ORDER, 'M', 1, 1)];
  return changes;
}

// answerGit answers a git request about a site, and null for any other.
export function answerGit(sites: Array<Record<string, unknown>>, path: string, qs: URLSearchParams): Response | null {
  const site = sites.find((s) => s.domain === qs.get('domain'));
  // The dialogs name a worktree by its branch, and the main checkout by none.
  const all = checkouts(site);
  const checkout = all.find((c) => c.branch === qs.get('branch')) ?? all[0];
  switch (path) {
    case '/api/sites/git-status':
      return Response.json({ checkouts: all });
    case '/api/sites/git-diff':
      return Response.json(diff(qs));
    case '/api/sites/branch-plan':
      return Response.json(plan({ target: 'a1b2c3d4' }));
    case '/api/sites/pull-plan':
      return Response.json(plan({ behind: checkout?.behind, branch: checkout?.branch, head: 'b2c3d4e5', target: 'a1b2c3d4' }));
    case '/api/sites/branch-switch':
      if (site) site.branch = qs.get('branch') || site.branch;
      return streamed([`Switched to branch '${qs.get('branch')}'`]);
    case '/api/sites/pull':
      if (checkout) pulled.add(checkout.path);
      return streamed(['Updating b2c3d4e5..a1b2c3d4', 'Fast-forward'], { ok: true, moved: true });
    case '/api/sites/pull-undo':
      if (checkout) pulled.delete(checkout.path);
      return streamed(['HEAD is now at b2c3d4e5']);
  }
  return null;
}
