## Lerd, a local PHP development environment

This project runs on **lerd**, a Podman-based PHP development environment. It is framework-agnostic: Laravel, Symfony, WordPress, Drupal, Magento, CakePHP and any custom framework are all driven by a framework definition (YAML), never by lerd hardcoding a framework's name. Use the `lerd` MCP server to manage it from the chat.

The MCP surface is **fifteen tools**, each driven by an `action` argument except `test`: `site`, `service`, `db`, `env`, `runtime`, `worker`, `exec`, `test`, `framework`, `diag`, `logs`, `request`, `worktree`, `workspace`, `plugin`. Always pass `action`. Most actions also accept an optional `path` that defaults to the directory the assistant was opened in (then `LERD_SITE_PATH` if set), so you can usually omit it. Start with `site` `list`.

### Architecture

- PHP runs in Podman containers named `lerd-php<version>-fpm`; each has composer and the site's Node (or the image's, as `exec` output says); the PHP version is resolved from `.lerd.yaml` → `.php-version` → `composer.json` `require.php` constraint (matched against installed versions) → global default
- Nginx routes `*.test` domains to the correct PHP-FPM container
- Services (MySQL, Redis, PostgreSQL, etc.) and custom services run as Podman containers via systemd quadlets
- Node.js runs through a version manager, mise (default), or an nvm or fnm already there (switched with `node:manager`, patched with `node:update`); per-project version via `.node-version`. The **package manager** is the project's, not lerd's: a `packageManager` pin in `package.json` wins, then the lockfile (`pnpm-lock.yaml` → pnpm, `yarn.lock` → yarn, `bun.lock*` → bun, else npm). pnpm and yarn run through corepack, and installs use the manager's frozen-lockfile mode (`pnpm install --frozen-lockfile`, `yarn install --immutable`, `npm ci`). Never assume `npm run dev`/`npm ci` — the worker command and the setup steps follow the detected manager
- Framework workers (queue, horizon, vite, …) run as systemd user services named `lerd-<worker>-<sitename>`, defined per-framework in YAML; Laravel's `vite` host worker runs the dev script for HMR via the project's package manager; workers and setup commands take an optional `check` (`file` or `composer`) for conditional visibility; `conflicts_with` auto-stops conflicting workers on start. Per-worker flags: `host: true` (runs on the host, for HMR-sensitive Node tools), `per_worktree: true` (one per worktree, `lerd-<worker>-<site>-<branch>`), `replaces_build: true` (serves the asset manifest while running, so a worktree add skips the static build)
- `.lerd.yaml` `env_provider` (Infisical, Doppler…) loads secrets from tmpfs into web, workers and CLI, so they are absent from `.env` on purpose; never add them there. The user approves it with `lerd env`
- `front_controller: true` in `.lerd.yaml` routes every `.php` URL through `index.php`; use it, not an nginx override, when an app's own `.php` routes 404
- `.lerd.local.yaml`, an untracked file next to `.lerd.yaml`, overrides it key by key: per-checkout settings (an extra domain, `db_isolated`, worker starts/stops as `worker_overrides`) go there, not the committed file; lerd keeps its keys out of `.lerd.yaml` on save, and a change to one of its keys is a no-op
- Custom workers can be added per-project (`.lerd.yaml` `custom_workers`) or globally (`~/.config/lerd/frameworks/<name>.yaml`); use the `worker` tool's `add`/`remove` actions — both survive framework store updates
- Framework setup commands (one-off bootstrap steps like migrations, storage links) are defined in the framework YAML and shown by `framework` `action: "setup"`; Laravel has built-in storage:link/migrate/db:seed; custom frameworks can define their own
- Service version placeholders (`{{mysql_version}}`, `{{postgres_version}}`, `{{redis_version}}`, `{{meilisearch_version}}`) are available in framework env vars and resolved from the service image tag at env-setup time
- **Non-PHP frameworks**: NestJS, Django, Rails, Go and Rust projects link on their definition with a host dev server.
- **Custom containers**: other non-PHP sites can define a `Containerfile.lerd` and a `container:` section in `.lerd.yaml` with a port; lerd builds and runs it as `lerd-custom-<sitename>`, and nginx reverse-proxies to it; the project is mounted at its host path as the workdir, so do NOT add `WORKDIR` or `COPY` to the Containerfile; workers exec into the custom container; `container.trust_ca: true` trusts lerd's CA in the image; services resolve by name on the `lerd` network; **hot-reload watchers must poll on macOS** (no inotify over virtiofs): nodemon `--legacy-watch`, Vite `server.watch.usePolling: true`, webpack `watchOptions: { poll: 1000 }`
- **Custom-image PHP sites (custom-FPM)**: a PHP project can define a `Containerfile.lerd` (must build `FROM lerd-php<ver>-fpm:local`) plus a `container:` section with **no port**; lerd builds a per-site image (`lerd-custom-<site>:local`), runs a dedicated FPM container `lerd-cfpm-<site>`, and serves it by fastcgi instead of the shared `lerd-php<ver>-fpm`. Otherwise a normal PHP site, with xdebug, dumps, the profiler, `lerd shell` and every worker in the per-site container. The PHP version is fixed by the `FROM` line (the UI selector is read-only); `lerd rebuild` rebuilds the image. `runtime` for these reports `fpm-custom`.
- Git worktrees automatically get a `<branch>.<site>.test` subdomain; `vendor/`, `node_modules/`, `.env` and `.lerd.yaml` `worktree_include` paths are seeded from the main checkout. `env_overrides` templates env vars (`{{domain}}`, `{{scheme}}`, `{{site}}`, `{{branch}}`, `{{parent}}`) in worktrees and, via `lerd env`, the main checkout, less `{{branch}}`/`{{site}}` values and DB keys

