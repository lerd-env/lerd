---
title: "Fix failed Laravel queue workers"
description: "Laravel queue worker stuck in a failed state? Run lerd worker heal to reset it and start it again, and find out why it stopped in the first place."
---

# Healing failed workers

Framework workers (queue, schedule, horizon, reverb, custom) run as systemd user units on Linux and under lerd-supervisor on macOS. Both restart a worker that crashes. systemd stops trying after enough rapid failures and parks the unit in `failed` until something resets it; lerd-supervisor keeps retrying with a 15 second backoff and reports the worker `failed` while it waits.

`lerd worker heal` is the recovery primitive: it reset-clears the failed state and starts the unit again, on every surface (CLI, dashboard, TUI, MCP).

## When workers go to `failed`

Two common paths:

1. **Restart-rate-limit cascade.** If something stops the unit's parent FPM container repeatedly (a quadlet rewrite cascade, a podman-machine bridge wedge on macOS, an external process), the worker's `BindsTo=` directive stops it as collateral. systemd then tries to restart it, hits `StartLimitBurst`, and parks the unit in `failed`.
2. **Application crash loop.** A worker that throws on startup (missing env var, bad migration, dependency removed) exits faster than `RestartSec=`, exhausts the burst budget, and lands in `failed` with the same message.

The second case requires fixing the underlying error before heal will stick. Heal will start the unit, but if it crashes again it'll burn through the rate limit and re-enter `failed`. The dashboard banner will reappear; check the worker logs (`lerd worker logs <name>` or the dashboard logs pane) for the real cause.

## Workers that run but stop serving

A worker can keep its process alive after its server has died: a Vite dev server whose HTTP server crashes under `npm` while the Node process lingers. systemd still reports the unit active, so process liveness alone reads it as running when nothing is listening.

A worker that declares a [`health` block](/usage/framework-workers) is probed for reachability instead. While its process is up, lerd reads the URL file the server writes on boot (Vite's `public/hot`) and dials its host and port; if nothing is accepting, the worker is reported **unreachable** and heal restarts it (a plain start is a no-op on a still-running unit). Workers with no `health` block keep the process-only check.

Per-worktree workers are covered by the same pass. A `per_worktree` worker runs under its own `lerd-<worker>-<site>-<branch>` unit, so a Vite dev server that died on a branch checkout is found and healed exactly like the main site's.

The probe is deliberately conservative about what it treats as a failure, because a false positive restarts a server that was working:

- The URL file is read against the unit's activation time. A file older than the unit's current run is a leftover from the previous one, not a live address, so it is not dialled.
- A missing URL file is not a failure. A Vite config with its own `hotFile`, a worker that only watches and never serves, or a project that cleans `public/` on build all legitimately have no file to read. Absence is a signal lerd cannot use, so the probe stands down rather than restarting a healthy worker forever.
- A worker still inside its startup grace window is left alone, so a server that is simply slow to bind is not killed while it comes up.

What the probe does catch is the case it exists for: a URL file written by the current run, pointing at a port that refuses a connection.

A unit whose worker the site no longer declares is skipped as well. A framework definition that retires a worker reaches every install within a day, and the unit it wrote stays on disk, so a heal pass that looked only at systemd would keep reporting a worker the store had not named for hours. There is no start that would fix such a unit, so `lerd site:doctor` reports it once under **Worker Units** and offers to remove it; see [stale worker units](framework-workers.md#stale-worker-units).

A worker with a `schedule` is not probed at all. It is a oneshot unit driven by a systemd timer, so it is inactive between ticks by design; its liveness is the timer's state, and a failing last run still surfaces from the service.

## CLI

```sh
lerd worker heal
```

Scans every registered, non-paused site and resets-and-starts every worker unit currently in `failed`. Prints one line per unit.

```sh
lerd worker heal queue
```

Heals one worker for the site at the current working directory. Equivalent to `systemctl --user reset-failed lerd-queue-<site> && systemctl --user start lerd-queue-<site>` but runs through the same code path the dashboard and MCP use.

## Dashboard

When the detector finds any failed worker, an amber banner appears at the bottom of the dashboard listing the affected workers. Clicking **Heal** runs the same reset-and-start sequence and streams per-unit progress (`Starting lerd-queue-myapp…`) until done. The banner disappears when the count returns to zero.

**Stop them** is the other answer. Healing a worker that crashes on every start only buys the next crash, so the banner also offers to put every worker it is reporting down: that runs the same stop the site's own toggle does, disabling the unit and removing it, and a disabled unit is one the detector deliberately leaves alone afterwards. The worker shows as switched off in the site's controls and stays down until you turn it back on. Its Logs tab stays too, so the journal explaining the crash is still there to read.

The banner is the only in-page surface for a downed worker. The `worker_failed` notification still records itself in the bell and still reaches the desktop when the window is not focused, but it no longer raises a toast beside the banner saying the same thing.

The banner refresh is event-driven: the dashboard reloads health on every `sites` WebSocket push (debounced 500ms), so heal results show up without polling.

On macOS a worker's state is read from one `launchctl list` that lerd reuses for up to two seconds, instead of a `launchctl print` per worker on every refresh. Starting, stopping or healing a worker drops that list, so the change shows on the next read. A worker the list does not show, which is every lerd job when lerd runs from an SSH shell outside your GUI session, is still asked about with `launchctl print`.

## TUI

Press `H` from any pane to heal every failed worker on the box. The status line tracks progress; the snapshot reloads automatically once heal returns. Failing workers also show as red glyphs (`q`, `s`, `v`, `h`, `•`) in the site list, the same surface the dashboard banner reflects.

## MCP

Two tools:

- **`workers_health`**: read-only. Returns the JSON list of unhealthy workers (site, worker name, full unit name, state). Call before deciding whether to heal.
- **`workers_heal`**: heals every failed worker, or one named unit if `unit` is passed. Returns `{summary, healed, failed}` so the agent can report what was fixed without re-querying.

## What heal will not do

Heal is intentionally narrow. It is a runtime recovery, not an enable/disable knob:

- **It does not write `.lerd.yaml`.** A failed worker is a transient runtime condition, not a change of user intent. Adding or removing workers from a site's enabled list still belongs to `lerd worker add` / `lerd worker remove` (or the equivalent dashboard / TUI / MCP actions).
- **It does not rewrite the unit file.** If the unit drifted (e.g. you renamed the site directory and the `WorkingDirectory=` is stale), heal won't fix it. Run `lerd install` to regenerate the unit file from the framework definition first.
- **It does not touch paused sites.** A worker that's failed because its site is paused stays as it is.
- **It does not loop.** Heal makes one attempt per unit. If the underlying cause is still present, the unit will go back to `failed` shortly after; the banner is the signal to look at logs, not a button to mash.
