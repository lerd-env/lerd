# Building a lerd plugin

Read this before writing a plugin for the user. A plugin adds behaviour to lerd on this machine: CLI commands, site commands, hooks on lerd's events, MCP tools, API endpoints, a dashboard page, a tab on every site, a card on a site's Overview, a script on a site's own pages, and services or frameworks of its own.

## Plugin or store

A new framework, a new framework version, or a service everyone could use belongs in lerd's stores, as YAML, not in a plugin: point the user at the lerd-env/frameworks and lerd-env/services repositories. A plugin is for behaviour that is code, or that only this user wants.

## Workflow

1. Pick the surfaces the request needs, and only those.
2. `plugin` `new` with a name (lowercase letters, digits, dashes). It writes a working boilerplate that uses every surface into `~/.local/share/lerd/plugins/<name>/` and returns the path.
3. Edit the files there in place. Delete every surface from `plugin.yaml`, and the files behind it, that the request does not need. lerd reads plugins on every call, so a change applies at once; the dashboard needs a reload to show a new page or tab.
4. `plugin` `list` after each edit. A plugin that does not load is listed with the reason, and nothing else of it runs.
5. Drive every surface you kept, as the user would, before saying it works (see Verifying below).

Building the plugin somewhere else, such as a repository the user will publish? Then `plugin` `install` with that folder's path copies it in. The installed copy does not follow the folder and an install never replaces one, so after a change run `lerd plugin remove <name>`, which keeps the plugin's data, and install again; or make the change in the installed folder too.

## plugin.yaml

Only `api_version` and `name` are required; `name` must match the folder. Paths are relative to the plugin folder and may not leave it. Every `run` is an executable file (chmod +x) whose first line names its interpreter.

```yaml
api_version: 1
name: notes
lerd: ">=1.38"              # oldest lerd it needs, a lower bound only; `new` fills it in
platforms: [linux, macos]   # omit for both; WSL counts as linux
version: 0.1.0
description: One line, shown in the dashboard and the catalog
docs: DOCS.md               # instructions shown on the plugin's Documentation tab, offline
icon: icon.svg              # single-colour SVG on its card; a rail page's icon stands in when omitted
screenshots: [docs/tab.png] # shown on its card in the dashboard; png, jpg, gif or webp

commands:                   # lerd notes:add
  - {name: add, usage: Add a note to this site, run: bin/add}
site_commands:              # a site's Commands menu
  - {name: export, label: Export notes, description: Write notes.md, run: bin/export, confirm: false}
hooks:                      # event -> executable
  site.linked: bin/on-event
mcp:
  skill: SKILL.md           # written beside lerd's own skill by lerd mcp:inject
  tools:                    # exposed as notes_add
    - name: add
      description: Add a note to a lerd site
      input_schema: {type: object, required: [site, text], properties: {site: {type: string}, text: {type: string}}}
      run: bin/add
api:                        # /api/plugins/notes/list
  - {path: list, methods: [GET], run: bin/list}
  - {path: wipe, methods: [POST], run: bin/wipe, loopback_only: true}
schedules:                  # runs on its own once the user allows it
  - {name: tidy, every: 1h, run: bin/tidy}
processes:                  # kept running once the user allows it and it is started; names are lowercase letters and digits
  - {name: server, run: bin/server}
requires: [jq]              # commands the scripts call beyond their interpreters
ui:                         # only ui/ is served
  page: {title: Notes, icon: ui/icon.svg, entry: ui/index.html}
  site_tab: {title: Notes, entry: ui/site.html}   # add when: to show it only where it applies, see below
  overview_card: {title: Notes, entry: ui/card.html}
  page_script: ui/page.js
```

A share tool, `share_tools: [{name: tunnel, label: Relay, run: bin/share}]`, adds a tunnel service to `lerd share` and the share menu as `<plugin>:<name>`. Its executable gets `LERD_PORT`, `LERD_SITE` and `LERD_DOMAIN`, stays in the foreground while the tunnel lives, prints `{"lerd_url":"https://..."}` on a line of its own, and is stopped with SIGTERM to its process group. A tool's `options: [{key: token, label: Auth token, type: secret, description: ...}]` (types `text` and `secret`) are filled in from a cog in the share menu or `lerd share:option`, and reach the executable as `LERD_OPTION_<KEY>`. Declare `lerd: ">=2.0"` with it. For a CLI installed separately, declare `binary: relay-cli` on the tool with an optional `install_url`. A missing binary disables the tool in the menu without stopping the plugin from loading; don't also put it in `requires`.

Events: `site.linked`, `site.unlinked`, `site.secured`, `site.php_changed`, `worktree.added`, `worktree.removed`, `service.started`, `service.stopped`, `lerd.started`, `lerd.stopped`. Any other name refuses the plugin.

