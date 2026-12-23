---
title: "Put a local dev server on a .test domain"
description: Run any dev server on the host with nginx reverse-proxying the domain to it
---

# Host-Proxy Sites

A host-proxy site runs your project's dev server directly on the host instead of inside a container, and nginx reverse-proxies the site's domain to it. The dev server can be anything that listens on a port: a Node tool (NestJS, Next, Nuxt, Vite, Angular), a Python server (Django, FastAPI/uvicorn), Rails, a Go or Rust binary, or any command you'd normally run by hand. Lerd supervises it as a worker so it auto-restarts, has logs, and self-heals.

Compared to [custom containers](custom-containers.md), host-proxy sites skip the image build and the container entirely, so they start instantly and file-watch/HMR works natively (no virtiofs inotify caveat). The trade-off is that the dev server runs on the host, so it reaches lerd's services over loopback rather than the container network. Lerd's env writer handles that for you (see [Env](#env)).

When a [framework definition](framework-definitions.md#frameworks-that-are-not-php) describes the project, it brings its dev command, workers, commands, env wiring and doctor checks with it.

## Quick start

`lerd init` sets it up for you. With no PHP in the project, the wizard recognises the runtime from its manifest and offers proxy mode as the default: a `package.json` is Node and gets its dev script (`start:dev`, `dev`, `serve`, `start` in preference order), a `config.ru` is Rack or Rails, `manage.py` is Django, and a `Gemfile`, `go.mod`, `Cargo.toml`, `pyproject.toml` or `requirements.txt` gets that language's usual command. It auto-assigns a free port and asks about HTTPS and services:

```bash
cd ~/Projects/api.example.com
lerd init
lerd link
```

The command is only a starting point, so edit it in the wizard when your app starts differently (a FastAPI app under uvicorn, say). Or write the `proxy` block in `.lerd.yaml` by hand and link. The command and port are all lerd needs:

```yaml
domains:
  - api.example.com
secured: true
services:
  - postgres
  - redis
proxy:
  command: python manage.py runserver 0.0.0.0:8000
  port: 8000
```

```bash
lerd link
```

Lerd starts the dev server, generates the proxy vhost, and serves the domain. Open `https://api.example.com.test` (or whatever TLD you configured).

## Configuration

The `proxy` section in `.lerd.yaml` is mutually exclusive with `container:` (a site is one or the other, and `lerd site:doctor` rejects setting both). For a framework whose definition declares its dev server, the section is optional: it overrides only the fields it sets, and the definition supplies the rest, the `port` included.

| Field | Required | Default | Description |
|-------|----------|---------|-------------|
| `command` | no | | Dev command lerd supervises, e.g. `npm run start:dev`, `python manage.py runserver`, `bin/rails server`. Empty means proxy-only: you run the server yourself and lerd only wires the proxy. |
| `port` | yes, unless the framework declares it | | Port the dev server listens on. lerd injects this and proxies to it. |
| `ssl` | no | `false` | Set to `true` only if the dev server itself serves HTTPS on its port (nginx proxies via `https://` with `proxy_ssl_verify off`). On a dev server that answers plain HTTP it makes every request a 502; the site's own HTTPS comes from `secured`. |
| `port_env_key` | no | `PORT` | Environment variable the port is injected as. Most servers read `PORT`; set this if yours uses a different name. |
| `host_env_key` | no | `HOST` | Environment variable the bind address is injected as. Most servers read `HOST`; set this if yours uses a different name, e.g. `HOSTNAME` for a Next.js standalone server. |
| `inject_host` | no | `true` | Whether lerd injects the bind-address env (see [Binding](#binding)). Set `false` to opt out entirely, for a server that reads `HOST` for something else or manages its own bind. The port injection is unaffected. |

## Ports

For Node projects the port is auto-assigned: `lerd init` starts from a default and walks up to the first free port, skipping any port another host-proxy site reserves and any port already bound on the host (so it never silently collides with a lerd service, for example gotenberg on 3000). A port named explicitly in the command is respected and reused. For hand-written configs, set `port` to whatever your server listens on.

Lerd sets both sides of the contract: it injects the chosen port via `PORT` (or `port_env_key`) so a server that honours it binds there, and points nginx at the same port. It does not probe the live socket, so a server that ignores the env var and hardcodes a different port will not be reached. For those, name the port directly in the command (for example `vite --port 5173 --strictPort`, or `runserver 0.0.0.0:8000`) so both sides agree.

When another process has the port as lerd starts the server, what happens depends on the site's framework. With a definition that declares [`move_port`](framework-definitions.md#frameworks-that-are-not-php), lerd waits five seconds for the server's own old process to let go and then starts it on the next free port, points nginx there and says so. The move lives on this machine only: `.lerd.yaml` keeps its port, and the site goes back to it the next time its server starts and finds it free. A command that names the port itself is never moved. Any other site keeps its port: lerd names the command that finds what has it, and `lerd site:doctor` reports it. A port you edit in `.lerd.yaml` reaches nginx and the server on the next `lerd link`.

A server that stays running without its port, as `nest start --watch` does when the port is taken at boot, is moved by `lerd restart`.

A command may also read the port itself, as `$PORT`, `${PORT}` or `${PORT:-5173}` (or the same with your `port_env_key`). Lerd writes the assigned port into those references before it starts the server, so `vite --port ${PORT:-5173} --strictPort` binds the parent's port on the site and each worktree's own port in that worktree.

## Binding

nginx runs inside a container and reaches your dev server over the host gateway, not loopback. A server bound to `127.0.0.1` (the common dev default) is therefore unreachable through the proxy: depending on the framework it surfaces as a connection error, or as a stray all-interfaces HMR socket answering every request with `426 Upgrade Required` (the symptom seen with Nuxt).

To avoid this, lerd injects `HOST` (or `host_env_key`) alongside the port, which Nuxt, NestJS, and most Node servers honour. On Linux it injects the host-gateway IP nginx proxies to, so when that gateway is a private bridge address the dev server is reachable from the container but stays off your other interfaces. It falls back to `0.0.0.0` when the gateway isn't known yet or isn't a local address lerd can bind (some rootless networking modes), and macOS uses `0.0.0.0` because it reaches the host through gvproxy. Where netavark's `host.containers.internal` does not reach the host, lerd tries the address of its `lerd0` link (`192.0.2.1`) next, before the host's LAN IP. That address does not depend on your network connection and is not routed on your network, so a dev server bound to it starts at boot without Wi-Fi and by default other machines cannot reach it. Setups where neither works and the container routes back to the host through the host's LAN IP bind that address, so the dev server stays reachable from the LAN. When the host gateway changes (a network switch), lerd rebinds and restarts any running dev server so it tracks the new address. The watcher also checks every 30 seconds that each host-proxy vhost and running dev server is on the address in lerd's hosts file, so an address that `lerd start` or `lerd link` moved, as after an upgrade, is picked up as well; a dev server whose command changed since you approved it is left running as it is until you `lerd link` to review it. A `HOST` you set yourself later in the command still wins. Servers that ignore the env var (notably the raw Vite CLI, which reads a flag) must bind explicitly: name `--host` in the command, for example `vite --host --port 5173 --strictPort`.

If a server reads `HOST` for something else, or you already set it in your `.env` (dotenv won't override a variable already in the environment, so the injected value would win), set `inject_host: false` to suppress the injection and manage binding yourself. The port injection is unaffected.

## Vite

Vite checks the request's `Host` header against its `allowedHosts` list and answers anything else with `403 Blocked request`. Because nginx proxies with the site domain as the `Host`, a default Vite project returns 403 through the lerd proxy until you allow the domain. Add it to `server.allowedHosts` in `vite.config` (or set `allowedHosts: true`). The raw Vite CLI also ignores `HOST` (see [Binding](#binding)), so add `--host` to the command. `lerd init` prints these reminders when it detects a Vite dev command.

## Ruby and Rack

`lerd init` treats a project with a `config.ru` as a Rack app, even when a `package.json` sits next to it, as it does in a Rails app with jsbundling. The default command depends on what it finds:

| Project | Default command |
|---------|-----------------|
| Rails (`bin/rails` present) | `sh -c 'exec bin/rails server --binding "$HOST"'` |
| Any other Rack app (Sinatra, Roda, Hanami…) | `sh -c 'exec bundle exec rackup --host "$HOST" --port "$PORT"'` |

The shell wrapper is there because these servers don't bind from lerd's variables on their own: rackup ignores `PORT` and `HOST` entirely, and Rails reads `PORT` but takes its bind address from `BINDING`. Reading the variables inside `sh -c` keeps the port lerd assigns, including a worktree's own port, and follows the host gateway when it changes.

Rails also answers requests for an unknown `Host` with "Blocked hosts" in development. Recent versions allow `.test` and `.localhost` out of the box, so the default TLDs work as they are; on another TLD, add your site domain in `config/environments/development.rb`, for example `config.hosts << ".dev"`. `lerd init` and the web wizard remind you when they detect a Rails app.

Lerd doesn't manage Ruby itself; [Finding your toolchain](#finding-your-toolchain) lists where it looks for one. rbenv reads `.ruby-version`, while mise and asdf want `.tool-versions` (or `mise.toml`), since mise ignores `.ruby-version` unless you enable idiomatic version files. If you'd rather not install Ruby on the host, use a [custom container](custom-containers.md): the starter Containerfile `lerd init` writes for a Rack app installs your gems and runs rackup on the chosen port.

## Finding your toolchain

Lerd brings its own handling for Node, but Ruby, Python, Go and Rust come from your machine. The dev server runs with a fixed PATH rather than your login shell's, so for every manifest at the project's root lerd adds the directories where that toolchain usually lives, when they exist. They come right after lerd's own shims, so its `php` still wins:

| Manifest | Added to the dev server's PATH |
|----------|--------------------------------|
| `Gemfile`, `config.ru` | mise, rbenv and asdf shims |
| `pyproject.toml`, `requirements.txt`, `Pipfile`, `manage.py` | mise, pyenv and asdf shims |
| `go.mod` | mise and asdf shims, then after the system directories `/usr/local/go/bin` from the go.dev installer and `~/go/bin` for tools you `go install`, such as air |
| `Cargo.toml` | mise and asdf shims, `~/.cargo/bin` from rustup |

Each tool picks the version the way it does in your shell: mise from `mise.toml` or `.tool-versions`, asdf from `.tool-versions`, rbenv and pyenv from `.ruby-version` and `.python-version`, rustup from `rust-toolchain.toml`. A mise shim with no version set falls through to the next directory, while asdf needs one set, `system` included. A toolchain your distro or Homebrew installs works as is. A custom `CARGO_HOME`, `RUSTUP_HOME` or `GOPATH` isn't followed, because lerd's background services rewrite the dev server unit without your shell's environment, so with one, set it in the command and call the tool by its full path.

## Lifecycle

The dev server is the site's main process, not a togglable worker. Its health drives the site's running indicator, and its lifecycle follows the site:

- `lerd link` and `lerd unpause` start it.
- `lerd pause` stops it (and replaces the vhost with a landing page).
- `lerd restart` restarts it. A process that outlives its unit can hold the port for a moment after the unit reports stopped, so the restart stops the server, gives the port up to 30 seconds to come back, and then starts it. If the port is still taken it says so and starts the server anyway, because what usually holds a dev server's port is something else entirely, and the unit retries by itself until the port frees. Run the `ss`/`lsof` command it prints to find out what has it.
- `lerd unlink` stops it and removes its unit.

If it dies it is restarted automatically (`Restart=always`), and lerd's worker-heal pass recovers it if it ever gets stuck, while leaving paused sites alone. Because pause already stops it, there is deliberately no separate start/stop toggle for the dev server in the dashboard.

A server that compiles before it answers (Rust, Go, Java, .NET) shows a Compiling, Rebuilding or Build failed page while its port is down, when its framework declares a build step. A site waking from idle-suspend starts on what it built unless a watched file changed while it slept, and a server whose own watcher restarts it can keep its socket through the restart. See [Servers that compile first](framework-definitions.md#servers-that-compile-first).

For a proxy-only site, which has no command for lerd to run, there is no unit to reflect, so the running indicator instead follows the proxied port: it is green while the dev server you start yourself is listening on it, and grey otherwise.

The dashboard shows a **Proxy** badge with the port (mirroring the container badge custom-container sites get), and the dev server's journal is available under a read-only **Dev Server** logs tab. The site header carries a reload button that restarts the dev server, the same thing `lerd restart` does; proxy-only sites, which have no command for lerd to run, do not get it. From the CLI:

```bash
journalctl --user -u lerd-app-<site> -f
```

## Trust and consent

A host-proxy dev server runs your project's command directly on the host (as a systemd `--user` unit on Linux, under lerd-supervisor on macOS), outside any container. Because the command can come from a project's committed `.lerd.yaml`, lerd will not silently supervise a command you have not agreed to run. Three gates enforce this:

- **Explicit setup only.** A dev-server unit is only ever created by an explicit action: `lerd init`, `lerd link`, or clicking Link in the dashboard. Nothing is installed just because a folder appears in a parked directory.
- **Command confirmation.** When you `lerd link` a project whose `.lerd.yaml` already carries a `proxy:` block you did not author through the wizard, lerd prints the exact command and asks before installing and starting it. Re-linking with the same approved command, choosing it in the `lerd init` wizard, clicking Link in the dashboard, or passing `lerd link --yes` all count as consent and skip the prompt. A non-interactive `lerd link` with an unapproved command is refused rather than run blindly.
- **Drift protection.** lerd records the approved command in its site registry. If `.lerd.yaml`'s dev command later changes (for example after a `git pull`), `lerd start` and boot restore will not auto-run the new command; they warn and wait for you to `lerd link` again to review and approve it.

Two global settings in `config.yaml` tune this (both default to the safe value, so existing installs are unaffected):

```yaml
host_proxy:
  disabled: false           # set true to refuse all host-proxy dev servers
  skip_confirmation: false  # set true to link without the confirmation prompt
```

Note that this gate is about consent, not sandboxing: a dev server you approve runs with your full user privileges, exactly as if you had run it in a terminal. Only link projects you trust, the same way you would before running `npm run dev` or `npm install` on them.

## Env

A host-proxy app runs on the host, off the podman bridge, so it can't resolve container DNS names like `lerd-postgres`. `lerd env` rewrites service connections accordingly: any `lerd-<name>` host, whether bare (`DB_HOST=lerd-postgres`) or embedded in a URL (`MONGO_DSN=...@lerd-mongo:27017/db`), becomes `127.0.0.1`, and the port is remapped from the container port to the service's published host port (so mariadb's `3306` becomes `3411` while redis stays `6379`). Only a whole hostname is rewritten, so a domain that merely contains `lerd-`, such as a worktree's `APP_URL=https://feature-lerd-fix.acme.test`, keeps its value.

```bash
lerd env
```

Run this after linking so the app can reach postgres, redis, and friends on loopback. `lerd env` is geared to the common `.env` conventions; if your stack reads connection settings from somewhere else, point it at `127.0.0.1` and the service's published host port yourself.

## Services

Add services in `.lerd.yaml` exactly as for any other site. They run as lerd-managed containers and publish on the host's loopback interface, which is where `lerd env` points the app.

```yaml
proxy:
  command: npm run start:dev
  port: 3000
services:
  - postgres
  - redis
```

## HTTPS

`lerd secure` and `lerd unsecure` work with host-proxy sites. nginx terminates TLS and proxies plain HTTP to the dev server.

If the dev server serves HTTPS on its own port, set `ssl: true` under `proxy:` so nginx proxies via `https://` and skips certificate verification.

## Proxy-only mode

Leave `command` empty (or unset) to run the server yourself. Lerd only wires the nginx vhost to the configured port and supervises nothing:

```yaml
proxy:
  port: 3000
```

Start your server however you like; nginx proxies the domain to it.

## Worktrees

[Git worktrees](../features/git-worktrees.md) of a host-proxy site each run their own dev server from the worktree checkout, mirroring the parent's command on their own auto-assigned port, behind the worktree domain (`branch.site.test`) using the parent's wildcard certificate for HTTPS. Add one from the dashboard's worktree modal or with `git worktree add`; lerd detects it and wires the per-worktree dev server automatically. The modal omits the assets build step for host-proxy sites since the dev server runs continuously.

lerd starts a worktree's dev server once, when the worktree is created. A commit or checkout in the worktree refreshes its vhost and leaves the server as it is. When the watcher restarts it refreshes the worktree dev servers that are running and starts one only for a worktree that never had one, such as a worktree added while the watcher was down, so a stopped one stays stopped and a restart never starts one for every branch at once. Unlinking the site forgets this, so its worktrees' dev servers start again once it is linked and the watcher restarts. Run `lerd worker stop app` or `lerd worker start app` inside the worktree to stop or start its dev server by hand.

Starting a dev-server worker such as Vite in a worktree leaves its domain proxied to the worktree's own dev server, never served as a PHP site.

A worktree keeps its port for good: lerd writes it to the worktree's `.env` under `PORT` (or `port_env_key`), or, for a project that keeps its environment elsewhere, such as a secrets manager, records it on the parent site. Each worktree's port stays reserved, so worktrees started together never share one.

[Database isolation and cloning](database.md) work for host-proxy worktrees: lerd clones the parent database into a per-worktree database and repoints the worktree's `.env`. Migrations are never run as part of isolation, the clone already carries the schema, so there is no need for lerd to know your migration command. If you isolate with an empty schema instead of cloning, run your own migration command in the worktree.

## CLI commands

| Command | Description |
|---------|-------------|
| `lerd init` | Detect a Node project and run the host-proxy wizard |
| `lerd link` | Start the dev server and generate the proxy vhost |
| `lerd unlink` | Stop the dev server, remove its unit and vhost |
| `lerd env` | Wire service connections to loopback for the host app |
| `lerd secure` / `lerd unsecure` | Toggle HTTPS |
| `lerd pause` / `lerd unpause` | Pause/resume the site and dev server |
| `lerd restart` | Restart the dev server |
