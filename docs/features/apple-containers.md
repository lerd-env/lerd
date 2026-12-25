---
title: "Run lerd's services in Apple containers on macOS"
description: "Move MySQL, Redis, Postgres and the other lerd services from the Podman VM to Apple's container runtime, so a service that goes to sleep hands its memory back to macOS."
---

# Apple containers

On macOS every service normally runs inside one Podman Machine VM. A VM keeps the memory it has touched, so when [idle-suspend](../usage/idle-suspend.md) puts MySQL to sleep the container stops but its RAM stays held by the VM. Apple's container runtime starts one small VM per container instead. Stopping a service ends its VM, and its memory goes straight back to macOS.

Measured on an M-series Mac with MySQL 8.4:

|  | Podman VM | Apple containers |
| --- | --- | --- |
| Memory back to macOS when MySQL stops | none | about 1 GB |
| Waking a sleeping service | 0.7 s | 1.6 s |
| Opening a connection | 6.5 ms | 11 to 15 ms |
| Single query, writes | same | same |
| Mixed concurrent load (16 clients) | 22 s | 4.5 s |

::: tip macOS on Apple silicon, with native PHP
Apple containers need an Apple silicon Mac and the [native runtime](native-runtime.md), which runs PHP and nginx on the host so only the services stay in containers. lerd installs Apple's runtime with Homebrew the first time you switch.
:::

## Switching

```bash
lerd container:runtime apple    # move the services to Apple containers
lerd container:runtime podman   # back to the Podman VM
lerd container:runtime          # show the current runtime
```

Or from the dashboard: **System → Runtime → Container runtime**. The installer also asks on a first install that picks native PHP, with Podman as the default. Picked there, Lerd is set up without Podman at all, and `lerd doctor` does not ask for it.

A switch stops the services that are running, rewrites every service for the new runtime and starts them again there, waiting for each to answer. Data directories, config files and published ports stay exactly where they were, so sites keep the same `.env` and see the same databases. Site [Stripe listeners](../usage/stripe.md) and [FrankenPHP](frankenphp.md) sites move with the services, their image built in the new runtime. If a service does not come up, the switch stops what it started and moves everything back to the runtime you had, then says why.

Once everything is on Apple, lerd stops the Podman Machine. Its disk stays on your Mac, so switching back is quick; the dashboard's **Disk** card offers to remove it under **Reclaim disk**, and switching back to Podman then creates a fresh VM. On a Mac without Podman, switching back installs it with Homebrew first.

## What changes

- Each service runs in its own VM with up to 1 GB of memory. The dashboard's **Resources** card lists each one with what it uses, and has no VM bar.
- Apple has no name service between containers and gives a container a new IP each time it starts. lerd writes each service's IP into the hosts file it mounts into every container, so `lerd-mysql` and the other names keep working for dashboards like Adminer.
- A service with a data directory runs as your user, since Apple's file sharing refuses the ownership change an image's entrypoint makes. Files keep your ownership on the Mac either way.
- Container PHP needs the Podman VM, so **System → PHP runtime** offers Container only while services run on Podman.
- Sites in a custom container or custom PHP-FPM container cannot move yet, since host nginx cannot reach them ([#3163](https://github.com/lerd-env/lerd/issues/3163)). The switch names any such site and refuses.

## Troubleshooting

Apple's containers reach the network through macOS's network sharing, where the Podman VM uses its own proxy. After a network change, or with a VPN whose kill switch blocks shared traffic, containers can reach your Mac but nothing beyond it, and pulls or builds stall on "Network unreachable". Restarting Apple's runtime usually brings it back:

```bash
container system stop && container system start
lerd start
```

`lerd doctor` reports when Apple's runtime is not running.
