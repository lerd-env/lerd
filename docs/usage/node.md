---
title: "Node.js version per project with mise, nvm or fnm"
description: "Use a different Node.js version for each project. Lerd works with mise, nvm or fnm and reads .node-version, and it can run a project on Bun instead."
---

# Node

## Commands

| Command | Description |
|---|---|
| `lerd node:install <version>` | Install a Node.js version globally |
| `lerd node:uninstall <version>` | Uninstall a Node.js version |
| `lerd node:update [major]` | Install the newest patch of one major, or of every installed major that has one |
| `lerd node:use <version>` | Set the global default Node.js version |
| `lerd isolate:node <version>` | Pin Node version for cwd: writes `.node-version` and installs the version |
| `lerd node:manage` | Opt into lerd-managed Node: install the version-manager shims and a default version |
| `lerd node:unmanage` | Stop managing Node: remove lerd's shims (and, with an fnm lerd installed, its versions) for a clean system |
| `lerd js:runtime [bun\|node\|auto]` | Pin the current site's JS runtime (or show it with no argument) |
| `lerd php:bun install [version]` | Install a musl bun inside the PHP-FPM container |
| `lerd php:bun remove` | Remove the in-container bun and clear its shared persistent volume |
| `lerd php:bun update [version]` | Update the container's bun in place (`bun upgrade`) |
| `lerd php:bun version` | Show the bun version installed in the PHP-FPM container |

---

## Usage

`lerd install` places shims for `node`, `npm`, and `npx` in `~/.local/share/lerd/bin/`, which is added to your `PATH`. You use them exactly as you normally would, lerd picks the right version automatically:

```bash
node --version
npm install
npx tsc --init
```

---

## Package manager

The package manager is the project's choice, not lerd's. lerd detects it and routes every install, dev and build through it, so a pnpm project is never quietly installed with npm.

Detection runs in this order:

1. A `packageManager` field in `package.json` (`"pnpm@9.1.0"`, `"yarn@4.2.0"`, `"npm@10"`, `"bun@1.1"`), the Corepack convention and the most explicit signal
2. The lockfile: `pnpm-lock.yaml` → pnpm, `yarn.lock` → yarn, `bun.lockb` / `bun.lock` → bun, `package-lock.json` → npm
3. npm, as the fallback

