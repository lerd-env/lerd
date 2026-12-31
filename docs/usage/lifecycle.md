---
title: "Start, stop and autostart your PHP environment"
description: "What lerd start, lerd stop and lerd quit each do, how to turn autostart on or off, and how to work offline without pulling any images."
---

# Start, Stop & Autostart

Day-to-day lifecycle commands for the entire lerd stack: DNS, nginx, PHP-FPM containers, services, workers, the Web UI, the watcher, and the system tray.

::: tip You don't need to run `lerd start` after installing
`lerd install` already starts everything for you on first run: it boots `lerd-dns`, `lerd-nginx`, the `lerd-watcher`, and the system tray. Services like MySQL or Redis are started on demand the first time something needs them (`lerd service start`, `lerd init`, or `lerd env`). Reach for `lerd start` only after a `lerd stop`, a reboot without autostart enabled, or after you've manually killed containers.
:::

---

## Commands at a glance

| Command | Stops | Starts |
|---|---|---|
| `lerd start` | nothing | DNS, nginx, watcher, tray, all PHP-FPM containers in use, services that were running before stop, queue / schedule / reverb / messenger workers, stripe listeners, Web UI |
| `lerd stop` | All containers and workers above **except** `lerd-dns`. Leaves the watcher, Web UI, and the DNS forwarder alone. | nothing |
| `lerd quit` | Everything `lerd stop` does, **plus** the DNS forwarder, Web UI, watcher, and tray. macOS: also stops the Podman Machine VM. | nothing |

`lerd stop` is the everyday "give my laptop back its CPU" command. `lerd quit` is a full shutdown: use it before a reinstall, a system reboot without autostart, or when you really want lerd out of the way.

Only one of `lerd start`, `lerd stop` and `lerd quit` runs at a time, whether it comes from the CLI, the Web UI or the tray. A second one waits for the first to finish. While one is running, the `php`, `composer` and other shims leave the Podman Machine alone, so a worker that calls `lerd php` during a start (a Vite dev server running Wayfinder, for example) cannot restart the VM under it.

---

## `lerd start`

```bash
lerd start
```

Walks the install in dependency order:

