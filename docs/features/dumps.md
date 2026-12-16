---
title: "Dump viewer for PHP dump() and dd() calls"
description: "Laravel dump() and dd() output that gets lost in a queue job or XHR response shows up in Lerd's dump viewer. Works for any PHP site served by PHP-FPM."
---

# Dump viewer

`dump()` and `dd()` are the fastest way to inspect a value in PHP, but the output gets lost the moment it ships through Blade, a queue worker, or an XHR response. lerd's dump viewer captures every `dump()` / `dd()` call and streams it to the dashboard, the System sidebar, the TUI, and the MCP tools, so the value is always one click away even when the response itself isn't readable.

![Dump viewer on a site's Dumps tab](/assets/screenshots/site-detail-dumps.png)

The feature is **off by default**. Enable it with `lerd dump on`, the antenna toggle in the Sites sidebar, the Enable button on a per-site Dumps tab, the *Debug bridge* item in the system tray menu, or `dumps_toggle` via MCP. All of these flip the same global flag, and that one flag arms the entire Debug window: `dump()` / `dd()` capture plus the `lerd_devtools` collector (queries, mail, views, events, jobs, logs, outgoing HTTP).

## How it works

The bridge is always mounted into every PHP-FPM container regardless of the toggle state:

- `/usr/local/etc/lerd/dump-bridge.php`: a small PHP file that, when active, defines `dump()` and `dd()` (taking precedence over Symfony's stock helpers via `function_exists` guards) and ships each cloned variable as newline-delimited JSON to lerd-ui.
- `/usr/local/etc/php/conf.d/97-lerd-dump.ini`: sets `auto_prepend_file=...dump-bridge.php` so the bridge is loaded before every request.
- `/usr/local/etc/lerd/enabled.flag`: runtime sentinel. The bridge's first line is `file_exists('/usr/local/etc/lerd/enabled.flag') || return;`. Present file = capture is on, absent file = the bridge is a fast no-op (one stat call per request, no functions overridden).

Toggling the bridge writes or removes that sentinel file. **No FPM container restart, no worker cascade, no quadlet rewrite.** The bridge file and its conf.d ini stay mounted whether or not captures are active.

The receiver's transport depends on the host:

- **Linux**: a per-user Unix socket bound by `lerd-ui` at `~/.local/share/lerd/run/lerd-dumps.sock`. PHP-FPM containers reach it via the existing `%h:%h` bind mount. No host TCP listener, no LAN exposure.
- **macOS**: TCP loopback `127.0.0.1:9913`. Unix sockets don't traverse the podman-machine virtio-fs boundary as functional sockets, so FPM senders inside the VM reach `lerd-ui` on the host via `host.containers.internal:9913` (gvproxy forwards that upstream).

`lerd-ui` keeps the newest events (5,000 by default) in a SQLite file, `~/.local/share/lerd/debug-events.db`, rather than in memory, and the dashboard asks it for one page at a time instead of holding the events itself. Each Debug lens reads its rows from lerd-ui already grouped by request, searched, narrowed by worker, status or level, and for queries flagged for duplicates and N+1, 30 requests to a page with up to 100 rows each; scrolling to the end reads the next page, and a request with more rows loads them on demand. The lens badges are counts lerd-ui takes the same way. Rows come without their call stack or a mail's HTML, which load when a row is opened. While a lens is scrolled to the top it rereads its first page as events arrive, at most twice a second; scrolled down, a pill counts what arrived until you go back up. Events fan out to four surfaces:

- **Web dashboard**: three places:
  - Each site detail pane has a **Dumps** tab next to Overview and Tinker, pre-filtered to that site. Its lenses are grouped as Dumps, then errors (Exceptions, App log, Browser), then the request (Queries, Views, Cache, HTTP), then background work (Jobs, Messages, Events, Mail), and the maximize button at the end of the lens bar fills the window with it, like Tinker's; Esc leaves.
  - **System > Debug bridge** opens a global view with the listener address, the buffered count, an Enable/Disable button, and every dump across every project. The site name that leads each group header links to that site's own Debug tab, so an event you spot in the global view takes you straight to where it came from; a name that matches no linked site stays plain text.

    ![System Debug bridge detail](/assets/screenshots/system-dump-bridge.png)

  - The Sites list header has a small antenna toggle. Pulsing emerald dot when capturing, grey when off. With the list hidden, the toggle moves to the site's address row, beside Xdebug.
  - Each dump entry carries the `file:line` it came from, shortened to its last three segments. Click it to open the file in your editor, or use the small copy button beside it to take the full path.
  - Arrays and objects render as a tree you can fold. Each nested array or object starts on its own line, indented under the key that holds it. Anything deeper than two levels starts folded.
  - The System Health card on the dashboard shows the bridge state alongside DNS / nginx / watcher.
- **TUI**: press **D** in `lerd tui` to swap the detail pane for the live dump feed (global).
- **CLI**: `lerd dump tail` streams events to your terminal, with `--site` and `--ctx` filters.
- **MCP**: `dumps_recent`, `dumps_status`, `dumps_clear`, `dumps_toggle` for AI-agent access.

## Ray

`ray()` is a dump call like any other, except that the package ships it over loopback to the Ray desktop app instead of returning it to the page. From inside an FPM container that address answers nothing, so the call has always been silent here. lerd takes the payload on its way out and puts it in the Debug window, which means `ray()` works with the composer package alone: no desktop app, no licence, nothing listening on 23517.

The capture is a store-declared seam on the package (`packages/spatie-ray.yaml`), so it reaches every install through the store rather than through a release. Every ray call funnels through one method, whatever built it, so a plain `ray($user, $order)` arrives as one dump per argument labelled `ray`, and the chained calls that build their own payload (`->table()`, `->measure()`, `->text()`, `->exception()`, `->json()`) arrive labelled with what they are, `ray:table` and so on. The package converts a value for its own app before it reaches the seam, wrapping anything that is not a scalar in the markup Symfony's HTML dumper draws, so lerd takes that markup back off and shows the dump that was inside it. The calls that only tell the app how to draw itself, a colour, a screen switch, a size, have nothing to show in a window that is not Ray, so they are dropped rather than arriving as empty rows.

Ray's own transport still runs and still fails to reach anything, which costs a refused connection per call and nothing else. Nothing about the project changes: no `RAY_HOST`, no config file, no service provider.

## Wire format

Each event is one line of JSON. A PHP worker writes its events down one connection that it opens on the first one and keeps across requests, and reopens it whenever lerd has closed it for sitting idle. On macOS the connection is TCP, and one closed at the end of every request left a port behind for each, enough under load to run the Mac out of them. The shape is stable from v1 of the protocol:

```json
{
  "v": 1,
  "id": "...ULID...",
  "ts": "2026-05-10T12:34:56.123Z",
  "kind": "dump",
  "ctx": {
    "type": "fpm",
    "site": "acme",
    "branch": "feat-a",
    "domain": "acme.test",
    "request": "GET /users/42",
    "pid": 1234
  },
  "src": { "file": "/home/u/Code/acme/app/Http/Controllers/X.php", "line": 84 },
  "label": "user",
  "text": "App\\Models\\User {#42 ...}"
}
```

`src` is the first frame that is not code the project installed, so it points at the line a developer wrote rather than the layer that happened to run it. Anything under a directory Composer installed a package into is skipped, read from the project's own `vendor/composer/installed.php`, which covers a framework whose core lives outside `vendor/`: Drupal core installs at `web/core`, so without that the source of every query was Drupal's PDO wrapper and never the module doing the querying. A request with no project code in the stack at all, a page served entirely by framework internals, keeps the first frame it found, since there is nothing better to name.

`ctx.branch` is set when the dump came from a worktree, so a request to `feat-a.acme.test` carries `branch: "feat-a"` alongside the parent `site: "acme"`. It is plumbed end-to-end via the `LERD_SITE` and `LERD_BRANCH` fastcgi params on the worktree vhost. Because every worktree shares the parent's `site`, the branch is what separates a worktree's events from the parent's: request grouping keys on it (a worktree request never merges into the parent's group), every group is labelled `[site@branch]` in the dashboard and the TUI, the CLI tail prints `site@branch` in each event header, and the search box matches the branch name. To isolate a single worktree, filter by branch: `lerd dump tail --branch feat-a`, the `branch` query param on `/api/dumps`, or the `branch` argument to the `dumps_recent` MCP tool. Parent-site requests leave the field empty and render as plain `[site]`. Inside a site's own Debug tab the site name is dropped and only `[branch]` is shown, unlinked, since you are already on that site.

`ctx.instance` is set when the dump came from one [instance](../usage/instances.md) of an app, from the `LERD_INSTANCE` that nginx passes on the instance's vhost. Request grouping keys on it beside the branch, so two instances' requests on one pool worker never merge, and the search box matches it.

`ctx.test` is set to `true` on every event captured inside a PHPUnit or Pest run, and omitted otherwise. The signal is PHPUnit's own `PHPUNIT_COMPOSER_INSTALL` bootstrap constant, so it holds for any framework and any test runner built on PHPUnit, and it is a separate field rather than a third `ctx.type` because a feature test that simulates a request is still meaningfully a web or CLI context. A suite fires hundreds of requests and would push every genuine dump out of the buffer, so lerd **does not record tagged events by default**: the receiver drops them before they reach the buffer. Dumping inside a failing test is still one step away: tick **Show test runs** in any lens toolbar and rerun the test. Unticking it removes the test events already buffered, and the setting is saved in the global config so it holds across restarts.

`ctx.command` is the CLI counterpart of `ctx.request`: the invocation an event came from, the script basename plus its arguments (`artisan queue:work --queue=high`), stamped on every cli-SAPI process. It names the run, not its payload: an argument value longer than 32 characters is elided to its flag (`artisan tinker --execute=...`), and the whole line is capped at 120 characters, since the exact code and query origin already ride the event's own `src` and `data`. A web event carries `request` and no `command`, a console event the reverse, so anything reporting where an event happened has a name to use whichever side it came from. `ctx.worker`, when the opted-in worker capture sets it, is the more specific label and still wins.

`ctx.site` is set on terminal runs too: `lerd php` (and everything shimmed through it, `artisan` included) passes `LERD_SITE` into the container, so an event from an artisan command carries the registered site name rather than the directory it happened to run in, and a run inside a worktree checkout reports the parent site.

Reserved fields: `tree` (structured cloner output, populated in a future revision) and `trunc` (set to `true` when the cloner output exceeded the per-event cap).

## CLI

| Command | What it does |
| --- | --- |
| `lerd dump on` | Touch the sentinel; the next PHP request captures into the dashboard. |
| `lerd dump off` | Remove the sentinel; subsequent requests are no-ops. |
| `lerd dump status` | Print enabled/disabled, listener address, buffered count. |
| `lerd dump tail [--site X] [--branch Y] [--ctx fpm\|cli]` | Stream events to the terminal until Ctrl-C. |
| `lerd dump clear` | Clear the in-memory ring without disabling the bridge. |

None of these commands restart any FPM container or worker.

## Caveats

- **The bridge intercepts `dump()` / `dd()`; the rest of the Debug window comes from the engine-level collector.** Database queries, outgoing mail, rendered views, dispatched events, queued jobs as they run, log records, messages sent on any channel and outgoing HTTP requests are all captured by the `lerd_devtools` extension and shown as sibling tabs in the same Debug view, see the [Query viewer](queries.md) for the full set, the framework-agnostic seams, and the N+1 / slow-query analysis. The bridge and the collector share one enable flag, so a single toggle arms the whole window.
- **Response output is suppressed by default.** While the bridge is on, `dump()` and `dd()` ship to the dashboard only, the HTTP response stays clean. If you'd rather keep the original `sf-dump` output in the response too (useful as a fallback when `lerd-ui` isn't running), flip the "Also print to response (passthrough)" toggle on **System > Debug bridge**, or set `dumps.passthrough: true` in `~/.config/lerd/config.yaml`. Passthrough is read at PHP-FPM startup, so toggling it via the UI restarts every `lerd-php*-fpm` unit; editing the config file by hand requires a manual restart for the change to take effect. Tinker invocations always run with passthrough on regardless of this setting, otherwise the REPL would print nothing when a bare expression like `User::count()` gets auto-wrapped in `dump()`.
- **VarCloner caps.** Defaults are `setMaxItems(2500)` and `setMaxString(4096)`. Override via `LERD_DUMP_MAX_ITEMS` in the site's `.env`.
- **Loopback only.** On Linux the receiver binds a per-user Unix socket under `~/.local/share/lerd/run/lerd-dumps.sock` (no host TCP listener). On macOS it binds `127.0.0.1:9913`, reachable from FPM inside podman-machine via gvproxy's `host.containers.internal:9913` mapping, not from the LAN.
- **Kept on disk, owner-only.** The buffer is the SQLite file above, mode 0600 since events carry SQL bindings and request payloads, so it survives a `lerd-ui` restart and `lerd dump clear` empties it. The slowest request of each route keeps its events past the buffer so its timing bar still opens, but those kept requests together hold no more events than the buffer size; past that the biggest ones are dropped whole, so the file stays at roughly twice the buffer. No single request or CLI run keeps more than a quarter of the buffer, its oldest events going first, and when the buffer is full finished CLI runs give way before web requests.
- **First upgrade restarts FPM once.** Existing installs that update to v1.20 will see their FPM `.container` files rewritten on the next `lerd install` / `lerd start` to add the always-mounted bridge volumes. Every subsequent toggle is restart-free.
