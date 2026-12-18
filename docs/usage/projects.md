---
title: "Link the apps of a monorepo as one project"
description: One app on the project's domain and the others under it, linked from one .lerd.yaml at the repository's root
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

## Starting a project from a site

Set the main app up as any site, with `lerd setup` or `lerd init` in its directory, then add the other apps to it from there. The main app becomes the project's entry and keeps its domain, and each app you add answers on its name under it.

```bash
cd ~/Projects/acme          # the main app, linked as acme on acme.test
lerd project add api apps/api
lerd project add web apps/web
# api.acme.test and web.acme.test
```

The first `lerd project add` starts the project: it writes the root `.lerd.yaml` at the top of the site's git repository, or in the site's own directory outside one, names the project and lists the site as its entry. On a terminal it asks for the project's name, offering the repository's folder, and the project answers on that name; `--project <name>` names it without asking. Without a terminal or the flag, the project is named after the site and keeps the domain the site has. `--yes` approves an app's [host-proxy](host-proxy.md) dev command as `lerd link --yes` does, so a script can add an app that runs one; without it, adding such an app without a terminal stops and says so. The site can be that root itself, as above, or an app inside it. Every add then links the project at its root, as `lerd link` there does. A path is always from the project's root, as in its `.lerd.yaml`. An app already linked on its own is taken over, see [below](#linking-and-unlinking). `lerd project remove <app>` takes an app out again and gives it a domain of its own. `lerd project list` lists the apps, the entry first, with their paths from the root and the domains lerd serves them on, or the domain an app not linked yet would take, as `lerd instance list` lists a site's instances; the MCP `site` tool's `list` names each site's project, as it lists its instances. Both act on the project of the current site, or on the project whose root is the current directory.

The same is in the dashboard: the group dialog of a site in no project offers **Add an app**, a folder browser that stays inside the repository, where the folder you open is the app to add and gives it its name; the project is named after the site. The app is then asked about as **Add a site** asks about a new site, its PHP and Node versions, HTTPS, database, services and workers, and once added to the project it gets its env file and the same setup steps. A proxy app is added the same way: its questions offer its dev command and port, as **Add a site** does. The MCP `site` tool has `project_add`, whose `domain` names a project it starts, `project_remove`, `project_main`, which switches the entry as `lerd project entry` does, and `project_values`, which lists or sets an app's values as `lerd project values` does.

`lerd link` in a directory with no framework and no index of its own, such as a monorepo's root, whose directories hold apps lerd knows, links nothing: it names the apps and points to linking the main one, then `lerd project add`. `lerd link <name>` there still links the root itself, as does a root already linked. The dashboard's **Link an existing project** names the apps before it asks anything, and opens the one you pick as the directory to link, under the root's folder name, so picking `apps/api` from `storefront` serves it on `storefront.test`; then add the others. **Link the Root Anyway** links the root under its folder name; the wizard then ends on the same hint and skips the setup steps.

## Declaring a project

The root `.lerd.yaml` names the project, lists its apps and the [values they take from each other](#values-that-name-other-apps). It holds nothing else: each app keeps its own `.lerd.yaml` for how it runs, such as its `proxy:`, framework, workers and [instances](instances.md), so an app still links on its own exactly as it did before.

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
| `project` | The project's name, a DNS label. Each app lerd links for the project is named `<project>-<app>`, such as `acme-server`; an app that was already linked keeps its name |
| `domain` | The project's domain, without the TLD. Defaults to the project name |
| `apps` | The apps, keyed by a name that is also their label under the project's domain |
| `apps.<app>.path` | The app's directory, relative to the root. The entry app may be the root itself, `.` |
| `apps.<app>.entry` | `true` on exactly one app, which answers the project's domain |
| `apps.<app>.site` | The name of a site the project took over, which lerd writes itself, see [below](#linking-and-unlinking) |
| `apps.<app>.env_overrides` | Values written into the app's env file, which may name another app or instance, see [below](#values-that-name-other-apps) |

lerd refuses a project with no entry or with two, an app whose path leaves the repository or names no directory, an app other than the entry at the root, and two apps on one directory, and names the key at fault.

When the entry app is the root, the root `.lerd.yaml` is that app's own file too: it holds `project:`, `domain:` and `apps:` beside the app's own keys, such as its framework and workers, and lerd keeps the project's keys at the top of the file whenever it writes the app's.

Every app has a domain. An app that only runs a dev server another app proxies to, such as a Vite frontend behind a router, is an ordinary [host-proxy app](host-proxy.md) with a `proxy:` block, and it answers on its name under the project as well.

## Linking and unlinking

Run `lerd link` at the root. lerd links each app the way `lerd link` in its directory would, entry first, and then groups them: the entry becomes the group's main on the project's domain and each other app a secondary on `<app>.<project domain>`. Each app's own `.lerd.yaml` gets its domain in the project as its primary domain, as grouping a site writes it, so a link inside the app's directory later serves it in the same place and keeps its name.

```bash
cd ~/Projects/acme
lerd link
lerd sites
# project acme
# acme-edge          acme.test
# ↳ grp acme-server  server.acme.test
# ↳ grp acme-web     web.acme.test
```

An app's [instances](instances.md) sit under its name, `eu.server.acme.test`, and a secured app's certificate covers them. HTTPS follows the group's rules: securing the entry secures every app with it.

`lerd setup` at the root links the project as `lerd link` there does, then sets up each app as `lerd setup` in its directory would, the entry first. Only the entry's setup opens the browser.

`lerd unlink`, `lerd pause` and `lerd unpause` at the root act on every app, the entry last. `lerd start` and `lerd stop` keep their meaning and start or stop lerd itself.

Linking again after an edit to `apps:` applies it. An app the project no longer lists leaves it the way `lerd group remove` takes a site out of a group: it goes back to a domain of its own, made from its directory name, and its `.lerd.yaml` follows. `lerd unlink` leaves each app's `.lerd.yaml` as it is, as unlinking a group's site does, so the next `lerd link` at the root serves everything where it was.

lerd's watcher applies an edit to `apps:` it did not make, such as a pull, as `lerd link` at the root would, the way it applies an edit to an app's `instances:`. It links only an app new to `apps:`, and only when `lerd park` would, so a new app that runs a dev server or a container waits for `lerd link` at the root, and the watcher says so in its log. An app you unlinked by name stays unlinked. While the entry app is unlinked, by name or with the rest at the root, the watcher leaves the project alone until the next `lerd link` at the root. An edit `lerd link` at the root already applied gives the watcher nothing left to do, as with an edit `lerd instance add` made. The watcher learns a newly linked project on its sweep every 30 seconds, as it does a newly linked site, so an edit made sooner waits for the next `lerd link` at the root.

`lerd link` at the root refuses an edit that moves `entry: true` to another app while the project is linked, since the old entry still holds the project's domain. `lerd project entry <app>` makes the switch itself: after you confirm that the project's addresses change, it unlinks the apps at the root, writes the new entry and links them again, as you would by hand with `lerd unlink` and `lerd link` there. `--yes` skips the question. An entry at the root cannot be handed on, since only the entry can be the root.

The root is a site only when it is the entry app. `lerd park` and the watcher skip it either way, as `lerd link` there links the project, and `lerd init` there refuses and points to `lerd link`.

An app whose directory is already linked on its own is taken over: it keeps its site name, and so its database and workers, and moves under the project's domain the way `lerd group add` moves a site into a group, dropping its old primary domain. lerd writes that name into the root as the app's `site:`, so a link after `lerd unlink` at the root registers it under the same name again.

A root linked as a site of its own, such as one linked before the root `.lerd.yaml` was written, is taken over too. When the root file lists the root as the entry, with `path: .`, that site is the entry and keeps its name. Otherwise the root is no app and is never served, so `lerd link`, `lerd setup` and `lerd project add` at the root unlink its site first, and the entry takes the domain it held.

Before it links anything, `lerd link` at the root refuses a root that is a site in another project or a site group, an app whose name or domain another site already holds, an app linked as a site of another project or of a site group, naming that site so you can take it out first, and an app whose name is that of an [instance](instances.md) of the entry app, since both would answer on the same subdomain. An app that fails to link stops the run, and the apps linked before it stay in the project, so `lerd unlink` at the root still reaches them.

`lerd sites` lists the apps under a row naming the project, and the dashboard's site list marks every app of a project with a project icon, whose tooltip names the project. Clicking an app's project icon opens the project dialog. It lists the apps the root `.lerd.yaml` declares, the entry first, each with its domain and its path from the root; the dashboard calls the entry the project's main, and a radio before each app marks it. The site the dialog was opened from is highlighted. On an app other than the entry, a checkbox shares the entry's database.

With full access to the dashboard, the dialog manages the project as an edit to the root's `apps:` would, or as `lerd project add` does: add an app by opening its folder in the browser, which never leaves the root, and answering its questions, remove one, and make another app the entry by picking its radio. Each change writes `apps:` in the root `.lerd.yaml`, keeping its other keys, and then runs `lerd link` at the root, whose output the dialog shows. A change `lerd link` at the root would refuse is refused before anything is written, with the same message. Picking another app's radio asks first, since the project's addresses change, then switches the entry as `lerd project entry` does. An app that `.lerd.local.yaml` changes is left to that file. Without full access the dialog lists the apps and the root but changes nothing, as with an app's instances.

The dashboard links a project as it links any folder: pick the project's root in **Link an existing project**. The dialog asks nothing of a root, since its `.lerd.yaml` already says how its apps link, and runs `lerd link` there, ending on the entry app.

The project's `.lerd.yaml` decides which app sits where, so `lerd group add`, `lerd group remove`, `lerd group label` and the dashboard's group controls refuse an app of a project and point to it. Sharing the entry's database with `lerd group db share` still works as it does in any group.

## Values that name other apps

An app often needs another app's address: a router forwarding to the frontend, or to one region of the API. The app's entry in the root `.lerd.yaml` lists them under `env_overrides`, and a value may name another app of the project, or one of its instances, so nobody writes a URL by hand. The app keeps its own variable names, so its code names nothing from lerd.

```yaml
apps:
  edge:
    path: apps/edge
    entry: true
    env_overrides:
      WEB_ORIGIN: "{{web.url}}"          # https://web.acme.test
      US_ORIGIN: "{{server.us.url}}"     # https://us.server.acme.test
      EU_HOST: "{{server.eu.domain}}"    # eu.server.acme.test
```

| Placeholder | Resolves to |
| --- | --- |
| <code v-pre>{{&lt;app&gt;.url}}</code> | The app's scheme and primary domain |
| <code v-pre>{{&lt;app&gt;.domain}}</code> | The app's primary domain |
| <code v-pre>{{&lt;app&gt;.&lt;instance&gt;.url}}</code> | The instance's scheme and domain |
| <code v-pre>{{&lt;app&gt;.&lt;instance&gt;.domain}}</code> | The instance's domain |

`lerd project values <app>` lists an app's values, and `lerd project values <app> KEY=VALUE ...` sets them, where `KEY=` drops one, then links the project at the root. In the dashboard, the app's **Env** tab has **Shared overrides**, which edits its values in the root next to the app's own `env_overrides`, each as `KEY=value` lines, and reloads the env file once they are written.

`.lerd.local.yaml` at the root can change single values of an app, such as one key under its `env_overrides`, and the committed fields stay, as it does for an [instance](instances.md).

A value may also take the app's own <code v-pre>{{domain}}</code>, <code v-pre>{{scheme}}</code> and <code v-pre>{{parent}}</code>, as an app's own `env_overrides` do. `lerd link` at the root refuses a value that names an app or an instance the project does not have, or any other placeholder, and names the key.

Every URL names the app's domain, which the host and lerd's containers both reach through nginx, so one value serves an app on the host and one in a container alike.

lerd writes the values into the env file the app's framework writes, or `.env` when no framework describes the app, on `lerd link` at the root and on `lerd env` in the app. A key the app's `.env.lerd_override` sets stays the user's, and the keys of the app's database connection, such as `DB_DATABASE`, are left out, as they are from an app's own `env_overrides`: the database is the one lerd set up for the app. Each of the app's [instances](instances.md) takes them too, over the app's own `env_overrides`, so a value naming another app, such as <code v-pre>APP_URL: "{{edge.url}}"</code>, stays the same on every instance rather than becoming the instance's own URL. An app with no env file gets none, and the link warns. A value that names an app or instance that is not linked, such as one unlinked on its own, is left as it was in the env file and lerd warns, so the file never holds a placeholder. An edit to an app's values in the root's `apps:` is applied by the watcher too. When an app's URL moves, because it is secured or unsecured, its domain changes or the TLD moves, or one of its instances' domains changes, lerd rewrites the values of every app in the project. A host-proxy app whose values changed has its running dev server restarted, so a server that reads its env file once at start sees them, as lerd restarts a Vite dev server whose addresses moved; a server that is down stays down. A dev server reads the file only if it loads it, such as `node --env-file=.env` or a framework that reads `.env` itself.

## Limits

- **No worktrees.** lerd finds a site's git worktrees only when the site's directory is the root of its repository, and an app in a subdirectory is not, so the apps of a project are served from the main checkout alone.
- **One level.** As in any group, an app cannot have apps of its own under it. Its instances are the one level below its name.
- An older lerd ignores `project:` and `apps:`, and `lerd link` at the root with it links the root directory as one site.
