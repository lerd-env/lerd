---
title: "System tray app for Linux and macOS"
description: "Start and stop your local PHP environment from the Linux or macOS system tray. Has the build requirements and notes on desktop support."
---

# System Tray

`lerd tray` launches a system tray applet that gives you at-a-glance status and one-click control without opening a browser.

```bash
lerd tray              # launch (detaches from terminal automatically)
lerd tray --mono       # plain white icon in place of the default, for existing launch agents
```

The tray detaches from the terminal immediately, your shell prompt returns straight away.

Only one tray runs at a time. Launching it again while one is up does nothing, and `lerd start` or `lerd tray on` replaces the running applet rather than adding a second icon.

---

## Menu layout

```
🟢 Running          ← overall status (disabled, informational)
  🟢 nginx
  🟢 dns
  🟢 4 workers       ← per-site workers, hidden when there is nothing to report
─────────────────
Open Dashboard       ← opens http://lerd.localhost
Stop Lerd            ← toggles between Start / Stop Lerd
─────────────────
Services (2/3)  ▸    ← submenu, the count is running out of installed
PHP 8.5         ▸    ← submenu, the label is the current default
─────────────────
Settings        ▸    ← submenu holding the global toggles
Check for update...  ← becomes "⬆ Update to vX.Y.Z" once one is cached
Quit Lerd            ← stops the environment and exits the tray
```

The submenus hold the entries you click:

```
Services (2/3) ▸   🟢 mysql        ← click to stop
                   🔴 redis        ← click to start
                   🟡 meilisearch  ← paused, click to start

PHP 8.5        ▸   ✔ 8.5           ← current default
                   8.4             ← click to switch

Settings       ▸   Autostart at login: ✔ On   ← enables/disables every lerd unit
                   Expose to LAN: Off         ← Linux only
                   Managed service LAN access: Off ← explicit database/cache port access
                   Debug bridge: Off          ← `lerd dump on/off`
                   Notifications: ✔ On        ← `lerd notify on/off`
                   High-contrast icon: Off    ← `lerd tray icon default/high-contrast`
                   Turn off system tray       ← `lerd tray off`, quits the applet for good
```

The menu refreshes every 30 seconds, and again right after any click so it redraws against the result instead of waiting for the next poll. **Start Lerd** and **Stop Lerd** ask the running dashboard daemon to do the work, falling back to the CLI when it is not up; while the command runs the item reads **Starting Lerd…** or **Stopping Lerd…** and the colour icon blinks until it finishes. Clicking a service toggles it on/off. Clicking a PHP version sets it as the global default. "Quit Lerd" stops the entire environment before closing.

The **Debug bridge** item shells out to `lerd dump on` / `lerd dump off`, see [Dumps](dumps.md). The **Notifications** item shells out to `lerd notify on` / `lerd notify off`, see [Notifications](notifications.md). Both are global toggles, persisted to `config.yaml`.

The **Services** submenu shows only core services (MySQL, Redis, PostgreSQL, etc.), and its parent row hides itself when none are installed, which means installed and none, never a poll that failed to read them. If you ever install more than the menu has room for, the last row reports how many are not shown rather than dropping them quietly.

The **workers line** summarises the per-site workers (queue, schedule, Horizon, Reverb, Stripe, and any framework-declared worker) without listing them, since their number grows with your sites. It shows the running count in green, or a red warning naming the site when one has actually broken. A worker stopped because its site is paused or idle-suspended is not a fault, so it never raises the warning, and the line hides itself entirely when nothing is running and nothing is wrong. Workers are still started and stopped from the web UI or their CLI commands.

The **update item** shows "Check for update..." when no update information is cached, and "⬆ Update to vX.Y.Z" once the background checker finds a newer release. Clicking it opens a terminal to run `lerd update`. The tray asks the dashboard (`lerd-ui`) to open it, Terminal or iTerm on macOS, and on Linux starts the first terminal it finds itself only when the dashboard is not answering, since the update restarts the tray and would take a terminal started from it down too. If neither works, nothing opens and the reason is written to the tray's log.

