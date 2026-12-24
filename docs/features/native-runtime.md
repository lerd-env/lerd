---
title: "Run PHP natively on macOS without the Podman VM"
description: "Speed up PHP on macOS by running PHP-FPM and nginx directly on your Mac instead of inside the Podman VM. Includes benchmarks and the known gaps."
---

# Native runtime

On macOS your project lives on the host and is mounted into the Podman VM, so a containerised PHP crosses that boundary for every file it reads. The native runtime removes the boundary: PHP-FPM, the CLI, composer and the workers all run directly on the host, and so does nginx, while the services stay in containers.

Measured on an M-series Mac against a Laravel 11 app with Horizon, Filament and Cashier, both runtimes with the framework caches warm:

|  | Container | Native |
| --- | --- | --- |
| Warm request | 61 ms | 55 ms |
| 100 requests, 10 concurrent | 62 rps | 238 rps |

Single requests are close because a warmed framework touches few files. The gap opens under concurrency, which is where the mount contention shows. The underlying difference, same PHP process, 2000 files: `stat` costs 108 ms in a container against 4 ms on the host, and `include` 320 ms against 31 ms.

::: tip macOS only
The native runtime is macOS only. The installer offers it as the default answer on a first install, while `lerd install` on its own keeps containers; switching either way is a single command.
:::

## Switching

```bash
lerd php:runtime native      # move PHP onto the host
lerd php:runtime container   # back to the containers
lerd php:runtime             # show the current runtime
```

Or from the dashboard: **System → PHP runtime**. Either way, a move to native offers to remove the PHP-FPM images once the switch has succeeded, which reclaims the disk they hold; they are built again if you ever switch back, every missing version at once. In a terminal it is a question that defaults to no. With no terminal to ask in, the command prints a hint instead, and `lerd php:runtime native --remove-images` removes them without asking, on an install that is already native too. The offer is only made in that direction, since on the container runtime those images are what serves every site.

`lerd cleanup` keeps the image of every installed PHP version, so this offer is the way to get that disk back. Most of it sits in the base images they were built on, so removing them also sweeps those bases straight away. With automatic cleanup turned off (`lerd cleanup auto off`) that sweep is skipped, and the bases keep their layers until you run `lerd cleanup`. On macOS the space stays inside the Podman Machine disk until `lerd machine reclaim` returns it, and the command says so after removing them.

With PHP native, the services can also leave the Podman VM: [Apple containers](apple-containers.md) runs each in its own small VM that hands its memory back to macOS when it sleeps.

The setting is install-wide, not per site. The FPM container is shared by every site on a PHP version, so sites cannot be moved one at a time.