### DNS modes

Lerd has two install-time DNS modes recorded in `~/.config/lerd/config.yaml`:
- **Managed (default)**: `dns.enabled: true`, `dns.tld: test`. Sites at `*.test` via lerd-dns + mkcert; `site` `tls_enable` works.
- **Disabled**: `dns.enabled: false`, `dns.tld: localhost`. Sites at `*.localhost` via RFC 6761; no mkcert CA, TLS toggling unavailable.

Read `diag` `action: "status"` for `dns.tld` and `dns.enabled` instead of assuming `.test`; do not propose `tls_enable` when `dns.enabled` is false.

### MCP tools

#### `site` — sites and their configuration
Actions: `list` (discover sites — CALL FIRST), `link`, `unlink`, `domain_add`, `domain_remove`, `group_assign`, `group_unassign`, `group_label`, `group_db`, `group_list`, `tls_enable`, `tls_disable`, `tls_renew`, `php`, `node`, `pause`, `unpause`, `restart`, `rebuild`, `runtime`, `nginx_read`, `nginx_write`, `nginx_reset`, `park`, `unpark`. `unlink` never deletes files (`--delete-files` is the user's call).
- `container_build_failed`: still on the old image, `rebuild`
- `instances`: an app with `instances:` runs as several, each with its own domain, database, and workers; app-booting and database tools take `instance`
- `link` registers a directory; a non-PHP project without a definition needs `.lerd.yaml` `container.port` + a Containerfile, or it registers as PHP
- `link` runs `lerd link` and returns its output verbatim, so read the reply. It will NOT start a `proxy.command` dev server (`command not approved`); ask the user to run `lerd link --yes`
- `domain_*` take a domain without the `.test` TLD; you can't remove the last domain
- `group_*` nest a secondary site under a main's subdomain (one level deep): they identify the secondary by `path` (defaults to cwd), not by `site`; `group_assign` with `main` + `label` (+ optional `share_db`), `group_db` = share|separate
- a group secondary follows its main's HTTPS: `group_assign` under a secured main secures the secondary, `tls_enable` on a main secures its secondaries too, and `tls_disable` on a secondary is refused while its main is secured (the main's `*.<main>` wildcard would answer the subdomain and serve the main's app). Disable the main's TLS first
- certificates renew themselves before they expire; `tls_renew` forces it by hand for one site
- `php`/`node` take `version`; pass `branch` to pin the override on a worktree's checkout
- `runtime` switches `fpm` ↔ `frankenphp` (`worker: true` enables frankenphp worker mode)
- `nginx_write` saves a custom override (runs `nginx -t`, backs up, reloads); `branch` targets a worktree, `scope` picks the file: `server` (default) sits at the end of the server block, `location` inside the block serving the site, the only place a `fastcgi_param` or `proxy_set_header` override takes effect; a param every site of a framework needs belongs in its definition's `nginx.fastcgi_params` (store or `~/.config/lerd/frameworks/<name>.yaml`)
- `park` registers a parent dir and auto-registers every PHP project under it; `unpark` reverses it (project files kept)

#### `service` — built-in & custom services
Actions: `start`, `stop`, `restart`, `pin`, `unpin`, `update`, `rollback`, `migrate`, `remove`, `reinstall`, `add`, `expose`, `port`, `env`, `config_read`, `config_write`, `config_restore`, `config_reset`, `config_list_backups`, `preset_list`, `preset_search`, `preset_install`, `check_updates`, `entities`, `entity_action`.
- `update` pulls a newer image (in-strategy); `migrate` dumps + restores across a cross-strategy upgrade; `reinstall` with `reset_data: true` wipes and reprovisions; `remove` with `remove_data: true` renames the data dir aside. Both wipes snapshot every database first (`pre-remove-<ts>` / `pre-reset-data-<ts>`, restore with `db` `restore` + `all_databases`): the renamed data dir only reads back under the image that wrote it, so the dump is the recovery path. A snapshot that fails stops the wipe; `no_snapshot: true` goes ahead without one
- `start` (image not here yet), `preset_install`, `update`, `migrate`, `rollback` and `reinstall` disclose an image they would fetch instead of fetching it: the reply names it and its size, nothing is downloaded, and a repeat with `confirm: true` goes ahead. Relay the size first, it is the user's bandwidth. An image already on the machine is never disclosed
- `stop` marks the service paused — `lerd start` skips it until started again; `pin` keeps it always running
- `add` registers a custom OCI service (`depends_on` wires dependencies, `init: true` for mysql/mariadb); prefer `preset_install` for anything in `preset_list` (phpmyadmin, pgadmin, mongo, mongo-express, selenium, stripe-mock, mysql, mariadb…)
- `preset_list` returns the installable presets with the metadata each declares: `category` (the discovery heading), `icon`, and `admin_for`, the services this preset's admin UI administers, which is **not** `depends_on`. phpMyAdmin depends on mysql but administers mariadb too, and RedisInsight administers valkey without depending on it. To answer "which dashboard administers this database", read `admin_for`, not `depends_on`. `preset_search` queries the store by `name` for presets that are not bundled locally
- `env` returns the recommended `.env` connection keys; `expose` publishes an extra `host:container` port
- `port` moves the service's primary published host port (`published_port`, or `reset: true` for the default); it stays bound to 127.0.0.1, the container-internal port is unchanged, and a host-proxy site that points at the old port is realigned automatically
- `entities` lists what a service holds that is not a database: the kinds its preset declares (RustFS buckets today, more later), each kind's rows and the actions it supports. Databases have their own tool, so they are not repeated here. `entity_action` runs one of those declared actions (`kind`, `entity`, `entity_action`); export and import stream a file and stay on the CLI and the dashboard
- `config_*` read/write/restore/reset a service's runtime tuning override

#### `db` — databases
Actions: `list`, `set`, `move`, `create`, `export`, `import`, `snapshot`, `snapshots`, `restore`, `snapshot_delete`, `snapshot_keep`, `auto`, `auto_set`, `extension_list`, `extension_add`.
- `list` reports an engine's databases with sizes; `service` picks the engine, else it resolves from the project. No introspect command, nothing to report
- with instances, `export`/`import`/snapshots/`extension_*` need `instance` or `database`
- `set` picks the project DB (`database`: sqlite, mysql, postgres, or a family alternate like mariadb / postgres-pgvector / mysql-5-7); persists to `.lerd.yaml`, writes the keys the framework declares for that engine, starts the service, creates the DB + `_testing`. sqlite is a wiring the framework declares, not a service: nothing is installed or started and it is not among the site's services, so never report it as stopped or missing. Moving between engines clears the framework's cache, which otherwise serves errors from definitions built against the old database
- `move` migrates sites between two installed same-family services (`from`/`to`, `sites: [...]` or `all: true`) and repoints each `.env`; source data is left intact
- `create`/`export`/`import` auto-detect service and database; pass `service` to override. `import` drops a hosted provider's ownership/DEFINER statements (which can never apply here) and creates any extension the dump's types need; pass `fresh: true` to empty the database first so a dump replaces what is there instead of colliding with it. What an engine can list and act on is declared in its preset, so this is not a mysql/postgres-only set
- `extension_list`/`extension_add` are postgres-only. An `import` already creates whatever extension the dump's types reach for, so use these to see what the engine offers and what the database has, or to add one (`extension: postgis`) before any dump arrives
- `snapshot`/`snapshots`/`restore`/`snapshot_delete` are named, restorable snapshots (MySQL/MariaDB/PostgreSQL); `restore` is destructive; `all_databases` covers the whole service
- `auto` reads the snapshot schedule and what it covers; `auto_set` writes it (`enabled`, `every`, `keep`, `keep_for`, `selection`), or opts in a site (`site` + `mode` on/off/default) or a database no site points at (`service` + `database` + `mode` on/off). `enabled: false` stops all. `selection` is opt-in (default: none unless included) or opt-out (all unless excluded), so an empty covered list is the policy, not a fault. On by default; the watcher takes them, not a tool call
- retention only ever drops snapshots the schedule took, never one taken by hand. `snapshots` reports `auto`, `kept` and an automatic one's `expires_at` (`estimated: true` when that date moves with the schedule rather than being an age cutoff); `snapshot_keep` pins one so retention leaves it alone (`kept: false` releases it). Check the expiry before offering a snapshot as a rollback point

#### `env` — the file the framework actually reads
Actions: `setup`, `check`, `override`.
- `setup` configures services, DBs, APP_KEY and APP_URL; on a fresh Laravel clone call `db` `set` first to move off sqlite, then `env setup`, then ALWAYS `framework setup` or migrations never run
- the file and format come from the framework definition, not from an assumption of dotenv: a `.env`, WordPress's `wp-config.php` constants, a returned PHP array (Magento's `env.php`, CakePHP's `app_local.php`) or `$var[...]` assignments (Drupal's `settings.php`). Only changed statements are rewritten, so comments and hand edits survive, and a read-only settings file is unhardened for the write and restored after. Never hand-edit these to wire a service, and never assume Laravel's `DB_CONNECTION`/`DB_DATABASE` mean anything on a project that does not declare them
- `check` compares `.env` against `.env.example`. A key a dotenv file sets twice is a `site_doctor` finding, not an error here: lerd reads the first and Symfony reads the last, so the two disagree silently until someone picks one
- `override` manages the personal, gitignored `.env.lerd_override` (its `set` KEY=VALUE win over lerd defaults; `LERD_EXTERNAL_SERVICES=<svc,svc>` marks vars lerd writes but won't start)

#### `runtime` — PHP/Node versions & extensions
Actions: `versions`, `node_install`, `node_uninstall`, `node_manager`, `php_list`, `ext_list`, `ext_add`, `ext_remove`, `ports_list`, `ports_add`, `ports_remove`, `ini_read`, `ini_write`, `ini_reset`.
- `ext_add`/`ext_remove` change one declared set applying to EVERY PHP version, so a site keeps its extensions across a version change. They rebuild one version's FPM container now (slow); others rebuild on next use. `ext_add` accepts `apk_deps` for extra Alpine build packages
- `ext_list` reports the declared set plus, per version: has it, predates the set (rebuild fixes), or cannot load it (rebuild won't). Never assume a declared ext is present: `mongodb` needs 8.1+, 7.4/8.0 are Alpine 3.16
- `node_manager` with no argument reports the version manager lerd drives, whether nvm is present and whether lerd manages Node at all; with `manager` it switches, which also rewrites the PATH shims and regenerates host workers
- `php_list` sets `base_update` when the published base image a version was built from has been republished (an upstream PHP or Alpine fix); `lerd php:rebuild <version>` picks it up. 8.6 is FPM only, without igbinary, pcov or xdebug yet
- `ports_add`/`ports_remove`/`ports_list` publish extra host ports on a PHP version's FPM container so a process started in `lerd shell` is reachable at `localhost:PORT`. `ports_add` takes `host` and optional `container` (defaults to `host`); a busy port shifts to the next free one. Per version, loopback-bound (follows `lan:expose`), restarts that FPM. Prefer host-proxy or a worker+proxy for a single site. CLI: `lerd php:ports add/remove/list [--php version]`. ODBC drivers: CLI `lerd php:odbc add <name> <so>`
- `ini_read`/`ini_write`/`ini_reset` edit php.ini: pass `version` for a per-version file, or `shared: true` for the shared file applied to every version. The shared file loads below the per-version one, so a per-version key still wins and an unknown key on some version is ignored (not fatal). Prefer shared for a setting you want everywhere, so a version change never drops it. `ini_write` takes full `content`, backs up, and restarts the affected FPM containers. CLI: `lerd php:ini [version|shared]`
- `ext_add` rebuilds the version's image, so a missing base image is disclosed the same way and waits for `confirm: true`
- **extra Alpine packages**: `lerd php:pkg add/remove/list <packages>` (CLI) bakes runtime apk packages (CLI tools, libs) into every FPM image, saved in config under `php.packages` and re-applied on every rebuild, so they survive `php:rebuild` and base image updates. One declared set applies to every PHP version. Layered onto the shared image, not the published base.
- **Pest browser testing (CLI-only)**: `lerd pest:browser install|doctor|remove [version]` sets up `pestphp/pest-plugin-browser` in the FPM container by baking Alpine's chromium and Xvfb into the images. Chromium only, current PHP versions only (7.4/8.0 rejected). Needs the `playwright` npm package first; re-run install after bumping it. Tests then run through `lerd test`/`lerd pest`; `--headed` works on a virtual Xvfb display.
- **host CAs (CLI-only)**: curl error 60 on an internal host → `lerd php:trust-host-ca on` + `lerd php:rebuild`.
- **native PHP runtime (macOS)**: PHP-FPM, the CLI and the workers can run on the host instead of in containers (`lerd php:runtime [container|native]`, install-wide, 8.1+, Linux is always container mode). Under it `ext_add`, `ext_remove` and `php:pkg` refuse because the extension set is fixed at build time, and `lerd shell` has no container to enter; xdebug, dumps and the profiler still work.
- **bun**: lerd never installs or version-manages bun. On the host, JS install/dev/build run through bun when the project is a bun project (its lockfile or `bunfig.toml`) or when Node is unmanaged, no system Node exists, and bun is present. CLI-only: `lerd node:manage`/`node:unmanage` opt in or out of lerd-managed Node (unmanage drops only lerd-owned versions), `lerd js:runtime [bun|node|auto]` pins one site's runtime, and `lerd php:bun install|update|version` manages an in-container bun (on the container PATH). These are host operations, not container exec actions.

#### `worker` — background workers
Actions: `list` (CALL FIRST), `start`, `stop`, `add`, `remove`, `health`, `heal`, `mode_get`, `mode_set`, and the framework workers `queue_start`, `queue_stop`, `horizon_start`, `horizon_stop`, `reverb_start`, `reverb_stop`, `schedule_start`, `schedule_stop`, `stripe_start`, `stripe_stop`, `stripe_config`.
- call `list` to discover a site's workers before `start`; pass `branch` to target a per-worktree unit
- with instances, `start`/`stop` reach every instance unless `instance` names one
- `queue_*`, `horizon_*`, `reverb_*` and `schedule_*` are `start`/`stop` of that worker, as its framework definition allows; Horizon needs a Redis queue
- `list` reports each worker's tunable `options` (name, definition default, project value); `start`/`queue_start` take them back as `options: ["name=value"]`, persisted to `.lerd.yaml`, so pass one only to change it; an undeclared name is refused
- `add` saves a custom worker to `.lerd.yaml` (or the user overlay with `global: true`); does not auto-start
- `health` reports unhealthy units (read-only); `heal` resets and restarts them (`unit` for one, omit for all); `mode_get` reports the macOS worker runtime, `mode_set` switches it (`mode`: exec|container)
- a worker's health `state` is one of `failed` (the unit died), `expected-but-stopped` (it should be running and isn't), or `unreachable`: the unit is active but its server no longer accepts connections, a wedged dev server. All three are heal-able; `heal` restarts the unit. Per-worktree units (`lerd-<worker>-<site>-<branch>`) are covered by the same pass, so a dead per-worktree Vite heals like any other. A worker with a `schedule` is a oneshot driven by a timer and is idle between ticks by design, which is healthy
- Stripe: `.env` secret (STRIPE_SECRET, STRIPE_SECRET_KEY, STRIPE_API_KEY); `stripe_config`: webhook_path, secret_env_key, project_name (CLI login), thin_events (no snapshot events unless thin_path)
- **Auto-reload (CLI-only)**: `lerd horizon:reload [on|off]` and `lerd octane:reload [on|off]` (FrankenPHP worker mode) restart workers on file changes; both need the project's `chokidar` npm package
- **Idle-suspend (CLI-only)**: `lerd idle on/off` toggles activity-driven suspension globally; suspended workers stop after the idle timeout (`lerd idle timeout <dur>`) and resume on the next request/CLI/MCP/file-save. `lerd idle pin/unpin <site>` exempts a site; `lerd idle status` reports policy and last-active. A worker shown as suspended is healthy, not failed, so do not `heal` it. `lerd idle services on` sleeps idle services too; any request or tool call wakes one, so never `start` or reinstall it

#### `exec` — run tooling in the PHP-FPM container
Actions: `artisan` (Laravel), `console` (other frameworks), `composer`, `vendor_bins`, `vendor_run`, `commands_list`, `commands_run`, `command_add`, `command_remove`.
- `artisan`/`console`/`composer` take `args` (array); tinker needs `--execute=<code>`. With instances, `artisan`/`console` need `instance`; the `test` tool takes none
- **Tests: the `test` tool**, not vendor_run or a shell: no arguments runs all; `file`, `filter` narrow
- `vendor_run` runs other tooling (pint, phpstan): `vendor_bins`, then `bin` + `args`. `lerd cpx <package>` (CLI-only) runs a package's binary without adding it
- `commands_*`/`command_*` list, run, add and remove the on-demand commands in a site's `.lerd.yaml` `commands:` block; `commands_run` needs `force: true` for confirm-gated commands
- **composer over git SSH (CLI-only)**: when `composer` needs a private repo reachable only over SSH, `lerd auth ssh` starts a shared ssh-agent container and loads the host's `~/.ssh/id_*` (or named keys) so passphrase-protected keys work in the FPM container; `lerd auth ssh --list` shows loaded keys, `--remove` flushes them. Keys live only in agent memory and clear on machine restart or `lerd quit`

#### `framework` — framework definitions & scaffolding
Actions: `list`, `add`, `remove`, `prune`, `search`, `update`, `project_new`, `setup`.
- `add` with `name: "laravel"` merges custom workers/setup into the built-in framework; a worker or command gated on a composer package is declared once in the store as `packages/<vendor>-<name>.yaml` and merged onto the resolved definition, so it is not always in the framework's own file
- `remove` refuses to drop a definition a linked site still uses (pass `force: true` to override); `prune` removes every definition no site uses
- `search`/`update` use the community store; definitions auto-fetch on link, so `update` is the manual refresh (no `name` refreshes the catalogue and all installed definitions; with `name` it fetches that one, auto-detecting version from `composer.lock`)
- `project_new` scaffolds a new project (absolute `path`, default laravel) from the definition the store publishes now, with `version` for an older major, refused if the store has none, and `starter` to start from a store starter; follow with `site` `link` + `env` `setup`. `lerd setup --list-steps` prints the setup plan as JSON; `--step` runs the named ones
- `setup` runs the framework's post-install steps (migrations, storage:link…) — MANDATORY after `env setup` on new/cloned projects; idempotent. With instances, `per_instance` steps run as each instance, not the checkout. A framework's own installer (Drupal's site install) is not among them: hand the user `lerd setup`

#### `diag` — diagnostics & observability
Actions: `status`, `doctor`, `doctor_fix`, `site_doctor`, `which`, `check`, `dns_diagnose`, `bug_report`, `analyze_queries`, `route_timing`, `optimize_route`, `dumps_recent`, `dumps_status`, `dumps_clear`, `dumps_toggle`, `dumps_buffer`, `browser_events`, `browser_toggle`, `browser_presets`, `profiler_toggle`, `profiler_status`, `profiler_clear`, `profiler_report`, `xdebug_on`, `xdebug_off`, `xdebug_status`.
- `status` (DNS/nginx/FPM/watcher/tools health) and `doctor` (JSON findings, each tagged with a fix tier) are the first stops when something is broken; `dns_diagnose` walks the DNS chain
- `doctor_fix` applies the safe (non-heavy, non-sudo) repairs for environment findings; package installs, `lerd install` and `lerd cleanup` stay manual
- `site_doctor` runs framework-agnostic app checks for one site (env file and drift, app key, composer/node install and lock, `composer audit`/`npm audit`, PHP range, a `slow_routes` warning for routes whose p95 runs well above the site's typical time, plus the framework's own); pass `site` or `path`, defaults to cwd. It is read-only: a failing check carries a `severity` and often a `fix` naming the command to run yourself. Host-side fixes (starting a declared service, rewriting a drifted vhost, repointing or creating a database, deleting undeclared worker units) belong to `lerd site:doctor --fix`, which the user runs. `slow_routes` is the exception, read from the watcher's timing snapshot with no command fix: profile the route instead (`profiler_toggle`)
- reading logs lives in the `logs` tool (below), not here
- **site registry backups**: every rewrite of `sites.yaml` copies it aside, last ten in `sites.bkp`; if sites go missing, `lerd sites:restore` puts one back instead of relinking by hand.
- `which` shows resolved PHP/Node/docroot/nginx for a site; `check` validates `.lerd.yaml`
- debug bridge loop: `dumps_toggle` (enable) → `dumps_clear` → hit the page → `analyze_queries` (N+1 / slow-query report with file:line) or `dumps_recent` (filter by site/branch/ctx/kind/since/limit; test runs need Show test runs). Kinds `log` (app log), `exception` (Sentry/Inspector) and `message` (notifier/notifications) need the package installed; `ray()` arrives as `dump`
- `dumps_buffer` reads or sets (`size`, 3000-20000) how many events lerd-ui keeps; raise it when a request left the buffer before you read it
- browser loop: `browser_toggle` (site, enable; needs `dumps_toggle` on too) → load the page (or ask the user) → `browser_events` (site, `types` e.g. ["error","network"]): page views newest first, each with its errors (stack, file:line), rejections, console and failed requests, plus `counts` and a `hint` when empty. `browser_presets` (site) lists frontend-library event presets with `detected`/`applied`; `preset` + `enable` adds or removes one
- `route_timing` returns the per-site response-time table: the typical (median) time and the routes whose p95 runs well above it (method, example path, p95, multiplier, samples), read from the watcher's snapshot of real traffic, no capture needed. `site` accepts either the site name or its domain, as do `analyze_queries`, `optimize_route`, and `dumps_recent`
- `optimize_route` is the join: each slow route paired with the N+1 and slow-query findings captured against that same route (with the caller file:line), so you get the symptom and its cause in one call. Needs the query capture on (`dumps_toggle` enable) plus a few real hits. When the SPX profiler was on for the route's traffic, each slow route also carries a `profile` block, the top functions by exclusive wall time from the freshest capture, distilled to a few outliers (not the raw trace), so a CPU-bound route shows where its time went next to its queries
- **optimizing a slow site**: don't read controllers to guess at N+1s, drive it from real traffic. `route_timing` to see which routes are slow → `dumps_toggle` (enable) and `profiler_toggle` (enable) → hit the slow route a few times → `optimize_route` to get its N+1/slow queries with file:line and, from the profiler, the top CPU functions behind it → fix the caller (eager-load, index, cache) or the hot function
- **stay ahead of regressions**: after changing request handling or database code, enable dumps, hit the affected route and run `optimize_route` before moving on, and fix any new N+1 or `slow_routes` warning. Timing is a live in-memory signal, so a route you fixed clears itself; the durable catch is the `slow_route` push notification.
- `profiler_*` toggle the global SPX profiler and surface the flame-graph UI; `profiler_report` (site + `args`, e.g. `["artisan","app:heavy-report"]`) runs that command under SPX and returns a text flat profile, the top functions by wall time and call count, the CPU-bound analog of `analyze_queries` for when a slow route's cost is not in its queries (a reproducible CLI command, not a live HTTP request); `xdebug_*` control Xdebug on port 9003 (`mode` defaults to debug)
- `bug_report` writes an anonymised diagnostic report for a GitHub issue
- **disk cleanup (CLI-only)**: `lerd cleanup` reclaims podman disk from orphaned lerd images (`--dry-run` to preview, `--deep` for the aggressive tier); a daily safe-tier sweep plus post-rebuild reaping runs automatically, toggled with `lerd cleanup auto on|off|status`. Its preview is a floor, a run usually frees more. macOS: `lerd machine reclaim` returns disk the Podman Machine VM freed to the host

#### `logs` — read logs from any source, filtered
Actions: `sources`, `fetch`.
- `sources` lists every queryable source for the site plus shared infra: `app:<file>` (framework log files), `fpm`, `worker:<name>[@<instance>]` (queue/horizon/schedule/custom), and the globals `nginx`, `dns`, `watcher`, `ui`, services, `php<ver>`. Call it first to learn the names
- `fetch source=<name>` reads one source. Filter with `grep` (regex, falls back to literal substring), `since`/`until` (relative like `15m`/`1h`/`2h30m`, or a timestamp), `level` (app logs only: error/warning/info/debug), and `lines` (default 50)
- streaming is polling: every `fetch` returns an opaque `cursor`; call again with `since=<cursor>` (or `cursor=<cursor>`) to get only the new lines. The cursor format differs per backend, so treat it as opaque and echo it back
- a worktree's logs: pass its checkout `path`
- entries come back chronological (oldest first). Raw logs with no timestamps ignore `since`/`level` and just return the last N; a not-running container returns partial output, not an error

#### `request` — one request, through the Debug lenses
Actions: `list`, `lenses`, `lens`.
- `list` (site, branch, limit): last hour's requests, newest first, with `rid` (none: capture off)
- `lenses` (rid): count per lens, `php` (time, memory, FPM wait), `issues` (N+1, slow SQL, errors); `browser`: its page and failed fetches
- `lens` (rid, lens, offset, limit 50): one lens's events, oldest first, with `offset_ms` and `at`

#### `worktree` — git worktrees
Actions: `list`, `add`, `remove`, `wait`, `db_isolate`, `db_share`.
- create worktrees with `add`, never plain `git worktree add`; it waits for deps, runs asset build + DB setup, reports `provisioned` and `ready` (`provisioned: false`: still running; `timeout_seconds` default 300). `build` (`auto`|`skip`|`worker:<n>`|`script:<n>`) and `db` (`share`|`empty`|`clone-main`|`clone-<branch>`) override. Leave `db` unset: `add` diffs migrations with the parent checkout (site folder's branch), logs `Database:`; without one, diff yourself: branch-only: `clone-main` + migrate; parent-only: behind (merge, or `empty`); none: `share`. New branch off a ref: `branch`+`base`. Secured sites get `*.<branch>.<site>.test` wildcard cert SANs + nginx `server_name`
- `wait` is that readiness check alone, for a plain-git worktree. **Never** judge readiness from the tree: `node_modules/` and `vendor/` read as finished mid-install, and racing the watcher leaves `vendor/` with no `autoload.php`
- SQLite project: `add` copies the parent's file; pass `db: share`, as isolating a file database errors
- `db_isolate` gives a worktree its own database (seed via `source`: empty|main|<branch>); `db_share` points it back at the main; `remove` keeps an isolated DB unless `keep_db: false`
- a framework definition can declare what its worktrees need (an isolated database, its source, setup commands), and `add` does that work
- request timing is recorded per worktree; pass `branch` to `route_timing`, `optimize_route` and `dumps_recent` to read one branch's traffic

#### `workspace` — group sites for display
Actions: `list`, `create`, `rename`, `delete`, `assign`, `move`.
- a workspace is a **display-only** bucket of sites, shown in the dashboard sidebar and the TUI. It never touches nginx, domains, certificates or `.env`. This is not the same thing as the `site` tool's `group_*` actions, which nest a real site under another's subdomain and regenerate vhosts and certs — reach for `group_*` when a site should be served at `<label>.<main>.test`, and for `workspace` when the user just wants their site list organised
- `assign` takes `sites` (names or domains) and a `workspace`, creating it if new; `workspace: "none"` ungroups them. `move` reorders a workspace with a zero-based `position`
- `delete` drops the workspace and ungroups its members; no site is touched

#### `plugin` — build a plugin for the user
Actions: `guide`, `new`, `list`, `install`.
- when the user wants lerd to do something it does not, build a plugin; read `guide` first (Claude Code: `plugins.md` beside this skill). A framework or service for everyone goes in the stores
- `new` scaffolds into the plugins folder, edits apply at once; `list` shows what loaded and why not; `install` copies a local folder only

### Key conventions

- **PHP navigation, LSP before grep**: `lerd lsp` (plugin `lerd-php`, deferred `LSP` tool: load it) for definitions, callers, types; facade calls via its `@method` line; grep last. None in Claude Code? Suggest `lerd mcp:enable-global`, restart
- **After a browser test**: take each response's `X-Lerd-Rid` (dumps on) and run `request` `lenses`; fix any `issues`. `browser_toggle` first adds JS errors
- Discover before acting: `site` `list` for sites, `worker` `list` for a site's workers, `service` `preset_list` before `preset_install`, `exec` `vendor_bins` before `vendor_run`
- **SQLite has no service**, so every `db` action refuses on a sqlite project, naming the file. Move it with `db` `move` or target a service explicitly; the refusal is not a broken database
- **External servers** (DBngin): the user runs `lerd service external`, then `db` `set`. Other hosts are refused: never use a lerd service instead
- **A version can be refused by what the project installed**, not just what it declares: the floor in `vendor/composer/platform_check.php` counts too, so a fresh Laravel 13 site rejects 8.3. The refusal names every constraint
- **Keys owned by `.lerd.local.yaml` cannot be set from here.** That untracked file overrides `.lerd.yaml` key by key, so pinning a version it also sets is refused and nothing is written; tell the user to edit it
- **Commands return once the change is serving**, so no sleep is needed before a follow-up request
- **Domain conflicts on link**: a link drops a domain another site owns (reported in `warnings`) and registers the survivors, falling back to `<dirname>.<tld>`; `.lerd.yaml` is untouched. `domain_add` still hard-errors
- **Custom APP_URL**: `env` `setup` writes `<scheme>://<primary-domain>`; override via `app_url` in `.lerd.yaml` (committed) or the per-machine `sites.yaml` entry, then re-run `env setup`
- Built-in service hosts follow `lerd-<name>` (e.g. `lerd-mysql`, `lerd-redis`, `lerd-postgres`); default DB credentials are username `root`, password `lerd`
- **Custom container sites** (Node.js, Python, Go, …) — mandatory order: (1) write a Containerfile (default `Containerfile.lerd`); (2) write `.lerd.yaml` with `container: {port: <N>}` (plus optional `domains`, `services`, `secured`); (3) configure the project's `.env` with service hosts (`lerd-mysql`, etc.) and start needed services via `service` `start`; (4) call `site` `link`. Never link before steps 1–3 or the site registers as PHP-FPM; if that happens, `site` `unlink`, write the files, then link again
- Worker unit names follow `lerd-<worker>-<site>` (per-worktree: `lerd-<worker>-<site>-<branch>`)
- **Opening a project (CLI-only)**: `lerd open` sends the site to the browser, `lerd code` the directory to the configured editor; inside a worktree both act on the checkout you are standing in
- **Streaming mode (CLI-only)**: `lerd streaming enable|on|off` hides private workspaces from the dashboard and TUI, not from these tools
- **lerd's own lifecycle is CLI-only**: no tool starts, stops or updates lerd; when it is down, hand the user `lerd start`
- **Host tools (CLI-only)**: `diag` `status` reports Composer and mkcert against the versions lerd pins, and flags any that differ. Applying an update is `lerd tools:update`, and the optional tray applet is `lerd tray off|on`; neither has a tool here, so tell the user to run it
- **Sharing a site is CLI-only and deliberate**: `lerd share` (ngrok, cloudflared, Expose, serveo, localhost.run, Pinggy) and the dashboard's share menu put a site on the public internet, the same menu's public share serves it through the user's own reverse proxy on a base domain they control instead of a tunnel service, and `lerd lan:expose` puts it on the local network. None is exposed here, so never claim you can share a site; hand the user the command and let them decide
