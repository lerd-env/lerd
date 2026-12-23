---
title: "Community plugins and how to write your own"
description: "Write your own Lerd plugin in shell, Python, Node or anything else that runs on your machine, or install one from the community catalog."
---

# Community plugins

A plugin adds behaviour to lerd without touching lerd itself: CLI commands, tools and a skill for AI assistants, a page on the dashboard's rail, a tab on every site, commands in a site's Commands menu, API endpoints, and hooks that run when something happens. A plugin is a folder holding a `plugin.yaml` and the files it names, and every one of those surfaces is served by running one of its executables, so a plugin can be written in anything that runs on the machine: a shell script, Python, Node, a compiled binary. PHP is the one exception, since lerd runs it in containers.

Frameworks and services are not plugins. They are declarative definitions that live in the [framework](../usage/frameworks.md) and [service](../usage/services.md) stores and reach every install on their own. A plugin is code you install yourself.

---

## Getting started

```bash
lerd plugin new hello       # scaffold a working plugin from the boilerplate
lerd plugin list            # installed plugins, and any that failed to load
lerd hello:greet shop       # run one of its commands
```

`lerd plugin new` writes the boilerplate to `~/.local/share/lerd/plugins/<name>/`. It exercises every surface apart from [services and frameworks](#services-and-frameworks), so the fastest way to write a plugin is to delete what you don't need from it. Reload the dashboard to see its rail page and site tab.

| Command | What it does |
|---|---|
| `lerd plugin new <name>` | Create a plugin from the boilerplate, ready to edit |
| `lerd plugin search [term]` | List the approved plugins in the catalog |
| `lerd plugin install <name>` | Install an approved plugin at the commit it was approved at |
| `lerd plugin update [name...]` | Move catalog plugins to their newly approved commit |
| `lerd plugin install <path\|git-url>` | Install a plugin from a directory or a git repository, outside the catalog |
| `lerd plugin remove <name>` | Remove a plugin; the data it stored is kept |
| `lerd plugin list` | List installed plugins, with the reason any of them failed to load |
| `lerd plugin page <name> on\|off` | Switch a plugin's page script on or off for the site in this directory |
| `lerd plugin card <name> on\|off` | Switch a plugin's Overview card on or off for the site in this directory |
| `lerd plugin tab <name> on\|off` | Show or hide a plugin's tab on the site in this directory |
| `lerd plugin process start\|stop <name> <process> [--site <site>]` | Start or stop one of a plugin's [long-lived processes](#long-lived-processes), for a site when it [runs per site](#processes-that-run-for-a-site) |
| `lerd plugin process status <name>` | Show whether each of a plugin's processes runs |

The dashboard does the same on its **Plugins** page, which the puzzle-piece button at the end of the rail's plugin group opens, as do the command palette's **Plugins** and **Browse plugins** and, on a phone, the **Apps** page. **Installed** shows each plugin as a card with whether it loaded; opening one shows what it adds, what it requires, where it came from and its last failure, with **Update** and **Remove**, broken plugins included. The **Add a plugin** card that ends the list opens **Browse**, and **Install from a folder or git** above it opens a dialog that takes a folder path or a git URL. Because installing puts code on the machine, a remote dashboard only shows it once `lerd remote-control full-access on` is set.

A plugin that fails to load is skipped and listed with its error; it never stops lerd or the other plugins.

An installed plugin's card opens with its icon, name, version and author over four tabs. **Overview** shows its screenshots, where it came from and what it requires. **Features** names everything it adds: each command with its usage, each site command, AI tool, page, tab and hook, and each long-lived process with whether it runs. **Documentation**, when the plugin has docs, shows its own instructions. **Logs** lists its recent failures in full, newest first, each with a **Report to the author** link when it came from the catalog. lerd keeps the last 50 in a log file per plugin, `plugin-failures/<name>.log` in its data folder.

### Building one with an AI assistant

Ask your assistant for the plugin you want. lerd's MCP server has a `plugin` tool whose `guide` teaches it how a plugin is written, the rules it follows and how to check each surface works; `new` scaffolds the boilerplate and `list` shows what loaded and why anything did not, and `failures` reads the same failures as the plugin's Logs tab. Claude Code also gets the guide as `plugins.md` beside lerd's skill when you run `lerd mcp:inject`. The assistant can install a plugin from a folder; installing from a git URL or the catalog stays a command you run.

### The catalog

[plugins.lerd.sh](https://plugins.lerd.sh) lists the plugins approved in the [lerd-env/plugins](https://github.com/lerd-env/plugins) registry, and the dashboard's **Browse** tab shows the same list as cards with each plugin's first screenshot, filtered by category, searched and sorted, a page at a time. Each card names the version the catalog approved beside the plugin's name, read from that commit's plugin.yaml, and so does its detail; a catalog from before versions were listed shows none. Opening a card shows all its screenshots and details, with the Install button. Each listing names a repository and the exact commit a maintainer approved, and that commit is the only one lerd installs: it fetches that commit alone, checks it is the one it got, and keeps no git history beside it, so a repository that moves on later changes nothing on your machine. When a newer commit is approved, the dashboard says so: the Plugins button on the rail carries a count, the plugin's card shows `↑` with the new version, and its detail shows the version it moves from and to, with a **What changed** link to GitHub's comparison of the two commits. **Update** in the detail, **Update all** on the Installed page or `lerd plugin update` moves to it, keeping the data the plugin stored. The dashboard re-reads the catalog every hour for this, and raises one notification per newly approved commit, under the same Updates setting as lerd's own; nothing on the page waits on that check.

To be listed, a plugin meets the registry's [approval terms](https://github.com/lerd-env/plugins/blob/main/SUBMITTING.md). Among them, everything it runs is a script a reviewer can read, in shell, Python, Node or similar: compiled binaries are not listed, though a plugin you install from a folder or your own repository can be a binary too.

lerd reads the catalog at most once a day from the command line and every hour while the dashboard runs, and keeps the last copy, so browsing and installed plugins work offline. To try another index, such as a registry pull request's, set `LERD_PLUGIN_CATALOG` to its `index.json` URL for the command: `LERD_PLUGIN_CATALOG=http://127.0.0.1:8000/index.json lerd plugin search`. That index is cached on its own, so the real catalog is never mixed in. Plugins installed from a folder or a repository of your own show as not listed and are never updated from the catalog.

#### Plugins suggested for a site

A plugin can be suggested on the sites it does something specific for. When one in the catalog fits a site, the puzzle-piece button in the site's header carries a count, and opening it says how many fit with a **Browse plugins for this site** link. That opens Browse narrowed to those plugins, with a chip to show the whole catalog again. Nothing names a plugin outside Browse, and nothing is installed until you choose it there. **Dismiss**, or following the link, drops the count for that site until another plugin starts to fit, and on a site with no plugin switches the button goes away with it; the choice is kept in the browser. Browse narrowed to a site opens on **Best match**, best fit first. A plugin already installed, one that needs a newer lerd or one that does not run on this platform is never suggested.

What a plugin is suggested for is set in its registry entry at review, under `suggest_for`, not by the plugin itself:

```yaml
suggest_for:
  frameworks: [axum, laravel-rust]   # the site's framework
  services: [postgres]               # a service the site uses, by name or family
  packages: [laravel/sail]           # a composer package the project requires
  site: [database]                   # database (any database, SQLite included) or worktrees
```

Any one match is enough. A package match ranks first, then the catalog's star count. A plugin that fits every site, such as one that lists a site's services, gets no `suggest_for` and stays in Browse only. Values are matched by name, so a new framework or service needs no lerd release, and a `site` fact this lerd does not know matches nothing.

#### When a plugin is pulled

A plugin removed from the catalog is simply no longer offered: what you installed keeps running, and gets no more updates. A plugin pulled for a security problem is **revoked** instead, with a reason. On its next catalog check, lerd stops a revoked plugin you have installed: its commands, hooks, pages, tabs, tools and endpoints stop running, its long-lived processes are stopped, it shows as broken on the Plugins page with the reason, and the dashboard shows a banner on every page until you answer, plus one notification. **Remove** uninstalls it; **Keep using it**, or `lerd plugin keep <name>`, runs it again if you trust it, until a later revocation asks again. A revocation can name the commits it covers, so once a fixed commit is approved, an install at an older one is stopped and offered the update.

A listing means a maintainer read the plugin's code at one commit. It is not a warranty or a security audit: a plugin is its author's work, it runs as you, and lerd and its maintainers are not responsible for what an installed plugin does.

---

## plugin.yaml

Every key except `api_version` and `name` is optional. Paths are relative to the plugin's folder and may not point outside it; every `run` must be an executable file.

```yaml
api_version: 1
name: hello                 # lowercase letters, digits and dashes; must match the folder name
lerd: ">=1.37"              # the oldest lerd it runs on; lerd plugin new fills in the one that wrote it
docs: DOCS.md               # instructions on its Documentation tab in the dashboard, read offline
icon: icon.svg              # single-colour SVG on its card; its rail page's icon when omitted
screenshots: [docs/tab.png] # images shown on its card in the dashboard
platforms: [linux, macos]   # where it runs; both when omitted
notifications: true         # it sends notifications, once the user allows it
version: 0.1.0
description: A starting point for a lerd plugin

commands:                   # lerd hello:greet
  - name: greet
    usage: Print a greeting for a site
    run: bin/greet          # a shell script; each file's first line picks its language
  - name: sites
    usage: List lerd's sites through its API
    run: bin/sites.js       # Node
  - name: report
    usage: Summarise a site's slowest requests
    run: bin/report.py      # Python, found on the machine's path

site_commands:              # a site's Commands menu and the command palette
  - name: greet
    label: Greet
    description: Print a greeting for this site
    confirm: false          # ask before running
    run: bin/greet
    timeout: 45m            # longer than the 30 minute default, up to 1h
  - name: check
    label: Cargo check
    run: bin/check
    expected_exits: [101]   # exits that are the tool's answer, not a plugin fault; commands take it too

hooks:                      # event -> executable
  site.linked: bin/on-event

mcp:
  skill: SKILL.md           # installed by lerd mcp:inject as .claude/skills/lerd-hello/SKILL.md
  tools:
    - name: greet           # exposed as hello_greet
      description: Return a greeting for a lerd site
      input_schema:         # JSON Schema for the arguments, passed to the assistant as is
        type: object
        properties:
          site: {type: string}
      run: bin/greet

api:                        # served at /api/plugins/hello/greet
  - path: greet
    methods: [GET]          # GET when omitted
    run: bin/greet
    loopback_only: false    # true keeps it to the lerd host, like lerd's own host actions
    timeout: 2m             # longer than the 30 second default, up to 10m
  - path: shell
    run: bin/shell
    pty: true               # a terminal, opened from a page with lerd.terminal, see below

schedules:                  # run on their own, once the user allows it; see Schedules below
  - name: sweep
    every: 1h               # a duration of at least 1m, like 15m, 6h or 24h
    run: bin/sweep
    timeout: 10m            # longer than the 5 minute default, up to 10m

processes:                  # kept running by lerd once the user allows it and the plugin starts them; see below
  - name: server            # lowercase letters and digits
    run: bin/server
  - name: tunnel
    run: bin/tunnel
    site: true              # a worker per site: a switch on each site's Workers card, sleeping and pausing with that site

requires: [jq]              # commands its scripts call, beyond the interpreters lerd reads itself

provides:                   # jobs the plugin takes over from lerd, see below
  worktree_database: bin/db

ui:                         # files live under ui/, the only folder the dashboard serves
  page:     {title: Hello, icon: ui/icon.svg, entry: ui/index.html}
  site_tab: {title: Hello, entry: ui/site.html}
  # site_tab: {title: Data, entry: ui/site.html, when: database}   # only where it applies, see below
  overview_card: {title: Hello, entry: ui/card.html}   # on a site's Overview once switched on for that site
  page_script: ui/page.js   # runs on a site's pages once switched on for that site
```

A site tab shows on every site unless `when` limits it. `when` holds one or more conditions:

| Condition | Holds when |
|-----------|------------|
| `database` | The site points at a database: one a lerd service or an external server holds, a `db:` block in `.lerd.yaml`, or a SQLite file the site's framework detects |
| `framework:<name>` | The site's framework definition has that name, such as `laravel`, `symfony` or `wordpress`. `*` matches any run of characters, so `laravel*` also matches a `laravel-legacy` of your own and `framework:*` any site with a framework |
| `framework:<name>@<major>` | The same, on that major version: `@12` for exactly 12, or `@>=11`, `@<=12`, `@>10` and `@<13` |

Join conditions with `and`, `or` and `not`, and group them with parentheses. `not` binds tightest, then `and`, then `or`:

```yaml
when: framework:laravel@>=11
when: database and not framework:wordpress
when: framework:laravel or framework:statamic
when: framework:laravel@>=10 and framework:laravel@<13
when: (database and not framework:wordpress) or framework:laravel*
```

`database` and `framework` are the only conditions. `lerd framework list` shows the framework names and versions this machine has, and `lerd framework search` those the store offers. A site without a framework matches no `framework:` condition, so `not framework:*` means plain PHP, static and proxy sites. The version is the site's major, the one the dashboard shows beside the framework, and a framework whose definitions carry no version matches no `@`. A worktree is judged on its own checkout, so a branch on a newer major can show a tab its main checkout does not. A framework this machine does not know is valid and just never matches.

The site's plugin menu leaves out the switch for a tab that cannot show on any of the site's checkouts. Anything else in `when`, such as an unknown condition, `@^12` or a value starting with `!`, which YAML reads as a tag, refuses the plugin with a message naming it. lerd 1.39 knows only `when: database` and refuses the plugin over anything more, and a lerd from before that ignores `when` and shows the tab everywhere, so a plugin that uses conditions declares the release that added them in `lerd:`.

A manifest written for a newer lerd still loads as long as its `api_version` is one this lerd knows: unknown keys are ignored. An unknown value in a known key, such as a hook for an event this lerd doesn't have, refuses the plugin with a message naming it.

### Docs and screenshots

`docs` names a markdown file in the plugin, `DOCS.md` in the boilerplate, which the dashboard renders on the plugin's **Documentation** tab from the installed copy, so it reads without a network. It is for the person who installed the plugin: what it does, how to use each part and what to set up. The README stays the repository's page, free to say anything else. `screenshots` lists images in the plugin, png, jpg, gif or webp, shown on its card. `icon` is a single-colour SVG drawn on the plugin's card, in the theme's colour like lerd's own icons; a plugin without one shows its rail page's icon, or a puzzle piece.

Only the plugin's `ui/` folder, its `icon` and the files listed under `screenshots` are served over HTTP, so an image in the docs shows when it is one of those, and a relative link to another file in the plugin is shown as plain text. Raw HTML in the docs is dropped. A `docs` file that is missing or not markdown, or a screenshot that is missing or not an image, refuses the plugin with a message naming it.

### Which lerd a plugin runs on

`lerd` names the oldest release the plugin needs, compared on major and minor. Give it a lower bound only, never an upper one: every later lerd keeps loading the plugin, so it never needs a new version just because lerd shipped one. A lerd older than the bound refuses to install or load it and says which release it needs, and the Browse tab shows the requirement in place of the Install button. An approved update that needs a newer lerd than yours is not offered until you update lerd. A beta counts as the release it leads to, so 1.38.0-beta.1 installs a plugin that needs `>=1.38`, and a lerd built from source past its last tag installs any plugin, since it already holds the next release.

A change that would break existing plugins raises `api_version` instead, which is the one thing that can make a plugin stop loading on a newer lerd.

### Which platforms a plugin runs on

`platforms` lists where the plugin runs, `linux`, `macos` or both, and a plugin that leaves it out runs on both. Set it when a script depends on one of them, such as GNU `sed -i` or a tool only Linux has. On Windows lerd runs inside WSL, so plugins there run on `linux`. On a platform the plugin doesn't list, lerd refuses to install or load it and says where it runs, the Browse tab shows that in place of the Install button, and an update is not offered. Any value other than `linux` or `macos` is refused by name.

---

## Services and frameworks

A plugin can bring services and frameworks of its own, written exactly like the ones in the [service](https://github.com/lerd-env/services) and [framework](https://github.com/lerd-env/frameworks) stores, one file each:

```
hello/
  plugin.yaml
  services/queuebox.yaml      # name: queuebox
  services/queuebox.svg       # optional mark, drawn like a store service's
  frameworks/acme.yaml        # name: acme
```

A service shows up in the service picker beside lerd's own and is installed from there like any other; installing the plugin starts nothing. A framework is detected, listed by `lerd framework list` with the source `plugin`, and serves sites like a framework of your own. Each file's `name` must match its file name, and a framework comes as a single `<name>.yaml` with no per-version files. A service's mark sits beside its YAML as `<name>.svg`, a single-colour drawing that goes through the same cleanup as a store mark, so colours, scripts and links are dropped and the dashboard paints it in the service's brand colour.

A plugin that ships a service must say in its README where each one comes from: the image it runs and the project that publishes it, so whoever installs the plugin knows what they are pulling before they pull it. The catalog only approves plugins that do.

A plugin only adds names. One that ships a service or framework lerd already has, from itself, the store, your own definitions or another plugin, is refused at install with the names it clashes on. Should the store publish the same name later, the store's definition wins. A service installed from a plugin's definition is marked as that plugin's, as `[plugin <name>]` in `lerd service list` and "from plugin" on its dashboard card, and can still be removed on its own like any other. Removing the plugin takes its definitions away and stops and removes every service installed from them, so nothing it brought keeps running; each service's data is kept, the way `lerd service remove` keeps it, and goes with `lerd service remove <name> --purge` once the plugin is gone.

---

## Taking over a job from lerd

A plugin can declare itself in charge of a job lerd normally does, under `provides`. Lerd then hands that job to the plugin instead of doing it, and only one installed plugin can be in charge of a job: installing a second one is refused with the name of the first. A lerd that doesn't know a job refuses the plugin and names the job.

### worktree_database

Whenever a worktree gets a database of its own, from `lerd worktree add`, `lerd db:isolate`, the dashboard or an assistant, lerd runs the plugin's executable instead of creating and copying the database itself. It is meant for tools that branch a database copy-on-write, where lerd's own copy is a full dump and import.

The executable runs as `bin/db create` or `bin/db drop`, with the request as JSON on stdin and each field also as `LERD_<FIELD>`:

| Field | create | drop |
|---|---|---|
| `site`, `branch` | the site and the worktree's branch | same |
| `service` | the lerd service holding the parent's database, like `mysql` | same |
| `database` | the name lerd would have used | the database to drop |
| `parent_database` | the parent site's database | |
| `source` | `empty`, `main`, or the branch whose isolated database to copy | |
| `site_path`, `worktree_path` | the two checkouts | |

`create` prints a JSON object with the `database` it made and, when it serves that database somewhere other than the parent's service, the `host` to reach it on. Lerd writes both into the worktree's env file under the keys the framework declares, so env stays with the site, and records the plugin as the database's owner. Any other field in the answer is refused by name. Sharing the parent's database again, or removing the worktree, runs `drop` with the database `create` answered.

When `create` fails, the worktree keeps sharing the parent's database and the error carries what the plugin wrote to stderr. Lerd never falls back to a full copy on its own. When `drop` fails, the worktree stays on its own database and lerd keeps the record of it, so nothing is left behind unaccounted for. A database kept from a removed worktree is reconnected to only through the plugin that made it: with that plugin removed or no longer in charge, reusing it is refused and the record stays, rather than an empty database taking its place. Lerd's database tools, such as snapshots and the database shell, still work only on databases a lerd service holds.

### mail_notification

When Mailpit catches a mail, lerd runs the plugin's executable instead of sending its own `mail` [notification](notifications.md), so each mail is announced once. It is meant for a plugin that can say more than lerd does, such as which site sent the mail. The job needs lerd 2.1 and `notifications: true`, and lerd keeps announcing mail itself until the user allows the plugin's notifications, and again once they are switched off or the plugin is removed.

The executable runs as `bin/mail send`, with the request as JSON on stdin and each field also as `LERD_<FIELD>`:

| Field | send |
|---|---|
| `mail` | the mail's id, which `/api/v1/message/<id>` on Mailpit's web port answers for |

That port is the one published for container port 8025 under `mailpit`'s `secondary_ports` in `/api/services`. The plugin sends the notification itself, through `/api/notifications/plugin`, and lerd reads no answer. Mailpit reports at most one mail a second and skips the rest, so a plugin that must not miss one looks in Mailpit's list for newer mails once that second is over. Up to four runs go on at once; a mail that waits 30 seconds for one of them to end is not handed over. That, like a run that fails, is recorded as the plugin failing, and lerd does not announce that mail in its place.

## Adding a share tool

A plugin can add public tunnel services to `lerd share` and the dashboard's share menu, next to ngrok, Cloudflare Tunnel and the others lerd ships. Each tool is listed as `<plugin>:<name>`, so it never clashes with a built-in tool or another plugin's. It is used only when picked: from the menu, with `lerd share --tool relay:tunnel`, or as the default set with `lerd share:tool relay:tunnel`. Auto-detection never picks a plugin's tool.

```yaml
lerd: ">=2.0"
share_tools:
  - {name: tunnel, label: Relay, run: bin/share}
```

If the tool wraps a CLI users install separately, put `binary: relay-cli` on the share tool and optionally add `install_url: https://relay.example/download`. Lerd checks for the binary on the plugin's `PATH`. If it is missing, the Share menu keeps the tool visible but disabled and shows the install site's hostname when supplied. The CLI reports what to install. Use this instead of putting the binary in the plugin-wide `requires`, which would prevent the plugin from loading at all.

Lerd starts a local proxy in front of the site, as it does for its own tunnels, and runs the executable with `LERD_PORT` (the proxy's port on 127.0.0.1), `LERD_SITE` and `LERD_DOMAIN`. The executable stays in the foreground for as long as the tunnel lives and prints one line announcing the public URL:

```
{"lerd_url":"https://abc123.relay.example"}
```

A tool can declare settings the user fills in, from a cog beside it in the share menu or with `lerd share:option`. Each has a `key` (lowercase letters, digits and underscores), a `label`, an optional `description`, and a `type`: `text`, shown as it is stored, or `secret`, which is stored readable only by the user and never shown again, only replaced or cleared. The executable gets each stored value as `LERD_OPTION_<KEY>`. Removing the plugin deletes its stored values. A type lerd does not know refuses the plugin and names the type.

```yaml
share_tools:
  - name: tunnel
    label: Relay
    run: bin/share
    options:
      - {key: region, label: Region, type: text, description: Where the relay runs}
      - {key: token, label: Auth token, type: secret}
```

Every other line is the tool's own output. The key is `lerd_url` rather than `url` so a JSON log line from the tool is never taken for the announcement. A field beside `lerd_url` that lerd does not know is ignored, so the line can grow without an older lerd missing the URL. Lerd waits 45 seconds for it; if the executable exits first, the share fails with the last lines it printed. Stopping the share sends SIGTERM to the executable's whole process group, so a tool it started as a child stops with it. A tool that keeps its tunnels in a background service of its own should trap SIGTERM and remove the tunnel there. A lerd older than 2.0 ignores `share_tools`, so declare the release in `lerd:`.

---

## What a plugin's executable receives

Every surface runs the file the same way. Context arrives in environment variables, and anything structured arrives as JSON on stdin.

| Variable | Value |
|---|---|
| `LERD_PLUGIN_NAME` | The plugin's name |
| `LERD_PLUGIN_DIR` | The plugin's folder |
| `LERD_PLUGIN_DATA` | A writable folder of its own, kept when the plugin is removed or reinstalled |
| `LERD_SURFACE` | Who ran it: `cli`, `site_command`, `hook`, `mcp`, `api`, `schedule`, `share` or `process` |
| `LERD_BIN` | The lerd binary, for calling lerd commands |
| `LERD_API_URL`, `LERD_API_TOKEN` | Access to lerd's API, see below |
| `LERD_SITE`, `LERD_SITE_PATH`, `LERD_DOMAIN` | The site, when the surface has one |

Per surface:

- **CLI commands** get their arguments on argv and the terminal's stdin, stdout and exit code. Run inside a linked project, they also get the site.
- **Site commands** run in the site's directory with `LERD_BRANCH` set when a worktree is selected and `LERD_INSTANCE` when an [instance](../usage/instances.md) is, and stream their output to the dashboard's run modal like any other command.
- **MCP tools** get the tool's arguments as JSON on stdin; stdout is the result, and a non-zero exit is reported to the assistant as an error. A `site` argument hands over the site.
- **API endpoints** get the request body on stdin and `LERD_METHOD` and `LERD_QUERY`; a `site` query parameter hands over the site, and a `branch` beside it runs the call in that worktree's checkout with `LERD_BRANCH` set, answering 404 for a branch the site has no worktree of. An `instance` beside it sets `LERD_INSTANCE`, answering 404 for one the site does not declare. Every lerd command the plugin runs then follows that instance: `lerd db:shell` opens its database unless `--database` names another, and `lerd php`, `lerd shell` and the console boot the app as it. `LERD_SITE_PATH` stays the main folder and `LERD_DOMAIN` the site's own domain. lerd before 1.40 ignores `branch` and runs in the main folder, and lerd before 2.1 ignores `instance` and runs as the main. A zero exit answers 200 with stdout, served as JSON when it parses as JSON, and any other exit answers 500 with stderr.
- **Terminals**, endpoints with `pty: true`, run on a pseudo terminal with `TERM=xterm-256color`, in the same folder and with the same variables as any endpoint. What they print goes to the page and what the page types reaches their stdin. One the page has typed into keeps running when the page goes away, so leaving the tab or reloading the dashboard comes back to it; it ends when it exits, when the page closes it, or ten seconds after the last dashboard window closes. Ending hangs up on it and everything it started, as closing a terminal window does.
- **Hooks** get `LERD_EVENT` and the event's payload, both as JSON on stdin and as `LERD_<KEY>` variables.
- **Schedules** get `LERD_SCHEDULE`, the schedule's name, and nothing on stdin. Their output goes to `schedule.log` in the plugin's data folder.
- **Processes** get `LERD_PROCESS`, the process's name, run in the plugin's folder with nothing on stdin, and log where lerd's own units do.

### How long it may run

Every surface but the CLI stops an executable that runs past its limit, together with everything it started, and records it as a failure, so a stuck script never holds up the dashboard, an assistant or the operation that fired a hook. A CLI command has no limit, since it runs in your terminal where Ctrl-C is yours.

| Surface | Default | `timeout:` up to |
|---|---|---|
| Hooks | 30s | fixed |
| API endpoints | 30s | 10m |
| MCP tools | 2m | 10m |
| Site commands | 30m | 1h |
| Jobs under `provides` | 5m | fixed |
| Schedules | 5m | 10m |

A terminal has no limit either, since it runs until you close it, and a `timeout` on one refuses the plugin. Neither does a long-lived process, which runs until it is stopped.

`timeout` takes a duration like `90s` or `10m` on a single site command, MCP tool, API endpoint or schedule. A value past the ceiling refuses the plugin with a message naming it.

### Which language

Lerd runs the file itself, on this machine, so its first line picks the interpreter: `#!/bin/sh`, `#!/usr/bin/env python3` or `#!/usr/bin/env node`. PHP is the exception: lerd keeps PHP in its containers rather than on the machine, so a script whose first line names `php` is refused, with a message saying so.

Lerd reads that first line from every file the manifest runs, and adds anything else the scripts call that you list under `requires`, such as `jq` or `git`. Together they are the plugin's requirements, shown on its card in **Browse** and in the installed list. A plugin whose requirements this machine lacks is refused at install with the names it is missing, and one that loses a requirement later shows as broken with the same reason. Lerd's own bin folder is always on the path a plugin runs with, so a `node` lerd installed is found even when the dashboard's service started with a bare one.

---

## Events

| Event | Payload |
|---|---|
| `site.linked` | `site`, `site_path`, `domain` |
| `site.unlinked` | `site`, `site_path`, `domain` |
| `site.secured` | site keys, `secured` (`true` or `false`) |
| `site.php_changed` | site keys, `php_version` |
| `worktree.added` | site keys, `worktree` |
| `worktree.removed` | site keys, `worktree` |
| `service.started` | `service` |
| `service.stopped` | `service` |
| `lerd.started` | none |
| `lerd.stopped` | none |

Events fire once, from wherever the change was made: the CLI, the dashboard, the TUI or an AI assistant. Hooks run one after another once the operation has succeeded; a hook's output and failures go to `hooks.log` in its data folder and never fail the operation. A hook that runs longer than 30 seconds is stopped.

---

## Schedules

A schedule runs one of the plugin's executables every so often, for work no event marks, such as cleaning up after a pull request merges elsewhere. Lerd's dashboard service runs it, so a plugin never installs a cron job, systemd timer or launchd agent of its own. Schedules pause while lerd is stopped, like lerd's own scheduled workers, and stop with `lerd quit`.

Nothing runs until the user allows it. Installing or updating a plugin that declares schedules asks once, naming each schedule and how often it runs: in the terminal for `lerd plugin install` and `lerd plugin update`, and on the dashboard's Plugins page otherwise, including for one installed from a terminal that could not be asked. The answer covers the schedules it was given for: an update that keeps them keeps the answer, while one that adds a schedule or changes one's name, interval or executable is asked again, a refusal included, and none of the plugin's schedules run until it is answered. Removing the plugin forgets the answer. The plugin's card has a **Schedule** switch and lists each schedule with its interval, when it last ran and how that went, and `lerd plugin schedule <name>` shows the same with when each runs next, while `lerd plugin schedule <name> on` or `off` changes the answer. The answer is kept in lerd's own config, and a request carrying the plugin's token cannot give it.

Lerd checks once a minute. A schedule that never ran goes at the next check after it is allowed, then again once `every` has passed since it last started, and lerd remembers when that was across restarts, so restarting the dashboard does not run it again early. After a laptop sleeps through its time it runs once on waking, not once per missed interval. A run still going when the next one is due is left to finish rather than started twice. A failing run is recorded like any other plugin failure and shown with its error.

A plugin that wants the user to pick how often it runs declares the shortest interval it offers and skips the runs it does not need, reading its own setting from its data folder. Lerd ignores `schedules` before the release that added it, so a plugin that relies on them declares that release in `lerd:`.

## Long-lived processes

A plugin that needs something kept running, such as a server on the host, declares it under `processes` instead of installing a launchd agent, a systemd unit or a `brew services` entry of its own:

```yaml
lerd: ">=2.1"
processes:
  - {name: server, run: bin/server}
```

Nothing runs in the background until the user allows it. Installing or updating a plugin that declares processes asks once, naming each process and its executable, exactly like schedules: in the terminal for `lerd plugin install` and `lerd plugin update`, and on the dashboard's Plugins page otherwise. The answer covers the processes it was given for, so an update that adds one or changes one's name or executable is asked again, and removing the plugin forgets it. The plugin's card has a **Background processes** switch, and `lerd plugin process on <plugin>` or `off` changes the answer from the terminal; turning it off stops and removes every one of the plugin's processes, and reports any that would not stop. The answer is kept in lerd's own config, and a request carrying the plugin's token cannot give it.

Declaring one, or allowing it, starts nothing. The plugin starts and stops it through lerd, with `$LERD_BIN plugin process start <plugin> <process>` and `stop`, or with its token:

```bash
curl -fsS -X POST -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" "$LERD_API_URL/api/plugin-processes/server/start"
curl -fsS -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" "$LERD_API_URL/api/plugin-processes"
```

`POST /api/plugin-processes/<process>/start` and `/stop` answer `204`, and `GET /api/plugin-processes` answers `[{"name": "server", "state": "active"}]`, each process with `active`, `inactive` or `failed`. The plugin is always the one the token belongs to, so a plugin can only start its own processes; a start the user has not allowed answers `403` with how to allow it, a process it does not declare answers `404`, a call without a valid token `401`, and the API only answers on the lerd host.

Lerd runs each one as a unit named `lerd-plugin-<plugin>-<process>`: under `lerd-supervisor` on macOS, logging to `~/Library/Logs/lerd/`, and as a systemd user unit on Linux, logging to the journal. It is restarted when it fails, and an exit with 0 is taken as the process ending on purpose, so it stays down. It stops with `lerd stop` and comes back with `lerd start`, and at login while autostart is on, until the plugin stops it. The unit runs the plugin's executable through lerd, which reads the manifest again on every start, so the next start after an update runs the new code, and a plugin that no longer declares the process, was removed, was revoked or is no longer allowed starts nothing. Removing the plugin, or a catalog fetch that revokes it, stops and removes all of its processes; a process that fails to stop keeps its unit, and the removal reports the error, so nothing keeps running out of sight. After `lerd quit` a removal needs no running lerd, while one caught by a restart of `lerd-supervisor` asks to be tried again a moment later. `lerd status` lists the started ones with their state under **Plugin processes**, `lerd plugin process status <plugin>` shows each one's state, the dashboard's **Workers** card lists the started ones under **Plugins** as `<plugin>/<process>`, a failed one marked down, and the plugin's card lists them on its **Features** tab.

### Processes that run for a site

A process that serves one site at a time, such as a tunnel or a watcher for a project, declares `site: true` and becomes a worker the plugin brings to every site. Each site's **Workers** card lists it beside the site's own workers as `<plugin>/<process>`, with a switch to start and stop it and a shortcut to its log, while the plugin is allowed to run in the background. The plugin can start and stop it per site too, `$LERD_BIN plugin process start <plugin> <process> --site <site>` or `POST /api/plugin-processes/<process>/start?site=<site>`, and lerd runs one unit per site, named `lerd-plugin-<plugin>-<process>_<site>`. The process gets the site the way a site command does, in `LERD_SITE`, `LERD_SITE_PATH` and `LERD_DOMAIN`. A site process started without a site, a process that belongs to no site given one, an unknown or paused site, or a site whose name holds anything but letters, digits, `-` and `_` is refused, `400` on the API, and `GET /api/plugin-processes` lists a site process once per site it runs for, with `site` beside its name.

The unit follows its site the way the site's workers do. When idle suspend puts the site to sleep, it stops with the workers and comes back on the site's next request; pausing the site stops it and unpausing brings it back; unlinking the site stops and removes it. While the site sleeps or is paused its unit is gone, so neither `lerd start` nor login starts it. The same allowance covers every site the plugin runs it for, and turning it off, removing the plugin or a revocation stops them all. Turning a process into a site process, or back, is asked again, and an update doing it stops the units started the other way. A stop, from the card, the CLI or the API, holds while the site sleeps or is paused, so the wake or the unpause leaves it stopped. The dashboard's **Workers** card and `lerd status` show a running one as `<plugin>/<process>@<site>`. A site process runs for the site's main folder, not for its worktrees. A lerd older than 2.1 ignores `site` and would run the process once for no site, so declare `lerd: ">=2.1"`.

### Sleeping with the sites

A process that belongs to no site sleeps the way a service nobody uses does. With idle suspend on and **Services** turned on with it (`lerd idle services on`), it stops once every site and worktree has been idle past the timeout, its unit gone so neither `lerd start` nor login brings it back, and it starts again on the next request to any site. A pinned site keeps it awake, and turning idle suspend off wakes it. A stop while it sleeps holds, and one the plugin no longer declares, or the user no longer allows, stays down.

A process gets its context in the same variables as every other surface, never from the manifest: settings belong in the plugin's data folder, and a site's environment stays in the site's `.env`. Process names are lowercase letters and digits, so every unit name maps back to one plugin; anything else refuses the plugin with a message naming it. A lerd that does not know `processes` ignores the key and answers `404` on the API, so declare the release that added it in `lerd:`.

## Calling lerd from a plugin

Every plugin process gets `LERD_API_URL` and `LERD_API_TOKEN`, and may call the same API the dashboard uses by sending the token in the `X-Lerd-Plugin-Token` header:

```bash
curl -fsS -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" "$LERD_API_URL/api/sites"
```

The token is the plugin's own: lerd derives it from the plugin's name and a secret only your user can read, so a call can be traced to the plugin that made it. For anything else, `$LERD_BIN` runs lerd's CLI.

`/api/services` gives each service's `label`, the name the dashboard shows when its definition sets one (capitalize the `name` when it is absent), and its `domain` when lerd serves it on one, so a plugin listing services needs neither the dashboard's naming rules nor lerd's config files.

`/api/sites` gives each site's `has_database` and `databases`, the server databases it points at as `{service, database}` pairs, read the way lerd's own database commands read them: the `db:` block of `.lerd.yaml` first, which gives none when it names only a service, then the framework's env file and any connection string aimed at a lerd engine. A site on SQLite has `has_database` and no `databases`. Pass a pair to `lerd db:shell --service=<service> --database=<database>` to open it.

### Backing up a service's data

A plugin that backs up or restores what a service holds goes through the same export and import the dashboard uses, so the service's definition decides the format and the commands run inside its own container. The plugin only ever names a service and one of its entities, never a path inside it. Today that covers the databases on MySQL, MariaDB, PostgreSQL and the other database engines, and the buckets on RustFS. A cache or a search index has none, since a site rebuilds those from its database.

```bash
H="X-Lerd-Plugin-Token: $LERD_API_TOKEN"
# An import answers 200 even when it fails, so read "ok" and any "errors" count.
loaded() { case $1 in *'"ok":true'*) case $1 in *'"errors"'*) ;; *) return 0 ;; esac ;; esac; echo "restore failed: $1" >&2; exit 1; }
# A bucket out to the plugin's data folder, then back into a new bucket.
curl -fsS -H "$H" -o "$LERD_PLUGIN_DATA/media.tar.gz" "$LERD_API_URL/api/entities/rustfs/buckets/export?name=media"
loaded "$(curl -fsS -H "$H" -F name=media-restored -F file=@"$LERD_PLUGIN_DATA/media.tar.gz" "$LERD_API_URL/api/entities/rustfs/buckets/import")"
# A database, the same way.
curl -fsS -H "$H" -o "$LERD_PLUGIN_DATA/shop.sql" "$LERD_API_URL/api/databases/mysql/export?database=shop"
loaded "$(curl -fsS -H "$H" -F database=shop -F file=@"$LERD_PLUGIN_DATA/shop.sql" "$LERD_API_URL/api/databases/mysql/import")"
```

An import answers `{"ok": true}` once it loaded, and `{"ok": false, "error": "..."}` with the reason when it did not, both with `200`. A database load the engine only partly accepted still answers `ok`, with an `errors` count and the statements it refused under `issues`, so a plugin treats that as a failed restore too.

`GET /api/entities/<service>` lists what a service holds and which actions it declares, and `/api/services` lists the services. `lerd db:export` and `lerd db:import` through `$LERD_BIN` do the same for a site's database.

An import loads into what is already there rather than refusing it, and lerd does not ask the user first, so the plugin does. Before it replaces anything, it asks on its own page and takes a snapshot the user can go back to, `lerd db:snapshot` for a database, the way the Sync plugin does before a pull. The catalog review expects both.

### Telling the user something

A hook runs where nobody watches, so a plugin that needs the user to act sends a notification instead. It says so in its manifest:

```yaml
notifications: true
```

and lerd asks the user whether to allow it when the plugin is installed, or when an update first adds the key: in the terminal for `lerd plugin install` and `lerd plugin update`, and in the dashboard's Plugins page otherwise, including for one installed from a terminal that could not be asked. The answer holds across updates and is forgotten when the plugin is removed. Each plugin that asks has its own switch on its card and under **Plugin messages** in the notification settings, and `lerd plugin notifications <name> on|off` sets it from the terminal, so a plugin that is too loud is silenced without the rest. The answer is kept in lerd's own config, and a request carrying the plugin's token cannot give it.

Once allowed, it sends with the same token:

```bash
curl -fsS -X POST -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" -H 'Content-Type: application/json' \
  -d '{"title":"Hosts file out of date","body":"myapp.test is missing from the hosts file.","tag":"hosts"}' \
  "$LERD_API_URL/api/notifications/plugin"
```

| Field | | |
| --- | --- | --- |
| `title` | required | At most 100 characters. Shown as `<plugin>: <title>`, so a message never passes for lerd's own |
| `body` | optional | At most 300 characters |
| `url` | optional | A dashboard link starting with `#`, such as `#sites/myapp`, opened when the notification is clicked |
| `tag` | optional | `a-z`, `0-9` and `-`, at most 64. In the browser and Web Push, a newer message with the same tag replaces the older one. The dashboard drops a repeat with the same tag within two seconds, and desktop notifications show each message. Without a tag, every message stands alone |

It is delivered like every other notification, to the dashboard, Web Push or the desktop, under its own **Plugin messages** category the user can switch off. The plugin is the one the token belongs to. lerd answers `204` once it is sent, or when notifications are off; `403` when the manifest does not declare `notifications` or the user has not allowed it; `400` for a field it does not know or a value out of bounds; `401` without a valid token; `429` past ten messages a minute from the same plugin. Older lerd answers `404`, so a plugin that relies on it declares the release that added it in `lerd:`.

---

## Dashboard pages and tabs

A rail page opens in the dashboard's panel, the same place service dashboards open, under its own rule on the rail below lerd's launchers; a site tab sits beside Overview, Logs and the rest, and receives `site`, `domain`, `branch` and `instance` as query parameters, `domain` being the one the picked worktree and instance answer on. The last two are empty on the main checkout and the main, and a page hands them on with every call, or it shows the main's data while an instance is picked. A tab shows on every site until hidden for one from the plugin icon in the site's header or with `lerd plugin tab <name> off` in the project. An Overview card is a section of its own on a site's Overview, below the services, and receives the same parameters. It is off on every site until switched on from the plugin icon in the site's header or with `lerd plugin card <name> on` in the project, and it grows to the height of its page, which the boilerplate's `ui/lerd.js` reports for it.

Plugin pages run in a sandboxed frame with no access to the dashboard, so a plugin page can never act with the dashboard's standing. It reaches its own API endpoints through the bridge in the boilerplate's `ui/lerd.js`:

```js
const text = await lerd.api('greet?site=' + encodeURIComponent(lerd.context.site));
await lerd.api('save', { method: 'POST', body: { key: 'value' } });
```

`lerd.api` only reaches `/api/plugins/<this plugin>/`.

### Showing a diff

A page that compares two versions of a file, such as a local copy and the server's, can open the dashboard's own diff on them instead of drawing one:

```js
lerd.diff({ path: 'wp-content/themes/shop/style.css', original: serverText, modified: localText, before: 'production', after: 'This site' });
```

`original` is drawn on the left and `modified` on the right, each up to 2 MB, and the file's extension picks the highlighting. A file that exists on one side only can be shown on its own, read only, with `lerd.view({ path, content, label: 'production' })`.

### Editing a file

`lerd.edit` opens a file in the dashboard's own editor, with Save and Cancel, and resolves with the saved text, or `null` when the user cancels. The page saves it through its own endpoint:

```js
try {
  const text = await lerd.edit({ path: '.lerd/scrub.sql', content: current, label: 'Runs after every pull' });
  if (text !== null) await lerd.api('scrub', { method: 'POST', body: { content: text } });
} catch {
  // An older lerd has no editor for plugin pages: offer a textarea instead.
}
```

The call rejects after a moment on a lerd that does not answer, so a page can fall back to its own editor. An older lerd ignores the call, so a page that relies on it should say which lerd it needs with `lerd:` in `plugin.yaml`.

### Opening a terminal

A page opens a terminal on one of its `pty: true` endpoints with `lerd.terminal`, sized in columns and rows, and gets a `MessagePort` to it. Post strings to type into it, `{type: 'resize', cols, rows}` when the page resizes, and `{type: 'close'}` to end it. Its output arrives as `ArrayBuffer`s, after `{type: 'session', id}` naming it, and `{type: 'close'}` once it has ended or the page let go of it:

```js
const port = await lerd.terminal('shell?site=' + encodeURIComponent(lerd.context.site), { cols: 80, rows: 24 });
port.onmessage = (e) => (e.data instanceof ArrayBuffer ? term.write(new Uint8Array(e.data)) : console.log('ended'));
term.onData((keys) => port.postMessage(keys));
```

The dashboard holds the connection for the page and lets go of it when the page goes away. To come back to a terminal, a page lists the site's terminals on an endpoint with a plain GET, `lerd.api('shell?site=...')`, which answers `[{id, started}]`, and opens one again with `session=<id>` in the path, which replays its last 256 KB of output first. Lerd draws nothing itself, so the page brings its own terminal, such as [xterm.js](https://xtermjs.org) shipped in its `ui/` folder. The call rejects after a moment on an older lerd, which serves the endpoint as a plain one, so a plugin with a terminal declares the release that added them in `lerd:`.

A terminal runs anything as you, so lerd treats it as `loopback_only` whatever the manifest says: a dashboard on the LAN reaches it only once `lerd remote-control full-access on` is set, and a site's page script never does. A terminal endpoint takes GET alone.

### Taking the whole page

A page that wants more room, such as a terminal, can cover the whole dashboard with `await lerd.maximize(true)` and go back to its place with `lerd.maximize(false)`; each resolves with whether the page is now maximized. The dashboard puts the page back whenever it is replaced, and leaves Escape to the page, so the page draws its own button to restore it. The call rejects after a moment on an older lerd, so a page can hide that button there.

### Saving a file to the user's disk

A plugin keeps what it makes, such as a backup archive, in its own data folder. A page lets the user save a copy anywhere, a USB drive or a Windows folder under WSL included, with `lerd.download`, naming the file relative to that folder:

```js
try {
  await lerd.download('archives/shop-2026-12-22.tar.zst');
} catch (err) {
  showError(err.message); // no such file, or a path outside the data folder
}
```

The dashboard checks the file, then hands it to the browser as a normal download, so the browser's save dialog decides where it lands and the plugin never learns the path. The file streams from disk however large it is. Only a regular file inside the plugin's own data folder is served: a path that climbs out of it, a symlink pointing outside it, or a folder is refused, so pack a folder into one archive first. Like a database export, it is served only on the lerd host itself unless `lerd remote-control full-access on` is set. The promise resolves once the download has started. The call rejects after a moment on an older lerd, so a plugin that relies on it declares the release that added it in `lerd:`.

### Linking to a site tab

A link can open a site tab, and one thing inside it: `#sites/<domain>/plugin:<name>/<id>` shows the tab on that site, or on a worktree or an instance when the domain is its own, and hands the page `<id>` as `open`, `lerd.context.open` in the boilerplate's `ui/lerd.js`. Escape an id that is not plain letters and digits with `encodeURIComponent`; the page gets it unescaped. Use it as the `url` of a notification about one item, and let the page open that item when it loads. Lerd before 2.1 opens the tab and drops the id.

### Speaking the user's language

A page also receives the dashboard's language as `lang`, like `en`, `ro` or `zh-TW`: `lerd.context.lang` in the boilerplate's `ui/lerd.js`, and the page's `<html lang>` when it sets none of its own. A plugin that ships translations picks its strings by it, falling back to English. Switching the dashboard's language reloads the dashboard, and the page with it.

### Looking like lerd

Every plugin page the dashboard serves starts with lerd's own look, in the dashboard's light or dark mode and its theme's accent, following the user as they switch. Plain elements already match: a `<button>` is lerd's 28px control, `<input>`, `<select>` and `<textarea>` are its fields, a `<table>` has its uppercase headers and row lines, and checkboxes take the accent. Mark the main button `class="primary"` and a destructive one `class="danger"`.

For the rest, use the dashboard's own pieces:

| Class | What it draws |
|---|---|
| `lerd-label` | The small uppercase heading above a block |
| `lerd-section` | A block with the dashboard's spacing below it |
| `lerd-card` | A bordered card; add `flush` for one holding a table or rows |
| `lerd-row` | A row in a flush card, with a line between rows |
| `lerd-toolbar` | A row of buttons; a `spacer` inside pushes what follows to the right |
| `lerd-tabs` | Underlined tabs; mark the open one `aria-selected="true"` |
| `lerd-pill` | A method, status or count; `ok`, `warn`, `bad` or `accent` colour it |
| `lerd-empty` | A centred empty state, its title in a `<strong>` |
| `lerd-muted`, `lerd-mono` | Secondary text, and code-styled text |
| `clickable`, `selected` on a `<tr>` | A table row that opens something, and the one that is open |
| `<dialog>` | A dialog like the dashboard's, opened with `showModal()`, its buttons in a `lerd-toolbar` |

Every rule has no weight, so any CSS the page writes wins over it; keep the page's own CSS to layout. The colours are custom properties too: `--lerd-accent`, `--lerd-on-accent`, `--lerd-text`, `--lerd-text-muted`, `--lerd-card`, `--lerd-line`, `--lerd-ok`, `--lerd-warn` and `--lerd-bad`, and the root has the `dark` class in dark mode. Plugins in the catalog are asked to build their pages from these, so every plugin looks like part of lerd.
---

## Scripts on site pages

A plugin's `page_script` runs on a site's own pages, for a toolbar, a debug bar or anything else that belongs on the page rather than in the dashboard. It is off everywhere until switched on for a site, from the plugin icon in the site's header or with `lerd plugin page <name> on` in the project. lerd adds it before `</head>` through nginx, the same way it adds browser logs.

The script runs in the site's origin, so it reaches its plugin's endpoints with a plain same-origin fetch under `/_lerd/plugins/<name>/api/`:

```js
const res = await fetch('/_lerd/plugins/hello/api/greet');
```

Those calls hand the endpoint the site, and when the page is a worktree's they run in that worktree's checkout with `LERD_BRANCH` set, and an instance's page sets `LERD_INSTANCE`. They are only answered for a site the plugin is switched on for, only from that site's own pages, and never for a `loopback_only` endpoint, since a phone on the LAN may be the one showing the page. The script shares the page with the app, so draw inside a shadow root as the boilerplate's `ui/page.js` does.

---

## Access and security

A plugin runs as you, with everything you can do, so install only plugins you trust; lerd and its maintainers are not responsible for what one does. Its API endpoints sit behind the same rules as lerd's own: open on the lerd host, closed to the LAN unless [remote control](../reference/commands.md#full-lan-exposure-dns-based) is on and the browser has signed in, and an endpoint marked `loopback_only` stays closed to remote dashboards until `lerd remote-control full-access on`. Only the plugin's `ui/` folder, its icon and its listed screenshots are served over HTTP, and a link among them that leads elsewhere is not followed.

---

## When a plugin fails

Lerd records each plugin's failures, whichever surface they came from: a hook, a command, a site command, an API endpoint, an MCP tool or a job it is in charge of. The last 50 stay in the plugin's own log file, `plugin-failures/<name>.log` in lerd's data folder. Its card on the **Plugins** page shows an amber dot after a failure, and its **Logs** tab lists them in full, newest first. For a plugin installed from the catalog, each one has a **Report to the author** link that opens a new issue on its repository, filled in with the plugin's commit, your lerd version and the error. A failing `lerd <plugin>:<command>` prints the same link in the terminal. A site command you stop by closing its run modal is not a failure, since lerd stopped it rather than the plugin.

A failure you were not watching, such as a hook the watcher ran, also raises a **Plugin failures** notification, which can be switched off in the notification settings like any other. The same failure again within the hour stays quiet. Reports go to the plugin's author rather than to lerd, since only they can fix their plugin; the issue says where to send it on if lerd turns out to be at fault.

### When a non-zero exit is the answer

A command that wraps a tool often ends the way the tool did, and for many tools a non-zero exit is an answer rather than a fault: `cargo check` exits 101 when the code does not compile, a test runner exits 1 when a test fails, a linter when it finds something. List those codes under `expected_exits` on the command or site command, and lerd passes them on as usual, to your terminal or the run modal, without recording a failure of the plugin or offering a report. Any other non-zero exit, such as the script crashing or the tool missing, is still recorded. Codes run from 1 to 255; anything else refuses the plugin with a message naming it. An older lerd ignores the key and records those exits as failures, as it always did.

MCP tools and API endpoints have no such list, since their exit code is part of the answer's format: a tool or endpoint that has found something to report exits 0 and says so in what it prints.

---

## When lerd can't do it yet

If your plugin needs an event lerd does not fire or a job it cannot hand over yet, [open an issue](https://github.com/lerd-env/lerd/issues) describing the plugin and what it needs, or add it yourself following [Extending the Plugin System](../contributing/plugins.md). Don't work around the gap by editing lerd's configuration files or reaching into its containers: a plugin that does is not approved for the catalog, and the next lerd release can break it. To run something in a service your plugin ships, call `lerd service exec <service> -- <command...>` rather than `podman exec`: it reaches the container wherever lerd runs it, the Podman Machine on macOS included, passes the output through and exits with the command's code, and refuses a service that is not running.
