---
title: "Uninstall Lerd on Linux, macOS and Windows"
description: How to uninstall Lerd completely on Linux, macOS and Windows (WSL2), what lerd uninstall removes, what it keeps, and how to clean up what is left.
---

# Uninstall Lerd

To uninstall Lerd, run `lerd uninstall`. It stops every container, removes the systemd or launchd units, the DNS setup, the binary and its `PATH` entry. It first asks what else should go: your data, the images Lerd built, trust in the local CA, the AI assistant setup and the desktop app. Your project code is never touched. Linked sites keep the env values Lerd wrote unless you ask for the originals back.

```bash
lerd uninstall              # asks what to remove, then shows the progress
lerd uninstall --force      # yes to everything, a full cleanup
lerd uninstall --keep-data  # no prompts, keeps config, databases and images for a reinstall
```

Without a terminal and without one of those flags, `lerd uninstall` stops before changing anything, so a script never removes Lerd by accident.

It opens full screen, like the installer, with one short page per question. Pressing Enter through the pages keeps your data for a reinstall and leaves your projects as they are. The images, the certificate trust, the AI assistant setup, the desktop app and the tools Lerd installed are ticked, so they go unless you untick them. What may be yours is not ticked. The last page lists what is removed and what is kept, and nothing is touched before you confirm there. `esc` goes back a page and `q` or `ctrl+c` leaves without changing anything. Your password is asked once, by sudo itself.

While it runs, `d` shows the details. At the end it lists only what is left for you to do, such as a package manager command. What stays on your computer, like the config and data folders or a project's old env file, is in the details, and the full log stays in your temporary folder, for example `/tmp/lerd-uninstall-123.log`. A terminal that cannot show the full screen gets the same questions one line at a time, and there Enter keeps each thing.

## What the questions remove

1. **Config and data**: `~/.config/lerd` and `~/.local/share/lerd`, which hold `sites.yaml`, certificates, bundled binaries and every service's databases. If you delete them and installed global packages through Lerd's `npm`, you can have those moved to your own npm first.
2. **MCP integration**: Lerd's registration in Claude Code, Cursor, Windsurf and Junie, plus the skill and rule files it wrote, globally and in every linked site.
3. **The Lerd CA**: removed from the system and browser trust stores. The CA files themselves stay in the CA directory.
4. **Lerd-built images**, asked when there are any: `lerd-php*-fpm:local` and `lerd-custom-*:local`. Images pulled from a registry, such as MySQL or Redis, stay, since your data lives in bind mounts rather than in them.
5. **The Lerd desktop app** (Linux and macOS): on Linux, asked only when the `sh.lerd.Desktop` flatpak is installed for your user, as the installer does it. It is closed first and every installed branch goes, a development build beside the stable one included. Its own data goes too when you also said yes to 1. A system-wide install stays, remove it with `sudo flatpak uninstall sh.lerd.Desktop`. On macOS it is asked when `Lerd.app` from lerd-desktop is in `/Applications` or `~/Applications`: the app is quit and its bundle removed, and its data in `~/Library/Application Support/Lerd` goes too when you said yes to 1. Only the app itself is touched, never another `Lerd.app`.

6. **Your original env files**: asked only when a linked site's env file differs from its [`.env.before_lerd`](/features/env-setup#automatic-backup). Yes puts the old value back for every key the backup has and keeps keys added since. On no, the copy stays in the project and Lerd prints where.
7. **mise**, asked when the copy in `~/.local/bin` is the one Lerd installed to run Node. It goes with every version of Node, Go, Python and the like that it holds, and the page names them. It is not ticked when it holds more than Node or your shell uses it too. Its config in `~/.config/mise` stays, and a mise you installed yourself is never touched.
8. **System packages Lerd installed** (Linux), such as Podman: only the ones `lerd install` added itself. Installs from before Lerd kept that list are not asked about them. One that another package needs stays, `dnsmasq` and NetworkManager are never removed as your network may use them by now, and Podman is not offered while it has containers that are not Lerd's, or while another user on the machine is set up to run it (an entry in `/etc/subuid`), as their containers are out of sight. The container images Podman downloaded stay on disk, and so do the helper packages that came with it, which `sudo apt autoremove` or `sudo dnf autoremove` offers to clean up. On macOS they are the Homebrew formulas Lerd installed, such as `container` and `nginx`. Homebrew's `podman` and `container` without such a record are offered on their own and not ticked, as they may be yours. Homebrew removes them without a password, and Podman stays while any Podman VM is left. `container` is not offered while it has containers that are not Lerd's, or is not running to tell.
9. **The Podman VM** (macOS): the VM Podman ran the containers in, and its disk with every image in it. It is ticked only when Lerd has a record of creating it, which older installs do not have. It stays, and says why, if it holds containers or volumes Lerd did not create.

`--force` answers yes to the first five. Neither flag restores env files or removes the tools in 7 and 8. `--keep-data` answers no to 1, 4 and 5 and yes to 2 and 3, so a reinstall finds the desktop app already there.

## Why are you leaving?

A plain `lerd uninstall` asks one optional question before the last page: why you are uninstalling, picked from a short list, with a line to add something in your own words. **Skip** is picked already, and with it nothing is sent. An answer goes to `feedback.lerd.sh` once you confirm the uninstall, with only the reason, your words, the Lerd version and the operating system (Windows when Lerd runs under WSL), no install id and no address, so it cannot be tied back to you. `--force`, `--keep-data` and runs without a terminal never ask. The Worker that receives it is in `workers/uninstall-feedback` in the Lerd repository.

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

The uninstall offers to remove the Podman VM and the Homebrew packages Lerd installed, see the list above. Without a terminal to ask, the VM stays; remove it with `podman machine rm` if nothing else uses it.

## Windows (WSL2)

Run `lerd uninstall` inside the distro. It also cleans the Windows side: `lerd.exe` and the `php`, `composer` and `node` shims with their `PATH` entry, the start at login, the Quick access pins, the desktop app's autostart and `lerd://` handler, and, in one administrator prompt, the `.test` DNS rule and the `lerd LAN` firewall rule. After a `--keep-data` uninstall, installing again inside the distro sets that Windows side back up, so `lerd.exe` works from Windows as before.

The Windows side belongs to one distro, the one that set it up last. Uninstalling Lerd in another distro leaves it alone and says so.

Two things are left for you:

- **The Lerd CA** in the Windows trust store. Open `certmgr.msc`, go to **Trusted Root Certification Authorities**, and delete it.
- **The desktop app** in `C:\Program Files\Lerd`. If you used `Install-Lerd.exe`, remove **Lerd** from Add/Remove Programs, which can also delete the WSL distro. After an `install.ps1` install, delete the folder yourself.

To remove the distro and everything in it, run `wsl --unregister <distro>` from PowerShell, for example `Ubuntu-26.04`. That deletes your projects inside it too.

## Leftover files

If Podman was already gone when you uninstalled, service data written inside the rootless namespace can survive. [Uninstall leaves the data directory behind](/troubleshooting#uninstall-leaves-the-data-directory-behind) shows how to remove it. Containers and images in Podman that Lerd did not build are never removed.

To install again later, follow [Installation](/getting-started/installation). After an uninstall that kept your data, `lerd install` in a terminal goes through its questions again with your saved choices already picked: how sites open, the ports, your databases and services, the tools and the extras. Press Enter through them to get the same setup back, or change what you like. A service you untick does not come back, but its data stays, and `lerd service preset <name>` installs it again on top of that data. Without a terminal nothing is asked and everything comes back as it was.
