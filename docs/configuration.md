---
title: "Configuration files: config.yaml and .lerd.yaml"
description: "Reference for Lerd's two config files, the global config.yaml and the .lerd.yaml you commit with a project, with every field and an example of each."
---

# Configuration

## Global config: `~/.config/lerd/config.yaml`

Created automatically on first run with sensible defaults. When lerd saves it, keys that build does not know are kept, so an older lerd cannot drop a newer setting. A lerd process that was running when lerd was updated, such as an MCP server started by your editor, refuses to save it and asks to be restarted.

```yaml
php:
  default_version: "8.5"
node:
  default_version: "22"
  managed: true           # optional. Whether lerd manages Node (install/use/default
                          # via the active manager). With mise that
                          # includes PATH shims; with nvm the user's shell owns
                          # node/npm/npx. Written by the install prompt and by
                          # lerd node:manage / node:unmanage; honoured on lerd
                          # update so an opt-out is not undone. Omitted on
                          # configs predating it, which fall back to whether a
                          # node shim is on disk.
  manager: mise           # optional. Which version manager lerd drives: "mise"
                          # (the default, installed only when the host has none),
                          # or "nvm" (a user-installed nvm, picked
                          # automatically when you decline managed Node and nvm
                          # is present). Switchable from the dashboard's Node
                          # page; switching to mise fetches it on demand.
                          # "fnm" drives one that is already installed. Empty
                          # means mise, or fnm while an older lerd's is there.
  nvm_dir: ~/.nvm         # optional. Where nvm lives when manager is nvm.
                          # Written at install/switch so lerd-ui and the watcher
                          # (which never load your shell rc) find a custom
                          # $NVM_DIR. Empty falls back to $NVM_DIR or ~/.nvm.
  fnm_bin: /opt/fnm/fnm   # optional. Where your own fnm lives, and fnm_dir its
  fnm_dir: /opt/fnm/data  # $FNM_DIR when you set one. Recorded from a terminal
                          # by lerd install and lerd node:manager fnm, so lerd-ui
                          # and the workers run the same versions. Absolute paths.
shims:
  path_disabled: false    # optional. Set true (or run lerd path:disable) to keep
                          # lerd's shims dir (~/.local/share/lerd/bin with php,
                          # composer, node…) off your shell PATH, for typing
                          # `lerd php` explicitly instead. Honoured by install
                          # and update, so the rc entry is not re-added. lerd's
                          # own commands and workers are unaffected.
share:
  default_tool: cloudflare  # optional. Tunnel tool lerd share uses when no tool
                            # flag is given: ngrok, cloudflare, expose, serveo,
                            # localhost-run or pinggy. Written by lerd
                            # share:tool; omitted (the default) means
                            # auto-detect.
  ngrok_args: --host-header=rewrite
                            # optional. Extra flags every ngrok share passes to
                            # ngrok, for the ngrok features lerd has no setting
                            # of its own for (a host-header rewrite, a traffic
                            # policy file). Written by lerd share:ngrok-args;
                            # lerd share --ngrok-args wins for a single run.
nginx:
  http_port: 80        # host ports nginx publishes. Change these when another
  https_port: 443      # service already owns 80/443; nginx still listens on
                       # 80/443 inside its container, so only the host side
                       # moves and sites are then reached at
                       # https://myapp.test:10443. Change them with
                       # `lerd nginx:ports`, which applies them at once and
                       # moves each site's APP_URL along. An
                       # edit here is applied by the next `lerd start`, or
                       # by `lerd install` when going back below 1024 on
                       # Linux, which can need sudo.
  request_timeout: 60   # optional, default 60. Seconds nginx waits on a slow
                        # request before returning 504. Maps to
                        # fastcgi_read_timeout/fastcgi_send_timeout for PHP-FPM
                        # sites and proxy_read_timeout/proxy_send_timeout for
                        # proxy and custom-container sites. A project's
                        # .lerd.yaml request_timeout overrides it per site.
  runtime: host         # optional, macOS only. host (the default) lets nginx move
                        # to the host beside the native PHP runtime; container
                        # keeps it in the lerd-nginx container whatever PHP does.
                        # Applied on the next lerd php:runtime or lerd install.
                        # See the native runtime page for what else keeps it
                        # in its container.
container:
  runtime: podman       # optional, macOS on Apple silicon. podman (the default)
                        # runs every service in the Podman VM; apple runs each
                        # in its own VM through Apple's container runtime. Set
                        # it with lerd container:runtime, which moves the
                        # services; see the Apple containers page.
dns:
  enabled: true          # whether lerd manages DNS (lerd-dns, .test, HTTPS). Asked
                         # once at first install, then flipped with lerd dns:enable
                         # / dns:disable, never re-prompted. dns:repair re-runs the
                         # setup to fix a broken but enabled resolver.
  tld: "test"            # the suffix sites are served under. Dot-separated DNS
                         # labels (letters, digits, hyphens), so "test" or
                         # "internal.example.com". An unusable value is refused
                         # and lerd serves .test instead, which lerd doctor
                         # reports rather than applying silently.
  upstream:              # optional. Pins the upstream DNS servers lerd-dns
    - 192.168.100.129    # forwards non-.test queries to. Leave unset to
                         # auto-detect from the system resolver. Set this when
                         # auto-detection picks the wrong servers (e.g.
                         # systemd-resolved fallbacks like 9.9.9.9 instead of
                         # your LAN resolver). Plain IPs; an optional #port is
                         # allowed (e.g. 192.168.100.129#5353).
host_proxy:
  disabled: false         # set true to refuse setting up or starting any
                          # host-proxy dev server (lerd never supervises a
                          # process on the host). Default false.
  skip_confirmation: false # set true to link a host-proxy project without the
                          # "start this command on your host?" confirmation.
                          # Default false so a command from a cloned repo is
                          # never run unconfirmed. See usage/host-proxy.md.
ui:
  theme: nord             # optional. The dashboard colour theme, by id: a built-in
                          # one or a file in ~/.config/lerd/themes. It lives here
                          # rather than in the browser so every device that opens
                          # the dashboard shows the same lerd. Empty means the
                          # default theme. Set from the dashboard's System page.
                          # See features/dashboard-themes.md.
  trusted_origins:        # optional. Extra addresses the dashboard is opened on,
    - https://lerd.dev.example.com # such as a reverse proxy on a hostname of
                          # your own. Without it the page loads there but its live
                          # updates are refused. Exact scheme://host[:port], no
                          # wildcards; lerd doctor reports an entry it cannot use.
                          # The proxy has to pass the Host header through.
                          # Applied at once. See usage/remote-development.md.
tray:
  disabled: false         # optional. Set true (or run lerd tray off) to keep the
                          # system tray applet out of lerd start and lerd install,
                          # for a desktop that already shows lerd's state elsewhere
                          # or has no tray host at all. Turning it off also takes
                          # lerd-tray.service out of the autostart set. Also
                          # switchable from the dashboard's System page.
  high_contrast_icon: false # optional. Swaps the running icon for a single green
                          # glyph that reads on any panel, for mixed themes like
                          # KDE Breeze Twilight. Toggled with lerd tray icon.
auto_cleanup: true      # when true (default), lerd reclaims its own orphaned
                        # podman images on its own: the lerd-watcher runs a safe
                        # daily sweep, and a PHP rebuild or a service update/remove
                        # reclaims the image it just superseded. Only ever removes
                        # lerd's own images (old PHP build and base images,
                        # superseded service versions), never data volumes or
                        # images in use. Toggle with `lerd cleanup auto on/off`
                        # (or set this key); `lerd cleanup` still works on demand
                        # when off. See reference/commands.md.
worktree_location: inside  # optional. Where lerd puts a worktree it names the
                           # folder for (dashboard, MCP, lerd worktree add with no
                           # path): "inside" the site (default) or "sibling" next
                           # to it, so an IDE opened on the site does not index
                           # every branch too. See features/git-worktrees.md.
parked_directories:
  - ~/Lerd
services:
  mysql:       { enabled: true,  image: "docker.io/library/mysql:8.4",             port: 3306 }
  redis:       { enabled: true,  image: "docker.io/library/redis:7-alpine",        port: 6379 }
  postgres:    { enabled: false, image: "docker.io/postgis/postgis:16-3.5-alpine", port: 5432 }
  meilisearch: { enabled: false, image: "docker.io/getmeili/meilisearch:v1.60",    port: 7700 }
  rustfs:      { enabled: false, image: "docker.io/rustfs/rustfs:latest",          port: 9000 }
  mailpit:     { enabled: false, image: "docker.io/axllent/mailpit:latest",        port: 1025 }
dumps:
  enabled: false        # toggle via `lerd dump on/off` (or the antenna button in the
                        # dashboard). The bridge file and its conf.d ini are always
                        # mounted into every PHP-FPM container; this flag controls a
                        # runtime sentinel that the bridge stats on each request.
                        # True = capture, false = fast no-op. No FPM restart on toggle.
                        # See features/dumps.md.
  passthrough: false    # when true (and the bridge is on), dump()/dd() ALSO emit to the
                        # response via Symfony's stock VarDumper handler. Default off so
                        # responses stay clean. Read at PHP-FPM startup, so changing it
                        # requires restarting the FPM container for the value to take
                        # effect (`systemctl --user restart lerd-php<ver>-fpm` or
                        # `lerd restart`).
  buffer: 5000          # events lerd-ui keeps on disk for the Debug window, about 4.5 KB
                        # each (5,000 is some 22 MB). Kept between 3000 and 20000. Set with
                        # `lerd dump buffer`, System → Debug → Settings or MCP
                        # `diag dumps_buffer`; a running lerd-ui resizes straight away.
php:
  extensions: [mongodb] # custom PHP extensions (`lerd php:ext`). One declared set,
                        # applied to every PHP image lerd builds: extensions belong
                        # to you, not to a version, so a site that changes version
                        # keeps them.
  packages: [chromium]  # extra Alpine packages (`lerd php:pkg`), same model.
  odbc_drivers:         # vendor ODBC drivers registered with `lerd php:odbc`.
    - name: HDBODBC     # the name a DSN's Driver={...} asks for.
      driver: /home/you/sap/hdbclient/libodbcHDB.so
      description: SAP HANA
                        # lerd generates the unixODBC registry from this list and
                        # mounts it into every PHP container, so one registration
                        # covers every version and every site. The driver file
                        # itself stays where the vendor's installer put it.
  fpm_ondemand: false   # run every FPM container's pool as pm = ondemand, so a
                        # child exits after idle_suspend.timeout without a request
                        # (`lerd php:ondemand`).
  trust_host_ca: false  # trust the root CAs this machine added (a company CA)
                        # in every PHP image (`lerd php:trust-host-ca`).
  ext_apk_deps:         # extra Alpine packages required at build time by
                        # `lerd php:ext add <ext> --apk-deps <pkgs>` invocations.
                        # Keyed by extension name (build deps don't vary by PHP
                        # version), value is a list of apk package names, e.g.
                        # `gd: [libwebp-dev, libpng-dev]`. The PHP-FPM
                        # Containerfile reads this block on rebuild so the extra
                        # build deps reattach to the layer automatically.
  realised:             # what each version's image actually loaded, verified
                        # after its build. Managed by lerd, not hand-edited.
    "7.4":              # the declared set can't always be honoured (mongodb needs
      packages: []      # 8.1+; the 7.4/8.0 images are Alpine 3.16), so lerd records
      extensions: []    # the truth per version and never advertises what an image
                        # does not have.
```

