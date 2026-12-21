---
title: "Stop idle queue workers automatically"
description: "Lerd stops queue workers on local sites you haven't used for a while and starts them again on the next visit. You can pin a site or turn this off."
---

# Idle-Suspend

Idle-suspend reclaims the resources a site's background workers hold while you're not using it. When a site sees no activity for the timeout, lerd gracefully stops **all** of its workers and resumes them on the next activity. It's on by default; `lerd idle off` turns it off.

On a typical dev box your sites share one PHP-FPM container, so the per-site resource cost isn't the web tier, it's the workers (queue, Horizon, scheduler, Reverb, the Stripe listener, Vite), which run around the clock whether or not you're working. Idle-suspend stops them while a site is quiet and brings them back the moment the site is used again. Workers are asynchronous, so the request that wakes them is served immediately while they boot in the background.

It is a single global policy: one on/off switch and one timeout for every site. There is no per-site enable or per-site timeout, to keep one site always-warm, [pin](#pinning-a-site) it.

## Commands

```bash
lerd idle status        # global policy, plus each site and worktree's last-active state
lerd idle on            # enable
lerd idle off           # disable (resumes everything immediately)
lerd idle timeout 30m   # set the timeout (e.g. 5m, 30m, 2h)
lerd idle services on   # also sleep services nobody is using (off by default)
lerd idle pin <site>    # keep a site always-warm (never suspended)
lerd idle unpin <site>  # let a pinned site sleep again
```

You can also toggle it and set the timeout from the dashboard's **System → lerd** page.

`lerd idle status` shows the global policy and the last-active state of every site, with each git worktree listed under its site:

```
Idle-suspend: enabled, timeout 30m
Services: enabled, sleeping: meilisearch, mysql

  myapp                 active 2m ago
    myapp/feature       active 8m ago
  shop                  idle 41m
  blog                  pinned
  legacy                paused
```

## Which workers are suspended

All of them. When a site goes idle, lerd stops every worker it runs, queue, scheduler, Horizon, Reverb, the Stripe listener, and Vite, and persists which it stopped so it can restart exactly those on the next activity. An idle site should do no background work at all.

Pausing a sleeping site hands its sleeping workers to the pause. They stay stopped when idle-suspend is turned off and come back with `lerd unpause`, along with the ones the pause stopped itself.

Suspension is graceful: workers receive `SIGTERM` and finish their current job before exiting, and Laravel's job reservation/retry covers anything in flight, so no jobs are lost.

A suspended worker's unit is removed entirely, so the only record that it is asleep (rather than simply off) is the persisted list. If that list is ever lost while the units stay gone, which replacing the lerd binary mid-session can do, the watcher re-marks the affected workers as suspended on its next evaluation, reading the site's declared workers from `.lerd.yaml`, so they show as sleeping again instead of off. It only re-marks a worker whose unit is gone entirely (idle-suspend's own signature); one that merely crashed or stopped keeps its unit and is left to the usual worker-healing, and one you genuinely stopped or removed is dropped from `.lerd.yaml`, so neither is revived this way.

**Vite is a special case.** Stopping the Vite dev server makes Laravel's `@vite` directive fall back to the built asset manifest, so before suspending Vite lerd runs `npm run build` (once, if no usable build exists) and clears `public/hot`. A sleeping site then serves built assets instead of a broken page. If a build can't be produced, Vite is left running for that site.

## Sleeping services

With `lerd idle services on` (or the **Sleep unused services** switch on the same dashboard card), idle-suspend also stops service containers. A service goes to sleep once everything that could be using it has been idle past the timeout: every site whose `.lerd.yaml` or env file points at it, each of those sites' worktrees, its own dashboard, and the dashboards of the services built on it (phpMyAdmin keeps MySQL awake while you browse it). When every site is asleep, nothing is left running but nginx, PHP-FPM and DNS. With [ondemand pools](php-versions.md#fpm-lifecycle) on, PHP-FPM's children exit after the same timeout too, leaving only each version's master process.

Stopping a database under a live app would turn the next request into a connection error, so before a service stops, every site using it is switched to a waking vhost, the same one a sleeping host-proxy site gets. The first request after a break is held there while the services the site needs start in parallel. Once they accept connections and nginx serves the real vhost again, lerd sends that same request on to the app and returns the app's own response, so any client gets its answer in the time the wake takes: a browser, `curl`, an API client or a webhook sender, with the method and body intact and no redirect to follow. nginx's new workers take a moment to replace the old ones after the reload, so a request that still reaches an old one is sent again for up to three seconds before it falls back to the waking page; a body over 1 MiB is streamed once rather than kept for a second try. A websocket upgrade, which cannot be replayed, is redirected to the same URL instead, as long as that URL is a path on the site; one a browser would read as another host, such as `//host` or `/\host`, gets the waking page. If the wake takes longer than a minute, or lerd-ui is not running, the request gets an auto-refreshing "waking up" page. The held request is not recorded in the site's request timings, and the first real request after it counts as a cold start, so waking never skews them. The site's workers resume right after. Swapping the waking vhost back for the real one replaces the file in a single step, so an nginx reload running at the same moment, from another `lerd start` for example, never finds it missing and keeps the site on the waking page. If the wake takes longer than a minute, or lerd-ui is not running, the request gets an auto-refreshing "waking up" page instead.

Any subdomain of a site counts as the site, whether or not it is registered: a visit to `tenant.myapp.test` keeps `myapp.test` awake and wakes it when it sleeps. Under a worktree's domain it counts as the worktree's.

The dashboard suggests the switch when it would pay off. While idle-suspend is on and sleeping services is off, a card at the bottom names the services that would be stopped once at least three of them, used only by idle sites, hold 400 MB or more between them. **Let them sleep** turns the switch on, after which the services stop within one more timeout if nothing uses them, and closing the card keeps services running. Either answer is saved in the global config, and so is turning the switch off yourself, so the question does not come back in another browser or after a restart.

A service also wakes when:

- you run a console command, `composer` or `php` in the project, which already starts the services it needs;
- anything reaches into it: a database list, dump, import, snapshot or restore, creating or dropping a database (a worktree's isolated database included), a bucket operation, or a service client such as `mysql` or `redis-cli`, whether from the CLI, the MCP tools, the TUI or the dashboard;
- an MCP tool runs the project's code (artisan, composer, a vendor binary), which waits for the site's services before it starts;
- you open its dashboard, from the dashboard, the TUI or a bookmarked `/_svc/<name>/` page. It starts along with the services it depends on or administers (adminer brings its databases), the dashboard shows a "waking up" page meanwhile, and that page reloads itself onto the dashboard once it answers. A dashboard that runs on its own port rather than inside lerd, Typesense Dashboard or Elasticvue for instance, opens through the same address, which wakes it and then sends you on to that port. While the dashboard stays open in lerd it counts as in use, however long the page sits idle, so the service and what it needs stay up until you close it;
- a request reaches its own domain, for a service that has one;
- you run `lerd service start`, or turn the setting or idle-suspend off.

However many of these happen at once, a service is started once. Every lerd process asks the watcher, which wakes it and waits until it answers, and tells each asker when it is ready; while the watcher restarts, during `lerd start` or an update, the processes take turns on a lock instead, so still only one of them starts it.

[Automatic snapshots](database.md#snapshots) keep working while a database sleeps. A database asleep since before its last snapshot is skipped, since nothing can have changed. One that went to sleep with changes no snapshot has captured yet is started just for the dump, every due database on it in one go, and stopped again straight after; its sites stay on the waking page and it stays asleep.

An admin UI that lists the servers it finds, phpMyAdmin across your MySQL and MariaDB services for instance, takes that list from the services running when its unit was last written, and that can happen while they sleep. So after a wake that brings up such a service, lerd refreshes the admin UIs of the woken service's family in the background, never while another service is being put to sleep or woken, and restarts one only when its list changed. A phpMyAdmin you open right after a wake can therefore restart once and come back with every server instead of asking for a login.

`lerd start` leaves sleeping services asleep, as it does sleeping workers, and so does a reboot: a sleeping service is taken off the login start-up until it wakes. Likewise `lerd install` keeps the waking vhost on every site whose services are asleep, so the next request still wakes them. A site is recorded as asleep before its workers and dev server are stopped, so this holds even when `lerd install` runs while sites are going to sleep. `lerd status` and `lerd service list` show them as sleeping rather than stopped.

A connection straight to a service's published host port, from a desktop database client for instance, reaches no part of lerd, so it cannot wake the service and does not keep it awake. The same holds for an app that reaches a service by its host port rather than its lerd name, such as a [host-proxy](host-proxy.md) dev server: list the service under `services:` in the site's `.lerd.yaml` so lerd counts the site as using it. [Pin the service](../reference/commands.md) (`lerd service pin <name>`) if you use it that way; a pinned service never sleeps, and neither does one used by a pinned site. Stopping a sleeping service yourself with `lerd service stop` keeps it stopped: idle-suspend only wakes what it put to sleep.

## How much memory it freed

As idle-suspend puts a site's workers, a worktree's workers or a service to sleep, it notes what each of them held, from a memory reading at most 30 seconds old, measured the way the dashboard's Resources card measures it. The dashboard's Services and Workers cards add those figures up beside their suspended count, for example `3/5 suspended, about 1.2 GB freed`. A figure goes when its owner wakes, and starting one sleeping worker yourself takes that worker's share off. It is what they held around the time they went to sleep rather than a live reading, so it reads as an estimate.

On macOS the containers run in the Podman VM, so stopping a service frees memory inside the VM. That gives the containers still running more room and makes it less likely the VM runs out of memory, but the Mac does not get it back, since the VM keeps the size it was given. The cards say so, `freed in the VM`, and split the figure when some of it was freed on the host, as it is for workers running on the host. On Linux everything it frees is the host's.

`/api/services` carries the figure as `idle_freed` on each sleeping service, and `/api/sites` on each site and worktree whose workers sleep, as `bytes` with `in_vm_bytes` for the part that was in the VM, so a widget or script can show it too.

## Pinning a site

A pinned site is excluded from idle-suspend: its workers stay running even while the feature is on. Pin from the CLI (`lerd idle pin <site>`) or from a site's overflow menu in the dashboard (the Pin item only appears while idle-suspend is enabled). Pinning a site that's currently asleep wakes it immediately. In the dashboard and the TUI a pinned site or service carries a coffee cup where a sleeping one carries the moon, green on a running site or service and gray on a paused site or stopped service, and hovering it says the site or service is pinned. A service that a pinned site keeps awake carries the cup too, and its tooltip names the site. A pinned site's own page shows the cup among its toolbar switches, and clicking it unpins the site.

A pin or unpin from the CLI or the TUI shows on an open dashboard within seconds, the same as one made there, including which services the site now keeps awake.

## Proxy-only sites

A [proxy-only site](/usage/host-proxy), one where nginx forwards to a dev server you start yourself, with no command for lerd to supervise, is excluded too. There is no process lerd could stop, so suspending it would only put the waking page in front of an app that is still serving. Such a site never shows as sleeping in the dashboard. A host-proxy site whose command lerd does supervise sleeps like any other.

## Worktrees

Each git worktree idles on its **own** timer, independent of the main checkout and of the other worktrees. Working on `feature.myapp.test` keeps that worktree's workers alive while the main site and other worktrees can sleep on their own schedules. Suspending a worktree stops every worker running for it under its own `lerd-<worker>-<site>-<branch>` unit, Vite (with the same build-on-suspend handling) and any queue or other worker you switched on for the worktree, and resumes them on the worktree's own traffic. The parent's workers follow the parent's timer.

## How activity is detected

Four signals count as activity, none of which poll or burn CPU:

- **HTTP requests**: nginx logs each request's host to a unix datagram socket the `lerd-watcher` owns; the watcher maps the host (including worktree subdomains) to its site or worktree and stamps it active.
- **CLI commands**: running `php`, `artisan`, `composer`, `npm`, or `node` through lerd's shims inside a project directory pings the watcher's control socket to keep that site awake, so working in the terminal doesn't let it sleep. A plugin's own scripts are the exception: they often run through the same shims in the site's folder, and that does not count as working on the site, so a plugin never wakes the site's workers. The services its commands need still start, the database for `db:shell`, and those the site's env names for a `php` or `artisan` run, so a tinker plugin can still query a sleeping database.
- **MCP tools**: a lerd MCP tool call that targets a site (by `site` name or `path`) marks it active too, so an agent working on a site keeps it warm.
- **Source-file saves**: `lerd-watcher` watches each site's (and each worktree's) source tree and treats a save as activity, so editing keeps the site awake even when nothing reaches nginx, a Vite HMR session, for instance, where the browser talks to the dev server directly and no request is logged. The watched directories default to the common source roots (`resources`, `src`, `app`, `routes`, ...) and never include `node_modules`/`vendor`. Writes to an app's SQLite files (`*.sqlite`, `*.db` and their `-wal`/`-shm`/`-journal` siblings) are not counted, since the app's own scheduler or queue writes them with nobody coding; a framework can override them with `source_dirs` in its definition. This is the primary idle signal on macOS, where the nginx access feed isn't reachable from the host.

A site is idle once it has gone `timeout` without any of these. The suspend engine lives in the `lerd-watcher` daemon (the same process that watches DNS, source files, and worktrees), so the activity it watches and the suspend/resume it performs sit together, and the dashboard only reads and displays the result. Last-active times are persisted, so a `lerd-watcher` restart or a redeploy restores each countdown instead of resetting it. A worker started while its site sleeps, say a dev command added to `.lerd.yaml`, is put to sleep with the rest at the next evaluation tick. Resume is immediate: activity on a suspended site wakes its workers right away, not on the next evaluation tick (which only bounds how long an idle site waits past its timeout before suspending). Turning the feature off brings every suspended worker back at once.

## Notes

- On by default, so a quiet dev box reclaims worker memory without being asked. While it is off the feature is fully dormant: the `lerd-watcher` does no activity tracking, file watching, or evaluation at all, it only keeps a tiny control socket bound so that toggling it on takes effect immediately. Turning it on or off (via `lerd idle on/off` or the dashboard) persists the choice and signals the watcher to start or tear the subsystem down on the spot. Turning it off, or restarting the watcher while it's off, also brings back any workers a prior session had suspended, so a disabled feature never leaves a site's workers stopped.
- Workers stopped by idle-suspend are not reported as failed by the health watcher; they're asleep on purpose.
- Starting a worker any other way re-arms idle-suspend for it. An install, a relink, or `lerd worker start` that brings a worker back clears it from the suspended set, and the `lerd-watcher` verifies the set against the workers actually running when it starts, so a site never stays awake because lerd still thought those workers were asleep.
