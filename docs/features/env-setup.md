---
title: "Set up a Laravel or Symfony .env file"
description: "Run lerd env to fill in a Laravel or Symfony .env file with working database, Redis and mail settings. It backs up your original and creates the database."
---

# Environment Setup

`lerd env` sets up the `.env` file for a Laravel project in one command:

```bash
cd ~/Lerd/my-app
lerd env
```

---

## What it does

1. **Creates the env file** from the framework's example file (e.g. `.env.example` for Laravel, `.env.dist` for Symfony) if no env file exists yet
2. **Detects which services the project uses**: for Laravel, by inspecting env keys (`DB_CONNECTION`, `REDIS_HOST`, etc.); for other frameworks, using the service detection rules defined in the [framework definition](../usage/frameworks.md). Services listed in `.lerd.yaml` are also included even when the env file does not reference them yet
3. **Writes lerd connection values** for each detected service (hosts, ports, credentials), preserving all comments and line order
4. **Creates the project database** (and a `<name>_testing` database, unless the project's PHPUnit config runs its tests on another database) inside the running service container; reports if they already exist
5. **Starts any referenced service** that is not already running
6. **Sets the app URL** (`APP_URL` for Laravel; the `url_key` defined in the framework for others) to the project's registered `.test` domain
7. **Generates `APP_KEY`** if the key is missing or empty (Laravel only). Uses `php artisan key:generate` when `vendor/` is installed; on a fresh project before `composer install`, writes a random base64 key directly so post-install scripts can boot without a `MissingAppKeyException`
8. **Generates `REVERB_*` values**: if `BROADCAST_CONNECTION=reverb` is detected, generates `REVERB_APP_ID`, `REVERB_APP_KEY`, `REVERB_APP_SECRET` using random secure values for secrets. Also assigns a unique `REVERB_SERVER_PORT` so multiple Reverb-enabled sites can run simultaneously without port collisions (starts at `8080`, increments per site). `REVERB_HOST`, `REVERB_PORT`, and `REVERB_SCHEME` are set to `localhost`, the assigned server port, and `http` respectively, since the queue worker runs inside the PHP-FPM container alongside Reverb and connects directly. `VITE_REVERB_HOST`, `VITE_REVERB_PORT`, and `VITE_REVERB_SCHEME` are set to the site's domain and external port so the browser connects through the nginx WebSocket proxy

---

## Example output

```
Creating .env from .env.example...
  Detected mysql:        applying lerd connection values
  Detected redis:        applying lerd connection values
  From .lerd.yaml mailpit: applying lerd connection values
  Setting APP_URL=http://my-app.test
  Generating APP_KEY...
Done.
```

Services prefixed with `From .lerd.yaml` were not referenced in the env file but are listed in `.lerd.yaml`. Their connection values are written and the service is started so the project is ready to use them.

---

## Automatic backup

Lerd edits your project's env file: linking a site, the setup wizard and `lerd env` write the connection values of Lerd's services and the site URL into it, so values from Herd, Valet or another tool are replaced. Your original is saved first.

The first time `lerd env` modifies an existing env file that has not yet been touched by lerd, it saves a copy next to that file and adds the copy to the repository's `.git/info/exclude`, so it stays out of `git status` without lerd touching your `.gitignore`. Once lerd has written its connection values, subsequent runs skip the backup entirely, so deleting it is safe and it will never be recreated. An env file that already contains the word `lerd` anywhere counts as touched and gets no copy.

The backup is named after the file it copies, so it sits beside the configuration it belongs to whatever the framework reads:

| Framework | File lerd writes | Backup |
| --- | --- | --- |
| Laravel, WordPress (Bedrock) | `.env` | `.env.before_lerd` |
| Symfony | `.env.local` | `.env.local.before_lerd` |
| CakePHP | `config/app_local.php` | `config/app_local.php.before_lerd` |

The backup lets you:
- **See exactly what lerd changed**: diff `.env.before_lerd` against `.env`
- **Restore the original** with `lerd env:restore` (see below)
- **Preserve original Sail credentials**: the [sail plugin](/usage/import-sail) reads Sail's settings from `.env.before_lerd` when it exists, so the original Sail MinIO bucket and endpoint are used even after lerd has overwritten `.env`

Example output when the backup is created:

```
Updating existing .env...
  Backed up original .env → .env.before_lerd
  Detected mysql:        applying lerd connection values
  ...
Done.
```

---

## Restoring the original .env

```bash
lerd env:restore
```

Compares the env file with the backup and puts the old value back for every key the backup has. Keys added since, by you or by Lerd, stay. It works on the file the backup was taken from, so a CakePHP project gets its `config/app_local.php` back and a Laravel one its `.env`. Useful when switching a project back to Laravel Sail or another local environment.

Run it before uninstalling, since the command goes with Lerd; `lerd uninstall` also offers to do it for every linked site. Without Lerd, copy the file back yourself:

```bash
cp .env.before_lerd .env
```

A key the backup has goes back to its old value even if you changed it yourself since. The `cp` above is cruder: it replaces the whole file, so keys added since are lost. A missing env file is recreated from the backup, and a PHP file whose old value was an expression such as `env('DATABASE_URL')`, or a `null`, number or boolean that can't be put back as that type, is refused and left as it is, so copy that one by hand. To keep using Lerd after restoring, run `lerd env` again to re-apply lerd connection values.

---

## Personal overrides (`.env.lerd_override`)

`lerd env` writes lerd's own defaults into `.env` (for example `DB_USERNAME=lerd`). When you want different values on your machine without hand-editing `.env` after every run, drop them into a personal `.env.lerd_override` file in the project root. It is plain dotenv syntax, it is never committed (lerd adds it to the repository's `.git/info/exclude`, never to your `.gitignore`), and every `KEY=VALUE` in it is layered on **last** when you run `lerd env`, winning over lerd's defaults and every computed value (`DB_DATABASE`, `APP_URL`, and so on). Securing or unsecuring the site, or changing its primary domain or TLD, rewrites the URL and `VITE_REVERB_*` keys in `.env` but leaves any of them the file sets.

