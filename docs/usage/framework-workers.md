---
title: "Background workers for PHP frameworks"
description: "Run schedulers, WebSocket servers and your own long-running commands as background workers. Lerd starts them per project and restarts them if they crash."
---

# Framework Workers

Every framework can define long-running workers (queue consumers, schedulers, WebSocket servers). This page covers the worker commands, conditional rules, conflicts, proxy wiring, project-specific custom workers, and orphan cleanup.

Each framework can define **workers**: long-running processes managed as systemd user services inside the PHP-FPM container.

| Command | Description |
|---|---|
| `lerd worker start <name>` | Start a named worker for the current project |
| `lerd worker stop <name>` | Stop a named worker |
| `lerd worker list` | List all workers defined for this project's framework |

Every worker also gets commands under its own name, generated from the framework definition rather than written by hand: `lerd queue:start`, `lerd horizon:stop`, `lerd reverb start` and so on, in both the `name:verb` and `name verb` spellings. They run the same implementation `lerd worker start` does, so a worker added to the store arrives with its own commands and no lerd release. Outside a linked project there is no framework to read them from, so they aren't there.

A worker whose definition has a `reload_command` also gets `lerd <name>:reload [on|off]`, which toggles restart-on-file-change for the current project and restarts the worker when it is already running. With no argument it prints the current state.

**Tuning flags**: a worker with a `tune_command` gets a flag per placeholder on its start command, so Laravel's `--queue={queue} --tries={tries} --timeout={timeout}` becomes `lerd queue:start --queue emails --tries 5`. Each default is read back out of the plain `command`, so nothing is duplicated, and a framework that spells its queue differently (CodeIgniter takes it positionally and has no timeout flag) gets exactly the flags it declares. Passing no flags runs the declared command verbatim.

**Required services**: a worker can name a service it cannot run without, optionally scoped to sites whose `.env` carries a given key. Laravel's queue worker requires Redis on `QUEUE_CONNECTION=redis`, so starting it with `lerd-redis` down says which service to start instead of leaving the worker to crash-loop on a DNS error:

```yaml
workers:
  queue:
    command: php artisan queue:work
    requires_service:
      name: redis
      when_env: QUEUE_CONNECTION=redis
```

## Worker features

**Conditional workers**: Workers with a `check` rule only appear when the condition passes (e.g. `laravel/horizon` is in `composer.json`):

```yaml
workers:
  horizon:
    command: php artisan horizon
    check:
      composer: laravel/horizon
```

**Conflict resolution**: Workers can declare conflicts. When a conflicting worker starts, the other is stopped automatically and hidden from the UI:

```yaml
workers:
  horizon:
    command: php artisan horizon
    conflicts_with:
      - queue      # stops queue before starting horizon; hides queue toggle in UI
```

**WebSocket/HTTP proxy**: Workers that need an nginx proxy block define a `proxy` config. Lerd auto-assigns a collision-free port and regenerates the nginx vhost:

```yaml
workers:
  reverb:
    command: php artisan reverb:start
    proxy:
      path: /app                    # URL path for the proxy location block
      paths:                        # every path the server answers on (optional)
        - /app
        - /apps
      port_env_key: REVERB_SERVER_PORT  # env key holding the port
      default_port: 8080            # starting port for auto-assignment
      upstream: container           # where the server listens: container (default) or host
      port: pinned                  # optional: lerd owns the port instead of .env
      subdomain: ws                 # optional: also serve it on ws.<site domain>
```

A server that answers on more than one path lists them all under `paths`, and each gets its own location block on the same port. Reverb is the case in point: the WebSocket connection lands on `/app` while the HTTP broadcasting API a server-side `ShouldBroadcast` event posts to lives on `/apps/{app_id}/events`, and a path left out falls through to PHP and answers 404. Where both are set, `paths` is the list that gets proxied and `path` is ignored, so a definition keeps `path` alongside it and still proxies on lerd versions released before `paths` existed.

Every worker that declares a proxy gets its own locations, so an asset server and a websocket server run side by side on the same site rather than the first one declared taking it.