1. Pre-flight: checks for **port conflicts** on 53, 80, and 443; refuses to start if another process is bound.
2. Rebuilds or pulls any missing container images (e.g. after a `podman rmi` or a podman cleanup), listing every image and its download size first (see [Image downloads](#image-downloads)).
3. Boots core: `lerd-dns`, `lerd-nginx`, `lerd-watcher`.
4. Boots every PHP-FPM container that has at least one site referencing its version. Unused PHP versions stay stopped.
5. Boots all installed services that are **not** marked as manually paused (see [Manually stopped services](services.md#manually-stopped-services) for the pause-state contract).
6. Restores per-site workers (`lerd-queue-*`, `lerd-schedule-*`, `lerd-reverb-*`, `lerd-messenger-*`, custom workers) and stripe listeners (`lerd-stripe-*`) from the `workers` list saved in each site's `.lerd.yaml`.
7. Starts the Web UI (`lerd-ui`) and the system tray.

A live spinner shows the per-unit progress. If a single SSL vhost references a missing certificate file, lerd switches that site back to HTTP automatically and continues; one broken cert no longer blocks the whole nginx start.

A container that is already running is left as it is, so starting lerd again (from the CLI, the dashboard or the tray) does not restart nginx or a service that was fine, and cannot lose a port that another process grabbed in the meantime. `lerd-dns` is the exception and always restarts.

::: info After a reinstall
If you ran `lerd uninstall` and then reinstalled, worker units and service quadlets are recreated by `lerd start` from each site's `.lerd.yaml`, and so is the container of a site on the FrankenPHP runtime, also after a `lerd sites:restore`. Sites with a committed `.lerd.yaml` come back fully wired up. Sites without one need their workers restarted manually.
:::

::: info After the binary moves
The `lerd-ui`, `lerd-watcher` and `lerd-tray` services and the shims on your `PATH` (`php`, `composer`, `laravel`, the client tools) all record where the lerd binary is. A package manager that installs each version into its own directory, Homebrew above all, retires that path on the next upgrade. On Linux, `brew upgrade lerd` repoints them as part of the upgrade and restarts the daemons, which matters on a machine that upgrades its packages unattended. Otherwise `lerd start` rewrites the services to point at the binary that is running and repoints any shim whose path has gone, and the shims themselves fall back to whatever `lerd` is on your `PATH`.
:::

::: info Deleted project directories are auto-cleaned
`lerd-watcher` removes sites from `sites.yaml` whenever their project directory disappears on disk. Two paths do this:

- **Instant**: fsnotify on every parked directory (configured via `lerd park`). When a direct subdirectory gets deleted, the corresponding site is unlinked within milliseconds. The watcher reads the parked list again every few seconds, so a directory parked or unparked while lerd is running is watched, or dropped, without a restart.
- **Periodic**: every 30 seconds the watcher sweeps the full site registry (parked and non-parked) and removes any site whose path no longer exists. The UI refreshes via the sites eventbus so the dashboard reflects the removal without a manual page reload.

Either way the site gets the same teardown `lerd unlink` performs: its workers are stopped, its shares closed, its vhost and certificates dropped, any per-site container removed, and its recorded request timings forgotten. Its worktrees go with it, so the branch subdomains stop being served and their workers, LAN shares and tunnels are released too. A site linked at a subdomain of its domain keeps its own worktrees. Isolated worktree databases are kept, as they are when you remove a worktree by hand, so nothing you have not backed up is deleted behind your back.

Both paths skip `Ignored: true` sites, those are explicitly parked by the user (e.g. via `lerd unpark` leaving a tombstone) and must not be reaped.
:::

---

## Image downloads

Every command that can pull or rebuild a container image says so before a single
byte moves. The block lists what is being fetched, how big it is, and why:

```
 ↓ lerd will download 2 images (~247.9 MiB total)
    pull    docker.io/library/mysql:8.0  ~222.8 MiB  missing, needed by mysql
    rebuild PHP 8.4 image                 ~25.1 MiB  missing, needed by php84-fpm
```

Sizes come from the registry manifest, so nothing is downloaded to work them
out. A registry that does not answer in time leaves the line without a number
rather than holding the command up.

`lerd install` reports the same block for the PHP versions it has to rebuild,
usually after an upgrade that changed the image recipe. It builds only the
default PHP version and the ones your linked sites run; a project sitting in a
parked directory gets its version built when the watcher links it. Each version then builds
behind its own progress line instead of streaming the raw build log; press
Ctrl+O while it runs to see the output.

The nginx image is listed only when it is not in the local store yet. Install
still pulls it on every run to pick up a newer image, but refreshing one that
is already there moves little or nothing, so it is not announced.

To see what a start would fetch without fetching it:

```bash
lerd start --dry-run
```

### In the dashboard

Installing a service, starting a built-in one for the first time, adding a
suggested service to a site, updating, migrating, rolling back or reinstalling
one, and installing or rebuilding a PHP version all ask first when the image they need is
not already on the machine:

> **Download required**
> MySQL needs a container image that isn't on this machine yet. Continuing
> downloads about 222.8 MB.

Nothing is fetched until you confirm. When the image is already in the local
store there is no download to warn about, so the operation runs straight away
with no extra click; a repeat PHP rebuild against a base you already pulled is
the usual case for that.

### From an assistant

The MCP tools that would fetch an image (starting a service whose image is not
here yet, installing a service preset, updating,
migrating, rolling back or reinstalling a service, and adding a PHP extension,
which rebuilds the image) report the image and its size back to the assistant
and download nothing. It takes a second call carrying `confirm: true` to go
ahead, so the size reaches the person paying for the connection before the bytes
move. An image already on the machine is not disclosed and the action runs
straight away.

### Offline mode

On a metered or offline connection, `--no-pull` (or `LERD_OFFLINE=1`, which
also covers the dashboard, the watcher and the MCP server) keeps lerd on the
images you already have:

```bash
lerd start --no-pull
LERD_OFFLINE=1 lerd service start redis
```

An image that is missing outright is still pulled, because nothing would run
otherwise. What offline mode skips is the refresh of something that already
works: a service pull that would only fetch a newer tag, and the PHP image
rebuilds a lerd update would otherwise trigger. Those stay deferred until you
ask for them yourself:

```bash
lerd php:rebuild
```

That includes `lerd install` and the reinstall a `lerd update` runs: offline,
they keep the PHP images you have and say so instead of rebuilding them, and
the download list they print leaves out every pull offline mode skips.

`lerd php:rebuild` and `lerd fetch` always run, offline or not: they exist
because you asked for the download.

---

## `lerd stop`

```bash
lerd stop
```

Stops everything `lerd start` started **except** the Web UI, watcher, tray, and the `lerd-dns` forwarder; those keep running so the dashboard stays reachable to bring lerd back up.

A few important details:

- **The DNS forwarder stays up.** `lerd-dns` is treated as install-level plumbing: the system resolver keeps pointing `.test` at it until `lerd uninstall`, so stopping it would leave the resolver aimed at a dead port and make `.test` lookups stall. It is only torn down by `lerd quit` or `lerd uninstall`.
- **Manually paused services are remembered.** If you stopped Mailpit earlier with `lerd service stop mailpit`, then `lerd stop` + `lerd start` will not bring Mailpit back. The pause flag survives the cycle. Starting it again on purpose clears the flag, whether with `lerd service start` or because `lerd env` or `lerd link` brought it up for a site that needs it.
- **Pinned services start anyway.** A `lerd service pin <name>` overrides auto-stop logic; pinned services are always started by `lerd start` regardless of which sites are active.
- **Worker state is preserved.** Workers running before `lerd stop` are restarted by the next `lerd start`; workers you manually stopped stay stopped.
- **Loaded SSH keys stay loaded.** The `lerd-ssh-agent` from `lerd auth ssh` keeps running, so a stop and start does not ask for your key passphrases again.

---

## `lerd quit`

```bash
lerd quit
```

The full off-switch:

1. Runs everything `lerd stop` does.
2. Stops the workers of every site's git worktrees, which `lerd stop` leaves running. Their units are kept, so the next `lerd start` brings them back. It also stops the `lerd-ssh-agent` started by [`lerd auth ssh`](../reference/commands.md), clearing the keys it held; run `lerd auth ssh` again to load them.
3. Stops `lerd-ui` (Web UI).
4. Stops `lerd-watcher`.
5. Kills the system tray process.
6. Stops the `lerd-dns` forwarder. Unlike `lerd stop`, quit is a full teardown, so it takes DNS down too. The watcher is stopped first (step 4) because it is the only thing that would restart `lerd-dns`.
7. **macOS only:** stops the Podman Machine VM.

After `lerd quit` there are no lerd processes left running. On macOS the Podman Machine VM is also shut down, so `lerd start` will bring it back up on the next run. This is the right command before a reinstall or before pulling a major update. Before a reboot it is optional on macOS, where the watcher now runs the same teardown for you.

The system tray's **Quit Lerd** menu item calls `lerd quit`.

---

## Shutdown on logout or restart (macOS)

On macOS you no longer have to remember `lerd quit` before rebooting. When you log out, restart, or shut down, launchd sends the watcher a `SIGTERM` and the watcher tears lerd down before it exits:

1. Stops containers, services, and workers.
2. **Stops the Podman Machine VM.**
3. Stops `lerd-ui`, `lerd-tray`, and `lerd-dns`.
4. Exits, which lets launchd finish terminating the session.

This matters most for databases. Killing the VM with a database mid-write leaves the data files dirty, and the container spends minutes replaying its write-ahead log on the next start; TimescaleDB and Postgres are the usual victims. Stopping the VM properly avoids that recovery pass entirely.

The VM goes down at step 2 rather than last precisely because it is the step whose loss costs something. The host processes above it are ones launchd is terminating anyway, so if the exit grace ever runs out they are the right thing to lose. That grace is 180 seconds for the watcher; every other lerd job keeps launchd's default, which `launchctl print` reports as 5 seconds.

The watcher needs that much because the containers stop before the VM does, and a database is entitled to the `stop_timeout` its service declares, 60 seconds for MySQL and Postgres, to finish writing. A grace sized for the containers alone would already be spent by the time the VM stop began, and launchd would kill the watcher partway through the one step this whole sequence exists to protect.

The watcher never stops its own unit here. Asking launchd to bootout the job the watcher is running inside would block until that process exits, which it cannot do from inside the call, so the teardown would hang until the grace expired and never reach the VM at all.

### Restarting the watcher does not tear anything down

A signal on its own does not mean the machine is going away. `lerd install`, `lerd update` and `lerd quit` all stop the watcher too, and launchd and systemd deliver those as exactly the same `SIGTERM` a logout does. Tearing the environment down there would stop every container and the Podman Machine VM in the middle of an install.

So lerd marks its own stops. Every path that stops or restarts the watcher writes a short-lived marker first, and the watcher reads it as "this came from lerd" and exits without running the teardown. You will see this in `~/Library/Logs/lerd/lerd-watcher.log`:

```
lerd watcher: received terminated from lerd itself, exiting without teardown
lerd watcher: received terminated, stopping lerd
```

The first is lerd restarting its own watcher. The second is a real logout.

The marker expires after a minute, so a watcher that was killed before it could read one can never leave a later logout suppressed. Booting the watcher out by hand (`launchctl bootout`) is not marked and does run the full teardown, which is the same thing `lerd quit` would have done.

Only `SIGTERM` counts as a logout. Neither launchd nor systemd signals a shutdown any other way, so running `lerd watch` in a terminal and pressing Ctrl-C exits the watcher and leaves everything else running.

Because this runs the full teardown, lerd is left in the stopped state after a reboot, exactly as if you had run `lerd stop`. That is deliberate: `lerd-ui`'s health watcher may still be alive while the machine is powering off, and without the marker it would read every unit being stopped as a crash and fire heal attempts and notifications against the teardown. If [autostart](#autostart-on-login) is enabled the marker is cleared automatically when `lerd-ui` comes back up; otherwise run `lerd start`.

::: tip Linux
None of this runs on Linux, and nothing is missing there. Podman runs natively, so there is no VM whose loss would cost you a crash recovery, and systemd already stops the container units on shutdown honouring the `stop_timeout` each one declares. The watcher simply exits when it is signalled, which also keeps `systemctl --user stop lerd-watcher` meaning what it says.
:::

---

## Several users on one machine (Linux)

lerd is rootless, so every Linux user who runs it has their own stack: their own sites, config, containers and images. Only one of those stacks can serve at a time, because they all want ports 80, 443, 5300 and 7073. lerd turns on linger for the user who installs it, so that user's stack keeps those ports even after they switch user or log out.

The simple way to take turns is `lerd quit` before the next user starts. `lerd stop` is not enough, because it leaves the dashboard and DNS running. When another user's lerd holds the ports, `lerd start` and `lerd install` name that user and say this. `lerd dashboard`, the application launcher and the tray's **Open Dashboard** do the same instead of opening that user's dashboard. A browser tab on `lerd.localhost` still shows whichever user's lerd is running.

To have lerd hand the ports over on its own, every user turns on multi-user mode:

```bash
lerd multi-user enable
```

From then on each user's watcher follows who is on screen. When another user's desktop takes the screen, it stops everything `lerd quit` would, except the watcher itself. When your desktop is back, it starts the stack again once the other user's lerd has let go of the ports, which takes a few seconds. While another user's desktop is on screen, `lerd start` refuses to take their ports and says so. A locked screen still counts as yours. The login screen counts as nobody's, so whichever stack is running keeps running. A stack you stopped by hand stays down when your desktop is back, dashboard and DNS included, until you run `lerd start`. The watcher is what follows the screen, so after `lerd quit`, which stops the watcher too, nothing comes back until your next login or `lerd start`.

On a machine with no screen session, such as a server you only reach over ssh, or WSL, there is nothing to follow, so multi-user mode does nothing there. `lerd multi-user disable` turns it off.

---

## `lerd machine reset` (macOS)

```bash
lerd machine reset        # asks for confirmation first
lerd machine reset --yes  # skip the prompt
```

Recreates the Podman Machine VM. Reach for it only when `lerd start` reports a container-storage error such as `getting graph driver info ... overlay: invalid argument`, which happens after the macOS host is shut down ungracefully while the VM is still running and leaves the VM's container storage corrupt. See [Troubleshooting → Podman Machine overlay-storage error](../troubleshooting.md).

The command stops the VM, removes it (`podman machine rm -f`), and re-initialises it. **Your data is preserved:** lerd bind-mounts every database and site directory to the host, not into the VM, so only the VM's container storage and images are discarded. Images are rebuilt automatically on the next `lerd start`.

::: tip lerd start already tries to self-heal
On macOS, `lerd start` detects this exact error and attempts an automatic recovery first (remount the VM's storage, rebuild the stale containers, retry once). `lerd machine reset` is the manual fallback for when that recovery isn't enough. This command is macOS-only; Linux runs podman natively with no VM.
:::

---

## `lerd machine reclaim` (macOS)

```bash
lerd machine reclaim
```

Returns disk the Podman Machine VM is holding but no longer using.

The VM stores everything in a sparse disk image on the host, and a sparse image only ever grows. When a container image is removed inside the VM the blocks are freed in the guest filesystem, but the host still counts them as allocated, so a VM genuinely using 14 GB can sit on 22 GB of your disk. `lerd machine reclaim` trims the guest filesystem, which hands those blocks back to macOS.

It also caps the VM's systemd journal at 200 MB and vacuums whatever it had grown past that. The journal inside the VM is container and machine noise with no reason to keep weeks of it, and left alone it reached 4 GB on a five-day-old machine. The cap is installed automatically on every `lerd start`, so this only matters on a VM created before lerd shipped it.

Nothing is deleted: containers, images, volumes and site data are all untouched. If you also want the images no container is using, that is `podman image prune` and it is not something lerd does for you.

This command is macOS-only. On Linux podman writes to the host filesystem directly, so there is no image holding freed blocks.

---

## `lerd machine memory` (macOS)

```bash
lerd machine memory          # has the VM run out of memory since it booted?
lerd machine memory 6        # restart the VM with 6 GB, asks for confirmation first
lerd machine memory 2.5      # half GB steps work too
lerd machine memory 6 --yes  # skip the prompt
```

When the Podman Machine VM runs out of memory, its kernel kills whatever is using the most, usually MySQL or a PHP worker, and commands that need them hang or fail. lerd reads the VM's console log on the host and counts those kills since the VM last booted, so checking costs nothing inside the VM.

With no argument the command reports the kills and suggests a size: 2 GB more than the VM has, but never past half of the Mac's memory. With a size in GB it stops the VM, waits up to two minutes for it to report stopped, sets its memory and runs `lerd start`, so every container is stopped for the minute or so that takes. Site data and databases live on the host and are untouched.

The dashboard shows the same finding as a banner while the VM has had kills, with a button that does the restart. The confirm stays open through the restart with its progress, and offers a retry at the same size if it fails. Dismissing the banner holds across reloads until the VM runs out of memory again or reboots. `lerd tui` shows it as a card under Needs attention with the command to run, and leaves the restart to you. `lerd doctor` reports it under Containers & Images. A size you set this way is kept, a smaller one than the default too: from then on `lerd start` raises the VM to that size instead of its default, and never lowers it.

**System → Runtime** in the dashboard sizes the VM with a slider, in a row under the PHP runtime choice and reached from the VM bar and the VM's own row on the Resources card, from 2 GB up to half of the Mac's memory in 512 MB steps, and does the same restart. Below the size container PHP is recommended for on this Mac, it says the VM only fits native PHP, and the PHP runtime picker warns before a switch to containers on a VM that small.

The default depends on the runtime. With native PHP the VM only runs services, so a new VM starts at 2 GB; a first install that picks native in the installer gets that size from the start. With container PHP the default scales with the Mac's memory, from 2 GB to 6 GB.

---

## `lerd machine auto-stop` (macOS)

```bash
lerd machine auto-stop on    # let the VM stay stopped while no container is installed and unpaused
lerd machine auto-stop off   # lerd start keeps it running (the default)
lerd machine auto-stop       # show the setting and what needs the VM
```

Under native PHP the Podman Machine VM only runs containers, and a setup with no service, FrankenPHP or custom container site, or nginx container has nothing for it to do. With auto-stop on, `lerd start` leaves the VM stopped in that case, turning it on stops a running VM that holds no container, and the first thing that does need it, such as `lerd service start mysql`, boots it with a notice. `lerd status` and `lerd doctor` report it as stopped by choice. Linux and the container PHP runtime refuse the setting, since there is either no VM or every site runs in it. See [letting the VM stop](../features/native-runtime.md#letting-the-vm-stop).

---

## Autostart on login

Lerd can boot itself every time you log in. Autostart is a single switch over every lerd-owned systemd user unit on the machine:

- the dashboard (`lerd-ui.service`), project watcher (`lerd-watcher.service`) and system tray (`lerd-tray.service`)
- every container quadlet (`lerd-mysql`, `lerd-nginx`, `lerd-redis`, `lerd-postgres`, `lerd-dns`, `lerd-php*-fpm`, `lerd-mailpit`, `lerd-meilisearch`, `lerd-minio`, `lerd-rustfs`)
- every per-site worker, queue, schedule, horizon, reverb, and stripe-listen unit

```bash
lerd autostart enable      # boot lerd on every login
lerd autostart disable     # stop booting on login
lerd autostart status      # report which one is in force
```

`lerd autostart enable` runs `systemctl --user enable` on the full set; `lerd autostart disable` runs the matching `disable`. On macOS every lerd unit runs under `lerd-supervisor`, so with autostart off the supervisor starts nothing of its own at login and `lerd start` brings lerd up. `lerd install` asks the same question on its Extras page. The dashboard's enabled state is the canonical "is autostart on" indicator surfaced by the UI and tray.

The switch is sticky. A worker you enable later, while autostart is off, stays disarmed as well, so it cannot come back on the next boot ahead of the databases and caches it needs and crash-restart against them.

The same toggle also appears in the **System Tray** menu under **Autostart**; see [System Tray](../features/system-tray.md).

The tray unit (`lerd-tray.service`) is wired to `graphical-session.target` and so requires a desktop environment that reaches that target on login: GNOME, KDE Plasma, and any compositor launched through `uwsm` (Omarchy's Hyprland setup included). Bare Hyprland / Sway / i3 launched without `uwsm` won't autostart the tray; see [System Tray, Autostart](../features/system-tray.md#autostart) for the workaround. Every other lerd unit uses `default.target` and is unaffected.

---

## From the Web UI

The dashboard at `http://127.0.0.1:7073` has **Start** and **Stop** buttons in the header:

- **Start** appears only when one or more core services (DNS, nginx, PHP-FPM) are not running. Clicking it calls `lerd start` via the API.
- **Stop** is always visible while lerd is running. Clicking it calls `lerd stop`.
- The tray's **Quit Lerd** menu item calls `lerd quit` (full shutdown including the UI).

These map one-to-one to the CLI commands above, no special UI-only behaviour.

---

## Status & verification

```bash
lerd status
```

Shows a live snapshot: DNS reachability, nginx, PHP-FPM containers, watcher, host tools, services, certificate expiry, and LAN exposure. Run it after every `lerd start` to confirm everything is healthy. See [Troubleshooting](../troubleshooting.md) if anything is reported as down.

The `[Tools]` section lists the host binaries lerd manages (Composer, mise, the Laravel CLI) with their installed versions, and flags any that differ from the versions lerd currently pins. The same information appears in the web UI under System > Tools, where the pending version on a tool's card is a button that updates that one tool. Apply pending updates from the terminal with:

```bash
lerd tools:update
```

The pins are read from a manifest that is cached for a day, so a newly published pin can take that long to show up on its own. "Check for updates" on the Tools page re-reads it immediately, and a tool that falls behind also raises an `update_available` notification. The dashboard's System health card counts the tools with an update in an **N updates** pill in its Tools section header. Each card on the Tools page has its own **Update** button, and **Update all** in the page header, or that pill, lists the outdated tools with a switch each and updates the ones left on, one at a time, reporting a failure by tool name without stopping the rest.

Tools that are already at their pinned version are left untouched, and tools that are deliberately absent (mise on an nvm-managed setup) are skipped. A mise or nvm you installed yourself is listed when it is the Node manager lerd drives, shown with its version only in `lerd status` and on the Tools page, and is never updated: it has no pin, and `lerd tools:update` leaves it alone. A tool whose version shows as unknown, for example Composer after a `composer self-update`, is re-downloaded at the pinned version.

Each tool is an independent download, so one that cannot be updated does not stop the others. The run carries on and closes with a count of what failed.

### Where the pins come from

The pinned versions live in `internal/tools/tools.yaml`. A copy is embedded in the binary as the offline fallback, and the published one is fetched before a download so a bad pin can be fixed without a release.

Because that file reaches every install without going through a release, a published pin is only honoured when its URL points at a host lerd downloads tools from: `getcomposer.org`, `github.com`, and GitHub's asset hosts. Anything else falls back to the embedded pin. Set `LERD_TOOLS_HOSTS` to a comma-separated list to allow additional hosts, and `LERD_TOOLS_URL` to fetch the manifest from somewhere other than GitHub.

A pin may also carry a `digests` map alongside `assets`, giving the sha256 of each platform's asset:

```yaml
tools:
  mise:
    version: v2026.9.12
    url: https://github.com/jdx/mise/releases/download/{version}/{asset}
    assets:
      linux/amd64: mise-{version}-linux-x64.tar.gz
    digests:
      linux/amd64: b4058dece685259910d3aba5782445996eea79dbdb3cf952a6eb81aadf0373ff
```

Where a digest is given the download is checked against it and rejected on a mismatch. The field is optional, so a manifest without it installs exactly as before, and binaries that predate the field ignore it. Either way a download is written to a temporary file and moved into place only once it is complete, so a failed or rejected download never replaces a working binary.

---

## Cheat sheet

| Situation | Command |
|---|---|
| Just installed lerd | Nothing, `lerd install` already started everything |
| Coming back to your laptop after `lerd stop` | `lerd start` |
| Reboot, autostart disabled | `lerd start` |
| Reboot, autostart enabled | Nothing, happens automatically |
| Free up CPU / RAM during a heavy build | `lerd stop` |
| Full shutdown before a reinstall | `lerd quit` |
| `lerd start` fails with an overlay / graph-driver storage error (macOS) | `lerd machine reset` |
| lerd's VM is holding more host disk than it uses (macOS) | `lerd machine reclaim` |
| lerd's VM keeps running out of memory (macOS) | `lerd machine memory` |
| Verify everything's healthy | `lerd status` |
| Update Composer / mise / the Laravel CLI to their pinned versions | `lerd tools:update` |
| Uninstall a service entirely (data preserved) | `lerd service remove <name>` |
| Uninstall and wipe data (snapshots the databases first) | `lerd service remove <name> --purge` |
| Reinstall a service in place | `lerd service reinstall <name>` |
| Reinstall with fresh data (snapshots the databases first) | `lerd service reinstall <name> --reset-data` |