Switching rewrites each site's `.env` so its services point at the loopback addresses and published ports a host process can reach, regenerates the vhosts, drops the framework config caches so they re-read those files, and restarts the workers. Going native also stops the shared FPM containers, which have nothing left to serve. Going back reverses all of it. The sites about to be rewritten are named first, and a site whose database is [not one of lerd's](env-setup.md#runs-lerd-starts-itself) keeps that connection.

A switch that fails once the new runtime is already saved, for example when a native PHP-FPM will not start, switches back to the runtime you had and says so in its error, rather than leaving the install pointed at a runtime nothing serves. If switching back fails as well, the error names both, and `lerd php:runtime` with the old mode finishes the job.

Each PHP version gets one native listener, the same way the FPM container is shared. It runs under `lerd-supervisor` as `lerd-native-php<version>`, which restarts it if it dies, and writes to `~/Library/Logs/lerd/`.

When a listener's definition or config changes, on an upgrade or a reinstall, lerd replaces the running pool, and leaves one already serving what is on disk alone. `lerd stop` leaves listeners running; `lerd uninstall` stops every one before it removes their files, so none is left running with nothing to manage it. A listener an older lerd left as a launchd job moves to the supervisor the next time lerd starts it.

The pools run on demand: a version nothing has asked for in a minute drops to zero worker processes instead of holding several resident, which matters on a laptop where sites sit untouched for hours. The first request after that pays a fork, not a warm-up, because the master process owns the opcache shared memory and keeps it across idle periods.

nginx keeps its connections to a native pool open and reuses them rather than opening one for every request: up to eight idle per worker when nginx runs in its container, and up to 24 on each of its four workers when it runs on the host, so a burst no longer runs the Mac out of ports. Each connection crosses the Podman machine's network to reach the host, and under load a connection opened per request was now and then dropped there and answered with a 504 after five seconds. A kept connection holds a PHP worker while it stays open, so a pool allows up to 128 of them, and on the host the 96 nginx can keep leave room for the profiler's own connection; on demand it still forks only for a connection that arrives, and nginx lets an idle one go after ten seconds.

FrankenPHP sites, custom containers and host-proxy sites are unaffected either way: they never used the shared FPM container. That goes for their commands too. In a FrankenPHP, custom-FPM or PHP-carrying custom container site, `php`, `composer`, `artisan` and the other shims run in the site's own container, where its `.env` hosts resolve, and lerd mounts its composer, composer's home and the project's worktrees checked out beside it into FrankenPHP containers for that. A worktree added after the container started is mounted the first time a command runs in it, which restarts the container once, and a removed one is dropped from the container's definition so its next start doesn't fail on a missing folder. A host-proxy site, a custom container without PHP, and any folder that is not a site keep running PHP on your machine.

Moving one site between the two moves where its PHP runs, whether that is `lerd runtime frankenphp` or `lerd runtime fpm`, the MCP `site_runtime` tool, or lerd dropping a FrankenPHP site back to FPM for a PHP version FrankenPHP has no image for. Each of those reruns `lerd env` and the site's `.env` points at the addresses the new side can reach. A FrankenPHP site in worker mode restarts its container afterwards, since Octane reads `.env` once when it boots.

## nginx on the host

Moving PHP to the host takes nginx with it, so a request no longer crosses the Podman machine twice, in to nginx and back out to PHP-FPM. `lerd php:runtime native` installs Homebrew's nginx when it is missing and runs it under `lerd-supervisor` as `lerd-nginx`, on lerd's own config, listening on the loopback ports the port forward relays 80 and 443 to, with the Mac's own paths for certificates and your overrides. Switching back brings the nginx container back the same way. Both directions say which way nginx moved.

nginx stays in its container when Homebrew is not installed, when a site runs in a container lerd cannot publish for it (a custom container or a custom FPM) or is a FrankenPHP site with worktrees, when lerd's data folder has a space in its path, or when `config.yaml` sets `nginx.runtime: container`. Where nginx runs changes only on `lerd php:runtime` and `lerd install`: while it runs on the host, linking a custom container or custom FPM site, or adding a worktree to a FrankenPHP site, is refused with a hint to run `lerd php:runtime container` first. A worktree made with plain `git worktree add` there is left unserved, with the same hint in the watcher's log. When native PHP would take nginx to the host and something keeps it in its container, `lerd php:runtime`, `lerd install`, `lerd status` and `lerd doctor` name the reason. The port forward the host's nginx needs asks for your password, so run `lerd install` in a terminal for it. With `nginx.http_port` and `nginx.https_port` both at 1024 or above there is nothing to forward, so nginx listens on those ports itself, needs no password and leaves 80 and 443 to another proxy. A LAN exposure toggle rewrites the host's nginx configs and reloads it, so a port other than 80 and 443 follows the new bind at once.

A FrankenPHP site keeps its own container and is served by the host's nginx too. While nginx runs on the host, lerd publishes the container on a loopback port, claimed once per site from 18000 and kept in the site registry, and the site's vhost proxies to `127.0.0.1` on that port while nginx runs on the host, by container name while nginx runs in its container. A FrankenPHP site with worktrees keeps nginx in its container, since a worktree is served by PHP-FPM while its commands run in the site's container, and the shared FPM containers for the versions those worktrees use keep running on the native runtime. Moving nginx to the host, and resuming a paused FrankenPHP site there, restarts the container when it does not publish its port yet. A hand-edited `_default.conf` is kept as it is, written in the host's form while nginx runs there and restored to the original when nginx moves back. Service domains proxy to the loopback port each service publishes, and follow it when `lerd service port` or lerd itself moves that port. Your per-site overrides in `custom.d` are loaded as they are and never rewritten, so one that names a container, such as `proxy_pass http://lerd-redis:6379`, or `host.containers.internal`, needs `127.0.0.1` and the published port on the host instead.

While nginx runs on the host, Homebrew's nginx is listed under **System → Tools** with the version Homebrew would upgrade it to, and its update runs `brew upgrade nginx` and restarts lerd's nginx. Podman is listed there too, for its version only: lerd never upgrades it, so that stays yours to run.

## Letting the VM stop

With PHP and nginx on the host, the Podman machine only runs what is still a container: services, FrankenPHP and custom container sites, nginx when something keeps it in its container, and the FPM containers a FrankenPHP site's worktrees use. When none of those is installed and enabled, the VM holds memory and CPU for nothing, so lerd can leave it stopped:

```bash
lerd machine auto-stop on    # let the VM stay stopped while no container is installed and unpaused
lerd machine auto-stop off   # back to the default, lerd start keeps it running
lerd machine auto-stop       # show the setting and what needs the VM right now
```

Or from the dashboard: **System → Runtime → Stop the VM when unused**. It is off by default, and `config.yaml` keeps it as `machine_auto_stop: true`.

With it on and no container service or site installed and unpaused, `lerd start` leaves it stopped, and turning it on stops a VM that is running. Neither stops a VM that still runs a container, one of your own included, and they say so instead. This goes by what is installed and not paused, not by what is busy: an idle service that is only asleep still holds the VM up, since waking it from a stopped VM would add a boot to its first request. Pausing the last service is enough: the next `lerd start` stops the VM. Starting anything already installed that runs as a container, a paused service from the dashboard or `lerd service start`, linking a FrankenPHP site, boots the VM first and says why, so nothing has to be turned off to get it back. A `lerd start` that restores a container site's or a service's missing unit, as after a reinstall, boots the VM for it too. `lerd status` shows the VM as stopped by choice, `lerd doctor` reports podman as stopped by choice rather than failing it, and waking from sleep no longer restarts a VM that is meant to be down.

Adding a new container service is different: it would bring back the VM you chose to stop, so while the VM is stopped by choice the dashboard closes the service store. Add a service, Discover, the command palette, the site wizard and a site's suggested services offer no presets, and say why where the store would be; an external database server stays on offer, since it needs no VM. `lerd service preset`, a first `lerd service start` of a service never installed, linking a site that would install one, and the same calls from the dashboard API and MCP are refused with a pointer to `lerd machine auto-stop off`. Container PHP runs every site in the VM, so the Container/Native switch under System, Runtime is hidden in the same state, and `lerd php:runtime container` is refused with the same pointer. Turn auto-stop off and everything comes back.

The setting only exists on macOS with native PHP. Linux runs containers without a VM, and on the container runtime every site is served from it, so `lerd machine auto-stop on` is refused there with the reason, and the dashboard does not show the toggle.

## Installing and updating

The builds are downloaded, not compiled here. Switching to the native runtime fetches whatever versions your sites run, verifying each against a published sha256, and `lerd use <version>` fetches one on demand:

```bash
lerd use 8.4                 # fetch the native build for 8.4 and make it the default
lerd php:update              # move every installed version to the newest patch
lerd php:update 8.4          # just this one
lerd php:list                # what is installed for the active runtime
```

Installing a version from the dashboard (**System → PHP → Install**) does the same: it fetches the native build and starts its listener, rather than building an image the native runtime would never use. Its list offers only the versions with a native build published for your Mac, so a new PHP release shows up there once its build is. `lerd start` fetches the default version and any version a site runs that is missing, the way the container runtime builds the default's image. If a build is republished under the same version, a download that fails its checksum against the cached pins re-reads them once before giving up.

Builds are published per PHP patch, so `8.4.24` and `8.4.25` are separate downloads and lerd pins one of them per minor. `lerd php:update` re-reads the pins past their cache, which matters because the passive check only looks once a day and the point of running it by hand is to find out now.

`php:update` follows the runtime, so it is one command either way: on the container runtime it rebuilds the FPM images from the newest base, which is what `lerd php:rebuild` does.

New patches arrive without a lerd release. The pins live in a manifest lerd reads at runtime, so a PHP released this week is offered to every install within a day of being built.

A patch is sometimes rebuilt without PHP itself changing, which is what happens when the engine-level extension beside it is fixed. The version is then the same on both sides and cannot say whether you hold that build, so each pin also carries the date it was published and lerd records it next to the binary. An update is offered when either the patch or that date moves, which means a rebuild reaches you the same way a new patch does.

The binaries land in `~/.local/share/lerd/bin` as `php-native-<version>`, with their loadable extensions in `~/.local/share/lerd/native-php/<version>/modules`. Extensions are kept per version because they are named for the extension rather than the build, and a module only loads into the PHP it was compiled against. An update replaces the binary and its extensions together and then restarts the pool, since a running pool holds both open and keeps serving what it started with.

**System → PHP** follows the runtime too. A version here offers **Remove**, plus **Update build** once a newer build is published, and nothing that names an image: there is no base to rebuild, no ports to map and no container to open a shell in. Update is `php:update` for that one version, downloading the published build and restarting its pool, and Remove takes the host build down and deletes its binaries, extensions and generated pool config, which is what it takes for the version to actually leave the list. The published builds are cached for a day; **Check for updates** in the page header reads them again right away.

## What stays the same

`php:ini` still edits the same files: the native runtime reads the shared, per-version, mail and xdebug fragments through `PHP_INI_SCAN_DIR`, so a setting applies whichever runtime you are on. Workers get the same files, so a queued job sees exactly what `lerd php` does. Xdebug works, shipped as a loadable extension alongside the binary. `dump()` and `dd()` capture works too, with the bridge reading its assets from their host copies. nginx keeps serving and terminating TLS, so HTTPS, domains, worktrees and site groups are untouched. PHP trusts lerd's certificates the way the containers do: curl and the openssl stream wrapper read a bundle of the root certificates macOS ships in its system keychain plus lerd's CA, so public hosts verify against the roots macOS itself trusts, and a request from one site, or one of its workers, to another `.test` site verifies without turning TLS checks off. Roots you added to the keychain yourself are not included.

## What is captured

`dump()` and `dd()` work: the debug bridge is plain PHP and reads its assets from their host copies. Xdebug and pcov ship as loadable extensions beside the binary, so `xdebug:on` and coverage runs behave as they always have, and SPX is compiled in, so the profiler works too.

The Debug window's query lens captures too. Those queries come from `lerd_devtools`, an engine-level extension the PHP image compiles in; the published builds ship it as a loadable object beside the binary, built against that exact PHP, and the runtime loads it automatically. A build that does not carry one leaves the lens empty, and the site doctor says so rather than letting it look broken.

## Known gaps

The extension set is fixed at build time, so `lerd php:ext add` has nothing to add to. The build carries the same set the image does, including intl, imagick, mongodb, redis, soap, xsl and SPX, so this bites only a project needing something outside it. The site doctor reports the drift before you hit it at runtime, and container mode remains the escape hatch.

Extensions that cannot be compiled into a static binary, Xdebug and pcov among them, ship as loadable `.so` files beside it instead. That is a packaging detail rather than a limitation: both load and behave normally.

`lerd php:ext` and `lerd php:pkg` refuse here, and `lerd shell` says there is no container to enter rather than starting one. `lerd doctor` follows the runtime as well: it reports the builds installed on the host instead of the FPM images, since there are none to inspect and the rebuild it would otherwise name refuses here. Switching a site's PHP version, with `lerd isolate`, the dashboard or MCP, checks for the version's host build the same way, and when one is missing says so and how to fetch it rather than suggesting a rebuild.

An `env_provider` is refused here, since its output is secret and the native runtime has no tmpfs to keep it in. [Instances](../usage/instances.md) work: their values are not secret, so lerd writes each one to a file only you can read under its run directory, and requests, workers and console commands load it as they do in a container. A console command in an app with instances refuses to run without `-i`, as it does there.

A version with no published native build cannot be installed at all, and the native runtime needs PHP 8.1 or newer. Switching names the sites standing in the way rather than failing one at a time.
