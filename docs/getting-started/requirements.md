---
title: "System requirements for Linux and macOS"
description: "Check that your Linux distro or Mac can run Lerd. On Linux you need systemd and Podman 4.5 or newer, and most installs pull Podman in for you."
---

# Requirements

## Linux

- **Distribution**: Arch, Debian/Ubuntu, Fedora-based, or omarchy
- **[Podman](https://podman.io/)** 4.5 or newer, rootless, with systemd user session active
- **[crun](https://github.com/containers/crun)**: recommended OCI runtime for rootless Podman
- **DNS resolver**: [NetworkManager](https://networkmanager.dev/) or [systemd-resolved](https://www.freedesktop.org/software/systemd/man/systemd-resolved.service.html) (at least one is required for `.test` DNS)
- **`systemctl --user` functional**: run `loginctl enable-linger $USER` if needed

You rarely need to install Podman yourself: the [apt and dnf packages](./installation#install-via-apt-ubuntu-debian) declare it as a dependency so it comes in with `lerd`, and the script installer detects a missing Podman and offers to install it. Only the Homebrew-on-Linux route expects the distro's Podman to be there already.

### Podman 4.5 minimum

::: warning
Lerd creates the `lerd` podman network with `podman network create --dns`, a flag added in podman 4.5 (April 2023). Older releases fail install with `Error: unknown flag: --dns`. Distribution defaults that ship podman older than 4.5:

| Distro                 | Default podman | Workaround                                                                       |
|------------------------|---------------:|----------------------------------------------------------------------------------|
| Ubuntu 22.04           | 3.4.4          | Install a newer podman from the [Kubic libcontainers OBS repo](https://podman.io/docs/installation#ubuntu-2204-2104-2010-2004) |
| Zorin 17               | 3.4.4          | Same Kubic instructions as Ubuntu 22.04 (Zorin 17 is jammy-based)                |
| Debian 12 (bookworm)   | 4.3.1          | `sudo apt install -t bookworm-backports podman` (ships 4.9+)                     |
| Debian 11 (bullseye)   | 3.0.1          | Upgrade to Debian 12 + enable bookworm-backports                                 |

Fedora 38+, Ubuntu 24.04+, openSUSE Tumbleweed, Arch and CachyOS all ship podman 4.5 or newer out of the box.
:::

::: warning Linger must be enabled
If `systemctl --user` units do not survive logout, run:
```bash
loginctl enable-linger $USER
```
This is required for Podman Quadlet containers to start automatically and persist across sessions.
:::

::: tip crun is the recommended OCI runtime
Most distributions ship `crun` as the default rootless Podman runtime. On Arch-based systems, `runc` is the default and `crun` must be installed separately. While both runtimes work, `crun` is lighter and purpose-built for rootless containers. `lerd doctor` will warn if `crun` is not installed.

```bash
# Arch / omarchy
sudo pacman -S crun

# Debian / Ubuntu
sudo apt install crun

# Fedora
sudo dnf install crun
```
:::

- **`certutil` / `nss-tools`**: for lerd to install the CA into Chrome/Firefox. Only needed when lerd manages DNS for `.test` sites with HTTPS. If you pick the `.localhost` mode at install time the installer skips this package, so immutable hosts like Fedora Silverblue don't need to layer it.
    - Arch: `nss`
    - Debian/Ubuntu: `libnss3-tools`
    - Fedora: `nss-tools`
- **`dnsmasq`**: only on hosts where NetworkManager ends up owning DNS rather than systemd-resolved (some Arch setups). NetworkManager's dnsmasq plugin needs the host binary to route `.test` to lerd; the installer detects this combination and offers the package like any other prerequisite. What counts is which resolver actually owns `/etc/resolv.conf`, not merely whether `systemd-resolved.service` is running: a host where the unit is active but `resolv.conf` is still NetworkManager's falls to the dnsmasq plugin and does need the package. Hosts where systemd-resolved really is the resolver never need it, and the `.localhost` mode skips it entirely since `.localhost` resolves to loopback with no resolver configuration at all.
    - Arch: `dnsmasq`
    - Debian/Ubuntu: `dnsmasq-base`

::: tip Go is only needed to build from source
The released binary is fully static with no runtime dependencies. You do not need Go installed to use Lerd.
:::

## macOS

- **macOS 13 Ventura or later**: Apple Silicon (arm64) or Intel (amd64)
- **[Homebrew](https://brew.sh/)**: used to install lerd and its Podman dependency
- **[Podman](https://podman.io/)**: installed automatically as a Homebrew dependency of `lerd`
- **Podman Machine**: `lerd install` boots and configures it on first run, unless you pick native PHP with [Apple containers](../features/apple-containers.md), which use no Podman
- **Xcode Command Line Tools**: required by Homebrew (`xcode-select --install` if missing)

DNS, the local CA, and nginx are all set up by `lerd install`. No system-level resolver configuration is needed; macOS picks up `.test` lookups from `/etc/resolver/test` which lerd writes for you.

### Podman Machine memory

On first start `lerd` sizes the Podman Machine VM based on your host RAM and PHP runtime, so 8 GB MacBooks aren't squeezed while larger machines get headroom for heavier workloads. Under native PHP the VM only runs services and gets 2 GB on any Mac. Under containers it depends on where workers run: in the PHP-FPM container (exec mode, the default) or each in its own container.

| Host RAM | Native PHP | Containers, exec workers | Containers, worker containers |
|----------|------------|--------------------------|-------------------------------|
| ≤ 8 GB   | 2 GB       | 2 GB                     | 3 GB                          |
| 9-31 GB  | 2 GB       | 3 GB                     | 4 GB                          |
| ≥ 32 GB  | 2 GB       | 4 GB                     | 6 GB                          |

The memory value is a ceiling, not a reservation: the VM only uses what your containers actually request. If the VM runs out of memory the dashboard says so and offers a restart with more. The confirm stays open while the VM restarts, showing each step, and if the restart fails it shows the error with a retry at the same size. You can also do it from the terminal:

```bash
lerd machine memory 6
```

See [`lerd machine memory`](../usage/lifecycle.md#lerd-machine-memory-macos).