```bash
lerd env:override DB_USERNAME=postgres DB_PASSWORD=secret
lerd env
```

`lerd env:override` creates the file from a commented template (and excludes it from git) on first run, and seeds any `KEY=VALUE` arguments you pass. Run it with no arguments to just scaffold the file, then edit it by hand. The file is the source of truth, so you can also create or edit `.env.lerd_override` directly (or in the dashboard's Env tab); whenever it is present, `lerd env` keeps it listed in `.git/info/exclude`. A project that isn't a git checkout has nothing to exclude it from, so lerd leaves it alone. Values are written into `.env` verbatim, so quote any value that needs it (spaces, `#`), e.g. `DB_PASSWORD="p@ss word"`. Because it is a partial overlay rather than a full env file, `lerd env:check` skips it.

### Using your own service instead of lerd's container

The one reserved key, `LERD_EXTERNAL_SERVICES`, lists services lerd should treat as externally managed (you run your own instance). For each named service lerd still writes its connection variables into `.env`, but it does **not** start the container and does **not** create the project database or S3 bucket. Combine it with the connection overrides that point at your own instance:

```dotenv
# .env.lerd_override: point this project at a host (system) database
DB_HOST=host.containers.internal
DB_PORT=5432
DB_USERNAME=postgres
DB_PASSWORD=mysecret

LERD_EXTERNAL_SERVICES=postgres
```

Use `host.containers.internal` for the host rather than `127.0.0.1`. The override is read inside the PHP-FPM container, where `127.0.0.1` is the container's own loopback, not your machine. lerd keeps a `host.containers.internal` entry in the container that resolves to the host. For MySQL use `DB_PORT=3306`.

On macOS that is all it takes: the connection is delivered to the host's loopback, so a server bound to `127.0.0.1` with `'user'@'localhost'` grants accepts it unchanged. On Linux it arrives from a real, non-loopback address instead, so a distro package left at its defaults refuses it and the server needs to listen past loopback and grant from somewhere other than `localhost`. [Using a service you run on the host](../usage/services.md#using-a-service-you-run-on-the-host) has the per-platform detail.

The file is personal to the checkout it sits in, so a worktree does not get a copy. A worktree still on the database server its parent marks external stays there when `lerd env` runs inside it: it takes the connection values from the parent's file, and its own database name when it has an isolated one. Nothing else in the parent's file reaches it, and a `.env.lerd_override` of the worktree's own replaces all of this.

A site that chose an [external database server](../usage/services.md#adding-an-external-database-server) with `lerd db:use` takes its connection from that server, so `lerd env` ignores the host, port, user and password in this file and says so. `DB_DATABASE` and every other key still apply.

The value is comma or space separated, so `LERD_EXTERNAL_SERVICES=postgres, redis` opts both out. The reserved key is consumed by lerd and is never written into `.env`. The [site doctor](/features/web-ui) reads it too: a service you run yourself is never reported as missing, and never offered for install, however loudly your project declares it.

The variables lerd writes for an external service are the ones your framework reads, since they are what the override file then overrides. An external MariaDB on Symfony gets the `DATABASE_URL` Doctrine reads, not the Laravel-shaped `DB_*` keys Symfony has no use for. A framework whose env file is a returned PHP array, as Magento's `app/etc/env.php` is, cannot take an override at all: its keys are dotted paths and `.env.lerd_override` is dotenv, so there is no key lerd could write that you would then point at your own instance. lerd writes nothing for it, tells you so, and leaves the connection in `env.php` to you.

Example output with an override file present:

```
Updating existing .env...
  postgres     externally managed (.env.lerd_override) — not starting it
  Detected redis:        applying lerd connection values
  Applying 5 override(s) from .env.lerd_override
  Setting APP_URL=http://my-app.test
Done.
```

---

## Editing .env in the dashboard

The site detail panel has an **Env** tab that opens the project's env files in an inline editor with line numbers and dotenv syntax highlighting (`KEY`, comments, quoted values). On a worktree the editor opens that worktree's files, not the parent's.

A dropdown at the start of the toolbar lists every env file the project has (`.env`, `.env.local`, `.env.testing`, `.env.example`, `.env.production`, anything matching `^\.env(\.[A-Za-z][\w-]*)?$`). Our own timestamped backups, temp files, and `.env.before_lerd` never appear in the dropdown. Pick the file you want to edit; the editor, save, and revert flows all scope to it. Next to the dropdown the toolbar shows the path of the file you are editing, shortened to `~` under your home directory, with the full path on hover. On a worktree tab that path points into the worktree's checkout, so it is always clear which file on disk a save will land on.

The file the framework actually reads is pre-selected and listed first, so it matches the file the doctor and service wiring use. For most frameworks that is the root `.env`, but Symfony opens `.env.local` (falling back to the committed `.env` when no `.env.local` exists) and CakePHP opens `config/.env` in the subdirectory. The version is resolved from the project (for example Symfony 7 versus 8), so per-version differences are respected. Frameworks whose configuration is PHP source rather than a dotenv file (WordPress, Magento) have no Env tab.

Edits stay client-side until you click **Save**, which opens a confirmation modal with a single checkbox: **Back up the current file first**. The box is unchecked by default; tick it to have lerd copy the current contents to `<file>.bkp.<YYYYMMDD-HHMMSS>` in the same directory before the new file lands. Each env file has its own backups, so `.env.testing.bkp.20260528-103045` belongs only to `.env.testing` and won't appear when you have `.env` open.

The save preserves the file mode of the existing file, including permissions narrower than `0644` such as `0600`. New files default to `0644`. The write is atomic (staged temp file + rename), so a partial failure leaves the previous file (and the timestamped backup, when requested) intact.

The **Revert** button rolls back the most recent backup for the active file. When a backup exists, clicking Revert opens a diff modal showing exactly what restoring will change (removed lines from the current file marked `-`, lines coming back from the backup marked `+`). Accept and the backup is copied over the file and removed. Repeated Revert clicks peel backups off newest-first. When no backup exists, Revert simply discards unsaved edits.

The endpoint is loopback only, the same gate that protects the env reader and `terminal`, so a LAN client cannot edit a project's env files even when remote-control is enabled with valid credentials.

---

## Safe to re-run

Running `lerd env` on a project that already has a `.env` is safe; it only updates connection-related keys and leaves everything else untouched.

The updated file is written beside the old one and swapped in whole, so two writes at once, such as adding a service from the dashboard while lerd wires the same service from `.lerd.yaml`, never read a half-written file, so neither can wipe the rest of your env. A symlinked `.env` stays a link. An env file lerd creates is written in place and gets your umask.

---

## Services added by a pull

When `.lerd.yaml` changes on disk, for example after `git pull` or a branch switch brings in a new service, lerd installs and starts that service and runs `lerd env` for the site, so the env points at it straight away. It acts on the same finding as the doctor's Service Wiring check, and only for services lerd has not wired into the site before. That run rewrites the connection keys of every service the project uses, except a database connection that [is not lerd's](#runs-lerd-starts-itself), so keep any other value you want to hold in [`.env.lerd_override`](#personal-overrides-envlerd_override). A service that fails to start is tried again on a later change after five minutes; a database or bucket that could not be created is reported by `lerd site:doctor` instead, since by then the env may hold your own edits. A new inline `custom:` service is not started this way, since its image and command come from the repository: run `lerd link` in the project to review and install it.

---

## Runs lerd starts itself

Some changes make lerd run `lerd env` for you: `lerd php:runtime`, moving one site between runtimes, `lerd service port`, `lerd service domain`, unpausing a host-proxy or native site, and [a pull that adds services](#services-added-by-a-pull). Those runs leave a database connection alone when it points at a server that is not lerd's, and name the sites they kept. Everything else in the env still follows the change. Worktrees answer for themselves: one on its own server keeps it, and one on lerd's follows even when its parent is kept. `lerd php:runtime` and `lerd service port` also name the sites they are about to rewrite before touching any.

A host other than `lerd-*` counts as someone else's server. On `127.0.0.1` the login decides: the user and password lerd writes mean lerd's own service, whatever port it was on, and any other login means another server on your machine, such as DBngin. A login you set in [`.env.lerd_override`](#personal-overrides-envlerd_override) counts as lerd's too, unless that file also names the host or marks the database external.

On lerd's own servers these runs only move the address. The database keeps the name the env gives it, and a site on `127.0.0.1` stays on the lerd service whose published port it names, such as `mariadb-10-11` on 3307, rather than falling back to the framework's default database. The driver stays too, so a site on `DB_CONNECTION=mariadb` is not switched to `mysql`.

A database you pick in `.lerd.yaml` still wins over the one the env names, so `lerd db:use` onto another server ends there.

Running `lerd env` yourself, or `lerd link`, still points the site at lerd. When the server your env named is up, lerd says that nothing was copied and your data is still there, links to [moving it over](../getting-started/moving-databases.md), and prints the commands that put the site back on your server. To keep another server for good, add it with [`lerd service external`](../usage/services.md#adding-an-external-database-server) or use [`LERD_EXTERNAL_SERVICES`](#using-your-own-service-instead-of-lerd-s-container).

## Checking for drift

`lerd env:check` compares all `.env` files in the project against `.env.example` and shows a single table of any keys that are out of sync:

```bash
lerd env:check
```

Example output when keys are out of sync:

```
  KEY              .env.example  .env  .env.testing
  ---------------  ------------  ----  ------------
  STRIPE_KEY            ✓         ✗         ✗
  STRIPE_SECRET         ✓         ✗         ✗
  LEGACY_TOKEN          ✗         ✓         ✗

  3 key(s) out of sync
```

When everything is in sync:

```
  all .env files are in sync with .env.example
```

The command automatically discovers all `.env*` files in the project directory (`.env`, `.env.testing`, `.env.local`, etc.) and checks each one against `.env.example`. Only keys that differ in at least one file are shown.

When called via the MCP server (AI assistants), `env_check` returns structured JSON instead of the formatted table:

```json
{
  "in_sync": false,
  "keys": [
    {"key": "STRIPE_KEY", "in_example": true, "files": {".env": false, ".env.testing": false}},
    {"key": "LEGACY_TOKEN", "in_example": false, "files": {".env": true, ".env.testing": false}}
  ],
  "out_of_sync_count": 3
}
```

## Filling in missing keys

`env:check` tells you *what* is missing; `lerd env:check --fix` fills it in. For each `.env` file that lacks keys from `.env.example`, it shows a unified diff of the exact lines it would add, then inserts them on confirmation:

```bash
lerd env:check --fix
```

The keys are not appended at the bottom. Each missing key is placed next to the neighbours it has in `.env.example`, so a missing `DB_PORT` lands inside your `DB_*` block rather than orphaned at the end, and a key's inline comment in the example is carried along with it. Values are copied verbatim from the example (placeholders and all), existing values are never changed, and keys your `.env` has beyond the example are left untouched, so the operation is purely additive and safe to run. When stdin is not a terminal (a script or the CI), it prints the diff and the count without applying anything.

In the dashboard's **Env** tab, the same placement powers the *Insert missing keys* banner: when the framework's `.env` is missing keys the app actually needs, a *Review keys* button opens a modal that lists every candidate key with the value it would get, so you see exactly what is about to be written before anything changes. Each row has a checkbox; the keys the app genuinely requires start ticked, the ones it reads with a code default start unticked, using the same required-versus-optional classification the site doctor uses for its env drift check. Tick the keys you want, click *Add*, and they drop into the editor each placed beside its example neighbours and marked with a green change bar in the gutter. The editor stays editable, so you can fill in the real values, delete any key you change your mind on, then Save as usual (the green bars track your edits and clear once you save).
