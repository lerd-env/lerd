---
title: Projects
description: Link the apps of a monorepo as one project, with one app on the project's domain and the others under it
---

# Projects

A monorepo often holds several apps that make up one product: a router on the main hostname, a frontend, an API. A project links them together from one `.lerd.yaml` at the root of the repository. One app, the entry, answers the project's domain, and every other app answers on a name under it, the way a [site group](site-groups.md)'s secondaries do.

```
acme/
├── .lerd.yaml          # the project
└── apps/
    ├── edge/           # acme.test
    ├── web/            # web.acme.test
    └── server/         # server.acme.test, its instances on eu.server.acme.test
```

## Declaring a project

The root `.lerd.yaml` names the project and lists its apps. It holds nothing else: each app keeps its own `.lerd.yaml` for how it runs, such as its `proxy:`, framework, workers and [instances](instances.md), so an app still links on its own exactly as it did before.

```yaml
# .lerd.yaml at the root of the repository
project: acme
domain: acme            # optional, the project name by default
apps:
  edge:
    path: apps/edge
    entry: true         # answers acme.test
  web:
    path: apps/web      # web.acme.test
  server:
    path: apps/server   # server.acme.test
```

| Key | What it does |
| --- | --- |
| `project` | The project's name, a DNS label. Each app is linked as `<project>-<app>`, such as `acme-server` |
| `domain` | The project's domain, without the TLD. Defaults to the project name |
| `apps` | The apps, keyed by a name that is also their label under the project's domain |
| `apps.<app>.path` | The app's directory, relative to the root |
| `apps.<app>.entry` | `true` on exactly one app, which answers the project's domain |

lerd refuses a project with no entry or with two, an app whose path leaves the repository or names no directory, and two apps on one directory, and names the key at fault.

Every app has a domain. An app that only runs a dev server another app proxies to, such as a Vite frontend behind a router, is an ordinary [host-proxy app](host-proxy.md) with a `proxy:` block, and it answers on its name under the project as well.

## Linking and unlinking

Run `lerd link` at the root. lerd links each app the way `lerd link` in its directory would, entry first, and then groups them: the entry becomes the group's main on the project's domain and each other app a secondary on `<app>.<project domain>`. Each app's own `.lerd.yaml` gets its domain in the project as its primary domain, as grouping a site writes it, so a link inside the app's directory later serves it in the same place and keeps its name.

```bash
cd ~/Projects/acme
lerd link
lerd sites
# acme-edge          acme.test
# ↳ grp acme-server  server.acme.test
# ↳ grp acme-web     web.acme.test
```

An app's [instances](instances.md) sit under its name, `eu.server.acme.test`, and a secured app's certificate covers them. HTTPS follows the group's rules: securing the entry secures every app with it.

`lerd unlink`, `lerd pause` and `lerd unpause` at the root act on every app, the entry last. `lerd start` and `lerd stop` keep their meaning and start or stop lerd itself.

Linking again after an edit to `apps:` applies it. An app the project no longer lists leaves it the way `lerd group remove` takes a site out of a group: it goes back to a domain of its own, made from its directory name, and its `.lerd.yaml` follows. `lerd unlink` leaves each app's `.lerd.yaml` as it is, as unlinking a group's site does, so the next `lerd link` at the root serves everything where it was.

lerd's watcher applies an edit to `apps:` it did not make, such as a pull, as `lerd link` at the root would, the way it applies an edit to an app's `instances:`. It links only an app new to `apps:`, and only when `lerd park` would, so a new app that runs a dev server or a container waits for `lerd link` at the root, and the watcher says so in its log. An app you unlinked by name stays unlinked. While the entry app is unlinked, by name or with the rest at the root, the watcher leaves the project alone until the next `lerd link` at the root. An edit `lerd link` at the root already applied gives the watcher nothing left to do, as with an edit `lerd instance add` made. The watcher learns a newly linked project on its sweep every 30 seconds, as it does a newly linked site, so an edit made sooner waits for the next `lerd link` at the root.

Moving `entry: true` to another app is refused while the project is linked, since the old entry still holds the project's domain. Run `lerd unlink` at the root, then `lerd link`.

The root itself is never a site. `lerd park` and the watcher skip it even when it has a `composer.json` of its own, and `lerd init` there refuses and points to `lerd link`.

Before it links anything, `lerd link` at the root refuses a root that is registered as a site an app whose name or domain another site already holds, and an app directory already registered under a name of its own, naming that site so you can unlink it by name first. An app that fails to link stops the run, and the apps linked before it stay in the project, so `lerd unlink` at the root still reaches them.

The project's `.lerd.yaml` decides which app sits where, so `lerd group add`, `lerd group remove`, `lerd group label` and the dashboard's group controls refuse an app of a project and point to it. Sharing the entry's database with `lerd group db share` still works as it does in any group.

## Limits

- **No worktrees.** lerd finds a site's git worktrees only when the site's directory is the root of its repository, and an app in a subdirectory is not, so the apps of a project are served from the main checkout alone.
- **One level.** As in any group, an app cannot have apps of its own under it. Its instances are the one level below its name.
- An older lerd ignores `project:` and `apps:`, and `lerd link` at the root with it links the root directory as one site.