`upstream` names where the server actually listens. The default, `container`, proxies to the site's own PHP-FPM container, which is where a worker without `host: true` runs. A worker marked `host: true` runs on your machine instead and is unreachable from inside that container, so its proxy needs `upstream: host` to be routed to the host address the vhost already knows.

The port comes from one of two places. Naming a `port_env_key` suits a server configured from the site's `.env`: lerd assigns a free port on first start, writes it to that key, and appends `--port` to the command. `port: pinned` suits everything else: lerd owns the port, keeps it clear of every other site's pinned ports and dev servers, records it on the site so it survives restarts, and hands it to the worker as `KEY=port` in front of its command, where `KEY` is the `port_env_key` the definition names. The project's own config reads it from the environment, and nothing is written to `.env`.

The environment reaches the process lerd starts and everything it spawns, including a command that re-enters the container on its way: lerd names the key for passthrough, so the `php` shim carries it into the site's runtime and a tool started through `php artisan something` binds the same port the vhost proxies to.

Stopping a worker clears what it left inside the container. A command that re-enters the runtime leaves the real process there when its unit stops, holding whatever port it bound, so lerd sweeps the site's container for processes matching that worker's command and working directory and signals the process group, which is what catches the tool a console command started.

Port assignment scans all proxy port env keys across all sites to prevent collisions between different workers and frameworks.

The generated nginx location anchors on `path`, so `/app` proxies `/app` and everything under it without also swallowing an unrelated route that merely starts with the same letters (`/appstore`, say). Write `path` as a literal URL path and lerd normalises it, so `/app`, `/app/` and `app` all anchor identically; a `path` of `/` mounts the worker at the site root and proxies everything. Regex-special characters are escaped (a literal `.` in something like `/socket.io`, for instance) before the path reaches nginx's location block, so write it exactly as the URL reads. A `proxy` block with no `path` names nothing to proxy and is ignored.

**Serving a worker on its own subdomain**: `subdomain` serves the worker on `<subdomain>.<site primary domain>` instead of under a path, with the whole host (WebSocket upgrades included) proxied to the worker's port. A proxy with only `subdomain` adds nothing to the site's own vhost; one with both `path` and `subdomain` gets both. The port and the upstream resolve exactly as they do for a path. The label takes what a worktree branch sanitises to: lowercase letters, digits and single inner hyphens, at most 50 characters. Anything else is refused with a message naming it, never reshaped. A secured site serves the subdomain under its own certificate, which already covers `*.<site domain>`, and the vhost follows the site through secure, unsecure, domain and TLD changes, PHP switches and unlink. While the site is paused, or waits on a sleeping service, the subdomain falls back to the site's landing page, and a request to it wakes the site the way one to the site's own domain does. Two workers of one site cannot share a label: the first in worker name order keeps it and the other is refused with a message naming both. The site doctor reports a worker subdomain vhost that is missing, out of date or left over from a removed label, and regenerating the vhost repairs it. Only a site served by PHP-FPM serves worker subdomains: on a FrankenPHP, custom container or host-proxy site `subdomain` is ignored, the label stays free for worktrees and secondaries, and switching a site to one of those runtimes removes its worker vhosts.

A worker subdomain shares its namespace with [worktrees](../features/git-worktrees.md) and [site group](site-groups.md) secondaries. A registered site always keeps its host: a secondary already on the label wins and the worker subdomain is not served. Grouping a site under a label one of the main site's workers serves on is refused, as it is for a label a worktree uses. A worker subdomain wins over a worktree: a branch whose subdomain matches it is served on `<branch>-wt.<domain>` instead, the same way a secondary reserves its label, and a worktree vhost already on that host is removed when the worker claims it.

lerd versions released before `subdomain` existed see a proxy with only a subdomain as one with no path, and ignore it.