A command or site command that ends the way a tool did can list the exits that are the tool's answer, such as `expected_exits: [101]` for `cargo check` finding code that does not compile. They reach the user as usual but are not recorded as the plugin failing; any other non-zero exit still is.

A site tab's `when` limits it to the sites it applies to: `database`, `framework:<name>` with `*` as a wildcard, and `framework:<name>@<major>` with `@12`, `@>=11`, `@<=12`, `@>10` or `@<13`, joined by `and`, `or`, `not` and parentheses, as in `when: database and framework:laravel@>=11`. The name is the framework definition's, as `lerd framework list` shows it with its versions, and a worktree is judged on its own checkout. lerd 1.39 knows only `database`, so a plugin using more declares the release that added it in `lerd:`. Never start the value with `!`, which YAML reads as a tag.

Time limits: hooks and API 30s, MCP tools 2m, schedules 5m, site commands 30m, CLI none. `timeout:` raises one entry up to 10m (API, MCP, schedules) or 1h (site commands).

For work no event marks, declare `schedules` rather than installing a cron job, systemd timer or launchd agent, which a plugin must never write. `every` is at least `1m`. lerd's dashboard service runs each one with `LERD_SCHEDULE` set, but only after the user allows the plugin to run on a schedule, which lerd asks at install and again whenever an update adds a schedule or changes one's interval or executable; `lerd plugin schedule <name>` shows when each last ran. To let the user pick how often, declare the shortest interval you offer and skip the runs you do not need, reading the setting from the data folder.

For a server that must keep running, declare it under `processes` rather than writing a launchd agent, a systemd unit or a `brew services` entry, which a plugin must never do. Nothing runs until the user allows the plugin to run in the background, which lerd asks at install and again whenever an update adds a process or changes one's executable; until then, or after `lerd plugin process off <plugin>`, a start fails (`403` on the API) saying how to allow it, so tell the user rather than retrying. Once allowed, the plugin runs `$LERD_BIN plugin process start <plugin> <process>` (or `stop`), or POSTs to `$LERD_API_URL/api/plugin-processes/<process>/start` or `/stop` with its token; `GET /api/plugin-processes` and `lerd plugin process status <plugin>` give each one's state. lerd runs it as the unit `lerd-plugin-<plugin>-<process>` under its own supervisor, restarts it when it fails, stops it with `lerd stop`, brings it back with `lerd start`, and stops it for good when the plugin is removed or revoked. It runs in the plugin folder with `LERD_PROCESS` set; keep its settings in the data folder, since the manifest declares no env. A process that serves one site at a time declares `site: true`; the plugin then passes `--site <site>` to start and stop (`?site=<site>` on the API), lerd runs one unit per site, `lerd-plugin-<plugin>-<process>_<site>`, with `LERD_SITE`, `LERD_SITE_PATH` and `LERD_DOMAIN` set, and stops it when the site goes idle, is paused or unlinked, bringing it back on wake or unpause. Each site's Workers card lists it with a start/stop switch, so the user can run it for a site without the plugin. A process without `site` sleeps once every site is idle while the user lets services sleep, and wakes on the next request. Don't stop and start either yourself around those; declare `lerd: ">=2.1"`.

## What an executable gets

| | |
|---|---|
| `LERD_SURFACE` | `cli`, `site_command`, `hook`, `mcp`, `api`, `schedule` or `process` |
| `LERD_PLUGIN_NAME`, `LERD_PLUGIN_DIR` | the plugin and its folder |
| `LERD_PLUGIN_DATA` | its writable folder, kept across reinstalls; write nowhere else |
| `LERD_SITE`, `LERD_SITE_PATH`, `LERD_DOMAIN`, `LERD_BRANCH`, `LERD_INSTANCE` | the site, when the surface has one, and the worktree and instance picked on it, both empty for the main |
| `LERD_BIN` | the lerd binary, for `$LERD_BIN php artisan ...` and every other lerd command |
| `LERD_API_URL`, `LERD_API_TOKEN` | lerd's own API; send the token as `X-Lerd-Plugin-Token` |

To back up or restore a service's data, use the export and import lerd already has, never the service's files: `GET /api/entities/<service>/<kind>/export?name=` and `POST .../import` (multipart `name`, `file`) for a bucket, `GET /api/databases/<service>/export?database=` and `POST .../import` (multipart `database`, `file`) for a database. An import loads into what exists without asking, so ask on the plugin's own page first and take a `lerd db:snapshot` before replacing a database.

