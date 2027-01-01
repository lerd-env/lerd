<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/public/assets/logo-dark.svg"><img src="docs/public/assets/logo.svg" width="104" alt="Lerd" /></picture></p>

# Lerd

> Open-source local PHP development environment for Linux and macOS,
> with Windows supported via WSL2. Podman-native, rootless, with a
> built-in Web UI.

[![CI](https://github.com/lerd-env/lerd/actions/workflows/ci.yml/badge.svg)](https://github.com/lerd-env/lerd/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/lerd-env/lerd/badge)](https://scorecard.dev/viewer/?uri=github.com/lerd-env/lerd)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/17068/badge)](https://www.bestpractices.dev/projects/17068)
[![OpenSSF Baseline](https://www.bestpractices.dev/projects/17068/baseline)](https://www.bestpractices.dev/projects/17068)
[![Release](https://img.shields.io/github/v/release/lerd-env/lerd)](https://github.com/lerd-env/lerd/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20WSL2-lightgrey)]()
[![Docs](https://img.shields.io/badge/docs-lerd.sh-blue)](https://lerd.sh)
[![Reddit](https://img.shields.io/badge/Reddit-r%2Flerd-ff2d20?logo=reddit)](https://reddit.com/r/lerd)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/5JK54s7xCC)

**Sponsored by**

<a href="https://www.jetbrains.com/phpstorm/"><picture><source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/lerd-env/lerd/main/docs/public/assets/sponsors/phpstorm-dark.svg"><img src="https://raw.githubusercontent.com/lerd-env/lerd/main/docs/public/assets/sponsors/phpstorm.svg" height="48" alt="JetBrains PhpStorm"></picture></a>

https://github.com/user-attachments/assets/6e5889f4-01b7-4e8f-ada4-dffed9ddc53c

Lerd runs Nginx, PHP-FPM, and your services as rootless [Podman](https://podman.io) containers,
designed for PHP developers on Linux and macOS, and on Windows through WSL2.
No Docker. No system pollution. Just `lerd link` and your project
is live at `project.test` with HTTPS.

## Built for PHP developers on Linux and macOS

Lerd is built for PHP developers who want frictionless local development, on a Linux desktop, a Mac, or Windows through WSL2: automatic `.test` domains, per-project PHP versions, one-click HTTPS, zero Docker. Works with Laravel, Symfony, WordPress, Drupal, Magento, CakePHP, Statamic, Yii, and any custom PHP framework.

<p align="center">
  <strong>Frameworks</strong><br>
  Detected when you link a project, with their workers, env wiring and health checks set up for you. Browse them in the <a href="https://github.com/lerd-env/frameworks">framework store</a>.<br><br>
  <a href="https://github.com/lerd-env/frameworks"><img src="https://raw.githubusercontent.com/lerd-env/frameworks/main/.github/logos.svg" width="760" alt="Frameworks in the Lerd framework store"></a>
</p>

<p align="center">
  <strong>Services</strong><br>
  Databases, caches, search engines, mail catchers and admin dashboards, one click to install and wired into your site's env. Browse them in the <a href="https://github.com/lerd-env/services">service store</a>.<br><br>
  <a href="https://github.com/lerd-env/services"><img src="https://raw.githubusercontent.com/lerd-env/services/main/.github/logos.svg" width="760" alt="Services in the Lerd service store"></a>
</p>

## Features

### Sites, domains and TLS

- 🌐 **Automatic `.test` domains.** One command gives a project a hostname and TLS that reissues before it expires, with no dnsmasq, no system resolver tweak and no sudo for the DNS bits. You can [opt out of lerd-managed DNS](https://lerd.sh/features/dns) for `*.localhost`, or toggle it later with `dns:enable` / `dns:disable` / `dns:repair`.

- 🔗 **Site groups.** Group related sites so a main site owns a base domain and the rest occupy its subdomains, with a shared or separate database per secondary.

- 🗂️ **Monorepos as one project.** A `.lerd.yaml` at the root of the repository names the apps, puts the main one on the project's domain and the others under it, and lets an app's `env_overrides` use another's URL, rewritten whenever that address moves.

- 👯 **One checkout, several instances.** `lerd instance add eu` serves the same code again on `eu.acme.test` with its own database, env values and workers, for an app deployed once per region or brand.

- 🧱 **Node, Python, Rails and more.** `lerd init` recognises a Node, Python, Rails or Rack, Go or Rust project, runs its dev server on the host under lerd's supervision and serves it at a `.test` domain with HTTPS, services and worktrees included, or as a rootless container from a starter `Containerfile.lerd`.

- 🌳 **First-class git worktrees.** Auto-detected branch domains, per-worktree PHP and Node versions, a database picked from the branch's migrations when a script adds it, wildcard cert SANs and a per-branch Vite worker. New worktrees go inside the site or, with `worktree_location: sibling`, next to it, and a bare `git worktree add` from any tool is provisioned automatically, and the site header fetches, pulls, pushes and switches branches, offering the installs and migrations the move needs with the database snapshotted first. Uncommitted changes open in a diff editor that stages, commits and stashes.

- 🌍 **Share a site.** On your LAN with a stable port and a QR code, or publicly through ngrok, cloudflared, Expose, Pinggy, serveo, localhost.run or a tunnel service a plugin adds. Set a base domain once and every share keeps the same URL between runs, through a tunnel service or the reverse proxy you already run.

- 🎨 **Dev servers on the site's own domain.** A running Vite serves its assets and its hot-reload socket under the site's `.test` hostname instead of advertising `localhost:5173`, so a shared, LAN-opened or worktree page arrives styled. Nothing in the project is edited and nothing is declared per framework.

### PHP, Node and runtimes

- 🐘 **Per-project PHP version.** 8.1 to 8.6 and a frozen 7.4 / 8.0 legacy tier, switched with one click. Custom extensions and Alpine packages are declared once for every image lerd builds, and the ODBC stack ships in all of them.
- ⚡ **PHP on the host, on macOS**. A native runtime runs PHP-FPM, the CLI, composer and the workers on the host, removing the bind-mount boundary a Mac pays on every file PHP reads: a Laravel app with Horizon and Filament went from 62 requests per second to 238. With Homebrew, nginx moves to the host with it. Containers stay the default, and a first install asks which one you want.

- 🍏 **Services in Apple containers, on macOS.** On a native PHP install each service can run in its own small VM instead of the one Podman Machine, so a service idle-suspend stops hands its memory straight back to macOS. One command, one toggle under System or a question in the installer moves them over and back, with data and ports where they were.

- ⚡ **FrankenPHP runtime.** Per site, as an alternative to shared PHP-FPM, with Laravel Octane and Symfony Runtime worker mode.

- 📱 **NativePHP, desktop and mobile.** The Electron app runs as a host worker and the mobile build reaches an emulator, a simulator or a device. A command whose runtime cannot live in a container is declared as host-only, so `native:run` opens its window instead of dying in the PHP container.

- 📦 **Node.js isolation.** Node 22 or 24 per project, read from `.nvmrc`, `.node-version`, `mise.toml` or `.tool-versions`, through mise, or an nvm or fnm you already have, switchable from the dashboard, and kept on each major's newest patch with one click or `lerd node:update`. Or **bun** as the JS runtime on the host and, opt-in, inside the container.

- 🪄 **No per-framework setup.** Workers, env values and the nginx vhost are configured when you link a project. "Env" means whatever file your framework reads, a `.env`, `wp-config.php`, Magento's `env.php` or Drupal's `settings.php`, written in place, and the worker options you pick are committed to `.lerd.yaml`.

- 🧩 **Framework store.** Laravel, Lumen, Symfony, WordPress, Bedrock, Drupal, Magento, CakePHP, CodeIgniter, Statamic, Winter CMS, Tempest, TYPO3 and Yii, detected per major. Composer packages declare their own workers and the services they need, and a new definition arrives without a lerd release.

### Services and databases

- 🗄️ **One-click services.** MySQL, PostgreSQL, Redis, Meilisearch, RustFS, Mailpit, OpenSearch, Solr, Kafka, LocalStack and more from a store that updates without a lerd release. Admin dashboards open already logged in, and a service page suggests what works alongside it, like SpamAssassin for Mailpit.

- 🔗 **Database servers lerd doesn't run.** DBngin, a native MySQL or any MySQL, MariaDB or PostgreSQL server becomes a service, and a site pointed at it keeps snapshots, restore, import, export, browsing and worktree isolation, run through the machine's own clients.

- 🔌 **Host tools that reach the container.** `psql`, `mysql`, `pg_dump` and friends run on your host against lerd's engines with no client installed. An IDE's phpstan, php-cs-fixer or phpcs run through the same shims in the project's PHP container, and `lerd cpx` runs any Composer package's command.

- 🧷 **IDE database wiring** for JetBrains. A project gets one data source pointed at its own lerd database on the host port it actually answers on, written on link and refreshed as the project's database changes, leaving every data source lerd doesn't own untouched.

### Debugging and performance

- 🛰️ **Debug window.** Every `dump()` / `dd()`, SQL with N+1 and slow-query detection, mail, views, events, jobs and outgoing HTTP from any client on PHP 8.2+, per site and branch, in the dashboard, TUI, MCP and `lerd dump tail`. `ray()`, the app log, Sentry or Inspector exceptions, outgoing SMS and Slack messages and the errors a site's pages hit in the browser land there too, and any recent request opens on a timeline of everything it ran.

- 🔥 **[SPX](https://github.com/NoiseByNorthwest/php-spx) profiler** with one-click on/off. Every PHP-FPM request becomes a flame graph viewable in a same-origin Profiler view in the dashboard, with no FPM restart and no code changes, and `lerd profile run` profiles a one-shot artisan or CLI command.

- 📈 **Request timing analytics.** A durable per-site view of typical and p95 response times, throughput, error rate, and the slowest routes ranked by recent p95 with one-click profiling. Agents get the same signal over MCP with `route_timing` and `optimize_route`.

- 🧪 **Tinker tab.** An in-browser PHP REPL per site with project-aware autocomplete, hover and diagnostics powered by [phpantom_lsp](https://github.com/PHPantom-dev/phpantom_lsp), so your models and Builder chains resolve as you type. Works on Laravel, Symfony and any composer project.

- ✅ **Run the tests.** `lerd test` runs the test runner the framework store declares for the project, such as Pest or PHPUnit, and the MCP `test` tool lets an assistant do the same.

### Interfaces

- 🖥️ **Built-in Web UI.** Sites and services dashboards, live widgets and a Cmd+K palette, in seventeen languages and twelve themes, or your desktop's own colours on Omarchy, Noctalia, Plasma, GNOME, macOS and Windows, carried into every embedded admin dashboard. Screen reader friendly, with a streaming mode.

- ✨ **Start a project from the dashboard.** The `+` in Sites scaffolds a project from the framework store or links one you already have, asks what `lerd init` asks, then runs composer and the JS build in the modal. Close the tab mid-install and it picks back up.

- 📚 **The documentation, offline.** Every page ships inside the binary, searchable and rendered in the dashboard, so the one moment you most need the docs, a machine with no internet, is not the moment they stop working. `lerd man` reads the same pages in the terminal.

- 💻 **Terminal dashboard** (`lerd tui`). A sidebar and a ctrl+p palette that reaches every page, site, service and action, drawn in the terminal's own colours, with live status, worktree tabs, a shell drop-in, log tailing, databases with their snapshots and each service's tools and tuning, for tmux and SSH.

- 🚀 **Start it without a terminal.** The dashboard brings lerd up from its own banner, streaming the start unit by unit. `lerd install` adds Lerd to the macOS Applications folder and the Linux app list, opening as a chromeless app window, so a cold start is a click. The tray is optional, strikes its icon through while lerd is stopped and shows a start as it runs.

- 🔌 **Plugins.** A folder with a `plugin.yaml` and scripts in shell, Python or Node adds commands, hooks, MCP tools, dashboard pages, services and schedules of its own, installed from the Plugins page out of a catalog where each plugin is approved at one commit and can be revoked. Each site picks which plugins show their scripts, Overview cards and tabs.

- 🧩 **PhpStorm plugin.** [Lerd for PhpStorm](https://plugins.jetbrains.com/plugin/34420-lerd) resolves the project you have open to its site and brings its logs, PHP version, workers, services, query findings and dumps into the IDE, with a path in a stack trace one click from the line that threw it.

- 🪟 **Omarchy bar widget.** [lerd Glance](https://github.com/lerd-env/lerd-omarchy-glance) puts sites, services, workers and container CPU and memory in the Omarchy Quattro bar, quiet until something breaks, so you can see the state of the environment without opening a tab.

- ✏️ **Edit config in the browser.** Per-site and global nginx at server and location scope, `php.ini` with the version's own file beside the shared one, `.env` files, and service runtime tuning, each validated (`nginx -t` where it applies), with timestamped backups and one-click restore.

- 📋 **Live logs** for PHP-FPM, Queue, Schedule and Reverb, per site, rendered in the colour the tool actually emits (artisan, composer, vite, pest) and with a button that hands any log to a real terminal so a long tail survives closing the tab.

- 🔔 **Notifications** for the things worth interrupting you, delivered to open dashboards, to subscribed browsers over Web Push, or to your desktop's native notification daemon. Every one also lands in the dashboard's sidebar bell, kept by lerd itself, so what arrived while no dashboard was open is waiting there with an unread count.

- 🤖 **MCP server.** Let AI assistants (Claude Code, Cursor, JetBrains Junie, Codex CLI, Gemini CLI, GitHub Copilot, Google Antigravity, Windsurf, OpenCode) manage your environment directly, registered with one command or one switch in the dashboard, on Windows too. Claude Code on Linux, macOS or inside WSL also gets lerd's PHP language server for exact definitions and callers.

### Health and upkeep

- 🧰 **Environment doctor** (`lerd doctor`). Checks the host lerd itself depends on and repairs what it safely can with `--fix`: missing directories, linger, a missing PHP image, the DNS wiring. Anything needing sudo is printed as a command and never run for you, and `--dry-run` shows it first.

- 🩺 **Site doctor.** Framework-agnostic health checks (env drift, application key, composer and node state, security audits, database presence, PHP version range) plus extra checks for your framework, each with a one-click fix, from the web UI, the TUI, `lerd site:doctor` and MCP.

- ⚒️ **Worker self-heal.** Failed queue, schedule, horizon, reverb and stripe workers are surfaced everywhere (CLI, dashboard banner, TUI, MCP) and recovered with one click or `lerd worker heal`. A worker that keeps failing can be stopped from the same banner rather than restarted into the same wall.

- 💾 **Nothing destructive without a way back.** A `service remove --purge` or a `reinstall --reset-data` snapshots every database first, while the data is still where the engine expects it, so recovery is an ordinary `db:restore -A`. Each engine declares how long it gets to shut down.

- 💤 **Idle-suspend, on by default.** Activity-driven suspension of a site's workers (queue, schedule, horizon, reverb, stripe, Vite) after a configurable idle timeout, and opt-in of the services nothing is using, resumed on the next request, CLI command, MCP call or file save, with the request held rather than redirected while they wake and per-site pinning, a coffee cup marking what a pin keeps awake.

- 📶 **Nothing downloads behind your back.** Every command that can pull or rebuild an image names it and its size first, read from the registry manifest. The dashboard asks, an assistant over MCP has to come back with your answer, and `--no-pull`, `LERD_OFFLINE=1` and `lerd start --dry-run` cover a metered link.

- 📌 **Pinned host tools.** Composer, mise, the Laravel CLI and wp-cli are pinned behind a published manifest rather than whatever `releases/latest` served that day, so an upstream release cannot break a fresh install, and the System page applies each update on the card that flagged it.

- 👥 **One Linux machine, several users.** When another user's lerd holds the ports, install and start name that user, and `lerd multi-user enable` lets each user's lerd follow the screen, stepping aside when another desktop takes it and coming back with its own.

- 🔒 **Rootless and daemonless.** Podman-native, no Docker required, dual-stack IPv4 + IPv6.

## AI Integration (MCP)

Lerd ships a built-in [Model Context Protocol](https://modelcontextprotocol.io/) server. Connect it to Claude Code, Cursor, JetBrains Junie, Codex CLI, Gemini CLI, GitHub Copilot, Google Antigravity, Windsurf, OpenCode, or any MCP-compatible AI assistant and manage your dev environment without leaving the chat.

```bash
lerd mcp:enable-global   # register once, works in every project
```

Then just ask:

```
You: set up the project I just cloned
AI:  → site(action: "link")
     → exec(action: "composer", args: ["install"])
     → env(action: "setup")        # detects MySQL + Redis, starts them, creates DB, generates APP_KEY
     → framework(action: "setup")  # storage:link + migrate for Laravel, doctrine:migrations:migrate for Symfony
     ✓  myapp → https://myapp.test ready
```

Twelve grouped tools, each driven by an `action`: `site`, `service`, `db`, `env`, `runtime`, `worker`, `exec`, `framework`, `diag`, `logs`, `workspace`, and `worktree`. Scaffold projects, run migrations, manage services, toggle workers, tail and search logs, enable Xdebug, manage databases and PHP extensions, park directories, switch runtimes between PHP-FPM and FrankenPHP, and more, all from your AI assistant.

📖 [MCP documentation](https://lerd.sh/features/mcp)

## Why Lerd?

|                         | Lerd | Laravel Herd | Laragon | DDEV | Lando | Sail |
|-------------------------|------|--------------|---------|------|-------|------|
| Linux                   | ✅   | ❌           | ❌      | ✅   | ✅    | ✅   |
| macOS                   | ✅   | ✅           | ❌      | ✅   | ✅    | ✅   |
| Windows                 | ✅   | ✅           | ✅      | ✅   | ✅    | ✅   |
| Podman-native           | ✅   | ❌           | ❌      | 🟡   | ❌    | ❌   |
| Rootless                | ✅   | ✅           | ❌      | ❌   | ❌    | ❌   |
| Open source             | ✅   | ❌           | ❌      | ✅   | ✅    | ✅   |
| Free, no paid tier      | ✅   | ❌           | ❌      | ✅   | ✅    | ✅   |
| Zero per-project config | ✅   | ✅           | ✅      | ❌   | ❌    | ❌   |
| Git worktrees as sites  | ✅   | ✅           | ❌      | ❌   | ❌    | ❌   |
| Web UI                  | ✅   | ✅           | ❌      | ❌   | ❌    | ❌   |
| Terminal dashboard      | ✅   | ❌           | ❌      | ❌   | ❌    | ❌   |
| Profiler & debug window | ✅   | ✅           | ❌      | ❌   | ❌    | ❌   |
| MCP server              | ✅   | ✅           | ❌      | ❌   | ❌    | ❌   |
| Plugins                 | ✅   | ❌           | ❌      | ✅   | ✅    | ❌   |

🟡 DDEV runs on Docker by default and can also use Podman as an alternative runtime; Lerd is built exclusively for rootless Podman.

🪟 On Windows, `Install-Lerd.exe` sets up WSL2, Lerd and the desktop app in one go, see the [Windows (WSL2) guide](https://lerd.sh/getting-started/wsl2). Laragon runs natively on Windows and has no Linux or macOS build, see [Laragon for Linux](https://lerd.sh/getting-started/laragon-linux) if that is what brought you here.

## Install

### Linux

```bash
curl -fsSL https://lerd.sh/install.sh | bash
```

At a terminal the install is a guided setup: a few short pages ask everything first, only what applies to your machine, then a progress bar shows each step, and the database and services you pick are running when it ends.

Update later with:

```bash
lerd update
```

It shows its progress on the same screen as the install.

Betas are published as prereleases, which the plain installer skips, so `bash -s -- --beta` is how you ask for one, on a first install or on an update.

<details>
<summary>Install via apt instead (Ubuntu/Debian)</summary>

The PPA publishes for every Ubuntu release in standard support and for the current development release. On one of those:

```bash
sudo add-apt-repository ppa:lerd/lerd
sudo apt update
sudo apt install lerd
```

On any other release the PPA has no packages, and `add-apt-repository` leaves behind a source entry that fails every later `apt update`. Remove it with `sudo add-apt-repository --remove ppa:lerd/lerd` and use the script installer above.

The package finishes setup with no prompt: its maintainer script applies the root-level steps and runs the per-user install, so `.test` DNS and HTTPS come up on their own. Update with `sudo apt upgrade`; a packaged lerd lives under `/usr`, so `lerd update` defers to your package manager instead of fighting it.

</details>

<details>
<summary>Install via dnf instead (Fedora)</summary>

The COPR builds for every Fedora release in standard support and for rawhide:

```bash
sudo dnf copr enable georged/lerd
sudo dnf install lerd
```

The package finishes setup with no prompt, exactly like the apt one: `.test` DNS and HTTPS come up on their own. Update with `sudo dnf upgrade`; a packaged lerd lives under `/usr`, so `lerd update` defers to your package manager instead of fighting it.

</details>

<details>
<summary>Install via Homebrew instead</summary>

```bash
brew install lerd-env/lerd/lerd
lerd install
```

Podman comes from your distro rather than as a brew dependency, and Homebrew on Linux needs its usual prerequisites (notably a C compiler). Update with `brew upgrade lerd`.

</details>

### macOS

```bash
curl -fsSL https://lerd.sh/install.sh | bash
```

Update later with:

```bash
lerd update
```

Lerd needs the `podman` CLI; the install offers to `brew install podman` if it's missing.

<details>
<summary>Install via Homebrew instead</summary>

```bash
brew install lerd-env/lerd/lerd
lerd install
```

Recent Homebrew versions block third-party taps until trusted, so you may need to run `brew trust lerd-env/lerd` first. Update later with `brew upgrade lerd && lerd install`.

</details>

### NixOS

NixOS has its own flake, since its declarative model doesn't fit the one-line installer's imperative DNS and self-install steps.

```bash
nix run github:lerd-env/lerd-nixos -- --help
```

The [`lerd-nixos`](https://github.com/lerd-env/lerd-nixos) flake packages the binary and ships the `configuration.nix` blocks the stack needs. See the [NixOS guide](https://lerd.sh/getting-started/nixos) for the full runbook.

### Windows

Download [`Install-Lerd.exe`](https://github.com/lerd-env/lerd-desktop/releases/latest/download/Install-Lerd.exe) and run it. The wizard sets up WSL2, the newest Ubuntu LTS with your Linux user, lerd and the Lerd desktop app, which holds the tray and notifications on Windows. Already running WSL? Install lerd inside your distro as on Linux, then run `lerd wsl:setup`. See the [Windows (WSL2) guide](https://lerd.sh/getting-started/wsl2) for every step.

> [!NOTE]
> See the [installation docs](https://lerd.sh/getting-started/installation) for details.

### Desktop app (optional)

Prefer a dedicated window to a browser tab? [Lerd Desktop](https://github.com/lerd-env/lerd-desktop) wraps the dashboard in a native app with native desktop notifications for captured mail, worker failures, and finished operations, no browser needed. On Windows `Install-Lerd.exe` installs it for you. On Linux the one-line installer offers it and installs it when flatpak is there, or install the Flatpak yourself:

```bash
flatpak install --user https://lerd.sh/lerd.flatpakref
```

`lerd install` offers it too when it is missing, and remembers a no. Once it's installed, `lerd dashboard` opens the app instead of the browser.

## Code signing

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

The macOS `lerd` and `lerd-tray` binaries are signed with the project's Developer ID and notarized by Apple. Lerd's application to the program is pending and Windows artifacts are not signed yet. See the [Code signing policy](CODE_SIGNING_POLICY.md).

## Quick Start

```bash
cd my-laravel-project
lerd link
# → https://my-laravel-project.test
lerd open           # the site in your browser
lerd code           # the project in your editor
```

Starting from nothing, `lerd new` asks which framework and which major from the store, and a starter where that major has some, such as Laravel with Filament or the official React, Vue or Livewire kits. It scaffolds the project and links the result, so you land on a served site rather than on three commands to type.

`lerd install` already starts everything for you on first run, so you can `lerd link` immediately. Day-to-day:

```bash
lerd start          # boot DNS, nginx, PHP-FPM, services, workers, UI
lerd stop           # stop containers and workers (UI and watcher stay up)
lerd quit           # full shutdown including UI, watcher, and tray
lerd autostart enable   # boot lerd on every login
lerd status         # health snapshot
```

See [Start, Stop & Autostart](https://lerd.sh/usage/lifecycle) for the full lifecycle reference.

## Framework Store

Install community framework definitions from [lerd-env/frameworks](https://github.com/lerd-env/frameworks):

```bash
lerd framework search                   # list all available
lerd framework install symfony          # auto-detects version from composer.lock
lerd framework install drupal@11        # explicit version
lerd framework list --check             # compare local vs store
```

Frameworks auto-detect when you `lerd link` a project, and its workers, env values, nginx proxy and setup commands are configured from there.

Services work the same way. Lerd ships the default stack, and every add-on lives in [lerd-env/services](https://github.com/lerd-env/services), so a new service reaches you without updating lerd:

```bash
lerd service search                     # browse the store
lerd service preset pgadmin             # install a store-only preset
```

## Project repositories

Lerd is developed across these repositories in the [lerd-env](https://github.com/lerd-env) organization:

| Repository | Purpose |
|---|---|
| [lerd](https://github.com/lerd-env/lerd) | CLI, web UI, TUI, tray, MCP server and documentation |
| [lerd-desktop](https://github.com/lerd-env/lerd-desktop) | Desktop app and Windows installer |
| [frameworks](https://github.com/lerd-env/frameworks) | Framework definitions |
| [services](https://github.com/lerd-env/services) | Service presets |
| [plugins](https://github.com/lerd-env/plugins) | Approved plugin catalog |
| [php](https://github.com/lerd-env/php) | Static PHP builds for the native macOS runtime |
| [homebrew-lerd](https://github.com/lerd-env/homebrew-lerd), [lerd-deb](https://github.com/lerd-env/lerd-deb), [lerd-rpm](https://github.com/lerd-env/lerd-rpm), [lerd-nixos](https://github.com/lerd-env/lerd-nixos) | Packaging |
| [lerd-phpstorm](https://github.com/lerd-env/lerd-phpstorm), [lerd-omarchy-glance](https://github.com/lerd-env/lerd-omarchy-glance), [claude-plugins](https://github.com/lerd-env/claude-plugins) | Editor, desktop and AI integrations |
| [plugin-db-browser](https://github.com/lerd-env/plugin-db-browser), [plugin-sync](https://github.com/lerd-env/plugin-sync), [plugin-db-import-host](https://github.com/lerd-env/plugin-db-import-host), [plugin-sail](https://github.com/lerd-env/plugin-sail), [plugin-example](https://github.com/lerd-env/plugin-example) | Lerd plugins |
| [.github](https://github.com/lerd-env/.github) | Organization profile and community files |

The `lerd-windows` and `windows-installer` repositories are archived.

## Documentation

📖 **[lerd.sh](https://lerd.sh)**

- [Requirements](https://lerd.sh/getting-started/requirements)
- [Installation](https://lerd.sh/getting-started/installation)
- [Quick Start](https://lerd.sh/getting-started/quick-start)
- [Start, Stop & Autostart](https://lerd.sh/usage/lifecycle)
- [Frameworks](https://lerd.sh/usage/frameworks)
- [Services](https://lerd.sh/usage/services)
- [Command Reference](https://lerd.sh/reference/commands)

## Sponsors

Lerd is free and open source, kept going by the people and companies who sponsor it. [Become a sponsor](https://github.com/sponsors/geodro).

Using Lerd across a team? Commercial support is available, covering onboarding, priority fixes and help with your stack. Get in touch at [george@dumitres.co](mailto:george@dumitres.co).

### Companies

<a href="https://www.jetbrains.com/phpstorm/"><picture><source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/lerd-env/lerd/main/docs/public/assets/sponsors/phpstorm-dark.svg"><img src="https://raw.githubusercontent.com/lerd-env/lerd/main/docs/public/assets/sponsors/phpstorm.svg" height="48" alt="JetBrains PhpStorm"></picture></a>

<a href="https://www.motional.io"><img src="https://avatars.githubusercontent.com/u/34476080?s=120&v=4" width="60" alt="Motional"></a>

### Backers

[Edward van Tonder](https://github.com/EA-Wardie) · [rolaca11](https://github.com/rolaca11) · [rais](https://github.com/raisilhamn) · [Anca Emcken](https://github.com/ancaemcken) · [Allen](https://github.com/yilanboy)

## Author

Lerd is built and maintained by [George Dumitrescu](https://github.com/geodro). Read why it exists on [lerd.sh/about](https://lerd.sh/about).

## Built on

Lerd stands on a set of excellent open-source projects it bundles or fetches to power the experience:

- [phpantom_lsp](https://github.com/PHPantom-dev/phpantom_lsp) - the PHP language server behind tinker autocomplete, diagnostics and semantic highlighting, and behind `lerd lsp` for AI agents
- [Monaco](https://github.com/microsoft/monaco-editor) - the editor engine for every in-browser editing surface
- [php-spx](https://github.com/NoiseByNorthwest/php-spx) - the profiler behind the SPX flame graphs
- [mise](https://github.com/jdx/mise) - the per-project Node version manager on new installs
- [fnm](https://github.com/Schniz/fnm) - the Node version manager installs set up before mise
- [static-php-cli](https://github.com/crazywhalecc/static-php-cli) - the prebuilt static PHP binaries lerd falls back to when a project's own bundled runtime is missing an extension a command needs
- [Composer](https://getcomposer.org) - fetched on the host for dependency operations
- [Starship](https://starship.rs) - the prompt in the container shell drop-in
- [Simple Icons](https://simpleicons.org) - the service marks in the dashboard, CC0
- [The Lerd logo](https://github.com/lerd-env/lerd/issues/1549) - designed by [Claxon](https://github.com/claxonberlin)

## License

lerd is MIT licensed, see [LICENSE](LICENSE).

The binary also carries code from the Go modules it links and the npm packages the dashboard is built from. Their copyright notices and license terms are reproduced in [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md), which ships in every release archive and is embedded in the binary itself, so `lerd licenses` prints it on any machine. The file is generated from the real dependency graph by `make licenses`, and CI fails when it drifts.

The tools lerd downloads onto your machine at runtime, listed above, are not redistributed by lerd and keep their own licenses where they are installed.