---

## Drawing the menu elsewhere

The dashboard serves the same menu, already resolved, so a tray that lerd does not draw itself (the desktop app's, or a status bar module) shows exactly what the applet shows and picks up changes with `lerd update`.

`GET http://127.0.0.1:7073/api/tray` returns the menu as JSON. Labels carry no glyphs: each row says how it is doing in `state` (`running`, `stopped`, `warning` or `disabled`) and leaves the colour to the client, toggles and PHP versions carry `checked`, and a row you can click carries an `action` id.

```json
{
  "running": true,
  "high_contrast_icon": false,
  "latest_version": "v1.40.0",
  "items": [
    { "label": "Running", "state": "running" },
    { "label": "nginx", "state": "running" },
    { "separator": true },
    { "label": "Services (1/2)", "items": [
      { "label": "mysql", "state": "running", "action": "service stop mysql" },
      { "label": "redis", "state": "stopped", "action": "service start redis" }
    ] },
    { "label": "Settings", "items": [
      { "label": "Notifications", "checked": true, "action": "notify off" }
    ] },
    { "label": "Update to v1.40.0", "action": "update" }
  ]
}
```

To run a row, post its id to `/api/tray/action` with the `X-Lerd-CSRF` header the dashboard's other clients send:

```bash
curl -X POST -H 'X-Lerd-CSRF: 1' -d '{"action":"service start redis"}' http://127.0.0.1:7073/api/tray/action
```

Only an id the current menu offers runs. Anything else answers `409`, including a toggle that has flipped since the client drew it, so the client should fetch the menu again. The answer carries the outcome for the client to show as its own notification: `{"ok": true, "title": "redis started"}`, or `{"ok": false, "error": "…", "title": "Couldn't start redis", "body": "…"}` with the last line lerd printed. An empty `title` means there is nothing to report, as when the dashboard opens. `update` opens a terminal running `lerd update`. Like stopping lerd from the dashboard, the action endpoint is only open to the local user.

---

## Icon appearance

The icon is the Lerd logo's stack of containers, and it doubles as a status light: plain while lerd is running, struck through with a slash while it is stopped. In the default colour mode it is drawn light, which would disappear on a light panel, so the tray reads your desktop's light/dark preference and switches to a dark icon whenever the panel is light. It reacts live: toggle your system theme and the icon recolours without restarting the tray.

The preference comes from the cross-desktop XDG desktop portal (`org.freedesktop.appearance` `color-scheme`), so it works the same on GNOME, KDE Plasma, and anything else that implements the portal. On a setup without a portal the tray keeps the light icon, which is the right default for the common dark panel.

macOS has no portal, and its menu bar tint follows the wallpaper and what sits under the bar, not only the light/dark theme, so no preference could tell the tray which colour to draw. There the default icon is a template icon: the system recolours it to match the menu bar, so it stays visible on a light, a dark and a wallpaper-tinted bar, and the icon follows the running state through the slash alone.

### High-contrast icon

The light/dark switch relies on the portal reporting a preference that matches the panel. On mixed themes that pairing breaks: KDE's Breeze Twilight uses light application colours with a dark Plasma panel, so the portal reports "light", the tray hands over the dark icon, and it vanishes against the dark panel. There is no portable way to read the panel's real colour, so no amount of detection fixes this case.

For that, turn on the high-contrast icon. It replaces the theme-adaptive icon with green containers while lerd is running and a red slashed one while it is stopped, both readable on any panel, and stops depending on the panel colour entirely.

```bash
lerd tray icon high-contrast   # always-visible green/red icon
lerd tray icon default         # back to the theme-adaptive light/dark icon
lerd tray icon                 # print the current style
```

You can also toggle it from the **High-contrast icon** item in the tray menu, which is shown on every platform. It is off by default and persisted to `config.yaml`. Switching between it and the default applies live, without restarting the tray.

`lerd tray --mono` (and `lerd-tray --mono`) draws a plain white single-colour icon on every platform instead of the default, with the same slash while lerd is stopped. It was the default before the colour icon and is kept for launch agents and units that already pass it. The high-contrast icon, being a saved choice, takes precedence over it.

---

## Turning the tray off

Some desktops already show what the tray shows. On Omarchy the lerd Glance widget carries the same running state and site list in the bar, which makes the applet a second copy of the same information, and on WSL2 there is no tray host to draw it at all. So the tray is optional:

```bash
lerd tray off   # quit the applet and stop lerd from launching it
lerd tray on    # bring it back
```

Turning it off quits the running applet, takes `lerd-tray.service` out of the autostart set, and stops `lerd start` and `lerd install` from launching it again, which masking the unit alone never achieved: both would relaunch the helper directly on the next start. Turning it back on re-enables the unit when autostart is on and starts the applet straight away.

The same switch is in the dashboard under **System**, and the tray menu itself carries a **Turn off system tray** item under **Settings**. That one is deliberately one-way: once the applet is gone there is no menu left to bring it back from, so use the CLI or the dashboard for that. The preference is persisted to `config.yaml` under `tray.disabled` and defaults to on, so an install that never touches it keeps the tray it has always had.

---

## Autostart

The tray follows the global `lerd autostart` toggle: when autostart is on (the default), `lerd install` writes and enables `lerd-tray.service` so the tray comes up on every graphical login. Run `lerd autostart disable` to turn off autostart for the entire environment, including the tray.

The tray is also started automatically by `lerd start` if it isn't already running.

The tray preference wins over the autostart one: with the tray off, `lerd autostart enable` arms everything else at login and leaves `lerd-tray.service` disabled, so turning autostart back on never brings back a tray you removed.

The two can still come apart, since a config restored from a snapshot carries the preference back without touching systemd. An armed unit is started by the desktop session itself, which never reads the preference, so the tray would otherwise return on every boot with nothing in the settings to explain it. `lerd start` disarms a unit it finds enabled while the tray is off, and says so when it does.

The unit is wired to `graphical-session.target`, which is reached automatically by GNOME, KDE Plasma, and any Wayland compositor launched through `uwsm` (including Omarchy's Hyprland setup). On bare Hyprland / Sway / i3 launched without `uwsm`, `graphical-session.target` is never started, so the tray will not autostart. Either run the compositor under `uwsm` or replace `WantedBy=graphical-session.target` with `WantedBy=default.target` in `~/.config/systemd/user/lerd-tray.service`.

---

## Desktop environment compatibility

The tray uses the **StatusNotifierItem (SNI) / AppIndicator** protocol (DBus-based).

| Environment | Status |
|---|---|
| KDE Plasma | Works out of the box |
| GNOME | Requires the [AppIndicator and KStatusNotifierItem Support](https://extensions.gnome.org/extension/615/appindicator-support/) extension |
| Sway / Hyprland with waybar | Works with `"tray"` module in waybar config |
| i3 with i3bar | Requires [snixembed](https://git.sr.ht/~yerlan/snixembed) to bridge SNI to XEmbed |
| XFCE / LXQt | Works out of the box |

---

## Build requirements

The tray uses CGO and requires `libayatana-appindicator` at build time:

::: code-group

```bash [Arch / CachyOS / omarchy]
sudo pacman -S libayatana-appindicator
```

```bash [Debian / Ubuntu]
sudo apt install libayatana-appindicator3-dev
```

```bash [Fedora]
sudo dnf install libayatana-appindicator-gtk3
```

:::

For headless / CI builds without the tray:

```bash
make build-nogui   # produces ./build/lerd-nogui (lerd tray returns an error)
```