- CLI commands: argv, the terminal, the exit code. Run inside a linked project they get the site.
- Site commands: run in the site's folder (a worktree's when one is picked), output streams to the dashboard.
- MCP tools: the arguments as JSON on stdin; stdout is the answer, a non-zero exit is an error. A `site` argument hands over the site.
- API endpoints: the body on stdin, `LERD_METHOD`, `LERD_QUERY`; a `site` query parameter hands over the site, and a `branch` beside it (send `lerd.context.branch` from a site tab or card) runs the call in that worktree's checkout with `LERD_BRANCH` set, 404 for an unknown one; `LERD_SITE_PATH` stays the main folder. Before lerd 1.40 `branch` is ignored. A site can run as several instances, each with its own database, domain and mail: send `lerd.context.instance` as `instance` the same way and `LERD_INSTANCE` is set, 404 for an unknown one, so every `$LERD_BIN` command acts on that instance (`db:shell` opens its database unless `--database` is passed). Before lerd 2.1 `instance` is ignored. Exit 0 answers 200 with stdout (as JSON when it parses), anything else 500 with stderr.
- Hooks: `LERD_EVENT` and the payload, as JSON on stdin and as `LERD_<KEY>`. Output goes to `hooks.log` in the data folder and never fails the operation.

`curl -fsS -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" "$LERD_API_URL/api/sites"` lists the sites, each with its `worktrees`, its `instances` as `{name, domain, domains, database}` (`domains` only when there are several, and a worktree serves one on `<branch>.<domain>`), `has_database` and its `databases` as `{service, database}` pairs to pass to `lerd db:shell --service= --database=`; `/api/services`, `/api/status`, `/api/stats`, `/api/stats/history` and `/api/disk` are the dashboard's own data.

To tell the user something, such as a command to run, declare `notifications: true` in plugin.yaml, then POST `{"title": "...", "body": "...", "url": "#sites/<site>", "tag": "..."}` to `$LERD_API_URL/api/notifications/plugin` with the token: only `title` is required (100 characters, `body` 300), `url` must start with `#` (`#sites/<domain>/plugin:<name>` opens your site tab, on a worktree or an instance when the domain is its own, and `/<id>` after it, escaped with `encodeURIComponent`, reaches the page unescaped as `lerd.context.open`, from lerd 2.1), a repeated `tag` replaces the earlier browser notification (desktop notifications show each), unknown fields are refused, and each plugin gets ten a minute. It reaches the user as a notification titled with the plugin's name, and only once they allowed it: lerd asks them at install, or at the update that adds the key, and answers `403` until then or after they switch it off, so treat a `403` as the user's choice and fall back to stderr. Never use it to report progress, and fall back to stderr when it fails, since older lerd answers 404.

To announce caught mail instead of lerd, declare `lerd: ">=2.1"`, `notifications: true` and `provides: {mail_notification: bin/mail}`. Lerd runs `bin/mail send` with `LERD_MAIL`, the id to look up in Mailpit's API (its port is on `/api/services`), and keeps announcing mail itself until the user allows the plugin's notifications. Mailpit reports one mail a second at most and skips the rest.

## Rules

