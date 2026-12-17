---
title: "Desktop notifications for workers and email"
description: "Get a desktop notification when a queue worker crashes or your local app sends an email, even if the Lerd dashboard is closed."
---

# Notifications

The dashboard can pop OS-level notifications for events you'd otherwise have to keep an eye on a tab to catch: a captured email, a message your app sent to a real person, a worker that just crashed, a long-running service operation that finished, a new image tag available for a service, or a `ray()`/`dump()` arriving from a site you're debugging. Notifications fire even when the dashboard tab is minimised, in the background, or fully closed, they're delivered via Web Push, which wakes the registered service worker through your browser vendor's push infrastructure (FCM for Chrome/Brave/Edge, Mozilla autopush for Firefox).

The first time you open the dashboard a small banner offers to enable browser notifications; clicking *Enable* prompts your browser for permission once. Granting it is sticky, the dashboard re-uses the permission across sessions and re-registers the push subscription on every page load so the server's subscription list stays in sync after browser resets or sub expiry.

## Delivery: browser or native desktop

Notifications have a single delivery **sink**, chosen per install and mutually exclusive so you never get the same alert twice:

- **Browser**: the WebSocket fan-out to open dashboards plus Web Push to subscribed browsers (the paths described under [How it works](#how-it-works)). Needs a browser permission grant, works cross-machine over the LAN, and delivers to a closed PWA.
- **Native desktop**: the `lerd-ui` daemon posts straight to the desktop notification service (`org.freedesktop.Notifications` over the session bus, using the DBus library lerd already ships). No browser, no permission prompt, and notifications appear even with nothing open. Web Push is suppressed in this mode, and so is the popup an open dashboard would otherwise raise itself, so the daemon's is the only copy and clicking it opens the desktop app. Inside [WSL2](../getting-started/wsl2.md#8-notifications) the daemon raises Windows toasts instead. On macOS lerd has no emitter of its own, so the native sink there needs the [Lerd desktop app](https://github.com/lerd-env/lerd-desktop) running, and the app raises them.

Switch under **System → Notifications** with the *Delivery* control, or from the CLI:

```bash
lerd notify target native     # daemon-posted desktop notifications
lerd notify target browser    # WebSocket + Web Push
lerd notify status            # shows the current sink
```

On a fresh macOS install the installer offers the desktop app the same way, and accepting it selects the native sink; macOS has no native notifier without the app, so declining asks nothing more. On a fresh Linux install with Flatpak available, the installer offers to install the [Lerd desktop app](#the-desktop-app), which also selects the native sink. If the app is already installed it selects the native sink without asking. Without Flatpak, or if you decline the app, it asks whether you want native desktop notifications or the browser instead. Both questions default to yes, and the answer is remembered. An unset target resolves to **browser**, so every upgrade and every non-interactive install stays on the browser sink unchanged, except while a desktop app is listening on `/api/desktop/ws`: the app is there to raise notifications, so an unset target then resolves to **native**. A target you chose is kept either way. The switcher and the native sink are offered only when a notification daemon is present (GNOME, KDE, Hyprland/mako, XFCE, dunst, …) or lerd runs inside WSL2; on a host without one, only browser delivery is shown. On macOS the native sink is offered while the desktop app is running.

## The desktop app

Lerd has an optional desktop app: a dedicated window around the dashboard that pairs with the native sink. It is distributed as a Flatpak (heading to Flathub), sandboxed, and registers the `lerd://` scheme so clicking a native notification focuses it at the right view:

```bash
flatpak install --user https://lerd.sh/lerd.flatpakref
```

Native notifications work with or without it, since the daemon posts them directly; the app just gives them a home to click into and a browser-free window for the dashboard.

In native mode, clicking a notification opens the [Lerd desktop app](https://lerd.sh) at the relevant view when it's installed (via its `lerd://` scheme), or the dashboard in your browser otherwise. Category toggles work the same, stored server-side under `notifications.kinds` in `config.yaml` since there's no browser device to hold them.

## Notification categories

| Kind | Fires when | Default | Urgency |
| --- | --- | --- | --- |
| `mail` | Mailpit captures an outgoing email. A [plugin in charge of mail notifications](plugins.md#mail_notification) that you allowed to notify announces it instead, under `plugin_message` | on | normal |
| `message` | A site sends an SMS, a chat post or a push. Unlike mail, nothing catches these locally, so the notification is the only sign one left the machine. Deduped per site over a five-second window, so one notification fanned out to several recipients is reported once. The only category besides the test that reaches the desktop while a dashboard window has focus: what it announces has already left the machine, and the developer on another tab has no other sign of it | on | normal |
| `worker_failed` | A queue / horizon / reverb / schedule / stripe worker needs healing: it entered the `failed` state, or it's still enabled yet found stopped (drift, e.g. an FPM restart knocked it out). The dashboard banner surfaces both and offers a one-click heal | on | high |
| `job_failed` | A queued job ends in the `failed` state, in a queue worker or wherever else it ran. Deduped per site and job class over a five-second window, so a job that is retried three times in a row is reported once | on | high |
| `nplusone` | A request (or worker invocation) runs the same query shape 3+ times, a likely N+1. Fires at most once per route/script per session so it warns without nagging, and warnings from one site within 3 seconds, such as every process of a parallel test run, arrive as a single notification | on | normal |
| `slow_route` | A route's p95 response time is running well above the site's typical time, from the watcher's request-timing snapshot. Edge-triggered: fires once when a route goes slow and rearms once it drops back within the typical band, so a later slowdown notifies again | on | normal |
| `plugin_message` | A plugin sends a message through `POST /api/notifications/plugin`, such as a command it needs you to run. Titled with the plugin's name, at most ten a minute per plugin, and only from a plugin you allowed, each with its own switch. See [Community plugins](plugins.md#telling-the-user-something) | on | normal |
| `op_done` / `op_failed` | A streaming service operation (install, migrate, reinstall, update, rollback) finishes | on | normal / high |
| `snapshot` | A scheduled [snapshot run](../usage/database.md#automatic-snapshots) finishes, naming how many databases it took and on how many sites | on | low |
| `update_available` | Something installed has fallen behind: a newer image tag for a service, a republished PHP base image or nginx image, or a host tool (Composer, mise) whose pin has moved. One notification per item, when it first goes stale | on | low |
| `dump` | A `ray()` / `dump()` / var-dump packet arrives | **off** | low |

A desktop notification is held back while a dashboard window has focus, since that window is already showing whatever the notification would say; the event still rides the websocket, so the bell and the notification centre have it either way. Focus is a lease each window renews every ten seconds and the server forgets after twenty five, not a flag a window sets once: a page that is closed, suspended, navigated away from or reconnecting after a restart stops holding notifications back within seconds of going quiet, rather than keeping them silenced until its socket is reaped. Messages are the exception and reach the desktop regardless, because what they announce has already left the machine. Bringing a dashboard window to the front also clears the popups it raised earlier. The app's badge shows lerd's unread count, the same one as the bell, and clears once you read them, in every open dashboard window. Clicking a desktop notification opens the dashboard where it points and marks it read in the bell. A dashboard opened inside lerd, such as Mailpit's inbox, cannot badge the app or raise popups of its own, since lerd already tells you when mail arrives. A dashboard page raises desktop popups only once lerd-ui has told it the browser is the sink. A page that loaded while lerd-ui was down, such as the desktop app at login, holds them back until its connection returns and it can ask again, so under the native sink it never doubles the daemon's popup.

The diagnostic categories (`nplusone`, `slow_route`) report a problem lerd found in your app rather than an action that completed, so the toast and the notification centre draw them as amber warnings, between the blue informational entries and the red failures.

Clicking a debug notification (`dump`, `job_failed`, `nplusone`) opens the originating site's **Debug** tab on the lens that holds the event. A `slow_route` notification opens the site's **Overview** instead, where request timing and its slowest routes are. The site is resolved from the event's site name, which may also be a worktree's `<site>/<worktree>` or the project folder a CLI run without `LERD_SITE` reports, or from the request domain when the bridge never saw one; if neither resolves, the click lands on the sites list rather than the global debug bridge view.

Each category can be toggled individually under **System → Notifications**, along with a master switch that turns every category off in one click. Preferences are stored client-side in `localStorage` and mirrored to the server via the push subscription, closed-PWA push respects the toggles even when the dashboard isn't running.

The dashboard's System health card also carries a bell toggle, next to the debug bridge and profiler ones, that flips the master switch and prompts for browser permission on first use. It dims when the browser has blocked notifications, in which case the recovery flow lives under **System → Notifications**.

Clicking a notification focuses the dashboard (or launches the PWA if closed) and deep-links to the relevant view: the captured email in the Mailpit overlay, the failing worker's site on its Overview, the finished service's tile, the site's Debug tab.

`worker_failed` waits before it speaks. Worker units restart themselves five seconds after a crash, so most failures clear on their own, and a notification sent the moment one is spotted usually describes a worker that is running again by the time you reach the dashboard. Instead the watcher holds new failures for thirty seconds, groups anything else that trips in that window into one notification, then re-checks health and drops the workers that recovered. You only hear about a worker that is still down after systemd has had several attempts at it, and the notification reflects its state at that point rather than when it first tripped. The dashboard banner is unaffected and still appears immediately, clearing itself when the worker comes back. Because that banner already says it, and keeps saying it for as long as it is true, `worker_failed` is the one category that never raises an in-page toast: it goes to the bell and, when the window is not focused, to the desktop.

## How it works

With the **native** sink selected the daemon skips everything below and posts once to `org.freedesktop.Notifications`, unless a dashboard window has focus. A desktop popup for something you are already looking at is noise, so while the app or a dashboard tab is focused nothing is raised on the desktop, on either sink: the event still rides the websocket to the page, Web Push is skipped since there is a live page to receive it, and delivery resumes the moment you switch away. Each connection reports its own focus, so a second window left in the background never suppresses anything.

A desktop app listening on `/api/desktop/ws` takes the native notifications over: whatever the daemon would have posted after the rules above goes to the app instead, which raises it itself. The Windows and macOS desktop apps do this, so their notifications open their own window rather than coming from PowerShell inside WSL, or not at all on macOS. With no app listening the daemon posts them as before.

Nothing is lost when the desktop is skipped: the dashboard shows the event in the page as a toast in the bottom-right corner. Informational ones clear themselves after a few seconds; a failed operation stays until you dismiss it, carries a link to the thing that failed, and is shown even when notifications are muted or the desktop popup already fired.

Under the native sink the page has no browser preferences of its own to consult, since that pane is hidden, so what reaches the bell follows the daemon's resolved per-kind `notifications.kinds` settings. A category the daemon posted to the desktop is recorded in the notification centre; one it filtered out is not.

Toasts are the passing surface; the bell in the sidebar is the permanent one. It keeps the last 200 notifications with an unread count, and each entry links to whatever it was about, so a migration that fails while you are on another page, or a popup you dismissed without reading, is still there to be found. lerd-ui records each notification as it sends it, in `~/.local/share/lerd/notifications.db`, so one raised while no dashboard was open, a mail caught overnight or a worker that went down with the browser closed, is waiting in the bell when you open one, and a restart keeps the list. Every window, the browser and the desktop app alike, shows the same list: opening the panel marks it read and Clear empties it everywhere. Which categories the bell lists still follows your preferences, so a category you turned off stays out of it.

With the **browser** sink (the default), two delivery paths run in parallel:

1. **WebSocket fan-out** (open tabs). Every notification rides the existing `/api/ws` channel as a `notification` frame. Open dashboard tabs route it through `lib/notify.ts`, which resolves the i18n key with Paraglide and calls `registration.showNotification(...)` so the toast lands in the OS notification center with a persistent click target.
2. **Web Push** (closed tabs / installed PWA). When permission is granted, the page subscribes via `pushManager.subscribe()` using the install's VAPID public key. The server stores the subscription endpoint plus the user's per-category preferences and, on every notification, sends an encrypted Web Push (RFC 8291) to each allow-listed subscription. The browser wakes the service worker, the SW shows the notification with the same payload shape it received over the WS.

Both paths receive the same JSON payload: `{kind, title, title_key, body, body_key, params, tag, url, data, icon}`. The SW uses `title`/`body` directly (no DOM, no Paraglide); the page uses `title_key`/`body_key` with `params` for proper localisation.

## Localisation

A snapshot run only notifies when it actually took something: a tick the schedule threw away, or a policy that covers no database, stays silent. There is deliberately no notification when a run *starts*, since it is unattended and there is nothing to do about it while it works. The watcher runs the schedule in its own process, so it hands the finished run to lerd-ui over a loopback-only endpoint rather than reaching the desktop bus itself, which keeps every notification behind the one category filter.

Notification copy is translatable. Every category has paraglide keys under `notify_*` in `internal/ui/web/messages/<locale>.json`, `notify_mail_title`, `notify_worker_failed_body`, `notify_op_done_title`, etc. The page side resolves them through Paraglide using the user's selected locale. The server-side English fallback is always sent in `title`/`body` so the SW (which has no DOM and no Paraglide bundle) can still render correctly when the tab is closed.

To add a new locale, drop a new file under `internal/ui/web/messages/` and copy the `notify_*` keys.

## Server state

- **VAPID key pair**: `~/.local/share/lerd/vapid-private.key` (mode 0600) + `vapid-public.key`. Generated lazily on first call. Re-using the same pair keeps existing subscriptions valid across lerd-ui restarts.
- **Subscriptions**: `~/.local/share/lerd/push-subscriptions.json`. One entry per browser. Each entry records the push endpoint, encryption keys, the User-Agent that subscribed, the timestamp, the master `enabled` flag, and the per-kind `enabled_kinds` allow-list.

Subscriptions that the push service retires (HTTP 410 Gone, 404 Not Found) are pruned automatically on the next send attempt, no manual cleanup needed.

## Settings panel

**System → Notifications** is the canonical control surface:

- *Master switch*, overrides every per-category toggle.
- *Per-category toggles*, one row per kind with a short description.
- *Send a test notification*, fires a no-op `test` push so you can verify the full pipeline (WS + push + SW) end-to-end. The `test` kind always passes the category filter so you can test even with everything muted.
- *Subscribed devices*, lists every browser that has subscribed (truncated UA + added-at timestamp). Click *Forget* to revoke a device's subscription server-side without touching the browser-side permission.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/push/vapid-public-key` | Returns the install's VAPID public key for `pushManager.subscribe`. |
| `POST` | `/api/push/subscribe` | Stores a new subscription or updates an existing one's preferences. |
| `POST` | `/api/push/unsubscribe` | Removes a subscription by endpoint. |
| `GET` | `/api/push/devices` | Lists subscribed devices (sanitised; never returns the p256dh/auth secrets). |
| `POST` | `/api/push/test` | Dispatches a hard-coded test notification through the central notifier. |
| `GET` | `/api/notifications` | Lists the bell's notifications, newest first, each with its id, time, read state and the payload as it was sent. |
| `POST` | `/api/notifications` | Records a failure the page itself detected (`{kind, title, body}`), so it joins the bell in every window. |
| `POST` | `/api/notifications/read` | Marks read every notification up to `{id}`, or those about one route with `{url}`. |
| `POST` | `/api/notifications/clear` | Deletes every notification up to `{id}`, so one that arrived meanwhile stays. |
| `GET` | `/api/notifications/target` | Returns the delivery sink, whether native is supported on this host, and the resolved native category prefs. |
| `POST` | `/api/notifications/target` | Sets the delivery sink to `browser` or `native`. |
| `POST` | `/api/notifications/kinds` | Toggles one native category (`{kind, enabled}`). |
| `GET` | `/api/desktop/ws` | WebSocket for a desktop app that raises native notifications itself. Each text frame is `{"type": "notification", "title", "body", "route", "urgency"}`, with `urgency` one of `low`, `normal` or `critical`. Like the tray actions, a remote session reaches it only with full access on. |

All endpoints sit behind the standard `withRemoteControlGate` (loopback-only by default). The mailpit webhook at `/api/webhooks/mailpit` has its own explicit bypass, the threat surface is bounded (a LAN attacker could spoof fake mail notifications) and lerd is a local-dev tool.

## Disabling notifications

Four layers; each is enough on its own:

- **Global mute**: `lerd notify off` (or click *Notifications* in the system tray). The central dispatcher short-circuits before either the WebSocket broadcast or the Web Push fanout runs, so every category, every device, every tab is silenced at once. Persists to `~/.config/lerd/config.yaml` under `notifications.disabled: true`. `lerd notify on` flips it back; `lerd notify status` reports the current state. On by default.
- Toggle off in **System → Notifications** (per-category or master).
- Reset the browser's notification permission for the dashboard origin (Brave / Chrome / Firefox → site settings).
- `rm ~/.local/share/lerd/push-subscriptions.json`: server-side wipe; the browser will silently re-subscribe on the next page load if permission is still granted, so combine with the first two options if you want a permanent uninstall.

## Browser support

- **Chromium-based** (Brave, Chrome, Edge): full support, including Web Push to a closed PWA. `lerd.localhost` is treated as a secure context.
- **Firefox 84+**: full support; same secure-context treatment.
- **Safari**: Notification API only works when opened at `http://localhost:7073` directly. Safari doesn't grant secure-context status to `.localhost` subdomains, so `lerd.localhost` is silently non-functional.

For installed PWAs, force a service-worker update if notifications stop popping after a lerd upgrade: open DevTools → Application → Service Workers and click *Update*, or run `(await navigator.serviceWorker.getRegistration()).unregister()` in the console and reload.