---

## Per-project config: `.lerd.yaml`

A portable, self-contained description of a project's local environment. Created by `lerd init` or written manually, committed to the repository, and applied automatically by `lerd link` and `lerd init`.

### Fields

| Field | Description |
|---|---|
| `php_version` | PHP version for this project (highest priority, overrides `.php-version` and `composer.json`). The framework definition's range still applies, and `lerd link` reports when it moves the pin |
| `node_version` | Node version (highest priority, overrides `.nvmrc`, `.node-version`, and `package.json`); writes `.node-version` on apply if the file does not already exist |
| `framework` | Framework name (overrides auto-detection) |
| `framework_def` | Full framework definition, embedded automatically for custom (non-Laravel) frameworks so the project is portable across machines |
| `public_dir` | Override for the framework's default document-root subdirectory, e.g. `public_html` for a Laravel skeleton that doesn't use the conventional `public/` folder. Empty means use the framework default |
| `request_timeout` | nginx request timeout in seconds for this site. Maps to `fastcgi_read_timeout`/`fastcgi_send_timeout` for PHP-FPM sites and `proxy_read_timeout`/`proxy_send_timeout` for proxy and custom-container sites. Overrides the global `nginx.request_timeout`. Omit (or `0`) to inherit the global default of 60s. Raise it for apps with deliberately long-running requests |
| `front_controller` | When `true`, nginx runs only `index.php` and rewrites every other `.php` URL onto it, for apps whose router owns those paths (GLPI 11). See [A single front controller](./usage/nginx-overrides.md#a-single-front-controller) |
| `secured` | When `true`, HTTPS is enabled on apply |
| `domains` | Site hostnames, with or without the TLD (e.g. `[myapp, api]` or `[myapp.test, api.test]`, both register the same pair). The first entry is the primary; additional entries become aliases. Conflict-filtered domains stay in this list on disk but are not registered. A hostname may not contain whitespace, a slash, a quote, nginx punctuation (`{`, `}`, `;`, `#`) or a shell character (`$`, `` ` ``, `(`, `)`, `&`, `<`, `>`, a pipe), since it is written into the generated vhost's `server_name` and into framework commands. A site named after its folder leaves those characters out |
| `app_name` | Name the dashboard tile and the TUI title the site by, for a project whose framework gives lerd no name to read (a plain PHP site, for example). Wins over a Laravel `APP_NAME`. Display only, nothing is written to `.env` |
| `app_url` | Override for `APP_URL` (or the framework's URL key) written to `.env`. Highest priority, it beats the per-machine `sites.yaml` override and the default `<scheme>://<primary-domain>` generator. Use for custom path prefixes, ports, or unrelated hostnames you want shared across machines |
| `env_overrides` | Map of env var names to templated or static values, written into the main checkout's `.env` by `lerd env` and `lerd setup`, rewritten there when the site is secured or unsecured or its primary domain or TLD changes, and written into each worktree's `.env` when it is created, by `lerd env` run inside it, in the same pass that secures, unsecures or renames the site, and on every watcher pass after. Values may use <code v-pre>{{domain}}</code>, <code v-pre>{{scheme}}</code>, <code v-pre>{{site}}</code>, <code v-pre>{{branch}}</code>, and <code v-pre>{{parent}}</code> placeholders, or be plain strings. The main checkout skips a value naming <code v-pre>{{branch}}</code> or <code v-pre>{{site}}</code>, since both name a worktree, and every database connection key lerd writes for the framework (driver, host, port, name, user, password or URL): its database is chosen by `services`, `lerd db:use` or `.env.lerd_override`. A URL key the framework reads but lerd does not write, such as Laravel's `DB_URL`, is written as declared, and lerd does not create the database it names. When `APP_URL` is in `env_overrides` it takes precedence over the default rewrite and `app_url`; declared keys override defaults, undeclared defaults still apply, and a personal `.env.lerd_override` still wins in the main checkout. An application key the map declares is not generated over. Only a dotenv env file takes the map. The one exception is `DB_DATABASE` on a worktree whose `db_isolated` is true: the isolation flow owns that key and the watcher won't re-render it from the parent's template until isolation is turned back off. See [Env overrides](./features/git-worktrees.md#env-overrides) |
| `worktree_include` | Paths, relative to the project root, copied from the main repo into every new worktree, for gitignored files the app needs to run (`auth.json`, a `storage/oauth-private.key`, a local config folder). Files and directories both work; a path the worktree already has is left alone, and a path that escapes the project root is ignored. See [Extra files in a worktree](./features/git-worktrees.md#extra-files-in-a-worktree) |
| `env_passthrough` | Host environment variable names, glob patterns allowed, forwarded from lerd's own process into the one-shot commands it runs in the container (`lerd php`, console commands, composer, tests, tinker, `lerd shell`, MCP). Names only, never values. For an environment exported into the shell by a provider like direnv or sops; a provider that wraps the command sets `LERD_PASSTHROUGH_ENV` instead. See [External environment providers](./usage/php.md#external-environment-providers) |
| `env_provider` | Host command whose stdout is dotenv lines, for example `infisical export --env=dev --format=dotenv`. lerd runs it on `lerd env`, `lerd start` and, on Linux, the watcher's start on boot, after a one-time approval, and keeps the output in a tmpfs file that PHP loads before the framework boots, for web requests, workers and CLI alike. Provided secrets never land in `.env` or anywhere else on disk. Linux, and macOS on the container runtime. See [External environment providers](./usage/php.md#keeping-secrets-off-disk-env_provider) |
| `services` | Services to start on apply. Accepts built-in names, custom service names, or full inline definitions |
| `workers` | The workers `lerd start` brings back for everyone who clones the project (e.g. `queue`, `horizon`, `schedule`, `reverb`, `stripe`). The team's default: once `.lerd.yaml` is committed, lerd never rewrites it when a worker is started or stopped, those choices go to `worker_overrides` in `.lerd.local.yaml`. Before the first commit, a new project's setup and worker starts write this list, creating `.lerd.yaml` if nothing has yet, since nobody else has the file. Edit it on purpose to change the default |
| `worker_overrides` | One developer's exceptions to `workers`, written to `.lerd.local.yaml` by starting or stopping a worker: `true` starts a worker the list leaves out, `false` skips one it names. A worker without an entry follows `workers`, so one the team adds later still starts. `lerd worker start` or `stop` with `-i` writes the instance's own `instances.<name>.worker_overrides`, which wins for that instance. See [Local overrides](#local-overrides-lerdlocalyaml) and [Instances](usage/instances.md#workers-of-an-instance) |
| `worker_options` | Values for a worker's tunable options, keyed by worker name then option (e.g. `queue: {queue: high,default,low}`). Written by `lerd queue:start --queue …` and by the dashboard's worker gear; read by every later start, so the project's own queues and limits survive a restart, a reinstall and a fresh clone. See [Worker options](./usage/queue-workers.md#worker-options) |
| `container` | Custom container config for non-PHP sites. When present, lerd builds a dedicated container from the project's Containerfile and nginx reverse-proxies to it. See below and [Custom Containers](./usage/custom-containers.md) |
| `custom_workers` | Custom worker definitions (name to config map). Works for both PHP and custom container sites. See below |
| `db` | Database targeting for non-PHP projects: `service` (e.g. `mysql`, `postgres`) and `database` name |
| `stripe` | Optional Stripe webhook listener config: `path` (forward route, defaults to `/stripe/webhook`), `secret_env_key` (which `.env` key holds the secret, defaults to auto-detection), `project_name` (a `stripe login --project-name` login used instead of the `.env` secret, written to `.lerd.local.yaml`), plus `thin_events` and `thin_path` to forward thin events. See [Stripe](./usage/stripe.md) |
| `instances` | Runs the checkout as several sites. Each key is an instance name, a DNS label such as `eu`, and each instance may set `domains` (default `<name>.<site domain>`), `db` (`service` and `database`), `workers` (replaces the top-level list for that instance) and `env_overrides`. An instance shares the checkout, PHP and Node versions, framework, `vendor/` and `node_modules/`. Instances need the shared PHP-FPM runtime, so FrankenPHP, custom container and host-proxy sites are refused, and on SQLite each instance must name its own database file under its `env_overrides`. `.lerd.local.yaml` can change single fields of an instance. See [Instances](./usage/instances.md) |
| `project`, `domain`, `apps` | Only in the `.lerd.yaml` at the root of a repository whose apps lerd links as one [project](./usage/projects.md): the project's name, its domain, each app's `path` with `entry: true` on the one that answers the domain, and an app's `env_overrides`, which may name another app such as <code v-pre>{{web.url}}</code> |
| `mcp_inject` | Set `false` to opt the project out of automatic AI/MCP config refresh. `lerd update`/`install` then never rewrites this project's committed MCP config or skill files. An explicit `lerd mcp:inject` still writes. See [MCP](./features/mcp.md#project-scoped-registration) |

### Basic example

```yaml
php_version: "8.5"
node_version: "22"
framework: laravel
secured: true
services:
  - mysql
  - redis
```

### Custom public folder

When the project ships with a non-standard document root (e.g. a Laravel skeleton that uses `public_html/` instead of `public/`), set `public_dir`:

```yaml
framework: laravel
public_dir: public_html
```

On `lerd link` this value becomes the site's document root in the generated nginx vhost; it takes precedence over the framework's default. No need to define a full `framework_def` just to change the doc root.

### Custom container example

For non-PHP sites (Node.js, Python, Go, etc.), define a `container` section instead of `php_version` and `framework`:

```yaml
domains:
  - nestapp
container:
  port: 3000
  containerfile: Containerfile.lerd
services:
  - mysql
  - redis
custom_workers:
  dev-server:
    label: Dev Server
    command: npm run start:dev
    restart: always
```

Every field of a worker becomes a line of the systemd unit lerd generates, so none of them may contain a newline or a NUL. A worker whose `label`, `command`, `restart` or `schedule` carries one is refused with the offending field named, rather than written out as a unit. `.lerd.yaml` is committed and travels with a checkout, so a cloned project cannot use a worker definition to add directives to a unit on your machine.

When `container` is present, `php_version`, `framework`, and `node_version` are ignored.

#### `container` fields

| Field | Required | Default | Description |
|-------|----------|---------|-------------|
| `port` | yes | | Port the app listens on inside the container |
| `containerfile` | no | `Containerfile.lerd` | Path to the Containerfile (relative to project root) |
| `build_context` | no | `.` | Build context directory (relative to project root) |
| `trust_ca` | no | `false` | Add lerd's CA to the image's trust store, so code in the container can call other `.test` sites over HTTPS |

See [Custom Containers](./usage/custom-containers.md) for the full guide.

### Custom workers

Custom workers can be defined for any site type (PHP or custom container). Each entry in `custom_workers` maps a name to a worker config:

```yaml
custom_workers:
  queue:
    label: Queue Worker
    command: node dist/queue.js
    restart: always
  cron:
    label: Cron Job
    command: node dist/cron.js
    restart: on-failure
    schedule: minutely
```

#### Worker config fields

| Field | Required | Default | Description |
|-------|----------|---------|-------------|
| `label` | no | worker name | Display name in the dashboard |
| `command` | yes | | Shell command to run inside the container |
| `restart` | no | `always` | `always` or `on-failure` |
| `schedule` | no | | systemd OnCalendar expression for timer-based workers (e.g. `minutely`, `*-*-* *:00:00`) |
| `conflicts_with` | no | | List of worker names to stop before starting this one |
| `host` | no | `false` | Run on the host through the Node version manager instead of inside the PHP-FPM container. Used for Node.js tools (Vite, Tailwind watcher, Encore) that need direct filesystem access for HMR |
| `per_worktree` | no | `false` | Worker can run independently per git worktree under `lerd-<wname>-<site>-<wt>`. Required for worktree auto-start; without it, host workers stay bound to the parent site only |
| `replaces_build` | no | `false` | While running, the worker provides the asset manifest so the static `npm run build` step is unnecessary. `lerd worktree add` skips its build prompt when an opted-in `replaces_build` worker is present |

Worker definitions stay in `custom_workers` permanently. The `workers` field (a separate list of names) tracks which are currently active and is synced automatically by start/stop commands.

#### Worker options

A framework worker that declares a `tune_command` exposes the values a project may want to change (Laravel's queue worker: `queue`, `tries`, `timeout`). They are persisted per worker under `worker_options` and applied on every start, so tuning survives the restart that produced it:

```yaml
worker_options:
  queue:
    queue: high,default,low
    tries: "5"
```

A value equal to the framework's own default is not written, values may not contain whitespace, and an option the definition does not declare is ignored. See [Worker options](./usage/queue-workers.md#worker-options).

Framework yamls (under `lerd-frameworks/frameworks/<framework>/<version>.yaml`) declare workers under a sibling `workers:` block with the same shape, so `host`, `per_worktree`, and `replaces_build` apply there too. Every framework yaml that builds assets with vite (Laravel 9+, Statamic 4+, Symfony 5+, CakePHP 4+, Tempest) uses this for `vite` (`host: true`, `per_worktree: true`, `replaces_build: true`), gated on `node_modules/vite` so the worker only appears once the project actually installs a dev server. Laravel also declares `mix` in the same shape for projects still on Laravel Mix, gated on `node_modules/laravel-mix`. Any custom framework can do the same to teach lerd about per-branch dev servers.

### Inline custom service definitions

Custom services can be defined directly in `.lerd.yaml` instead of (or in addition to) registering them with `lerd service add`. This makes the project fully self-contained: cloning it and running `lerd link` is enough to reproduce the environment.

Because an inline service runs a container image and command that come from the project, `lerd link` shows the image, command, and ports of a not-yet-installed inline service and asks before installing it (a non-interactive or dashboard link, which is itself an explicit action, proceeds without the prompt). lerd also rejects control characters in service fields so a definition can't inject directives into the generated container unit. Only link projects you trust, the same as before running their build or dev scripts.

```yaml
php_version: "8.5"
node_version: "22"
framework: laravel
secured: true
services:
  - redis
  - mongodb:
      image: docker.io/library/mongo:7
      ports:
        - 27017:27017
      environment:
        MONGO_INITDB_ROOT_USERNAME: root
        MONGO_INITDB_ROOT_PASSWORD: secret
      data_dir: /data/db
      description: "MongoDB document store"
      env_vars:
        - MONGO_URI=mongodb://root:secret@lerd-mongodb:27017/{{site}}
      site_init:
        exec: >
          mongosh admin -u root -p secret --eval
          "db.getSiblingDB('{{site}}').createCollection('_init')"
```

The inline definition schema is identical to a [custom service YAML file](./usage/custom-services.md#yaml-schema). On apply, the service is registered to `~/.config/lerd/services/<name>.yaml` then started.

If a service with that name already exists locally and the definitions differ, a diff is shown and you are asked whether to replace it:

```
~ service/mongodb already exists and differs:

--- service/mongodb (current)
+++ service/mongodb (.lerd.yaml)
@@ -1,4 +1,4 @@
 image: docker.io/library/mongo:7
-description: MongoDB
+description: MongoDB document store
 ...

Replace service/mongodb with the version from .lerd.yaml? (y/N)
```

Once a service is registered, the registered definition is the one lerd runs. The inline block stays a record of what the project asked for at link time, so an old copy committed months ago cannot put an already-installed service back on the image or the host port it shipped with: `lerd install` regenerates every unit from `~/.config/lerd/services/<name>.yaml`. Use the replace prompt above to move a registered service to a newer inline definition.

### Custom frameworks

When `lerd init` runs in a project that uses a custom framework (one added with `lerd framework add`), the full framework definition is embedded under `framework_def`. On a fresh machine the definition is restored automatically before linking, no manual `lerd framework add` step needed.

```yaml
framework: wordpress
framework_def:
  label: WordPress
  public_dir: .
  detect:
    - file: wp-config.php
  env:
    file: .env
  ...
```

If a framework with that name already exists locally and differs from the embedded definition, a diff is shown before applying.

### Applying `.lerd.yaml`

The config is applied whenever `lerd link` or `lerd init` runs in the project root:

- **`lerd link`**: framework definition restored, `.node-version` written, PHP version applied, HTTPS toggled, services registered and started.
- **`lerd init`**: installs PHP FPM if needed, then runs `lerd link` (which applies everything above). Re-runs the wizard if `--fresh` is passed.

Commit `.lerd.yaml` to the repository. On a fresh machine, `lerd link` is sufficient to reproduce the full local environment. Lerd writes the file through a temp file and a rename so a crash or two concurrent writers can never leave it half-written, and it normalises the output (two-space indentation, `services` and `workers` sorted), so a worker starting or stopping produces a minimal, stable git diff rather than a reshuffled block.

The Lerd watcher also monitors `.lerd.yaml` for changes. When you switch branches with a different config the PHP and Node versions are re-detected and applied automatically, no manual `lerd link` or `lerd init` needed. See [Automatic version switching](./features/project-setup.md#automatic-version-switching) for details.

`lerd isolate`, the UI PHP version selector, and the MCP `site` tool's `php` action all keep `php_version` in sync when this file exists.

`lerd secure`, `lerd unsecure`, the UI HTTPS toggle, and the MCP `secure`/`unsecure` tools keep `secured` in sync. Securing a project that has no `.lerd.yaml` yet creates one to record it, so relinking the project later brings it back on HTTPS; unsecuring never creates the file.

### Local overrides: `.lerd.local.yaml`

A second, untracked file next to `.lerd.yaml`. Every key it sets wins over the committed one, and nothing lerd writes ever moves those keys back into `.lerd.yaml`. Use it when a machine, or a temporary worktree, needs a setting the repository should not carry: an extra domain, an isolated database, a different PHP version for one branch.

```yaml
# .lerd.local.yaml
domains:
  - acme-checkout
db_isolated: true
```

The file takes the same fields as `.lerd.yaml`, in the same shapes. Merging is per top-level key: a list replaces the committed list entirely, a map or section (`env_overrides`, `worker_options`, `stripe`) merges key by key, and everything the local file does not mention keeps the committed value. When lerd saves `.lerd.yaml`, a section the local file only partly sets still gets its other keys written. The file is optional and may exist on its own, without a `.lerd.yaml` next to it.

You do not have to gitignore it: whenever the file exists, `lerd link` adds it to the repository's `info/exclude`, the one git reads for that checkout, so it never shows up in `git status`. That holds for a project in a subfolder of a repository and for a worktree checkout as well as for one at the root of a clone. Lerd writes three things there, keeping every other key in the file as it was and excluding it the same way: isolating or sharing a worktree's database records `db_isolated`, a Stripe CLI login records `stripe.project_name`, and starting or stopping a worker records it under `worker_overrides`. Lerd never removes the file.

Worker choices are recorded as exceptions rather than as a copy of the list, so the team's `workers:` keeps reaching you:

```yaml
# .lerd.local.yaml
worker_overrides:
  horizon: false   # the team list has it, don't start it for me
  schedule: true   # the team list doesn't, start it for me
```

Starting or stopping a worker sets its entry, and putting it back to match `.lerd.yaml` removes the entry. In a project with no `.lerd.yaml` yet, starting a worker creates the file with that worker in its list, and stopping one records nothing.

Because the committed file stays the source of truth for everything else, commands that persist a setting still write `.lerd.yaml`, and a save never leaks a locally overridden value into it. Changing a setting the local file owns, say running `lerd runtime frankenphp` while the local file pins `runtime`, is refused before anything is written: the local file has to change for that value to change. That includes the pins that also have a dotfile of their own, so `lerd isolate` and `lerd isolate:node` refuse rather than writing a `.php-version` or `.node-version` the next link would undo.

`lerd site:doctor` names the overridden keys in its `project_config` line, so a domain or a database that is not in `.lerd.yaml` is visible rather than looking like lerd ignoring the committed file. The watcher monitors the local file exactly like `.lerd.yaml`, so editing it re-applies the PHP and Node versions on the spot.