Anchoring also turns the location into a regex, and nginx runs regex locations in file order ahead of the prefix location it would otherwise have picked, so the proxy takes precedence over lerd's own PHP handling and dotfile deny for anything under `path`. That's the right call for a worker mounted on its own path, but it means a `.php` file or dotfile living under `path` is proxied rather than served by lerd.

**Server health probe**: A worker whose process can outlive its server (a Vite dev server that dies under `npm` while the Node process lingers) declares a `health` block, so lerd probes reachability rather than mere process liveness:

```yaml
workers:
  vite:
    command: npm run dev
    host: true
    health:
      url_file: public/hot   # a file the server writes on boot, holding its URL
```

`url_file` names a file the dev server writes when it binds (Vite's `public/hot` holds a URL like `http://[::1]:5173`). While the process is up, lerd reads that file and makes a short TCP dial to its host and port; if nothing is accepting, the worker reports **unreachable** instead of running and [worker-heal](/usage/worker-heal) restarts it. A worker with no `health` block keeps the process-only liveness check.

A missing `url_file` is never itself a failure, only a signal lerd cannot use: the worker keeps the process-only check. Plenty of healthy setups never write one, from a Vite config with a custom `hotFile` to `vite build --watch`, and idle-suspend clears `public/hot` while the unit is briefly still up. The failure the probe exists to catch is a *stale* file whose advertised port refuses a connection, which is what a dev server that died behind a live unit leaves behind. A file older than the unit's last activation is a leftover from a previous run and is not dialled.

**Host workers**: Workers that need to run on the host instead of inside the PHP-FPM container set `host: true`. The command runs through the Node version manager at the project's pinned Node.js version. This is used for tools like Vite that need direct filesystem access for HMR:

```yaml
workers:
  vite:
    label: Vite
    command: npm run dev
    restart: on-failure
    host: true
    check:
      file: vite.config.js
```

On Linux a host worker gets 10 seconds to exit once it is stopped, slept or restarted before systemd kills what is left, so a dev server that misses the signal while it is still starting cannot hold the stop for systemd's default 90 seconds.

The `command` is wrapped in `/bin/sh -c` so shell features (`&&`, `|`, env-var expansion, redirects) work as written. A composite command like `npm run build && npm run preview` runs end-to-end without quoting tricks.

Host workers auto-start in three places:

- when a worktree is created, with per-worktree units (`lerd-vite-<site>-<branch>`, supervised by systemd on Linux and lerd-supervisor on macOS) so multiple Vite instances can run simultaneously with auto-incremented ports.
- at daemon boot, so worktree units recover after a host reboot or `lerd stop && lerd start` even when fsnotify hasn't fired.
- on `lerd worktree remove`, the matching unit is stopped and its file removed; without this the unit would restart-loop against the deleted `WorkingDirectory`.

Host workers run with lerd's bin dir prepended to `PATH`, so subprocesses spawned by `npm run dev` (for example Inertia's wayfinder Vite plugin shelling out to `php artisan`) reach lerd's `php`, `composer` and `laravel` shims and route into the containerised runtime. Every worker carries `LERD_WORKER`, set to its own unit name: a container worker on its exec, and a host worker in its unit, from where the shims carry it into the container. When a host worker stops, whatever it started in there is stopped by that tag, and any other worker in the same directory is left alone, even one whose command starts the same way, such as the built-in queue worker beside a host `php artisan queue:work`. Stopping a host worker via the UI or `lerd worker stop` is now sticky: a HEAD-write event (commit, checkout, rebase, branch rename) inside a worktree no longer resurrects it.

On macOS the unit is a runner unit (`~/.local/share/lerd/runner/lerd-<worker>-<site>[-<branch>].service`) that lerd-supervisor runs, backed by a guard script under `~/.local/share/lerd/run/workers/` that `cd`s into the site/worktree and runs the command through the Node version manager. The worker runs in its own process group and stopping it signals that whole group, so a worker that hands off to a launcher (`npm` to `electron-vite` to Electron) doesn't leave the app running with nothing left to stop it. See [how workers are supervised](worker-runtime.md#how-workers-are-supervised). Scheduled workers (`schedule != ""`) still aren't supported on macOS; launchd's `StartCalendarInterval` isn't wired through the unit translator yet.