- Scripts only run on the machine, never in a container: shell, Python, Node, anything but PHP, which lerd refuses. PHP code runs through `$LERD_BIN php ...` in the site's folder.
- Write portable shell when `platforms` lists macos: no `sed -i`, `tac`, `\|` in sed, `readlink -f` or `date -d`.
- Mark `loopback_only: true` on every endpoint that runs code, changes files or restarts anything, so a dashboard on the LAN never reaches it.
- A page gets the dashboard's language as `lerd.context.lang` (`en`, `ro`, `zh-TW`...). English is enough; a plugin that adds translations picks its strings by it and falls back to English.
- Pages run in a sandboxed frame. Load the boilerplate's `ui/lerd.js` and call `lerd.api('<path>', {method, body})`; it reaches only this plugin's endpoints and resolves with the response text. A site tab or Overview card reads the site from `lerd.context.site`, and `domain`, `branch` and `instance` beside it. `lerd.diff({path, original, modified, before, after})` opens the dashboard's own diff on two versions of a file, for a page that compares them, and `lerd.view({path, content, label})` shows one file read only; older lerd ignores both. `await lerd.edit({path, content, label})` opens a file in the dashboard's editor and resolves with the saved text, or null on cancel; it rejects on a lerd without the editor, so offer a plain textarea then. For a terminal, give an endpoint `pty: true` (GET only, no timeout, always host only) and open it with `await lerd.terminal('<path>?site=...', {cols, rows})`, which resolves with a MessagePort: post strings to type, `{type: 'resize', cols, rows}` and `{type: 'close'}`; output arrives as ArrayBuffers after `{type: 'session', id}`, then `{type: 'close'}`. One the user typed into outlives the page while a dashboard is open: a plain GET on the endpoint lists the site's `[{id, started}]`, and `session=<id>` in the path reopens one with its output replayed. Ship your own terminal widget, such as xterm.js, in `ui/`. `await lerd.maximize(true|false)` lets a page cover the whole dashboard and back, resolving with its state; it rejects on an older lerd, and only the page's own button restores it. `await lerd.download('<path>')` saves a regular file from the plugin's data folder, path relative to it, through the browser's download, so the user picks where it goes; it rejects for a path outside the folder, a folder, or on an older lerd.
- An Overview card is a short summary, not a page: it grows to its content up to 800px, so keep it to a row or two and leave the detail to a site tab. It shows only on sites where the user ran `lerd plugin card <name> on` or switched it on in the site's header.
- Treat every value from the API, a site or a file as untrusted in a page: set `textContent`, or escape it before it goes into `innerHTML`.
- A page script shares the site's page with the app: draw inside a closed shadow root, as the boilerplate's `ui/page.js` does, and fetch only `/_lerd/plugins/<name>/api/...`. It is off until the user runs `lerd plugin page <name> on` in the project.
- Pages get lerd's look on their own, and must keep it: plain `<button>`, `<input>`, `<table>` and checkboxes already match the dashboard and its theme. Build the rest from lerd's classes: `lerd-label` for a section heading, `lerd-card` (`flush` for a table or rows) with `lerd-row` rows, `lerd-toolbar`, `lerd-tabs` with `aria-selected="true"`, `lerd-pill` (`ok`, `warn`, `bad`, `accent`), `lerd-empty`, `lerd-muted` and `lerd-mono`; `class="primary"` on the main button. Ask before anything destructive with a `<dialog>` opened by `showModal()`, its buttons in a `lerd-toolbar`, which looks like lerd's own dialogs, rather than `confirm()`. Write CSS for layout only, never colours, borders or fonts of your own. Ship a single-colour SVG icon, since the rail draws it as a mask.
- A service goes in `services/<name>.yaml`, written like a lerd-services preset, with the image pinned to a version and its source named in the plugin's README. A framework goes in `frameworks/<name>.yaml`. Names lerd already has are refused. To run a command in it, use `$LERD_BIN service exec <name> -- <command...>`, never `podman exec`: it works the same on macOS, where the container is in the Podman Machine, and exits with the command's code.
- `dump()` from PHP goes to the dashboard's Dumps tab while lerd's debug bridge is on, so print with `echo` or `print_r` where the output is the answer.

## Verifying

- CLI: `lerd <name>:<command>` in a project and outside one.
- MCP tools: call them; lerd lists them as `<name>_<tool>` once the plugin loads, though the client may need its tool list refreshed.
- API: `curl -fsS http://127.0.0.1:7073/api/plugins/<name>/<path>?site=<site>`.
- Hooks: cause the event (`lerd service start <svc>`, `lerd link`) and read `hooks.log` in the data folder.
- Schedules: `lerd plugin schedule <name> on`, wait for the next minute, then read `schedule.log` in the data folder and `lerd plugin schedule <name>`.
- Processes: `lerd plugin process on <name>`, `lerd plugin process start <name> <process>`, then `lerd plugin process status <name>` shows it active and `lerd status` lists it; read its output in `~/Library/Logs/lerd/lerd-plugin-<name>-<process>.log` on macOS or with `journalctl --user -u lerd-plugin-<name>-<process>` on Linux, and stop it again. A site process takes `--site <site>` and its unit ends in `_<site>`.
- Pages, tabs and cards: open the dashboard and check the frame shows real data with no console errors; for a card, `lerd plugin card <name> on` in the project first; for a page script, `lerd plugin page <name> on` and load the site.
- Failures from any surface show on the plugin's card on the dashboard's Plugins page and in `plugin` `list`.

## Docs and screenshots

Write `DOCS.md` for the person who just installed the plugin: what it does, every command and tab, and anything to set up. It is the plugin's Documentation tab in the dashboard and works offline, so do not leave the boilerplate's text in it. Keep it apart from the README, which is the repository's page. Relative images in it show only when they are screenshots or under `ui/`, since those are the only plugin files lerd serves, and relative links to other files are shown as plain text. When the plugin adds a page, tab, card or page script, take a screenshot of it, list it under `screenshots`, and check it shows on the plugin's card.

## Sharing it

To list a plugin on plugins.lerd.sh, it goes in its own public repository and is submitted to lerd-env/plugins under the terms in its SUBMITTING.md: scripts a reviewer can read, no compiled binaries, pinned images, and screenshots when it adds UI.
