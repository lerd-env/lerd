---
title: "Queue worker memory use on macOS"
description: "On macOS, Lerd can run queue workers inside the PHP container or give each its own. Sharing saves memory, and this page helps you pick."
---

# Worker runtime (macOS)

On macOS, lerd can launch framework workers (queue, schedule, horizon, reverb, and any custom framework workers) in one of two shapes. The choice is a memory-versus-supervision tradeoff.

On Linux lerd always uses the exec shape, because systemd is a dependable supervisor for `podman exec`. The setting is informational there and doesn't change behaviour.

## The two modes

### `exec` (default)

One `podman exec` process per worker, supervised by lerd-supervisor. All workers for a site share the project's PHP-FPM container, so they reuse OPcache, the loaded `vendor/` tree, and the parent PHP process's memory pages.

- **Memory**: near-zero extra per worker. Shared with the FPM pool.
- **Supervision**: lerd-supervisor runs the outer `podman exec` through a guard script (see [How workers are supervised](#how-workers-are-supervised)). Brief podman-machine SSH bridge hiccups can make the exec look dead while the inner worker is still running, so the guard keeps a pid file: if a previous process is still alive when the worker is restarted, the new invocation exits cleanly and waits for the real process to exit before trying again. When the outer `podman exec` has died and its worker is still running inside the container, as after a sleep, the guard stops that worker before it starts a new one, and `lerd worker stop` does the same. It finds the worker by the `LERD_WORKER` variable that lerd sets to the worker's unit name on every worker it starts, on macOS and Linux alike, and that the worker's children inherit. So a command wrapped in `sh -c` is found, its children go with it, and two workers running the same command in one directory never stop each other. A worker started by a lerd from before this tag carries none, and is found by its command and directory instead, with its process group, until it next restarts with the tag.
- **Matches Linux**: same architecture and memory profile as Linux under systemd.

### `container`

One detached container per worker, spawned from the shared FPM image. Every worker has its own container name (e.g. `lerd-horizon-astrolov`), its own process namespace, and its own PHP interpreter.

- **Memory**: one full PHP process per worker. Horizon is especially costly because it supervises its own pool of PHP workers. A site with queue + schedule + horizon + reverb + a couple of custom framework workers can add 5-7 extra containers.
- **Supervision**: 1:1 between podman's `--restart=always` and the worker. No host-side supervisor in the way, no SSH bridge ambiguity.

## How workers are supervised

Every exec-mode worker, and every host worker (Vite and other dev servers, and all workers of a [native site](../features/native-runtime.md)), runs under `lerd-supervisor`, one launchd job that supervises them all, rather than as its own launchd job. It is lerd's only launchd job, and the one Login Item, shown under the Lerd app: lerd's own daemons (`lerd-ui`, `lerd-watcher`, `lerd-tray`, `lerd-dns`, `lerd-autostart`) run under it too, as do native PHP pools, host nginx and the Stripe listener. Services and container-mode workers are not jobs at all: lerd runs them straight through podman, which restarts them itself.

- **Units**: each worker has a unit file in `~/.local/share/lerd/runner/`. The file means "this worker should run": `lerd worker stop` and pausing a site remove it, and the supervisor starts every unit it finds when it boots, unless lerd is stopped.
- **Restarts**: a worker that exits is started again with backoff, following its `restart:` policy. `always` restarts on any exit, `on-failure` leaves a clean exit alone (closing a NativePHP window keeps it closed, across supervisor restarts too, until the worker is started again), and a worker that keeps crashing waits 15 seconds between bursts of retries and shows as failed in the meantime.
- **Process groups**: each worker runs in its own process group, so stopping it also stops what it spawned (`npm` to `vite` to `esbuild`, or `npm` to `electron-vite` to Electron). If the worker's own process dies, whatever is left of its group is killed before the restart, so a dev server can't keep holding the port the new one needs.
- **Supervisor restarts**: the supervisor records each worker's pid in `~/.local/share/lerd/run/runner/`, with the kernel's start time for that pid. If it crashes, its workers keep running, and the supervisor that comes back adopts them instead of starting a second copy. A reused pid never matches its recorded start time, so an unrelated process is never adopted or killed. A planned restart of the supervisor (`make install`) works the same way, so a Vite server keeps its HMR connection, and restarting `lerd-watcher` or `lerd-ui` never touches workers. `lerd install` and `lerd update` still restart workers in their own start step, onto the new binary. `lerd stop`, `lerd quit`, uninstall and logging out still stop them. A worker adopted this way has no exit status to read when it ends, so `on-failure` takes its exit as a clean one.
- **Waking from sleep**: workers that die with the VM while the Mac sleeps are not restarted straight away. The supervisor notices the wake within a couple of seconds, makes sure the Podman Machine answers, waits until the services the workers' sites use are ready (leaving alone any service you stopped by hand), and only then lets the workers start again, so they don't burn through their restarts against a database that isn't back yet. If that takes longer than three minutes they start anyway.
- **Logs**: unchanged, `~/Library/Logs/lerd/<unit>.log`.
- **Upgrading**: workers left as launchd jobs by an older lerd move to the supervisor the first time it starts after the upgrade, keeping their restart policy. Their plists are removed.

## Switching modes

### Via CLI

```sh
lerd workers mode            # show current mode
lerd workers mode exec       # use shared FPM container (lower memory)
lerd workers mode container  # use per-worker containers (higher reliability)
```

### Via the terminal dashboard

Open `lerd tui`, press `S` for Settings, move the cursor onto the worker mode row, press `space` to toggle.

### Via the web UI

`GET /api/settings` returns `worker_exec_mode` (`exec` or `container`) alongside `worker_mode_applies` (`true` only on macOS). `POST /api/settings/worker-mode` with `{"mode": "exec" | "container"}` flips the setting. A future dashboard release exposes a UI control for this.

## Applying the change

On macOS, toggling the mode runs a scoped migration automatically: every active worker is stopped in its old shape, the stale on-disk artifacts (quadlet, service unit, guard script, pid file, leftover container) are cleaned up, and the worker restarts in the new shape. Other lerd surfaces (FPM, nginx, DNS, built-in services) are untouched, so the operation is fast and localised.

If a single worker fails to restart (e.g. the framework definition is missing), a warning is printed and the migration continues with the rest. Re-running `lerd stop && lerd start` always recovers.

On Linux the setting is informational, so no migration runs there.

## Which to choose

- **Default to `exec`** on a machine with limited RAM (8 GB or 16 GB MacBooks especially) or a site count where the container-per-worker model would add up to a gigabyte of headroom lost to worker containers. This is the current default.
- **Switch to `container`** if you see phantom or duplicate workers under heavy load, if your podman machine's SSH bridge is observably flaky, or if you want per-worker log isolation via `podman logs -f lerd-horizon-<site>`.

The choice is reversible at any time and doesn't affect site configuration.