**Declaring the dev server a worker starts**: lerd recognises a dev server by reading the worker's command, following one level of `npm run`. A framework that starts the same tool through its own console command is invisible to that, so the worker can say so instead:

```yaml
workers:
  vite:
    command: php artisan vite:watch theme-vampire
    host: true
    dev_server:
      tool: vite
```

A declaration is believed whatever the command looks like, and it is what opts a framework in rather than lerd inferring it. Naming a tool lerd has no integration for changes nothing.

Where the command starts the tool itself, lerd hands it a generated config and everything below applies unchanged. Where it does not, there is no flag to put that config on and the tool loads whatever the console command decides, so lerd writes the values instead, to `node_modules/.lerd/dev-server.mjs`, and the project imports them into its own config:

```js
import lerd from '../../node_modules/.lerd/dev-server.mjs';

export default defineConfig({
    server: { ...lerd.server },
    // the rest of the project's config
});
```

That file carries the site's origin, the hosts the server may answer for, the origins allowed to fetch from it, and the port, which is the worker's pinned proxy port when it declares one. lerd rewrites it and restarts the server whenever those addresses move, which is what `lerd secure`, `lerd domain add` and grouping all do, so the one thing a project cannot keep current by hand stops going stale.

**Dev servers on the site's own domain**: A dev server normally advertises its own address, so a Vite app renders asset URLs pointing at `localhost:5173`. That address means nothing to anyone else, so the page arrives unstyled over a share tunnel, over [LAN sharing](/usage/lan-sharing), or on any host other than the one that started it.

lerd puts a supported dev server behind the site's own domain instead. Everything the tool serves lives under one prefix (`/@lerd-vite/`), which the site's vhost proxies to it, so the assets and the hot-reload websocket both travel on whatever hostname the visitor actually used. Nothing needs rewriting, because the client derives its host, port and protocol from the URL it was loaded from. PHP-FPM, FrankenPHP and custom container sites all get the prefix, ahead of whatever else their vhost serves.

