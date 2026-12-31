---
title: Install Lerd on Linux, macOS and Windows
description: "Install Lerd with one command: curl -fsSL https://lerd.sh/install.sh | bash on Linux, Homebrew on macOS, Install-Lerd.exe on Windows. Packages for apt, dnf and Homebrew too."
---

# Installation

To install Lerd on Linux, run `curl -fsSL https://lerd.sh/install.sh | bash`, then `lerd link` inside a project to serve it at `https://<name>.test`. On macOS use Homebrew (`brew install lerd-env/lerd/lerd`, then `lerd install`), and on Windows run [Install-Lerd.exe](/getting-started/windows). Lerd needs Podman and, on Linux, a systemd distro, see [Requirements](/getting-started/requirements).

## Linux

::: warning Requires systemd
Lerd runs every container as a Podman Quadlet and every worker as a systemd user service, so a systemd-based distro is required. OpenRC (Gentoo, Artix-openrc, Alpine), runit (Void, Artix-runit), s6, and sysvinit-based distros (Devuan) are not supported.

Tested and known-good: Ubuntu, Fedora, Arch, Debian, Mint, Pop!_OS, openSUSE, CachyOS, Omarchy. Any systemd distro should work.
:::

### One-line installer (recommended)

::: code-group

```bash [curl]
curl -fsSL https://lerd.sh/install.sh | bash
```

```bash [wget]
wget -qO- https://lerd.sh/install.sh | bash
```

```bash [From source]
git clone https://github.com/lerd-env/lerd
cd lerd
make build
make install            # installs to ~/.local/bin/lerd
make install-installer  # installs lerd-installer to ~/.local/bin/
```

:::

The installer downloads the latest `lerd` binary for your architecture (amd64 / arm64), puts it in `~/.local/bin/lerd` and starts `lerd install`, which asks a few questions and does the rest. Given an older release, it leaves the job to the installer that release shipped with.

::: info Setup asks for sudo once, up front
Missing packages come first, if you let Lerd install them. Everything else `lerd install` needs root for happens in one step at the very start, before any downloading or container work: the unprivileged-port sysctl so nginx can bind 80 and 443, systemd linger so your containers survive logout, and a passwordless sudoers rule for the DNS resolver operations. It runs as `sudo lerd bootstrap --system`, the same command the apt package runs as root, so both routes apply identical settings. With `nginx.http_port` and `nginx.https_port` both at 1024 or above in `config.yaml`, `lerd install` leaves the port sysctl alone, since Podman can publish those ports without it. The mkcert CA is trusted in the system store the same way once it has been generated.

Running `lerd install` over an installed Lerd reuses what is already in place and only asks about what is new, and if a step cannot run through `sudo` it falls back to prompting for each one separately. Uninstalling takes the sudoers rule and the CA back out, so both last exactly as long as lerd does, including a rule a package's `lerd bootstrap --system` wrote.
:::

After install, reload your shell or open a new terminal so `PATH` takes effect.

