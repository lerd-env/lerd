import { apiFetch } from '$lib/api';
import { readSSE } from '$lib/sse';

// The events of a server action streamed by the Go streamSteps helper: each
// output line, then one done payload.
export interface BranchSwitchEvent {
  line?: string;
  done?: boolean;
  ok?: boolean;
  error?: string;
  // The snapshot taken before switching, offered back if a later step failed.
  snapshot?: string;
  // Local changes that clashed with the new code and stay in the stash.
  stash?: StashKept;
  // A pull's code moved, so it can be undone.
  moved?: boolean;
  // Steps that failed without failing the action, such as an add's migration.
  warnings?: string[];
}

export interface StashKept {
  label: string;
  sha: string;
  files: string[] | null;
}

// streamSteps POSTs to a streamSteps endpoint, with body as JSON when given,
// handing onEvent each output line and then the done payload.
export async function streamSteps(url: string, onEvent: (e: BranchSwitchEvent) => void, body?: unknown): Promise<void> {
  const res = await apiFetch(
    url,
    body === undefined
      ? { method: 'POST' }
      : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }
  );
  // A request refused before anything ran (the site or worktree is gone) answers in plain JSON.
  if (res.headers.get('Content-Type')?.includes('application/json')) {
    const r = (await res.json()) as { error?: string };
    onEvent({ done: true, ok: false, error: r.error });
    return;
  }
  await readSSE(res, (event, data) => {
    if (event !== 'done') {
      onEvent({ line: data });
      return;
    }
    try {
      const r = JSON.parse(data) as { ok?: boolean; error?: string; snapshot?: string; stash?: StashKept; moved?: boolean; warnings?: string[] };
      onEvent({ done: true, ok: Boolean(r.ok), error: r.error, snapshot: r.snapshot || undefined, stash: r.stash, moved: r.moved, warnings: r.warnings });
    } catch {
      onEvent({ done: true, ok: false, error: 'bad done payload' });
    }
  });
}