This needs no configuration and no framework definition. A host worker qualifies when the project has the tool installed and the worker command starts it directly, following one level of `npm run` indirection. [Vite+](https://viteplus.dev/) counts too: its `vp dev` starts Vite and forwards lerd's flags to it, so a project whose dev script is `vp dev` gets the same treatment as one that runs `vite`. A command that only reaches the tool through a runner such as `concurrently` is left alone, since the flags lerd appends would land on the wrong process.

Nothing in the project is edited. lerd writes a generated config to `node_modules/.lerd/` that merges in the base, origin and allowed hosts for `serve` only, then starts the tool against it. The project's own config is not imported there, it is handed back to the tool's own loader: a config's module format decides which build of every plugin it pulls in, and importing it into a generated file would resolve those plugins differently than a plain run of the same command does. A plugin whose ESM and CommonJS builds are not interchangeable would otherwise fail under lerd alone. That file is rewritten on every start, since a worktree seeds `node_modules` from its parent and would otherwise inherit the parent's domain. Reinstalling the packages, with `npm ci` in a terminal or the JS install of a dashboard pull or branch switch, deletes it along with the rest of `node_modules`, so the worker writes it back before every start, and lerd restarts a running dev server within a few seconds of the install finishing, which puts it on the new packages instead of the bundles it built before. A project with no config file for the tool, or one that tracks the generated path in git rather than ignoring it, keeps its dev server exactly as it was. The generated config also keeps the watcher out of `<project>/<project>-*/`, where lerd checks worktrees out: each carries its own `vendor` and `node_modules`, and watching them runs the host out of inotify watches until the parent's dev server dies.

Framework plugins released before Vite grew `server.origin` ignore it and publish whatever address the server bound to, writing it to the file the app reads to find its dev server. That address is a wildcard nothing can route to, and on a secured site the browser blocks the plain-HTTP request as mixed content and drops the padlock, so the page arrives unstyled. The generated config catches that one value as it is written and stores the site's own URL instead, which is what a current plugin writes there anyway. Upgrading the plugin remains worthwhile, but an old one no longer breaks the page.

Vite restarts itself when `.env` changes, and a change that lands while it is still starting, say right after idle-suspend wakes the site and a plugin is still generating types, used to restart it before its first listen. The restart took the port, the original startup then failed to take it again, and the process stayed up serving nothing, so supervision never stepped in and every page hung. The generated config holds such a restart until the server is listening, so the change still applies once startup is done.

The port is pinned, because the vhost proxies to it and the tool would otherwise drift to the next free one whenever several sites run. It is kept clear of other sites, of the site's own worktrees, and of whatever else the machine is holding, and a pin something has since taken is re-picked rather than left to fail. Each worktree pins its own port and takes its origin from its own subdomain.

The tool reads those addresses once, when it starts, so lerd writes them back and restarts the dev server whenever they move: `lerd secure` and `lerd unsecure`, `lerd domain add` and `lerd domain remove`, and grouping a site under a main. A dev server that is not running is left down, and a change that leaves the addresses exactly as they were restarts nothing.

A site with more than one domain serves its assets from the primary one, since a dev server can advertise only a single origin. The generated config lists every domain, each along with its subdomains to match the vhost's wildcard, both as a host the server answers for and as an origin allowed to fetch from it, so a page opened on a second domain or on a tenant subdomain such as `acme.myapp.test` loads normally instead of having its assets refused. The domains of the site's [instances](instances.md) are listed too, in the app's checkout and in each worktree.

Some plugin middleware registers itself ahead of the tool's own base handling and only answers unprefixed, which would 404 on URLs it advertised itself. nginx retries any 404 under the prefix once with the prefix removed, so those routes work without anything having to name them.

Stopping a worker that declares a `health.url_file`, whether the framework's or one of a project's own `custom_workers`, removes that file, so a Vite site falls back to its built assets instead of pointing at a server that is gone. A request under the prefix that still reaches a stopped dev server, say from a `public/hot` an app wrote some other way, gets a 502 saying nothing is listening on the dev server port and carries `Access-Control-Allow-Origin`, so a page on another of the site's domains shows that error in its console rather than a CORS failure.

When [idle-suspend](/usage/idle-suspend) is enabled it stops every one of a site's workers once the site has been idle, so workers carry no special configuration for it. A worker running for a git worktree, Vite or one you switched on there, is suspended per worktree, on each worktree's own idle timer.

## Workers a package brings

A worker gated on a composer package belongs to the package, not to the framework major it happens to be written in, so the store lets it be declared once in `packages/<vendor>-<name>.yaml` and merges it onto whatever definition the project resolved. It behaves like any other framework worker from there: same commands, same tuning flags, same lifecycle. See [package definitions](framework-definitions.md#package-definitions) for the schema and how a package narrows itself to a framework and a range of its majors.

## Project-specific custom workers

The `workers:` list in `.lerd.yaml` is what `lerd start` brings back, and since the file is committed it is the team's default. Starting or stopping a worker never rewrites it: the choice is recorded under `worker_overrides` in the untracked `.lerd.local.yaml` (see [Local overrides](../configuration.md#local-overrides-lerdlocalyaml)), so trying the scheduler or stopping Horizon to save memory stays on your machine. On a new project whose `.lerd.yaml` is not committed yet, nobody else has the file, so the workers started there, setup's included, go into `workers:` and reach the team with the first commit. A worker that is merely down, crash-looping or stopped for a rebuild, keeps its place and starts again with the rest. To change what starts for everyone, edit `workers:` itself.

Add workers to `.lerd.yaml` for project-specific needs that don't belong in the framework definition:

```yaml
# .lerd.yaml
framework: symfony
framework_version: "8"
workers:
  - messenger
  - pdf-generator
custom_workers:
  pdf-generator:
    label: PDF Generator
    command: php bin/console app:generate-pdfs --daemon
    restart: always
```

Custom workers with proxy support:

```yaml
custom_workers:
  mercure:
    label: Mercure Hub
    command: php bin/console mercure:run
    restart: always
    proxy:
      path: /.well-known/mercure
      port_env_key: MERCURE_PORT
      default_port: 3000
```

A custom worker running a dev server on the host can take a subdomain of its own, here a VitePress docs site on `docs.<site domain>`:

```yaml
custom_workers:
  docs:
    label: Docs
    command: npx vitepress dev . --host --port "$DOCS_PORT" --strictPort
    restart: always
    host: true
    proxy:
      subdomain: docs
      upstream: host
      port: pinned
      port_env_key: DOCS_PORT
      default_port: 5180
```

Vite answers 403 to a host it does not know, and `--host` only changes the address it listens on, so a Vite based server has to allow the subdomain in its own config. For VitePress that is `.vitepress/config.mjs`:

```js
export default {
  vite: { server: { allowedHosts: ['.test'] } },
}
```

Custom workers are merged with the framework's workers at runtime. They are committed to git so teammates get the same setup.

## Worker icons

A worker declares how the dashboard draws it, so a new worker gets an identity from the store with no binary release:

```yaml
workers:
  queue:
    label: Queue Worker
    icon: queue                 # built-in glyph, inked in the framework's colour
    command: php artisan queue:work
  vite:
    label: Vite
    icon: vite                  # a mark the store ships at workers/vite.svg
    color: "#9135ff"            # the mark's own tone, not the framework's
    command: npm run dev
```

`icon` names either one of the built-in glyphs (`queue`, `clock`, `bolt`, `broadcast`, `card`, `gear`, …) or a mark the framework store carries under `workers/<icon>.svg`. Marks are keyed by icon name rather than by framework, so every framework that runs Vite shares one drawing. lerd caches a mark beside the definition that named it, sanitises it on the way in, and serves it to the dashboard from its own copy, so a worker keeps its icon offline and over remote access.

`color` is optional. A worker without one takes its framework's brand colour, which is what tells two schedulers from different products apart; a worker whose mark has a tone of its own (Vite, Horizon) declares it, because inking Vite in Laravel red would read as a different product. A worker that declares neither falls back to its framework's own mark, and then to a plain gear.

Both keys are optional and ignored by older binaries, so a store update carrying them is safe for installs that have not updated yet.

## Worker logs

```bash
journalctl --user -u lerd-messenger-myapp -f
```

In the dashboard, a worker keeps its Logs tab whatever state it is in, drawn muted while it is stopped. The journal outlives the unit, so the tab is still the place to read why a worker died after it has gone down, or after the health banner stopped it.

Each worker's toggle carries a shortcut straight to that journal: the log-lines button on the right of the toggle opens the Logs tab with the worker's source already selected, without hunting through the tab strip.

## Managing custom workers

Use `lerd worker add` to add project-specific or global custom workers without manually editing YAML:

```bash
# Add a project-specific worker (saved to .lerd.yaml)
lerd worker add pulse --command "php artisan pulse:work" --label "Pulse" --check-composer laravel/pulse

# Add a worker that conflicts with another (stops it on start, hides it in UI)
lerd worker add custom-queue --command "php artisan queue:work --queue=emails" --conflicts-with queue

# Add a global worker (saved to ~/.config/lerd/frameworks/<name>.yaml)
lerd worker add pulse --command "php artisan pulse:work" --global

# Remove a custom worker (stops it if running)
lerd worker remove pulse
lerd worker remove pulse --global
```

The dashboard does the same for project workers. **Add worker** in the site's Runtime & workers header asks for a name, an optional label and the command, saves it to `.lerd.yaml` and starts it, so a second queue such as `php artisan queue:work --queue=long-running --timeout=600` gets its own toggle beside the framework's. The gear on a project worker's toggle edits its label and command, restarting it when it runs, and removes it. The dashboard never replaces a worker: a name the site already has is refused, and so are `queue`, `schedule`, `reverb` and `horizon`, which have controls of their own, and `stripe` and `app`, which lerd runs itself. A worker defined in `.lerd.local.yaml` is changed in that file, and one with a `tune_command` keeps its options gear, so neither gets the command editor. A host-proxy site has no container for a worker to run in, so it has no **Add worker**. A project with no `.lerd.yaml` yet gets one. Since these actions set a command lerd runs, a remote dashboard session needs full access to use them.

Project workers (`.lerd.yaml`) apply to a single project and are committed to git. Global workers (user overlay) apply to all projects using that framework. Both survive framework store updates.

The resulting `.lerd.yaml` looks like:

```yaml
framework: laravel
custom_workers:
  pulse:
    label: Pulse
    command: php artisan pulse:work
    check:
      composer: laravel/pulse
  custom-queue:
    command: php artisan queue:work --queue=emails
    conflicts_with:
      - queue
```

After adding, start the worker with `lerd worker start pulse`.

When running `lerd init --fresh`, existing custom workers are shown in a multi-select step before the workers step. Deselecting a custom worker removes it from `.lerd.yaml` and excludes it from the workers selection. If the removed worker had `conflicts_with`, those workers become available again.

## Orphaned workers

A worker becomes orphaned when its systemd unit is still running but its definition has been removed from `.lerd.yaml` (e.g. after a `git pull` or manual edit). Orphaned workers are detected and surfaced in several places:

- **`lerd worker list`**: shows orphaned workers with a stop hint
- **`lerd worker stop <name>`**: can stop orphaned workers even without a definition
- **`lerd setup`**: offers orphaned workers as pre-selected stop steps before framework worker starts
- **UI**: the stop button works for orphaned workers directly

## Stale worker units

A worker that leaves the definition entirely is a different case. A framework definition reaches every install within a day with no binary release, so a worker retired upstream is retired on every machine at once: it stops appearing in `lerd worker list`, and the dashboard stops drawing a toggle for it. Its unit file stays where it was written, though, still linked into `default.target.wants` and still armed for boot.

Nothing used to reconcile the two, so a unit that answered to nothing kept being walked by [worker-heal](worker-heal.md) and reported as a worker that needed healing. Two things changed. Worker-heal now leaves a unit whose worker the site no longer declares alone, so it no longer counts towards the failing-worker banner. And `lerd site:doctor` reports it once, under **Worker Units**, with a fix that disables the unit, deletes it, and reloads the daemon:

```bash
lerd site:doctor           # names the units that answer to nothing
lerd site:doctor --fix     # disables and removes them
```

The unit is never removed silently, because it may still be running something you want. A worker whose `check` rule simply stopped matching is not stale: the definition still names it, and the next branch checkout brings it back.

## Workers held back by an env value

A `check` rule can carry `when_env`, so Horizon only runs on `QUEUE_CONNECTION=redis`. When a worker listed in `.lerd.yaml` passes everything except that value, `lerd site:doctor` reports it under **Worker Env**, naming the value it needs and the one the site has. lerd never changes the queue driver on its own, since `sync` or `database` may be what the project wants.

When the wanted value points at a service the site declares (the framework's env detect rules say `QUEUE_CONNECTION=redis` belongs to `redis`), the finding comes with a fix that writes the value into `.env` and starts the worker:

```bash
lerd site:doctor           # horizon needs QUEUE_CONNECTION=redis (currently sync)
lerd site:doctor --fix     # sets it and starts horizon
```

Without that service the finding has no fix, since switching the driver would only move the failure to a service the site does not run.

## Web UI (worker toggles)

Framework workers appear as toggles in the Sites panel. Workers with a `check` rule only appear when the condition passes. Workers with `conflicts_with` suppress each other (e.g. when Horizon is available, the queue toggle is hidden).

Custom framework workers from `.lerd.yaml` also appear as toggles alongside the framework's standard workers.

---

See also: [Frameworks](frameworks.md) for the framework store and Laravel definition; [Framework definitions](framework-definitions.md) for the YAML schema.