On Omarchy a fresh install also turns the system tray off (`lerd tray off`) and adds the [Lerd Glance](https://github.com/lerd-env/lerd-omarchy-glance) plugin to the bar, which shows the same state where Omarchy already keeps it. `lerd tray on` brings the tray back.

`lerd install` will:

1. Put `~/.local/bin` on your shell's `PATH` (bash, zsh or fish), offer to install the packages it is missing (Podman, and for `.test` domains `certutil` and what your resolver needs), and check that the host ports lerd binds first (HTTP 80, HTTPS 443, DNS 5300) are free
2. Create XDG config and data directories
3. Create the `lerd` Podman network
4. Download static binaries: Composer, mise and the Laravel CLI. PHP comes with lerd too: a PHP you already have is left alone and not used for your sites
5. Generate the local CA and trust it in your system and browser stores
6. Write and start the `lerd-dns` and `lerd-nginx` Podman Quadlet containers
7. Enable the `lerd-watcher` background service (auto-discovers new projects)
8. Add `~/.local/share/lerd/bin` to your shell's `PATH`

At a terminal this runs in a full-screen view. It asks everything first, a few short pages with only the questions that apply to your machine, and nothing is changed until the last one:

- **Sites**: `https://myapp.test` or `http://myapp.localhost`, and other ports when another program holds 80 or 443.
- **Packages**, when some are missing: Lerd installs them with your package manager, or tells you the command to run yourself.
- **PHP** and **Containers**, on macOS: PHP on your Mac or in containers, services in the Podman VM or in Apple containers, and how much memory the VM gets.
- **Database** and **Services**, on a first install: the picked ones are downloaded and started at the end of the install, so your first site can use them right away. The list is the service store's own. When the store is slow or out of reach, Lerd lists the services an earlier install saved, and only a machine that never reached it leaves the pages out; you can add services at any time later.
- **Tools** and **Extras**: Node.js, Lerd's database clients over the ones you already have, the desktop app, AI assistants, and whether Lerd starts when you log in (on by default; `lerd autostart` changes it later).

**enter** goes on, **esc** goes back and **q** or **Ctrl+C** quits (only **Ctrl+C** on the password page, so a password typed early cannot quit). If something needs root, the last page says what for and `sudo` asks for your password once; Lerd never sees it. A run with nothing left to ask goes straight to the install.

Then a progress bar shows the phases it goes through and what it is doing right now.

- **d** shows the details, every line the install prints, and **↑/↓** scrolls them, with the latest output of an image build under its row and all of it when one fails.
- If a step needs your password again, the view steps aside for it and comes back afterwards.
- A problem the install can live with is marked ⚠ and listed at the end. One it cannot stops it, shows the reason, and **enter** tries again.
- When it is done you can open the dashboard, in the desktop app if you have it and in the browser otherwise, or close.

What it printed is kept in `~/.local/share/lerd/install.log`, including the full output of each image build. In a pipe, a script or with `TERM=dumb` the install prints plain lines instead, as does `--unattended`.

The downloaded tools are pinned to explicit versions, so a fresh install always gets the same Composer, mise and Laravel CLI regardless of what upstream shipped that day. The pins live in a small manifest published in the lerd repository: the binary fetches it before downloading and falls back to its embedded copy when offline, so a broken pin can be fixed for every install without waiting for a release. Downloads retry transient network and server errors with a short backoff, and a stalled transfer is cancelled and retried instead of hanging, so a momentary CDN hiccup doesn't abort the install. Already-installed tools are never touched by an upgrade; `lerd status` shows their versions and `lerd tools:update` brings them to the current pins when you want that. That includes the mise lerd installs as the Node manager when the host has none; a mise you installed yourself stays yours, and lerd never lists or replaces it.

::: info Running alongside Laravel Herd or another local stack
If another tool is already serving sites on ports 80/443 (Laravel Herd, a system nginx/Apache) or holding the DNS port, install prints a warning naming each busy port and how to find the process.

On a first install it then offers to serve your sites on high ports instead, 18080 and 18443 when they are free. Say yes and both tools run side by side, with your sites at `https://myapp.test:18443`. To choose the ports yourself, or to install from a script, pass them:

```bash
curl -fsSL https://lerd.sh/install.sh | bash -s -- --http-port 18080 --https-port 18443
# or, with the lerd binary already there
lerd install --http-port 18080 --https-port 18443
```

The options are for a first install, or one after an uninstall. Once lerd is installed, `lerd nginx:ports` changes them, and moves your sites along. Press Enter at the question to keep 80 and 443. Install then continues, so stop the other stack to free the ports, otherwise `lerd-nginx` and `lerd-dns` will fail to start. When `lerd-nginx` cannot start, install finishes the rest of its setup and then exits with an error naming the busy port, instead of reporting a complete installation; free the port and run `lerd install` again.

On macOS, Lerd also takes over `.test` by replacing `/etc/resolver/test`, so Herd's or Valet's sites stop resolving. It warns you, saves their file and puts it back on `lerd uninstall` or `lerd dns:disable`. Linking a project updates its `.env` for Lerd's services and saves the original as [`.env.before_lerd`](/features/env-setup#automatic-backup).
:::

---

### Install from a local build

If you built from source and want to skip the GitHub download:

```bash
make build
bash install.sh --local ./build/lerd
```

---

### Install via apt (Ubuntu/Debian)

Lerd is published to a Launchpad PPA, so you can install and update it with your package manager. The PPA publishes for every Ubuntu release in standard support and for the current development release; on one of those:

```bash
sudo add-apt-repository ppa:lerd/lerd
sudo apt update
sudo apt install lerd
```

::: warning On other Ubuntu releases
On a release the PPA does not publish for, `add-apt-repository` leaves behind a source entry that fails every later `apt update` with `does not have a Release file`. Remove it with `sudo add-apt-repository --remove ppa:lerd/lerd` and use the [script installer](#one-line-installer-recommended) instead.
:::

The package installs the binary to `/usr/bin/lerd` and finishes setup automatically: its maintainer script enables the unprivileged-port sysctl and systemd linger, then runs `lerd install` for your user, so the stack comes up straight away and again at every boot. `.test` DNS and HTTPS are configured with no prompt because the package sets up the sudoers rule and trusts the mkcert CA as root.

Updates come through apt like any other package:

```bash
sudo apt upgrade
```

A package-installed lerd lives under `/usr`, so `lerd update` (which self-replaces a `~/.local/bin` install) detects it and defers to your package manager instead of fighting it.

The setup steps behind the package are not Debian-specific: `lerd bootstrap` recognises the Debian, Fedora, Arch and openSUSE trust store layouts and picks whichever the system uses, so the same flow serves the deb and rpm packages alike and will serve a future AUR package. On distros with no writable system trust store (NixOS), it prints where the CA lives so you can trust it declaratively.

It is also not package-specific. A normal `lerd install` runs the same `lerd bootstrap` steps through `sudo` rather than through a maintainer script, so the machine ends up in the same state however you installed.

---

### Install via dnf (Fedora)

Lerd is published to the [`georged/lerd`](https://copr.fedorainfracloud.org/coprs/georged/lerd/) Fedora COPR, which builds for every Fedora release in standard support and for rawhide (the project follows Fedora branching, so new releases are picked up automatically):

```bash
sudo dnf copr enable georged/lerd
sudo dnf install lerd
```

The package behaves exactly like the apt one: it installs the binary to `/usr/bin/lerd`, its scriptlet runs the same root-level bootstrap and per-user install, and `.test` DNS and HTTPS come up with no prompt.

Updates come through dnf like any other package:

```bash
sudo dnf upgrade
```

As with apt, a package-installed lerd lives under `/usr`, so `lerd update` defers to your package manager.

---

### Install via Homebrew

Homebrew on Linux works too:

```bash
brew install lerd-env/lerd/lerd
lerd install
```

Unlike on macOS, Podman is not pulled in as a Homebrew dependency: lerd integrates with the distribution's own Podman, so install that with your package manager first. Homebrew itself needs its usual Linux prerequisites, notably a C compiler such as gcc, even though the formula only unpacks a prebuilt binary. If Homebrew refuses the tap as untrusted, run `brew trust lerd-env/lerd` once.

Update with `brew upgrade lerd`. Homebrew installs every version into its own directory, so an upgrade moves the binary; the formula repoints the user services and the shims at the new location as part of the upgrade and restarts the daemons, so an unattended upgrade leaves nothing broken behind it. The rest of the environment is reapplied by the first lerd command you run at a terminal afterwards.

---

### Update

```bash
lerd update
```

Fetches the latest release from GitHub, downloads the binary for your architecture, and atomically replaces the running binary. No restart needed.

At a terminal it shows what is new and asks before it starts. Then the same full-screen view as the install shows the progress. Your saved choices stay, so it only asks about something new, before anything runs, and `sudo` asks for your password first if a step needs it. In a script or a pipe it prints plain lines.

It also fetches a one-line file attached to every release, `update-linux-amd64.txt`, `update-darwin-arm64.txt`, `update-wsl-amd64.txt` and so on depending on where it runs and the CPU, and the installer fetches `install-wsl-amd64.txt` or `install-wsl-arm64.txt` when it runs under WSL. Nothing about you or your machine is sent; the GitHub download counts of those files are only how lerd tells updates apart from new installs, and WSL apart from native Linux, since they all download the same archives. Homebrew fetches none of them, so a `brew upgrade` counts as an install.

This applies to script and source installs in `~/.local/bin`. On a packaged install the binary is owned by apt or dnf, so `lerd update` prints that package manager's upgrade command instead of self-replacing; a Homebrew install updates with `brew upgrade lerd`.

Replacing the binary is only half of an update: quadlets, DNS, nginx config, the user services and the shims all have to be reapplied, which `lerd update` does for you by re-running `lerd install`. A package manager does none of that, so the first lerd command you run at a terminal after the new binary lands reapplies it for you and says so. It runs once per version, and never on a machine where `lerd install` has not run yet, in a script, or from a daemon.

Nginx is only restarted when its image or its quadlet changed, or when it was not running. Otherwise it is reloaded, which picks up the regenerated config without dropping the ports it holds, so sites stay up through an update and a port taken by another process in the meantime cannot keep nginx from coming back.

You can also re-run the installer:

::: code-group

```bash [curl]
curl -fsSL https://lerd.sh/install.sh | bash -s -- --update
```

```bash [wget]
wget -qO- https://lerd.sh/install.sh | bash -s -- --update
```

:::

Betas are published as GitHub prereleases, which the plain installer skips, so `--beta` is how you ask for one:

::: code-group

```bash [curl]
curl -fsSL https://lerd.sh/install.sh | bash -s -- --beta
```

```bash [wget]
wget -qO- https://lerd.sh/install.sh | bash -s -- --beta
```

:::

It works on a first install and alongside `--update`, and it takes the newest release of either kind, so once the stable version overtakes the beta line `--beta` installs the stable one. Running the installer without it on a machine already on a prerelease asks before moving you back to stable, rather than downgrading silently.

Once you are on a beta you stay on the beta line without asking again: `lerd update` offers the next prerelease, and the update notice in the status line, the dashboard and the tray follows it too. The stable release of that cycle outranks the betas it supersedes, so it is what ends the run and puts you back on stable.

To be offered betas while still on a stable version, turn on **Beta updates** on the dashboard's Lerd page, or run `lerd update:beta on` (`off` puts you back on stable-only, `lerd update:beta` reports where you are and how to change it). It changes what you are offered, not what you are running: the next `lerd update` is what moves you, and the notice starts naming betas as soon as one is published.

`lerd update:beta` takes only `on` or `off`, in lower case. Anything else is refused and leaves the setting as it was.

::: warning Running something older than 1.26?
`lerd update` fails on builds from before the project moved to the lerd-env organisation, with an error about an unexpected release URL. [Updating from a version before 1.26](./updating-from-pre-1.26.md) gets you across in one step.
:::

---

### Uninstall

```bash
lerd uninstall
```

Stops all containers, disables and removes Quadlet units, removes the watcher service, removes the binary, tears down the `lerd` podman network (including aardvark-dns runtime state), and cleans up the `PATH` entry from your shell config. It also deletes `/etc/sysctl.d/99-lerd-ports.conf` through `sudo`, so the lowered unprivileged port start that let Podman bind 80 and 443 no longer applies after the next reboot. On distros that build the initramfs with dracut (Fedora, Ubuntu 26.04), the image carries its own copy of the drop-in and applies it at boot until it is rebuilt, so uninstall prints `sudo dracut -f` when it finds one there.

It opens full screen like the installer and first asks what else should go. Nothing is removed before you confirm on the last page. Your data stays unless you choose to delete it, and the rest below is ticked, so untick what you want to keep. [Uninstall Lerd](/getting-started/uninstall) walks through every question. The main ones:

1. **Remove all config and data**: deletes `~/.config/lerd` and `~/.local/share/lerd` (takes your `sites.yaml`, bundled binaries, TLS certs, and all service data with it). Global npm packages that the `npm` shim installed into lerd's managed prefix are not silently lost: when a system npm exists you're offered a reinstall into your own prefix first, and otherwise the exact `npm install -g …` line to run afterwards is printed. Keeping them also keeps a note of the built-in services that were installed, so the next install brings back the ones no site lists as well, unless you have removed one with `lerd service remove` since.
2. **Remove MCP integration**: unregisters lerd from Claude Code, Cursor, Windsurf, and Junie at user scope, removes the lerd skill from every assistant's skills folder, and strips any lerd block an older release left in files such as `~/.codex/AGENTS.md` or `~/.junie/guidelines.md`. Also runs across every registered site to clean the same files per-project.
3. **Uninstall the lerd CA**: removes the CA from the system and browser trust stores so they stop trusting the CA that `install` added, including an anchor an older install wrote through mkcert. The CA files themselves stay in the CA directory.
4. **Purge lerd-built container images**: removes `lerd-php*-fpm:local` and `lerd-custom-*:local`, plus `lerd-dnsmasq:local` if an install before 1.37 left it. Upstream pulled images (mysql/redis/postgres/etc.) are deliberately left alone; they're expensive to re-pull and your database/app data lives in host bind mounts, not inside the images, so nothing is lost by keeping them.

To remove all of it without any questions:

```bash
lerd uninstall --force
```

To uninstall without prompts but keep your config, databases and images for a later reinstall, the unattended form of removing 2 and 3 and keeping 1 and 4:

```bash
lerd uninstall --keep-data
```

Run without a terminal and without either flag, `lerd uninstall` cannot ask, so it stops before touching anything and exits with an error.

If lerd came from apt, dnf or Homebrew, the teardown is the same but the binary stays where it is: deleting a file the package manager owns would leave it believing lerd is still installed. `lerd uninstall` prints the matching removal command at that step, so finish with `sudo apt remove lerd`, `sudo dnf remove lerd` or `brew uninstall lerd`.

On Omarchy `lerd uninstall` also takes the Lerd Glance plugin off the bar.

The installer's `--uninstall` runs `lerd uninstall`, so it does exactly the same teardown. [Uninstall Lerd](/getting-started/uninstall) covers every platform in one place.

---

### Check prerequisites only

```bash
curl -fsSL https://lerd.sh/install.sh | bash -s -- --check
# or, with the lerd binary already there
lerd install --check
```

It names each package Lerd would need and how to get it, changes nothing, and exits with an error only when Podman is missing. A Mac that runs everything on [Apple containers](../features/apple-containers.md) needs no Podman, so there it is not listed.

---

## macOS

### One-line installer (recommended)

::: code-group

```bash [curl]
curl -fsSL https://lerd.sh/install.sh | bash
```

```bash [wget]
wget -qO- https://lerd.sh/install.sh | bash
```

:::

The same installer powers Linux and macOS. On macOS it downloads the latest `darwin` binary for your architecture (amd64 / arm64) to `~/.local/bin/lerd` and starts `lerd install`, which will:

- Add that directory to your `PATH`
- Ask, on a first install, whether PHP should run natively on your Mac (the default) or in containers, where the services run and how much memory the Podman VM gets (see [PHP runtime](#php-runtime))
- Offer to `brew install podman` if the `podman` CLI is missing, unless you picked native PHP with Apple containers, which need no Podman
- Start Podman Machine when your choices use it, the local CA, DNS, and nginx
- Put a **Lerd** app in `~/Applications` (see [Lerd in the app list](#lerd-in-the-app-list))

Trusting the local CA writes it into the system keychain, which needs root, so `lerd install` asks for your password through `sudo` at that step. It asks again only when the CA is no longer trusted, for example after a macOS update cleared its trust settings.

### PHP runtime

On a first macOS install, `lerd install` also asks whether PHP runs natively on your Mac, or in containers inside the Podman VM. Native is the default answer. Native skips the VM's file sharing, which every file PHP reads otherwise crosses, and is markedly faster under load; it needs PHP 8.1 or newer. Choosing it installs PHP straight on your Mac and builds no PHP container image, and the Podman VM is created at 2 GB, since under native PHP it only runs services. On Apple silicon, native PHP picks Apple containers for the services by default, as each one gives its memory back to macOS when it sleeps. With Apple containers, neither Podman nor its VM is set up, and Lerd installs Podman later only if something needs it. If native PHP cannot be set up the install still completes on containers and prints the command to retry. A reinstall that finds sites from before moves them at the end instead. Choosing containers on an 8 GB Mac warns that the 2 GB VM it gets will run short once workers and services are running. An install with no terminal to answer, such as a script, asks nothing and stays on containers. Running it again never asks again, unless what the saved choice runs on is gone, such as Apple's `container` or Podman removed by an uninstall that kept the data: then the two questions come back with the saved answers picked, Enter installs what is missing, and another pick moves to it. After an uninstall that kept the data they come back with the rest of the questions. `lerd php:runtime` changes it any time.

::: info What Homebrew is used for
The installer itself doesn't require Homebrew. Lerd uses it to install what your choices need and your Mac lacks: Podman, nginx beside native PHP, and Apple's container runtime. You can also install Podman by any other means beforehand.
:::

### Install via Homebrew (alternative)

```bash
brew install lerd-env/lerd/lerd
lerd install
```

Podman is installed automatically as a Homebrew dependency.

::: warning Untrusted tap
Recent Homebrew versions refuse to load formulae from third-party taps until they're trusted. If you see `Refusing to load formula ... from untrusted tap`, run `brew trust lerd-env/lerd` once, then retry.
:::

### Update

```bash
lerd update
```

If you installed via Homebrew instead, update with `brew upgrade lerd`. The `lerd install` that finishes an update is applied for you by the first lerd command you run at a terminal afterwards, and running it yourself does no harm.

If you're running a local development build (a `git describe` version like `1.25.0-6-g7d03`), the one-line installer and `--update` detect it and ask before replacing it with a release binary, so an ahead-of-release build isn't overwritten silently. Decline to keep your build, or reinstall one explicitly with `install.sh --local <path>`. A beta is not a development build and is left alone by that check; it has its own prompt, and `--beta` skips it by saying which line you want.

### Lerd in the app list

`lerd install` writes a small **Lerd** app to `~/Applications`, so lerd shows up in Launchpad, Spotlight and Finder alongside everything else. Clicking it starts lerd if it isn't running and then opens the [Lerd desktop app](https://github.com/lerd-env/lerd-desktop) if you have it installed, or the dashboard in your browser if you do not, which means the environment can be brought up without ever opening a terminal. If lerd is already serving it goes straight to the dashboard.

A start takes the better part of a minute, so the app shows a native progress window while it runs, naming each unit as it comes up and counting them off against the total. It waits for the start to actually finish rather than for nginx to answer, because the vhost is up well before the databases behind it and a dashboard opened at that moment shows sites returning 500. Nothing about it is a browser window: it is a real application, built at install time with the `osacompile` that ships with macOS.

It is a launcher, not a second copy of lerd: it drives the same start the CLI does and hands the opening to `lerd dashboard`. Every `lerd install` and `lerd update` rebuilds it so it keeps pointing at the binary that is live, and `lerd uninstall` removes it.

With the [Lerd desktop app](https://github.com/lerd-env/lerd-desktop) installed there is no launcher: the app is also called Lerd, starts lerd when it is down and opens the dashboard, so `lerd install` removes the launcher rather than leave two identical icons. On a fresh install, the one-line installer offers to install the app, downloading its notarized DMG, checking it is signed by Lerd and copying it to `/Applications`, or `~/Applications` when that is not writable. Accepting also selects native notifications, which on macOS the app raises.

On **Linux** the same thing is a desktop entry at `~/.local/share/applications/lerd.desktop`, listed as **Lerd** in whatever your desktop uses to show applications. If you also have the Lerd desktop app, which ships an entry under that name of its own, this one is listed as **Start Lerd** instead so you are not looking at two identical icons. The app's entry is left alone rather than replaced, because it owns the `lerd://` association that lerd uses to open it. The name is decided when the entry is written, so installing the app afterwards is worth a `lerd install` to settle it. Clicking it behaves the same way: the environment starts if it is down, and then the Lerd desktop app opens if you have it installed, or your browser on the dashboard if you do not. Progress is reported through a desktop notification that rewrites itself as each unit comes up, which uses the same session bus lerd already posts its other notifications on rather than a dialog tool your desktop may not ship. A session with no notification daemon still starts normally, just without the progress popup.

::: tip Not showing up in Spotlight?
The install registers the app with LaunchServices, so it appears in Launchpad and Finder immediately. Spotlight is a separate index, and if nothing under your home directory is searchable (check with `mdls ~/Applications/Lerd.app`, which prints nothing when the volume has no index) the fix is to rebuild it with `sudo mdutil -E /`, not to reinstall lerd.
:::

### Uninstall

```bash
lerd uninstall
```

Tears down the launchd agents, the DNS resolver and the containers, then removes the binary. It offers to remove the Podman machine, when it holds nothing but Lerd's, and the Homebrew packages Lerd installed. If you installed via Homebrew, finish with `brew uninstall lerd`. See [Uninstall Lerd](/getting-started/uninstall) for the full cleanup.

## Windows

Lerd runs on Windows through WSL2, where the standard Linux build works unchanged once systemd and rootless Podman are set up. [Lerd for Windows](./windows) covers the one-click installer, and the [Windows (WSL2) guide](./wsl2) has the full walkthrough, including the `events_logger` Podman tweak and the mkcert root CA export to the Windows trust store.

## NixOS

NixOS's declarative model doesn't fit the one-line installer's imperative DNS and self-install steps, so the community [`lerd-nixos`](https://github.com/lerd-env/lerd-nixos) flake packages the `lerd` binary and provides the `configuration.nix` blocks the stack needs (rootless Podman, `*.test`-only DNS routing, the mkcert CA, and the systemd fixes for `lerd-ui` / `lerd-watcher`). See the [NixOS guide](./nixos) for the complete runbook from a fresh install.

## Verifying a release

Every release after 1.38.0 is signed and carries build provenance, both made by lerd's own release workflow with no key anyone holds. The `checksums.txt` on the release page lists every archive, and its signature sits beside it as `checksums.txt.sigstore.json`. Check the signature with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/), then the archive against the checksums:

```bash
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/lerd-env/lerd/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt          # Linux
shasum -a 256 --ignore-missing -c checksums.txt      # macOS
```

The provenance records which commit and workflow run built each archive. The GitHub CLI checks it directly:

```bash
gh attestation verify lerd_<version>_linux_amd64.tar.gz --repo lerd-env/lerd
```

## Desktop app (optional)

The dashboard runs in any browser, but [Lerd Desktop](https://github.com/lerd-env/lerd-desktop) wraps it in a dedicated window with [native desktop notifications](../features/notifications) for captured mail, worker failures and finished operations. It is optional and entirely separate from the lerd install itself, which keeps working unchanged without it.

On **macOS** it is a DMG, signed and notarized by Apple, that updates itself. Download [Lerd-arm64.dmg](https://github.com/lerd-env/lerd-desktop/releases/latest/download/Lerd-arm64.dmg) for Apple silicon or [Lerd-x64.dmg](https://github.com/lerd-env/lerd-desktop/releases/latest/download/Lerd-x64.dmg) for Intel, open it and drag Lerd to Applications. The one-line installer offers to do this for you.

On **Windows** it comes with the [Windows installer](https://github.com/lerd-env/lerd-desktop/releases/latest/download/Install-Lerd.exe), so there is nothing else to install.

On **Linux** it ships as a Flatpak:

```bash
flatpak install --user https://lerd.sh/lerd.flatpakref
```

Update it with `flatpak update`, or let your software centre do it. Once it is installed, `lerd dashboard` and the tray's **Open Dashboard** open the app instead of a browser tab, and clicking a native notification opens it through its `lerd://` scheme. On a fresh Linux install with Flatpak available, the one-line installer offers to install it for you.

`lerd install` asks the same question when the app is missing, so an install that never went through the one-line installer, such as `brew install lerd`, is offered it too. On macOS it does the same signature check and copy the one-line installer does, and on Linux it needs Flatpak and is never asked under WSL. It asks nothing when the one-line installer already asked during the same run, on an `--unattended` install, or with no terminal to answer. A no is remembered, so `lerd install` and `lerd update` stop asking.
