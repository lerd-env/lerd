---
title: "Uninstall Lerd on Linux, macOS and Windows"
description: How to uninstall Lerd completely on Linux, macOS and Windows (WSL2), what lerd uninstall removes, what it keeps, and how to clean up what is left.
---

# Uninstall Lerd

To uninstall Lerd, run `lerd uninstall`. It stops every container, removes the systemd or launchd units, the DNS setup, the binary and its `PATH` entry, then asks whether to delete your data, the MCP integration, the local CA and the images Lerd built. Your project code is never touched. Linked sites keep the env values Lerd wrote unless you ask for the originals back.

```bash
lerd uninstall              # asks before each optional step
lerd uninstall --force      # yes to everything, a full cleanup
lerd uninstall --keep-data  # no prompts, keeps config, databases and images for a reinstall
```

Without a terminal and without one of those flags, `lerd uninstall` stops before changing anything, so a script never removes Lerd by accident.

## What the prompts remove

1. **Config and data**: `~/.config/lerd` and `~/.local/share/lerd`, which hold `sites.yaml`, certificates, bundled binaries and every service's databases. Global npm packages installed through Lerd's `npm` are offered a reinstall into your own prefix first.
2. **MCP integration**: Lerd's registration in Claude Code, Cursor, Windsurf and Junie, plus the skill and rule files it wrote, globally and in every linked site.
3. **The Lerd CA**: removed from the system and browser trust stores. The CA files themselves stay in the CA directory.
4. **Lerd-built images**: `lerd-php*-fpm:local` and `lerd-custom-*:local`. Images pulled from a registry, such as MySQL or Redis, stay, since your data lives in bind mounts rather than in them.
5. **The Lerd desktop app** (Linux and macOS): on Linux, asked only when the `sh.lerd.Desktop` flatpak is installed for your user, as the installer does it. It is closed first and every installed branch goes, a development build beside the stable one included. Its own data goes too when you also said yes to 1. A system-wide install stays, remove it with `sudo flatpak uninstall sh.lerd.Desktop`. On macOS it is asked when `Lerd.app` from lerd-desktop is in `/Applications` or `~/Applications`: the app is quit and its bundle removed, and its data in `~/Library/Application Support/Lerd` goes too when you said yes to 1. Only the app itself is touched, never another `Lerd.app`.

6. **Your original env files**: asked only when a linked site still has Lerd's values and a [`.env.before_lerd`](/features/env-setup#automatic-backup) beside its env file. Yes puts the old value back for every key the backup has and keeps keys added since. On no, the copy stays in the project and Lerd prints where.

`--force` answers yes to the first five. Neither flag restores env files. `--keep-data` answers no to 1, 4 and 5 and yes to 2 and 3, so a reinstall finds the desktop app already there.

## Why are you leaving?

Once you confirm a plain `lerd uninstall`, before anything is removed, Lerd asks one optional question: why you are uninstalling, picked from a short list, with room for a sentence of your own. Pressing Enter skips it and nothing is sent. Arrow and other navigation keys are ignored, so pressing them and then Enter is still a skip. An answer goes to `feedback.lerd.sh` with only the reason, your words, the Lerd version and the operating system (Windows when Lerd runs under WSL), no install id and no address, so it cannot be tied back to you. `--force`, `--keep-data` and runs without a terminal never ask. The Worker that receives it is in `workers/uninstall-feedback` in the Lerd repository.

## Linux

It stops the watcher before it touches DNS, since the watcher would otherwise repair the setup it sees disappear, and if the watcher cannot be stopped, the uninstall ends there without changing anything. `lerd uninstall` also removes the `lerd` Podman network, the watcher, the desktop entry, the `lerd0` DNS interface and its NetworkManager rule, and `/etc/sysctl.d/99-lerd-ports.conf`. It restores systemd-resolved's fallback DNS servers if Lerd turned them off. On Omarchy it takes the Lerd Glance widget off the bar.

If Lerd came from a package, the binary stays for the package manager to remove, and `lerd uninstall` prints the command:

```bash
sudo apt remove lerd    # Debian, Ubuntu
sudo dnf remove lerd    # Fedora
```

On Fedora and Ubuntu 26.04, which build the initramfs with dracut, run the `sudo dracut -f` it prints so the lowered port setting stops applying at boot.

## macOS

`lerd uninstall` removes the launchd agents, the units lerd-supervisor runs (nginx, DNS, the dashboard, the watcher, the native PHP pools and every worker), the `.test` resolver, the containers, the Lerd app in `~/Applications` and the binary. A later `lerd install` writes them all back and starts them, the native PHP pools your sites use included, so a reinstall serves your sites without a `lerd start`. A reinstall over an uninstall from an older lerd, which left those units behind marked disabled, turns nginx back on when autostart is on. With Homebrew, finish with:

```bash
brew uninstall lerd
```

If another tool such as Laravel Herd had its own `/etc/resolver/test` when Lerd took over `.test`, that file is put back. If it cannot be, the uninstall stops there and names the saved copy. Start Herd again afterwards so it can take ports 80 and 443.

A resolver replaced by Lerd 1.40.0-beta.1 or older was not saved. Let Herd or Valet write it again, for example with `valet install`.

The Podman machine stays. Remove it with `podman machine rm` if nothing else uses it.

## Windows (WSL2)

Run `lerd uninstall` inside the distro. It also cleans the Windows side: `lerd.exe` and the `php`, `composer` and `node` shims with their `PATH` entry, the start at login, the Quick access pins, the desktop app's autostart and `lerd://` handler, and, in one administrator prompt, the `.test` DNS rule and the `lerd LAN` firewall rule. After a `--keep-data` uninstall, installing again inside the distro sets that Windows side back up, so `lerd.exe` works from Windows as before.

Two things are left for you:

- **The Lerd CA** in the Windows trust store. Open `certmgr.msc`, go to **Trusted Root Certification Authorities**, and delete it.
- **The desktop app** in `C:\Program Files\Lerd`. If you used `Install-Lerd.exe`, remove **Lerd** from Add/Remove Programs, which can also delete the WSL distro. After an `install.ps1` install, delete the folder yourself.

To remove the distro and everything in it, run `wsl --unregister <distro>` from PowerShell, for example `Ubuntu-26.04`. That deletes your projects inside it too.

## Leftover files

If Podman was already gone when you uninstalled, service data written inside the rootless namespace can survive. [Uninstall leaves the data directory behind](/troubleshooting#uninstall-leaves-the-data-directory-behind) shows how to remove it. Containers and images in Podman that Lerd did not build are never removed.

To install again later, follow [Installation](/getting-started/installation). A `--keep-data` uninstall brings your sites and databases back as they were.