pnpm and yarn run through [Corepack](https://nodejs.org/api/corepack.html), which ships with the Node lerd manages, so neither needs a separate global install. Corepack is enabled on demand the first time a project needs it.

Installs use each manager's frozen-lockfile mode, so a lerd install never silently rewrites your lockfile:

| Manager | Install | Dev | Build |
|---|---|---|---|
| npm | `npm ci` | `npm run dev` | `npm run build` |
| pnpm | `pnpm install --frozen-lockfile` | `pnpm run dev` | `pnpm run build` |
| yarn | `yarn install --immutable` | `yarn dev` | `yarn build` |
| bun | `bun install` | `bun run dev` | `bun run build` |

This is what the project-setup wizard runs, what a `lerd worktree add` runs when it installs a new checkout's dependencies, and what the Vite host worker runs for HMR. The wizard's step labels follow the detected manager, so a pnpm project shows **pnpm install** rather than **npm ci**.

Nothing needs configuring. If you want to change the manager, change the project's `packageManager` field or its lockfile and lerd follows.

---

## Version resolution

1. `.lerd.yaml`: `node_version` field (explicit lerd override, highest priority)
2. `.nvmrc` in the project root
3. `.node-version` in the project root
4. `mise.toml` or `.mise.toml` (`node` under `[tools]`), then `.tool-versions` (`nodejs` or `node`), so a project whose Node you already manage with mise or asdf gets the same version from lerd
5. `package.json`: `engines.node` field
6. Global default in `~/.config/lerd/config.yaml`

Inside `node_modules`, the folder above the outermost `node_modules` is resolved instead. A dependency's install script runs `node` from its own package folder, and its loose `engines.node` (such as `>= 10`) would otherwise pick an ancient Node over the project's.

`.nvmrc`, `.node-version`, `mise.toml` and `.tool-versions` are reduced to their major version, so `20.11.0` in any of them means Node 20. An alias such as `lts` or `latest` in mise or asdf has no fixed major, so resolution moves on to the next source. `.lerd.yaml` is not, so a full pin like `20.11.0` is used as written and reaches the version manager verbatim.

Every source has to be version shaped: letters, digits, dots, dashes, underscores and slashes, so `22`, `20.11.0`, `v18.20.4` and `lts/iron` all work. A value carrying anything else is ignored and resolution falls through to the next source. These values are put on the command line of the worker units lerd generates, and `.lerd.yaml` is committed to the repository, so a checkout can never decide what those units run.

To pin a project to a specific version:

```bash
cd ~/Lerd/my-app
lerd isolate:node 20
# writes .node-version and installs Node 20 via the active version manager
```

To install a version without pinning a project:

```bash
lerd node:install 22
```

---

## Default version

`lerd node:use <version>` sets the global default and stores it in `~/.config/lerd/config.yaml`. Sites without a pinned version use this default.

```bash
lerd node:use 22
```

Version numbers are normalised to the major only, so `22.11.0` and `22.14.1` are both treated as `22`, and only one entry per major appears in the UI and CLI.

When lerd manages Node, linking a site, with `lerd link` or through a parked directory, and resuming a paused one install the Node version the project and its worktrees need if it is missing. A version that already has a matching release is left as it is, and a project running on bun or in a custom container installs none. If the install fails, lerd warns and carries on, except for a host-proxy site's own version: Node serves that site, so the link stops or the site stays paused.

A paused site does not hold its Node version, so a version only paused sites use can be removed.

---

## Newer patches

A version pin like `24` means the newest Node 24 that is installed, so a newer patch only arrives when it is installed. The dashboard's Node page shows the full version behind each major and, when lerd manages Node, compares it with the releases published on nodejs.org. The list is cached for a day, and **Check for updates** on that page re-reads it right away.

A major with a newer patch shows `24.22.3 available` with an **Update** button, and the System health card counts them in an **N updates** pill in its Node.js section header. **Update all** in the page header, or that pill, lists them with a switch each and updates the ones left on, one at a time. From the terminal:

```bash
lerd node:update        # every major with a newer patch
lerd node:update 24     # just this one
```

An AI assistant connected to lerd's [MCP server](../features/mcp.md) reads the same answer with the `runtime` tool's `updates` action, which also covers PHP, the host tools and nginx, and applies it with `update`.

Older patches stay installed, since a site can pin one exactly. Sites pick up the new patch on their next `node` or `npm` call. A dev server that is already running keeps the Node it started with until you restart it.

## Version manager: mise, nvm or fnm

Node version management runs through a version manager, and lerd supports three: [mise](https://mise.jdx.dev), the default, and [nvm](https://github.com/nvm-sh/nvm) or [fnm](#fnm) if you already have one installed.

- **mise** is the default. If you already have mise, that is the one lerd drives, so a version you manage yourself is never shadowed by a second copy. With no mise on the host, lerd installs it to `~/.local/bin/mise`, mise's own location rather than a private one, so your shell and lerd see the same binary. lerd writes `node` / `npm` / `npx` shims into `~/.local/share/lerd/bin/` so those commands reach it from any shell.
- **nvm** is never installed by lerd. If `lerd install` finds an existing nvm (via `$NVM_DIR` or `~/.nvm`, or under a Homebrew prefix on macOS, where `brew install nvm` keeps `nvm.sh` in `$(brew --prefix)/opt/nvm` and leaves `~/.nvm` holding only the versions), it picks nvm automatically when you decline lerd-managed Node, so Node stays yours and lerd follows your nvm instead of a manager it would never install a version into. Answering yes uses mise; switch to nvm afterwards with `lerd node:manager nvm` or the dashboard. With nvm, lerd does **not** put node/npm/npx shims on PATH, your shell's nvm keeps owning those binaries (so `which node` and `nvm ls` behave normally). `lerd node` / `lerd npm`, host workers, a worktree's npm install and asset build, and the dashboard still drive nvm for install, use, and defaults. lerd never touches the Node versions you installed yourself with nvm.

Installing lerd from a package rather than interactively answers the same question by detection, since a maintainer script has nobody to ask. An existing nvm takes it, exactly as declining does above. With no nvm, lerd manages Node through mise and installs the default version during setup, so the package leaves you a working Node rather than one that appears the first time something reaches for it.

On macOS the choice decides whether folder permissions stick. The system asks before a tool reads `~/Documents`, `~/Desktop` or `~/Downloads`, and it remembers the answer against the signing identity of the binary that asked, not against the folder alone. Tooling lerd runs for a site reads the project, macOS attributes that to the version manager rather than to lerd, and fnm is published with no signature at all, so on Apple Silicon the system ad-hoc signs it on first run and the identity comes out of the bytes. The next pinned version is then a binary it has never seen and the folder is asked for again, with the previous answer lost. mise is signed and notarized under a Developer ID that stays the same from release to release, so an answer given once keeps matching. nvm never asks, being a shell function inside a terminal you already granted. That is why new installs use mise.

The choice is stored in `~/.config/lerd/config.yaml` under `node.manager` (`mise`, `nvm` or `fnm`) and, for nvm, `node.nvm_dir` (so `lerd-ui` and the watcher find nvm even without your shell rc). Switch later with `lerd node:manager mise|nvm|fnm` or from the dashboard's Node page, which shows a manager toggle (nvm can be picked only when it is installed, and fnm is shown only when it is). Switching to mise installs one only when the host has none. Switching updates PATH shims, installs under the new manager every version the old one had so nothing a site pins goes missing, and re-syncs host workers so the new manager takes effect at once. `node:install` and `node:use` act on whichever manager is active; `node:uninstall` and `node:unmanage` only ever remove Node versions when lerd owns them and leave your nvm-installed versions alone.

An existing install keeps the manager it already has.

### fnm

[fnm](https://github.com/Schniz/fnm) was the manager lerd set up before mise. lerd no longer installs it, but drives one that is already there, and only then offers it in the dashboard and in `lerd node:manager`.

- **Your own fnm** (on `PATH`, or where its installer, cargo or a package manager puts it) is treated like your own nvm. lerd follows it when you decline lerd-managed Node, unless you have nvm too, and you can switch to it with `lerd node:manager fnm`. A custom `$FNM_DIR` is recorded when you run `lerd install` or `lerd node:manager fnm` from a terminal, so the dashboard and workers use the same versions. lerd puts no shims on `PATH`, never updates it, and `node:unmanage` leaves its versions alone.
- **An fnm an older lerd installed** in `~/.local/share/lerd/bin/` keeps driving Node, with its shims, and is still updated by `lerd tools:update`. An update never moves you off it. `lerd node:manager mise` carries your installed majors across and then drops that fnm, and there is no way to get it back from lerd.

If the fnm in use is gone, the next `lerd install` sets up mise instead.

---

## Global npm packages

With **mise** (or an fnm lerd installed), `npm install -g <pkg>` works through the lerd shim. The package goes to a lerd managed prefix at `~/.local/share/lerd/node-global/`, and lerd writes a small wrapper script for every binary into `~/.local/share/lerd/bin/`, which is already on your `PATH` because `lerd install` adds it. After `npm install -g pm2` you can call `pm2` from any shell directly, no extra setup, on both Linux and macOS regardless of whether lerd itself was installed via Homebrew or curl-pipe.

The wrapper exec's the real binary through the active version manager's default version, so globally installed tools always run on the default node version regardless of the project you are inside when you call them. If you need a specific version for a global tool, change the default with `lerd node:use <version>` before installing it.

`npm uninstall -g <pkg>` removes the wrapper as well. Files in `~/.local/share/lerd/bin/` that lerd did not create with its own marker comment are never touched, so the existing `node`, `npm`, `npx`, `php`, `composer`, and `laravel` shims in the same directory stay safe.

With **nvm**, bare `npm` is your nvm npm (no lerd shim). Use `lerd npm install -g …` when you want the managed prefix and PATH wrappers.

If you configured your own npm prefix — `npm_config_prefix` / `NPM_CONFIG_PREFIX` in the environment or a `prefix=` line in `~/.npmrc` — lerd respects it: `npm install -g` lands in *your* prefix, no wrappers are written, and your globals never depend on lerd. The managed prefix is only used when you have none of your own.

Globals that did land in the managed prefix are never silently lost. `lerd node:unmanage` lists them, leaves them on disk, and removes the now-dead wrappers so a reinstall with your own npm is not shadowed. `lerd uninstall` with data removal offers to reinstall them with your system npm before deleting anything, and otherwise prints the exact `npm install -g …` line to run afterwards.

The same mechanism applies to `composer global require`. Composer's global vendor/bin (`~/.config/composer/vendor/bin/` by default, respecting `COMPOSER_HOME` and `XDG_CONFIG_HOME`) is mirrored into `~/.local/share/lerd/bin/` after every `composer` run, with wrappers that exec the real bin through `lerd php` so `#!/usr/bin/env php` shebangs resolve against the FPM container. After `composer global require psy/psysh` you can call `psysh` from any shell directly. `composer global remove` cleans the wrapper too.

---

## System-managed vs lerd-managed Node

If `lerd install` detects an existing `node`, `npm`, or `npx` on your `PATH` or under a known version-manager directory (nvm, volta, mise, asdf, fnm), it asks **"Let lerd manage Node.js?"** before changing anything. An installed nvm triggers the question too, even with no Node versions in it yet, since nothing else would reveal it.

- **Answer yes**: lerd sets up mise, picks the current LTS, and sets it as the default, writing the `node` / `npm` / `npx` shims into `~/.local/share/lerd/bin/`. Per-project version pinning works as described above (`.node-version` / `.nvmrc`). Switch it to your own nvm afterwards with `lerd node:manager nvm`.
- **Answer no**: lerd writes no node shims, removes any stale ones from a previous opt-in, and stays out of Node on `PATH`. Sites use whatever `node` your shell resolves; per-project pinning is your version manager's job. When you have nvm, that is what `lerd npm`, `lerd npx`, and site setup run through, so they follow your nvm versions rather than failing on an empty mise. They never install a version into it: a project's pinned version has to be one you installed yourself, and with no pin they run your own nvm default rather than lerd's `default_version`. Host workers get the version pinned for the site out of the same nvm, and no fnm is downloaded at all. The dashboard's Node tab disables the install controls and points back at `lerd install` if you change your mind.

With unmanaged Node, host workers (Vite and other `host: true` workers) run against a controlled `PATH` that never includes your login shell's version-manager hooks. lerd therefore resolves where your `node` and `npm` actually live when it generates the worker unit and bakes that directory into it, so a shell-hooked nvm Node or a snap Node works even after a reboot. When `node.manager` is `nvm`, that install wins and the worker gets the same version `lerd npm` resolves for the site (`.lerd.yaml`, `.nvmrc`, `.node-version`, `package.json` engines, then your own nvm default rather than lerd's global default), falling back to your nvm default when that version is not installed, since lerd never installs into your nvm. A default that points at another alias, such as the `lts/*` that `nvm install --lts` sets, is followed to the version it ends at. That matters because `lerd npm` in the project runs the same version, and a worker on a different one would run packages that were installed under another Node. Otherwise it checks `PATH` first (plus the Homebrew prefixes on macOS, which the launchd daemons never get on their own, so a unit written by the dashboard resolves the same Node as one written by the CLI), then the known version-manager directories (nvm, volta, mise, asdf, a self-installed fnm), then snap and linuxbrew. If nothing resolvable is found (and bun isn't installed either), the worker is held back with a message telling you to install Node or run `lerd install`, instead of crash-looping on `npm: command not found`.

`lerd node:install` / `node:use` / `node:uninstall` warn and require confirmation if you run them on a host where lerd isn't currently managing Node, and opt you in on accept so CLI matches the install flow. The MCP `runtime` tool's `node_install` refuses outright there, so an AI assistant cannot add versions to a manager you kept for yourself.

You can flip the choice at any time without re-running the whole installer:

- `lerd node:manage` opts in (writes the PATH shims when using mise, or just records managed mode for nvm) and installs a default version.
- `lerd node:unmanage` removes any node/npm/npx shims and, when lerd owns the manager (an fnm it installed), uninstalls the Node versions it installed, leaving a clean system so your own Node (or bun) is used directly. With nvm it only clears managed mode: your nvm versions stay put.

Both also regenerate any host worker units (Vite and other `host: true` workers) so they switch between the managed Node, your system Node, and bun to match the new state. The dashboard and Settings exposes the same toggle: the Node page shows a **Let lerd manage Node** / **Stop managing** button.

The question is asked once and then remembered in `~/.config/lerd/config.yaml` (`node.managed`, alongside `node.manager` for the manager choice). After that, neither `lerd install` nor `lerd update` asks again or undoes your choice, you change it only with `lerd node:manage` / `lerd node:unmanage`. A config predating this adopts whatever lerd is currently doing (shims present means managed) as the remembered choice without prompting, so existing installs are never re-asked.

---

## bun

lerd works with [bun](https://bun.sh) as a drop-in alternative to the Node + npm toolchain. lerd never installs or version-manages bun: you install it yourself (`curl -fsSL https://bun.sh/install | bash`) and update it with `bun upgrade`. lerd only detects it and routes work through it.

### When lerd uses bun

On the host, lerd runs install, dev (Vite), and build through bun instead of npm when either of these is true:

1. **The project uses bun**, detected from a `bun.lockb` / `bun.lock` / `bunfig.toml` file or a `packageManager: bun` field in `package.json`. The Vite host worker runs `bun run dev`, installs run `bun install`, and builds run `bun run <script>`.
2. **There is no Node available** (you ran `lerd node:unmanage` and have no system Node) but bun is installed. bun then becomes the fallback JS runtime for every project, since it can run the same `package.json` scripts.

If a project looks like a bun project but bun isn't installed, lerd falls back to npm and prints a one-line install hint. Node-managed projects keep using Node unless they opt into bun via a lockfile.

### Pinning the runtime per project

bun is not a perfect Node drop-in: apps with native N-API addons (NestJS with some dependencies, and similar) can crash on bun because its libuv coverage is incomplete. Pin the runtime in `.lerd.yaml` to override detection:

```yaml
js_runtime: node   # or "npm": always use Node/npm, never bun (opts out of the no-Node fallback too)
# js_runtime: bun  # always use bun, even with Node managed and no bun.lockb
```

Use `js_runtime: node` for a site that must run on Node (then install Node on your machine or let lerd manage it), while other sites still use bun. Leave it unset to auto-detect.

You don't have to edit the file by hand. From the site's directory, `lerd js:runtime bun` and `lerd js:runtime node` write the same `js_runtime` field for you, and `lerd js:runtime auto` clears it back to auto-detect. Each one re-syncs the site's host workers so a running Vite/dev worker switches runtime straight away, exactly like the dashboard's bun/Node toggle. Run `lerd js:runtime` with no argument to see the current setting and what it resolves to.

### Lifecycle

Detection is live for display (the dashboard and Settings show a `🥟 bun <version>` chip and switch the runtime label to **JS Runtime** when bun is active) and for any worker generated after bun appears. Existing host worker units are static, so they keep their old command until regenerated. Regeneration happens on:

- `lerd link` / `lerd setup` for that site,
- `lerd node:manage` / `lerd node:unmanage` (rewrites every host worker),
- `lerd update`, which re-syncs host workers to the current runtime when bun is installed (only workers whose command actually changes are restarted).

So if you install bun after a site is already running, the UI reflects it immediately, and a `lerd update` (or re-link) switches the running Vite worker onto bun.

### Node inside the PHP-FPM container

The PHP image carries Alpine's own Node, whatever version the Alpine release ships, and the host's Node cannot run in the container for the same musl reason as bun. So linking a site (`lerd link`, `lerd park` or the watcher), resuming a paused one, `lerd isolate:node` and `lerd shell` fetch a musl build of the exact version the site runs on the host, once, from Node's unofficial builds, checks it against that release's checksums, and keeps it in `~/.local/share/lerd/node-musl/`. From then on `node`, `npm` and `npx` in `lerd shell`, in starship's prompt, and in anything `lerd php`, `lerd composer`, a console command, tinker or the MCP `exec` tool shells out to are that version rather than Alpine's. Those commands never download it themselves: until the build is there they keep the image's Node and say so, on stderr, at the top of the MCP tool's output and in the dashboard's tinker, naming `lerd shell` as the way to fetch it.

Packages installed from the host carry native builds for the host's platform, Rollup, esbuild, Lightning CSS and Tailwind's engine among them, which Node in the container cannot load. npm records the linux-musl builds in `package-lock.json` even when it skips them, so before `lerd php`, `lerd composer`, a console command, a vendor binary or `lerd shell` runs in the container, lerd fetches any of them `node_modules` lacks, checks each against the lockfile's integrity, and puts it at the path the lockfile names. The host's Node ignores them, and a Composer script such as `"ci:check": ["npm run check", "@test"]` runs its JS step in the container as it would on the host. This reads npm's lockfile only; with pnpm, Yarn or bun, run JS steps on the host (`lerd npm run build`).

### bun inside the PHP-FPM container

The host bun can't run inside the container (it's built for your host's libc, the container is Alpine/musl), so the container gets its own bun:

```bash
lerd php:bun install        # installs a musl bun into the container, via the bundled npm
lerd php:bun version        # shows what's installed
lerd php:bun remove         # deletes it and clears the volume
```

bun is installed into a persistent volume (`~/.local/share/lerd/bun` mounted at `/root/.bun`), shared across every PHP version and **kept across image rebuilds and pulls** (it lives in the volume, not the image, so a new base image never reinstalls it). It is on the container's `PATH`, so a bare `bun` or `bunx` resolves everywhere inside it: `lerd shell`, console commands such as `lerd artisan dev`, queue workers, and anything your code shells out to during a request. Update it in place with `lerd php:bun update` (or `bun upgrade` from inside `lerd shell`). When bun is installed on the host, `lerd link` / `lerd setup` also installs it into the container automatically. `lerd php:bun remove` clears the volume so the next install starts clean; because the volume is shared it removes bun for every PHP version at once, and the container need not be running.
