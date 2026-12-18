---
title: "Framework definitions (YAML schema)"
description: "The YAML schema Lerd uses to support a PHP framework: detection, document root, env file, workers, logs, doctor checks and commands, and where definitions load from."
---

# Framework definitions (YAML schema)

Framework definitions are YAML files that tell Lerd how to detect a PHP framework, where its document root is, which env file it uses, and which workers and log paths it has. This page is the full schema reference.

## Definition sources and priority

Lerd resolves framework definitions from multiple sources. Higher priority wins:

| Priority | Source | Location | Purpose |
|----------|--------|----------|---------|
| 1 | User overlay | `~/.config/lerd/frameworks/<name>.yaml` | Manual overrides (merged on top) |
| 2 | Project embedded | `.lerd.yaml` `framework_def` | Portability for user-defined frameworks |
| 3 | Store package layer | `~/.local/share/lerd/packages/<vendor>-<name>.yaml` | A composer package's own workers, commands and checks (merged on top, see below) |
| 4 | Store-installed | `~/.local/share/lerd/frameworks/<name>@<version>.yaml` | Community definitions (auto-fetched) |
| 5 | Built-in | Compiled into lerd binary | Laravel fallback only |

Workers from the user overlay and project `.lerd.yaml` are merged on top of store or built-in definitions. A user overlay's `logs:`, `nginx:` and `requires:` replace the base definition's when set, and its `setup:` steps run after the base's. An overlay with no `detect:` block leaves detection to the store or built-in definition of the same name, so one that only adds workers never stops a project from being recognised. See [Framework workers](framework-workers.md) for the worker lifecycle and how custom workers are added and managed.

`lerd install` seeds the store: it pulls the index early, so detection sees the whole published catalogue rather than only the frameworks compiled into the binary, then fetches every definition the index lists. A fresh machine therefore ends up with the same definitions an established one has, and resolves any of them offline, instead of collecting them one at a time as the projects that need each one turn up. The refresh keeps any definition you already have that the store has since stopped publishing, and the watcher refreshes the index every six hours. An install that cannot reach the store keeps working on the built-ins and seeds itself on the next run.

::: warning Untrusted projects
A `.lerd.yaml` ships inside a project, so its embedded `framework_def` is treated as untrusted, and lerd strips its host-execution surfaces when restoring it into the store: `command`-type doctor checks, `host: true` workers, the whole `commands:` list, the `nginx:` block, `requires:`, `vendor_bin_args:`, `vendor_bin_tools:`, and `php.cli_ini` are dropped, because each would otherwise run on your host, rewrite your nginx config, or start containers straight from a cloned repo. Those run only for frameworks that come from the store, a built-in, or your user overlay (`~/.config/lerd/frameworks/`); a definition already installed there is never overwritten by a project's embedded copy. In-container workers, env, symlink, and combo checks are inert and still work from a project definition.

A project's own host extensions still work, just with consent: a `host: true` entry in top-level `custom_workers`, and any top-level `commands:` you run via `lerd run` or the dashboard, prompt once showing the exact command before they run on your host, and the approval is remembered per site. Set `host_commands.skip_confirmation: true` (or `host_commands.disabled: true` to refuse them outright) in the global config to change that.
:::

## Writing for binaries older than the definition

A store definition reaches every install within a day, whatever version of lerd it runs, and there is no version gate on the way in. An old binary will therefore read a definition written after it shipped, which makes backward compatibility a property of how the schema is allowed to change rather than something a release can fix later.

Two rules cover it. Add optional keys, never retype an existing one and never remove it, so a definition stays readable by every binary that came before; a key an old lerd has never heard of is ignored, while one whose meaning moved under it is not. And treat the accepted values of a key as part of its type: widening an enum is the same break as retyping the key, because the old binary's switch has no case for the new value and falls through to whatever its default happens to be.

On lerd's side the answer to a value it does not recognise is to refuse and say so, never to guess. An env format it cannot write is refused rather than appended as dotenv lines into a PHP settings file. A worker restart policy or schedule expression it cannot parse is refused rather than written into a unit systemd would then quietly downgrade or reject. An unknown doctor check type, preset file generator or update strategy is skipped, leaving the project exactly as it was. Refusing is the worst a binary too old for its definition should ever do, and `lerd update` is what resolves it.

## Package definitions

Most of what a definition declares is not really the framework's. A Horizon worker belongs to `laravel/horizon`, a fixtures command to `doctrine/doctrine-fixtures-bundle`, and NativePHP's worker, commands and checks to `nativephp/electron` and `nativephp/mobile`. Written into the version files, each one has to be repeated in every major of every framework that can carry the package, and corrected in all of them at once.

A package definition is that declaration written once, in the same store, as `packages/<vendor>-<name>.yaml`, a sibling of the `frameworks/` directory rather than something inside it, since a package is not a version of a framework. The composer name becomes the file name, the slash it carries being the only thing standing between it and a flat directory:

```yaml
package: nativephp/electron
frameworks:                       # optional: which frameworks, and which majors
  - name: laravel
    min: "11"                     # inclusive; max: works the same way, either may be omitted
workers:
  native:
    label: NativePHP
    command: vendor/nativephp/electron/resources/js/resources/php/php artisan native:serve
    host: true
commands:
  - name: native:build
    label: Build desktop app
    command: vendor/nativephp/electron/resources/js/resources/php/php artisan native:build
setup:
  - label: php artisan native:install
    command: php artisan native:install
    default: false
doctor:
  checks:
    - name: nativephp_runtime
      type: command
      command: test -x vendor/nativephp/electron/resources/js/resources/php/php
```

Workers, commands, post-link setup steps, doctor checks and the [`test`](#running-tests) runner are the whole schema, because that is what the duplication was made of. A `removes:` block takes entries away again, which is what a new major of the package needs (see below). Env wiring, detection and services stay with the framework, which is where they belong.

The layer is merged onto the resolved definition when the project has the package, and only for the frameworks the `frameworks:` list names. An empty list means every framework, which is right for a queue driver and wrong for `nativephp/electron`; `min` and `max` bound the framework majors it applies to, and are compared against the project's own major, so a Laravel 14 project still gets a package that declares `min: "11"`. The package wins any name collision: it is where the entry is maintained now, so a copy left behind in a version file is replaced rather than shadowing it, and the replacement keeps the position the definition listed it in. Your user overlay and a project's `.lerd.yaml` are merged after the package layer and still sit above it.

Having the package means composer installed it, not that the project named it. The manifest is read first, and then `composer.lock`, which is the only place a dependency that arrived under a meta-package shows up, and the only place a package that another one `replace`s or `provide`s exists at all: `tempest/framework` stands in for `tempest/database`, so a stock Tempest project has that code installed while its `composer.json` names neither. A `check:` on a worker, command, setup step or doctor check is answered the same way, since what it is really asking is whether the thing it runs is there. Detection is the exception and reads the manifest alone: a library repo testing against Laravel has `laravel/framework` in its lock, and that must not make it a Laravel site.

### A CLI composer installed globally

`host_binaries` names the executables a package installs that cannot run through the shim at all:

```yaml
package: laravel/cloud-cli
host_binaries:
  - cloud
```

`composer global require` puts a binary on your PATH as a wrapper into the PHP container, which is what makes a globally required tool work at all. A CLI that authenticates over a browser callback is the one shape that cannot survive that: it binds a loopback listener on a port it picks per run, and the browser dialling `127.0.0.1` on the host reaches nothing, because the listener sits in the container's network namespace. Publishing a port ahead of time is no help when the port is chosen at runtime.

A binary named here runs on lerd's own pinned PHP instead, downloaded to `~/.local/share/lerd/bin` the first time one is needed, at the version the directory you run it from resolves to. Nothing else about the call changes: same working directory, same environment, same arguments. It is matched by name against what `composer global require` installed, so it holds wherever composer put it and whatever `COMPOSER_HOME` is, and only for a package the global install actually carries. That is why this is a name rather than a `host_commands` pattern: a tool that belongs to no project has no framework to be resolved through, and no path that is the same on two machines.

### When a package major changes what lerd runs

A package that has kept its interface is one file and says nothing about versions. When a major renames a command, moves a binary, or changes what a worker should run, that major gets a file of its own, `<vendor>-<name>@<major>.yaml`, and the index entry lists it:

```json
{"name": "drush/drush", "versions": ["13", "11"], "latest": "13"}
```

A versioned file serves its own major and every later one until the next versioned file, and the unversioned file serves everything below the first of them. So `drush-drush.yaml` keeps answering for Drush 10 and older, `@11` covers 11 and 12, `@13` covers 13 and up. Adding a major is adding one file: nothing that already worked has to be restated, and no project is moved onto a definition written for a version it does not have. A constraint no major can be read out of (`dev-main`, `*`) takes the latest, since a project tracking a branch is on the newest thing published.

Publishing a major for a package that had one file asks every install for a file it has never fetched. Online that is one fetch, cached like any other. Offline, the newest cached file at or below that version answers instead, down to the unversioned one, so a worker a machine has been running for months does not disappear the day the store gains a version it cannot reach.

Each file is the whole answer for the versions it serves, not a patch on the one before it, so a command that survived the major is repeated in the new file. What a new major *removes* has to be said out loud, because the copy the declaration was lifted out of is still sitting in the framework's own version files and silence there means keep it:

```yaml
package: laravel/horizon
version: "6"
removes:
  commands:
    - horizon:snapshot          # by name
  workers:
    - horizon-metrics
  setup:
    - Publish Horizon assets    # a setup step by its label, the only name it has
  doctor:
    - horizon_supervisor
```

Removals run after the merge, so a package can replace an entry and drop another in the same file.

`lerd framework list` prints the layer under the definitions table: every package the store publishes, what each one declares, which file answers for the project you are standing in, and whether that project requires it. Everything a package contributes surfaces as an ordinary worker or command, so this is the only place that says where a declaration came from. It reads the cache and never fetches.

Only the packages listed under `packages` in the store index are ever looked up, so a project's dependency list never turns into a request for a file the store does not have. They are cached in `~/.local/share/lerd/packages/`, under the same file name the store serves, seeded by `lerd install`, refreshed by `lerd framework update` and on the same 24 hour window as a definition, so a package's worker resolves offline exactly like a framework's.

## Starters

A definition's `create:` is one way to start a project of that major. A starter is another, published in the same store as `starters/<framework>/<name>.yaml`, and offered by [`lerd new`](/usage/frameworks#starters) and the dashboard's site wizard once a framework and major are picked. It either swaps the skeleton or requires packages into the one the framework creates, or both:

```yaml
starter: filament
label: Filament
description: A Laravel app with a Filament admin panel   # optional, shown beside the label
framework:
  name: laravel
  min: "11"              # inclusive; max: works the same way, either may be omitted
require:                 # optional: composer packages, a constraint after a colon is allowed
  - filament/filament
```

```yaml
starter: react
label: React
framework:
  name: laravel
  min: "13"
create: composer create-project --no-install --no-plugins --no-scripts --stability=dev laravel/react-starter-kit
```

`create:` replaces the framework's own and takes the target directory the same way. `require:` runs after the skeleton lands, through lerd's composer and the same PHP the scaffold used. A skeleton created with `--no-install` has no lock yet, so the packages only go into `composer.json` and setup's `composer install` resolves them against the PHP the project is actually set up on; a skeleton that installed its vendor gets a full `composer require` so its lock stays current. A starter must have at least one of the two.

`framework:` is the same shape a package's `frameworks:` entries use, a single framework rather than a list, since the file already sits under that framework's directory. Majors outside the range are not offered, and asking for one by name is refused with the range the starter supports.

A starter has nothing to run after creation on purpose. The project is detected as its framework afterwards, so anything a required package needs to finish its install belongs to that package's definition, as a [`setup:`](#package-definitions) step. That way the step is offered on the first `lerd setup` of a starter project and of any existing project that requires the package by hand; Filament's panel install is gated on `missing_file: app/Providers/Filament` for exactly that reason.

The index lists every starter under `starters`, repeating its `name`, `label`, `description` and `framework` so the create step can offer it without fetching every file first:

```json
{"name": "filament", "label": "Filament", "description": "A Laravel app with a Filament admin panel", "framework": {"name": "laravel", "min": "11"}}
```

The store's schema guard fails a pull request whose index entry and file disagree. The file is fetched only when the starter is picked, so a starter never reaches a machine that does not use it, and a lerd that predates starters ignores the key and keeps offering the framework's own `create:` alone.

## Version resolution

When loading a framework definition for a project, the version is resolved in order:

1. `composer.lock`: the version composer resolved for the framework's own package (source of truth)
2. `composer.json`: the major read out of the declared constraint, for a project with no lock
3. A `version_file` regex, for a framework that ships no composer package
4. `.lerd.yaml` `framework_version`: the pinned version
5. Latest available in store

The lock leads because a constraint only says what would be installed: `"^11.0 || ^12.0"` carries two majors and is read as the older one, and `dev-main` carries none at all.

When `composer.lock` shows a different version than `.lerd.yaml`, the pinned version is auto-updated.

A project whose own major version has no definition published for it still gets one. Sitting below the published range, it is served the oldest definition and flagged as guessed, so that definition's PHP range is reported rather than enforced and a Laravel 6 project is still allowed PHP 7.4. Sitting above the range, or in a gap inside it, it is served the newest definition, the same one an install that already had definitions on disk would have fallen back to, so a WordPress 7 site is treated as a WordPress site rather than as no framework at all. A version the store's cached index does not list is never requested, since that fetch can only fail; an install that has never reached the store has no index to rule anything out and asks for the project's own version as before.

## Environment setup

The `env` section in a framework definition controls how `lerd env` works:

```yaml
env:
  file: .env                        # primary env file
  example_file: .env.example        # copied to file if missing
  format: dotenv                    # dotenv | php-const | php-array
  fallback_file: wp-config.php      # read when file doesn't exist (never written)
  fallback_format: php-const        # format for fallback_file
  url_key: APP_URL                  # env key holding the app URL (or "none")
  worktree_url_keys:                # keys set to a worktree's own base URL
    - system.default.web.unsecure.base_url
    - system.default.web.secure.base_url

  # Application key generation
  key_generation:
    env_key: APP_KEY                # env var to check/set
    command: key:generate           # artisan command to run if vendor/ exists
    fallback_prefix: "base64:"     # prefix for random key fallback

  # Per-service detection and env variable injection
  services:
    mysql:
      detect:
        - key: DB_CONNECTION
          value_prefix: mysql
      vars:
        - DB_CONNECTION=mysql
        - DB_HOST=lerd-mysql
        - DB_PORT=3306
        - DB_DATABASE={{site}}
        - DB_USERNAME=root
        - DB_PASSWORD=lerd
```

A rule normally matches when its `key` is set and, with `value_prefix`, starts with that prefix. `absent: true` inverts it: the rule matches when the key is not set at all. That is for a framework whose scaffold leaves the engine unset because it inherits a default elsewhere, as CakePHP does with the driver in `app.php`. Give the rule to the engine the framework itself defaults to, so an untouched project resolves there while a project that names another engine keeps matching its own rule and only its own.


### Which file lerd writes

`file` is the env file lerd writes, and `lerd env` creates it when it is not there yet, from `example_file` when the definition names one and empty otherwise. `fallback_file` is only ever read, so a project that is already configured is detected through the file it actually has.

`app_file` and `app_format` name the file the application itself reads, for a framework whose configuration is not a dotenv file at all: Drupal's database lives in a `$databases` array its installer writes into `settings.php`, and nothing lerd puts anywhere else reaches it. When a definition declares them, that file is what lerd both reads and writes, from the point its installer has created it: before that lerd writes the `file` the definition names, because a framework reads the skeleton lerd would leave in its place as a site already configured and fails instead of serving the installer. A definition naming no `file` at all has nowhere else to write, so its app file is created as normal. `file`/`fallback_file` also describe what an older binary should do with the same definition. That is why they are a separate pair rather than a change to the existing fields: a published definition reaches every install within a day, whatever version it runs, so one that renamed `format` to something an older release cannot parse would break those installs. An unknown field is ignored; an unknown *format* is not, and a binary too old for a format now refuses to write the file rather than treating it as dotenv.

lerd never seeds an `app_file` the application has not written yet. To a framework an empty one is not a blank slate but a claim that it is already configured: TYPO3 serves its installer while `config/system/settings.php` is absent and fails outright once an empty one exists. So `lerd env` writes the `file` the definition names in the meantime, which keeps the database and the service wiring happening on the way through, and `lerd site:doctor` points at the framework's own install rather than at `lerd env` when there is no example to seed from either. Once the installer has written the file, `lerd env` wires the project's services into it as usual. Magento's `app/etc/env.php` sits in the same position as TYPO3's settings file.

That distinction matters for a framework whose own configuration is not the file lerd writes. Drupal keeps its database in a `$databases` array its installer writes into `settings.php`, and its `site:install` command sources a `.env` at the project root to build the `--db-url` it hands drush. So the definition names `.env` as its `file` and `settings.php` as a read-only `fallback_file`: lerd writes the former, Drupal writes the latter, and neither trips over the other.

A definition that names no `file` at all has only its fallback, and then that fallback *is* the configuration and lerd writes it. That is WordPress, whose `wp-config.php` is the whole story.

### Env file formats

| Format | Shape | Key syntax |
|---|---|---|
| `dotenv` | `KEY=value` lines | `DB_HOST` |
| `php-const` | `define('KEY', 'value')` calls, as in WordPress's `wp-config.php` | `DB_HOST` |
| `php-array` | a PHP file that `return`s a nested array, as in Magento's `app/etc/env.php` | dotted path, `db.connection.default.host` |
| `php-vars` | a PHP file of top-level assignments, as in Drupal's `web/sites/default/settings.php` | dotted path rooted at the variable, `databases.default.default.host` |

`php-vars` is for a framework that configures itself through assignments rather than a returned array. `databases.default.default.host` addresses `$databases['default']['default']['host']`, and writing rewrites only the statements whose values change, leaving the rest of the file, which for Drupal is hundreds of lines of guidance the user may have edited, byte for byte. A key no statement covers is appended as one of its own. That is how lerd writes the file Drupal actually reads: its installer puts the `$databases` array in `settings.php` and reads it back on every request, so connection values left anywhere else wire nothing.

The `php-array` reader flattens the returned array to dotted keys, and the writer sets a dotted path, creating the intermediate arrays when they are missing. Scalar types are preserved, so an int stays an int and a bool stays a bool. The file is reparsed and reprinted rather than patched line by line, which is what Magento's own `DeploymentConfig\Writer` does, so comments in it are not preserved by lerd or by Magento. A rewrite that would not change anything is skipped, so a file already holding every value lerd wants keeps its mtime.

### Wiring the doctor checks

A service a project picks in its `.lerd.yaml` is expected to appear in the env file, and the doctor says so when it does not: it asks whether the file references the `lerd-<service>` container, which is a text question every format answers, so a WordPress site's `wp-config.php` and a Magento site's `app/etc/env.php` are held to it exactly as a `.env` is. Only services this section declares are checked, since those are the ones lerd knows how to wire; a `phpmyadmin` picked alongside `mysql` is picked for its own sake and is never expected in a project's config. A drop-in is checked against the block it stands in for, by family or by its preset's `env_role`, so a project on MariaDB is measured against your `mysql` block. A service listed in `.env.lerd_override`'s `LERD_EXTERNAL_SERVICES`, and `sqlite`, which has no container at all, are both left alone.

### Offering SQLite

A framework that can run on a file database declares an `env.sqlite` block, and that declaration is what puts SQLite in the database choice at `lerd init`. It takes the same `detect` and `vars` a service mapping takes: the detect rules say a project is already on a file database, the vars are what lerd writes to point it at one. A framework declaring none is never offered it, since picking it would configure a project for a database its application cannot open. A project lerd recognises no framework for keeps the option: nothing has declared otherwise.

```yaml
env:
  file: .env
  sqlite:
    detect:
      - key: DB_CONNECTION
        value_prefix: sqlite
    vars:
      - DB_CONNECTION=sqlite
      - DB_DATABASE=database/database.sqlite
  services:
    mysql:
      # …
```

It sits beside `services:` rather than among them because SQLite is not a service. Nothing installs it, starts it or draws a card for it, and a binary that read it as a service entry would announce it and then try to start a container that does not exist. That is also why it is a separate field rather than a `services:` key: a published definition reaches every install within a day, whatever version it runs, and an unknown field is ignored while an unknown service is not.

Choosing it records nothing in `.lerd.yaml`, for the same reason: the project's own configuration already says it is on SQLite, which is what lerd reads to answer that question. An entry left by an older lerd is ignored where it is found.

### A default database

A scaffold that names no database until its own installer runs leaves nothing to detect, so `lerd env` would write no connection and the installer would have nothing to install against. `env.default_service` names the `services:` entry such a project is wired to:

```yaml
env:
  default_service: mysql
  services:
    mysql:
      # …
```

It applies only when the project names no database at all: nothing in its configuration matches a database service's detect rules or the `sqlite` block, `.lerd.yaml` picks none, and no external database is set in `.env.lerd_override`. A project already on PostgreSQL or SQLite is never rewired, and nothing is written to `.lerd.yaml`, since from then on the project's own configuration says which engine it uses. The value must be a key of `services:`; a binary that finds one it does not define refuses the run and names it rather than guessing. It is a field an older binary ignores, which is why it is not an `absent` detect rule: a release before `absent` existed would read that rule as matching any project with the key set and rewire a working site.

### Drop-in services

A service preset publishes its connection under Laravel's key names (`DB_HOST`, `REDIS_HOST`), because that is what most projects read. Your framework may not: Drupal reads `DB_NAME` and `DB_USER`, Symfony and CakePHP read a `DATABASE_URL`, Magento addresses its config by dotted path. Those keys are the ones you declare under `env.services`, and they are what lerd writes.

So when a project picks a drop-in for a service you map, lerd wires it up through your mapping rather than the preset's keys, swapping in the drop-in's container. A Drupal site on MariaDB gets `DB_HOST=lerd-mariadb-11-8` alongside the `DB_DRIVER` and `DB_NAME` it actually reads, and a Magento site gets `db.connection.default.host: lerd-mariadb-11-8`. A drop-in is protocol-compatible with the service it stands in for, so the container is the only thing that moves; the port, credentials and driver name in your mapping still hold.

A key the preset sets that your mapping leaves unset is written too, as long as your definition names it somewhere: Laravel's `redis` block sets the host but not the cache, session and queue drivers Valkey switches on, and its `detect` rules name all three, so those still land. Your definition is your whole vocabulary, so a key it never names is a key your app cannot read, and lerd will not write it. That is what keeps the preset's Laravel-shaped `DB_*` keys out of a Symfony `.env`, where `DATABASE_URL` is the only key that means anything.

The drop-in is matched to the mapped service by its family, or by the [`env_role`](/usage/custom-services#yaml-schema) the preset declares when the relationship crosses families (MariaDB for MySQL, Valkey for Redis). On a `php-array` framework a picked service you map nothing for is started but left unwired, since a preset's flat keys are meaningless as dotted paths and lerd will not guess where they belong.

Do not pin a database version your framework passes to its ORM. Doctrine picks its platform from `serverVersion` when it is set, and that string cannot be spelled for a drop-in: a MariaDB server given `11.8` is read as MySQL. Left out, Doctrine asks the server and is right for every database and version, which is why Symfony's `DATABASE_URL` carries no `serverVersion`.

## YAML schema

```yaml
# Required
name: symfony                     # slug [a-z0-9-], must match filename stem
label: Symfony                    # display name
color: "#000000"                  # brand colour the dashboard tints the mark with
public_dir: public                # document root relative to project

# Version (required for store definitions)
version: "8"                      # framework major version this definition targets

# PHP version range (optional, used during lerd link/init to clamp PHP version)
php:
  min: "8.2"                      # minimum supported PHP version
  max: "8.5"                      # maximum supported PHP version
  cli_ini:                        # php.ini directives for PHP processes lerd runs (optional)
    memory_limit: 2G              # bounded: workers get these too

# Detection rules, any match is sufficient
detect:
  - file: symfony.lock
  - composer: symfony/framework-bundle
  - package: {file: Gemfile, name: rails}   # a dependency in another language's manifest

# The dev server a framework that is not PHP is served by (optional)
dev_server:
  command: npm run start:dev
  port: 3000                      # the first port init tries
  port_env_key: PORT              # only when the server reads another name
  host_env_key: HOST
  move_port: true                 # start on another port when this one is taken
  create: npx --yes @acme/cli new # scaffold command, run on the host

# The framework this one is built on, whose rules its projects match too
# (optional). Repeat it on the store index entry.
based_on: symfony

# Arguments lerd puts in front of a vendor/bin binary, keyed by its name (optional)
vendor_bin_args:
  wp:
    - --allow-root

# A lerd tool that stands in for a vendor/bin binary the project lacks (optional)
vendor_bin_tools:
  wp: wp-cli

# Env file configuration
env:
  file: .env.local
  example_file: .env
  format: dotenv                  # dotenv | php-const | php-array
  fallback_file: settings.php     # used when file doesn't exist (optional)
  fallback_format: php-const
  url_key: DEFAULT_URI            # env key holding the app URL (default: APP_URL;
                                  # `none` opts out for frameworks that keep the
                                  # base URL elsewhere, e.g. Magento's database)
  worktree_url_keys:              # keys set to a worktree's own base URL, even
    - web.unsecure.base_url       # when url_key is `none` — lets a worktree whose
    - web.secure.base_url         # canonical base URL is database-hosted (Magento)
                                  # override it in env.php and serve on its own
                                  # domain instead of redirecting to the parent
  vars:                           # unconditional env defaults, always applied (optional)
    - "CI_ENVIRONMENT=development" # e.g. force CodeIgniter into dev mode for local work
  key_generation:                 # application key generation (optional)
    env_key: APP_KEY
    command: key:generate
    fallback_prefix: "base64:"

  sqlite:                         # wiring for a file database (optional). Not a
    detect:                       # service: nothing installs, starts or draws it.
      - key: DB_CONNECTION        # Declaring it is what offers SQLite at `lerd init`.
        value_prefix: sqlite
    vars:
      - "DB_CONNECTION=sqlite"
      - "DB_DATABASE=database/database.sqlite"

  default_service: mysql          # services: entry wired when the project names no
                                  # database at all (optional)

  # Per-service env detection and variable injection for `lerd env`
  #
  # Template variables available in vars values:
  #   {{site}}              : project database / handle name (e.g. myapp)
  #   {{site_testing}}      : testing database name (e.g. myapp_testing)
  #   {{bucket}}            : S3-safe bucket name (lowercase, hyphens; e.g. my-app)
  #   {{domain}}            : site's primary domain (e.g. myapp.test)
  #   {{scheme}}            : http or https depending on TLS status
  #   {{mysql_version}}     : running MySQL server version
  #   {{postgres_version}}  : running PostgreSQL server version
  #   {{redis_version}}     : running Redis server version
  #   {{meilisearch_version}} : running Meilisearch server version
  services:
    mysql:
      detect:
        - key: DATABASE_URL
          value_prefix: "mysql://"
      vars:
        - "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}"

# Scaffold command for "lerd new"
create: composer create-project symfony/skeleton

# Service presets the framework cannot run without (optional). Link installs and
# starts them and records them in .lerd.yaml, so a teammate cloning the repo gets
# them too. The doctor fails when one is missing and warns when it is stopped.
requires:
  - opensearch

# Dependency installation. `false` means the framework never uses that package
# manager, and `lerd setup` does not offer its steps at all. Magento and Drupal
# set npm: false; WordPress sets both to false.
composer: auto                    # auto | true | false
npm: auto

# Console command (without 'php' prefix)
console: bin/console

# Console commands that cannot run in the container and the binary that runs them
# on the host (optional). `args` is a space-separated glob matched against the
# arguments as typed, so one entry covers `lerd php artisan native:run` and
# `lerd artisan native:run` alike; `binary` is relative to the project root. The
# first match wins, so a package declaration is never shadowed by the framework
# file it merges over, and a binary that is not installed is an error rather than
# a fall back into the container. `install_command` names the `lerd run` command
# that puts that binary on disk, and belongs to the entry rather than to the
# package, since a project can carry two packages installed by differently named
# commands. An entry declaring none says so rather than naming another's.
# `requires_extensions` names the PHP extensions that binary has to carry for the
# command to work. Bundled runtimes are trimmed static builds with dynamic
# loading compiled out, so a missing extension cannot be added to one. lerd asks
# the binary itself, and when it is short an extension the command needs, runs
# that command with lerd's own pinned PHP, downloaded to ~/.local/share/lerd/bin
# the first time a project needs it. The build matches the project's own PHP
# version, since the command runs project code against a composer.lock resolved
# for it, and falls back to the nearest pinned minor when lerd pins none.
# Everything else about the command is unchanged: same host, same working
# directory, same environment.
host_commands:
  - args: artisan native:*
    binary: vendor/nativephp/electron/resources/js/resources/php/php
    install_command: native:install
  - args: artisan native:jump
    binary: vendor/nativephp/php-bin/bin/host/php
    requires_extensions: [posix, pcntl]

# Background workers
workers:
  messenger:
    label: Messenger
    command: php bin/console messenger:consume async --time-limit=3600
    reload_command: ""            # alternate command for auto-reload (restart on
                                  # file changes) during development (optional). When a
                                  # project opts this worker into reload mode, lerd runs
                                  # this command instead of `command`, and on macOS
                                  # appends `--poll` since the container cannot observe
                                  # host filesystem events. Laravel's horizon worker sets
                                  # it to `php artisan horizon:listen`.
    tune_command: ""              # parameterized variant of `command` (optional). Every
                                  # {placeholder} becomes a flag on the worker's generated
                                  # start command, so
                                  # `messenger:consume {transport} --limit={limit}` gives
                                  # `lerd messenger:start --transport --limit`. Each flag's
                                  # default is read back out of `command`, so the values are
                                  # declared once; a placeholder `command` does not spell has
                                  # no default and must be passed.
    restart_command: ""           # graceful in-container restart, e.g.
                                  # `php artisan queue:restart` (optional). The queue
                                  # worker restarts on a .env change only when this is
                                  # set. lerd sends SIGTERM to a worker that handles it
                                  # and runs this command for one that does not
    requires_service: {}           # a lerd service the worker cannot run without (optional):
                                  #   name: redis
                                  #   when_env: QUEUE_CONNECTION=redis
                                  # `when_env` narrows the requirement to sites whose .env
                                  # carries that KEY=VALUE, read as dotenv reads it, so an
                                  # inline `# comment` after the value still counts. lerd
                                  # refuses the start and names the service instead of
                                  # letting the worker crash-loop.
    restart: always               # a systemd Restart= policy (default: always). Validated
                                  # before the unit is written; a value this lerd does not
                                  # know is refused rather than written, since systemd
                                  # silently downgrades one it cannot parse to Restart=no.
    schedule: ""                  # systemd OnCalendar expression (optional). When set, the
                                  # worker is run as a Type=oneshot service triggered by a
                                  # sibling .timer instead of a long-running daemon. Use this
                                  # for cron-style commands like Laravel <=10's
                                  # `php artisan schedule:run`, which exits immediately and
                                  # would otherwise restart-loop under restart=always. Any
                                  # value this host's systemd can parse is accepted (e.g.
                                  # `minutely`, `*:0/5`, `Mon..Fri *-*-* 02:00:00`), and one
                                  # it cannot is refused rather than written. Linux only; on
                                  # macOS scheduled workers currently log a warning and skip.
    check:                        # only shown when check passes (optional)
      composer: symfony/messenger # matches a package composer installed, not
                                  # only one composer.json names
      when_env: ""                # KEY=VALUE the site's .env must also hold (optional);
                                  # an inline # comment after the value is ignored.
                                  # Any rule takes it (check, exclude_check, a command's or
                                  # a doctor check's). Horizon reads only Redis, so its check
                                  # and the queue worker's exclude_check both carry
                                  # `when_env: QUEUE_CONNECTION=redis`, and a site queueing
                                  # to the database runs queue:work instead. Never write a
                                  # rule with only when_env: an older binary drops the key,
                                  # sees an empty rule and hides what it gates.
    exclude_check:                # only shown when this rule fails (optional), e.g. queue
      composer: laravel/horizon   # standing down for horizon
    conflicts_with:               # workers to stop before starting (optional)
      - other-worker
    proxy:                        # nginx proxy config (optional)
      path: /ws
      paths:                      # several paths on one port (optional)
        - /ws
        - /ws-api
      port_env_key: WS_PORT
      default_port: 8080
      upstream: container         # where the server listens: container (default)
                                  # or host, for a worker marked host: true
      port: pinned                # optional: lerd owns the port, keeps it clear
                                  # of other sites, and hands it to the worker as
                                  # port_env_key in front of its command
      subdomain: ws               # optional: serve the worker on ws.<site domain>,
                                  # the whole host proxied to its port
    dev_server:                   # the dev server this worker starts (optional)
      tool: vite                  # believed whatever the command looks like, for
                                  # a worker that reaches the tool through a
                                  # framework's own console command
    host: false                   # run on the host instead of in the FPM
                                  # container (optional, default: false). Used for
                                  # HMR-sensitive Node tools (Vite, Tailwind watcher).
    per_worktree: false           # run independently per git worktree under
                                  # lerd-<wname>-<site>-<wt> (optional, default:
                                  # false). Required for worktree auto-start.
    per_instance: true            # run once per instance of an app with instances
                                  # under lerd-<wname>-<site>-<instance> (optional,
                                  # default: true). Set false on a worker the
                                  # instances share, such as an asset dev server.
                                  # A host worker always runs once.
    replaces_build: false         # while running, provides the asset manifest;
                                  # `lerd worktree add` skips the build prompt for
                                  # opted-in workers (optional, default: false).

# One-off setup commands
setup:
  - label: "Run migrations"
    command: "php bin/console doctrine:migrations:migrate --no-interaction"
    default: true
    per_instance: true                               # once per instance, as that instance (optional, default: false)
    check:
      composer: doctrine/doctrine-migrations-bundle  # skipped if package not installed
  - label: "Install the app"                         # placeholders work here too
    command: "bin/install --url={{scheme}}://{{domain}}/ --db={{site}}"
    default: false
    check:
      missing_file: config/installed.php             # only while the app is not installed yet

# The framework's own installer (optional). Setup offers it ticked, first among the
# framework's steps, while missing_file is absent, and runs command through `sh -c`
# the way a custom command runs. A definition without missing_file is refused.
install:
  label: Install Drupal
  missing_file: web/sites/default/settings.php
  command: php vendor/drush/drush/drush.php site:install --yes ...

# Service presets the setup wizard offers for this framework, unticked, whether or
# not they are installed yet (optional). The reason is shown beside the suggestion.
# A package declares the same key, and its services are ticked in the wizard and
# suggested on the site's Overview, since requiring the package means the project
# uses them, with the package named beside the service. A package's entries are alternatives, most important first: lerd puts
# forward the first one this machine already runs, else the first, and none at all
# when the project already uses one of them.
suggest_services:
  - name: solr
    reason: Search API's usual search backend

# Application log files shown in the UI "App Logs" tab
logs:
  - path: "var/log/*.log"             # glob relative to project root
    format: raw                       # monolog | raw (plain text, default)

# Custom commands, shown in the dashboard and runnable with `lerd run` (optional)
commands:
  - name: cache:clear                 # stable id, unique; the `lerd run` argument
    label: Clear cache                # display name
    command: bin/console cache:clear  # shell, run through `sh -c`
    description: Clear the Symfony cache for the current environment
    output: silent                    # silent | text | url | terminal (default: text)
    confirm: false                    # gate behind a confirmation (optional, default: false)
    icon: broom                       # name from the known icon set (optional)
    cwd: .                            # working dir relative to project root (optional, default: .)
    check:                            # hide the command unless the rule matches (optional)
      composer: symfony/framework-bundle

# Site doctor checks, run after the universal baseline every framework gets (optional)
doctor:
  migrate_command: doctrine:migrations:migrate   # the command that applies the schema
  checks:
    - name: storage_link              # stable id
      type: symlink                   # env_key_set | env_combo | symlink | command
      label: Storage Link             # display label
      link: public/storage            # the path that must be a symlink
      target: storage/app/public      # skipped unless this dir exists
      requires_dir: public            # skipped unless this dir exists too (optional)
      fix: storage:link               # names one of the framework's own commands
      detail: The public/storage link is missing.   # overrides the generated message (optional)
      severity: warn                  # warn | fail (optional, per-type default)
      check:                          # drop the check unless the rule matches (optional)
        composer: nativephp/electron

# Where the Debug window's engine-level capture should observe this framework
# (optional). Jobs are one entry per method that runs a queued job, reported as
# processing then processed or failed, timed. Captures are calls that are the
# whole event by themselves, each naming the kind the collector should make of
# it; a package file declares those for the library it speaks for.
devtools:
  jobs:
    - implements: Drupal\Core\Queue\QueueWorkerInterface   # or class: / extends:
      method: processItem
      name: this                    # this | arg:N, optionally .method:getHook / .prop:queue
  captures:
    - kind: ray                     # what the collector makes of the call
      class: Spatie\Ray\Ray         # or implements: / extends:
      method: sendRequest

# Extra nginx config spliced into the site's server block (optional)
nginx:
  snippet: |
    location /static/ {
      try_files $uri $uri/ /static.php?$args;
    }

# Hand every .php URL to index.php instead of the file it names (optional)
front_controller: true

# Set on every instance of an app, with {{instance}} for its name (optional)
instance_env:
  APP_CONFIG_CACHE: bootstrap/cache/config-{{instance}}.php
  REDIS_PREFIX: "{{instance_key}}-database-"

# What a new worktree needs once its env file is seeded (optional)
worktree:
  db_isolation: required              # required | (unset, which prompts as usual)
  db_source: main                     # what an isolated database starts from: empty | main
  commands:                           # console commands run once env and database are ready
    - app:config:import
  migrations: database/migrations     # folder holding the schema migrations, relative to the project root
  worker_env:                         # written into a worktree's env file before one of these workers starts there
    workers: [queue, horizon]
    env:
      REDIS_PREFIX: "{{parent}}_{{branch}}_database_"
```

An app that keeps deployment state in its database cannot share the parent's. Magento hashes its file config and stores the hash in the database, so seeding a worktree's own base URL into `env.php` makes the store refuse to serve until `app:config:import` re-syncs it, and running that import against a shared database would rewrite the hash out from under the parent site. `db_isolation: required` therefore skips the prompt and isolates, `db_source: main` clones the parent's data (an empty schema is useless to a store that cannot bootstrap itself), and `commands` run afterwards, in the worktree, through the framework's own `console` binary.

`worker_env` gives a worktree its own queue storage. A worker in the worktree shares the parent's queue unless something in its env file tells them apart, and the two then take each other's jobs, so a job dispatched on main can run on the branch's code. Before a worker named in `workers` starts in a worktree, from the CLI, the dashboard, the MCP tools or an idle wake-up, lerd writes each `env` key into the worktree's env file, expanding the same <code v-pre>{{parent}}</code>, <code v-pre>{{branch}}</code>, <code v-pre>{{site}}</code>, <code v-pre>{{domain}}</code> and <code v-pre>{{scheme}}</code> placeholders as a project's [env overrides](../features/git-worktrees.md#env-overrides). A worktree that never starts one of those workers is left alone and keeps feeding the parent's queue, which then runs its jobs as before. A key the project's own `env_overrides` sets is left to it, a placeholder lerd does not know refuses the start with a message naming it, and only a dotenv env file can take the keys. Stopping the worker keeps them, so jobs dispatched while it is stopped, or while the worktree is asleep, wait for it rather than going to the parent.

`instance_env` gives each [instance](instances.md) of an app its own copy of state the app would otherwise share. Laravel's `config:cache` writes one `bootstrap/cache/config.php` for the checkout, so the first instance to cache it would serve its values to the others; with `APP_CONFIG_CACHE` set per instance, each caches to its own file. Queues, caches and Horizon share Redis the same way, so a job dispatched from one instance could run on another's worker against the other's database; a prefix per instance keeps them apart.

A value takes these placeholders, resolved for the instance in the checkout it runs in:

| Placeholder | Resolves to |
|---|---|
| <code v-pre>{{instance}}</code> | The instance's name, such as `eu` |
| <code v-pre>{{instance_key}}</code> | The instance in this checkout: `acme@eu` in the main checkout, `acme@eu@feat` in worktree `feat`. lerd refuses instances on a site whose name holds `@`, so no two instances share a key, and it is the one to use for a prefix |
| <code v-pre>{{domain}}</code> | The instance's domain in this checkout, such as `eu.acme.test` or `feat.eu.acme.test` |
| <code v-pre>{{scheme}}</code> | `http` or `https` |
| <code v-pre>{{site}}</code> | <code v-pre>{{domain}}</code>, lowercased, with each character outside letters, digits and `_` turned into `_` |
| <code v-pre>{{branch}}</code> | The first label of <code v-pre>{{domain}}</code>: the branch in a worktree, but the instance's own first label in the main checkout |
| <code v-pre>{{parent}}</code> | The app's site name as a slug, such as `acme` |

The keys reach the instance's processes through its provided env, after the project's own `env_overrides` and before the instance's, so the project's map cannot undo them by accident and the instance's own `env_overrides` is where to change one. This is the reverse of a worktree's `worker_env`, which leaves a key the project's `env_overrides` sets to it. The env file never wins either way, since the values are in place before the framework reads it. A key naming a placeholder lerd does not know is left out with a warning that names it, rather than reaching the app as raw text. An older lerd ignores the key.

`migrations` names the folder holding the schema migrations. When a worktree is added with no database choice, from the MCP tool or a `lerd worktree add` with no terminal, lerd compares the files in that folder between the new worktree and the parent checkout, the branch the site's own folder has checked out. The same set shares the parent's database. Migrations only the branch has get a copy of the parent's database, and migrations only the parent has mean the branch's code is older than the parent's schema, so it gets an empty database. Either way the definition's `doctor.migrate_command` then runs on the new database. A required isolation or an explicit choice always wins over the comparison.

## Queued job seams

A queue is the one part of a framework the Debug window cannot reach through a shared library: Laravel dispatches its own events, Symfony has Messenger, and everyone else runs jobs through a class only that framework knows. Rather than teach the extension each name, a definition declares the method that runs a job and lerd renders every framework's declarations into one file the extension reads at startup.

Exactly one of `class`, `implements` or `extends` selects what the seam applies to. `implements` is usually the right one: a framework's queue almost always defines an interface every job implements, so a single line covers whatever the project queues. The extension resolves the interface without autoloading, which is safe because the class being executed is loaded already and so is everything it inherits from.

`name` says where the job's label comes from, and defaults to `this`. The vocabulary is deliberately small: `this` or `arg:N` names the subject, and an optional `.method:getHook` or `.prop:queue` reads one value off it. A subject with no accessor yields its class, which is what a queued job is normally called; WordPress is the exception, where every job is an `ActionScheduler_Action` and the useful name is the hook it runs, so its seam reads `name: this.method:get_hook`.

Nothing about a seam is compiled in, so adding one is a store change that reaches every install within a day. A container already running picks up a new seam when it next restarts.

## Capture seams

A capture seam is the same machinery pointed at a call that is the whole event rather than the start of one. `kind` says what the collector should make of it, and the extraction for each kind lives in the collector, so the store declares where to look and never how to read it. `ray` is the kind so far: it takes what `ray()` was about to ship to a desktop app that is not running here and puts it in the dumps lens instead.

These belong in a package file rather than a framework one whenever the class they name ships with a composer package, which is the usual case: `packages/spatie-ray.yaml` declares Ray's seam once, and every framework a project might be built on gets the capture. Pick a method whose arguments are declared parameters: a variadic one carries its arguments where the observer cannot read them, so the seam sees the call and nothing in it. A kind the collector does not know is ignored, so a seam can be published before the release that reads it.

## The framework's own mark

A framework had a label and nothing else to identify it, so it showed up as a
text badge on the site header, in the sites widget, in a site tile's subtitle, as
the heading a sites dashboard groups under, and as the hint in the command
palette. A definition in the store can now bring its own logo: a
`frameworks/<name>.svg` beside the versioned files, fetched and cached with the
definition, so a framework published tomorrow arrives with its mark and no lerd
release.

The mark is per family, not per version. Laravel 11 and Laravel 12 are the same
logo, so one file sits next to `<name>/<version>.yaml` rather than inside each of
them, and every version resolves to it. The colour is the opposite: it is
declared in the YAML, which only exists per version, so each version file repeats
the same `color:`.

It is **monochrome**: a silhouette of filled paths with no colours of its own,
rendered through `currentColor` and tinted by `color:`. Because that markup is
remote and ends up inlined in the page, lerd cuts it down on the way in to the
same drawing subset a service mark gets, dropping script, `foreignObject`, event
handlers, external references and any `fill`, `stroke` or `style` of its own. See
[service presets](service-presets.md) for the exact subset; the rule is shared.

`color:` must be a plain hex literal. Anything else, a colour function or a CSS
variable, is dropped rather than passed through, and a colour too dark or too
light for the card it lands on is nudged toward it until it separates, so
Symfony's black still reads on the dark card. A framework that declares a colour
but ships no mark still gets the tint; one with neither renders as its label
alone, which is what every framework did before.

This is not the `icon:` a framework command declares. That names a glyph from the
built-in set for a button in the dashboard and is a different thing entirely.

## Site placeholders

The <code v-pre>{{site}}</code>, <code v-pre>{{site_testing}}</code>, <code v-pre>{{bucket}}</code>, <code v-pre>{{domain}}</code>, <code v-pre>{{scheme}}</code>, and <code v-pre>{{&lt;service&gt;_version}}</code> placeholders listed above are expanded in three places: the `env.services` vars, every `setup:` command, and every `commands:` entry. They resolve against the registered site the command runs for. A git worktree is not a registered site, so a command run against one resolves <code v-pre>{{site}}</code> but leaves <code v-pre>{{domain}}</code> and <code v-pre>{{scheme}}</code> alone.

This is what lets a framework whose bootstrap needs to know where the site lives declare that step as data. Magento 2.4 removed its web installer, so a fresh store is installed with `bin/magento setup:install --base-url=… --db-name=…`; the definition can now express exactly that. A step that creates schema should carry `default: false` so it is opt-in rather than running on every `lerd setup`, and it should gate itself on `check: missing_file:` naming the file the install writes, so it is offered on a project that has never been bootstrapped and nowhere else. `default: false` alone is not enough for that: `lerd setup --all` runs every step it is offered regardless of the default, and rerunning an installer over a working app is how its data goes away.

`per_instance: true` marks a setup step that acts on an [instance's](instances.md) own state, such as its database. On an app with instances, `lerd setup` and the MCP setup tool run it on the main checkout and then once per instance, as that instance. `lerd instance add` runs the new instance's `per_instance` steps that are `default: true`, after it creates the database and before it starts the instance's workers, so a queue worker never starts on empty tables. An app without instances runs the step once, as before, and so does an older lerd, which ignores the key.

A framework whose fresh project is unusable until its own installer runs declares that installer as `install:` rather than as a setup step. Setup offers it ticked while its `missing_file` is absent and not at all once the file exists, so a scaffolded Drupal lands installed and a working one is never reinstalled. It is a block of its own because a setup step runs as plain arguments with no shell, and because a binary that predates the block ignores it, where the same step in `setup:` would be offered on every project by a binary that predates `missing_file`.

A placeholder whose value is empty, or one lerd does not recognise, is left in the command verbatim rather than being replaced with an empty string, so a half-resolved context can never quietly produce `--base-url=://`.

<code v-pre>{{domain}}</code> is also left verbatim when the site's domain holds a character [`domains`](../configuration.md) refuses, such as `$` or `(`, since a command runs through a shell that would act on it. Only a site linked by a version of lerd that still accepted the domain can have one. To correct it, run `lerd unlink` in the project, remove the character from `domains` in its `.lerd.yaml` if it is listed there, and run `lerd link` again.

## Custom commands

The `commands:` list is the framework's own verbs: the things you would otherwise type into a console by hand. Each entry shows up on the site's dashboard, in the command palette, and as an argument to `lerd run`, and can be named as the `fix:` of a doctor check.

`name` and `command` are the only required keys. The name is a stable identifier, unique within the definition, and is what `lerd run <name>` and a doctor `fix:` both refer to, so treat it as API and don't rename it casually. The command is a shell string handed to `sh -c`, with the [site placeholders](#site-placeholders) expanded first. It runs in the site's PHP-FPM container, from the project root unless `cwd` moves it; `cwd` is a path relative to that root, and `.` and an empty value both mean the root itself. When a command is run against a git worktree, the root is the worktree's own checkout.

`output` decides where the command's output goes, and the four values are genuinely different surfaces:

| Value | What happens |
|---|---|
| `text` | Streams stdout and stderr into the run modal as they arrive, and the modal stays open afterwards showing the exit code and duration. This is what you get when `output` is omitted. |
| `silent` | Runs without opening the modal at all, and shows a toast when it finishes. A non-zero exit is the exception: the modal opens after all, carrying the captured output, because that output is the only thing that explains the failure. Use it for commands whose output nobody reads, like a cache clear. |
| `url` | Streams like `text`, and additionally lifts the first `http://` or `https://` URL out of the output into a copy-and-open panel on the finished modal. This exists for one-time login links, like Drupal's `drush uli`. |
| `terminal` | Spawns the user's terminal emulator running the command, instead of streaming it anywhere. Nothing is captured, so there is no output pane, no exit code, and no run history. Use it for commands that are interactive or long-lived enough that a modal is the wrong container. It is rejected over MCP, which has no terminal to open. |

`confirm: true` puts the command behind a confirmation showing the exact command line before anything runs, and the dashboard, `lerd run` (unless you pass `--yes`) and MCP (unless the caller forces it) all honour it. This is what lets a genuinely destructive command ship as a command rather than as a setup step: Laravel's `migrate:fresh` drops every table, and Magento ships `setup:install` this way.

`check` takes the same rule shape as a worker's or a setup step's, so `composer: <package>`, `file: <path>`, or `missing_file: <path>` for the opposite reading, and a command whose check fails is dropped from the resolved set rather than merely hidden, which means it also disappears from `lerd run` and from any doctor `fix:` pointing at it. Use it for commands that only make sense when an optional package is installed.

`icon` is drawn from a fixed vocabulary, and a name outside it renders a generic fallback rather than failing. The set is:

`broom`, `database`, `refresh`, `link`, `check`, `list`, `key`, `edit`, `arrow-down`, `arrow-up`, `play`, `terminal`

`lerd site:doctor` validates a definition's commands, and it is the fastest way to catch a typo: an unknown `output` is an error, and an unknown `icon` is a warning.

## Declining a warning

A definition can turn off a warning that says nothing useful about sites built on it:

```yaml
notifications:
  nplusone: false                 # this framework's own layers issue the repeats
```

The repeated-query warning is the case that needs it. On a content management system the entity, config and cache layers issue the repeats during an ordinary request, so the warning names a loop inside the framework that nobody using it can change, and browsing an admin fires one after another. Where the queries come from the code a developer writes, which is most application frameworks, it stays on and is worth having, so a definition saying nothing keeps it.

## Doctor checks

The `doctor:` section adds framework-specific health checks to the ones every site gets for free (a valid `.lerd.yaml`, env file present, every picked service wired into it, dependencies installed and locked, audit clean, PHP version in range, nginx vhost current). They run on `lerd site:doctor` and in the dashboard's doctor panel. Keeping them declarative is what stops the doctor from growing a Go branch per framework.

The section also takes a `migrate_command`, naming whichever of the framework's own `commands:` applies the schema. The universal database checks offer it as their fix, so an empty or missing database is reported with the button that fills it. A server database that does not exist at all is the exception: migrations have nowhere to run until the schema is there, so that finding carries a button that creates it and the migrate button returns on the re-check. `lerd site:doctor --fix` goes one step further and runs `migrate_command` itself right after creating the database, since the schema it just made is empty; pending migrations on a database that already existed are still left to you. A site whose database sits on a service lerd has not installed fails the same check, naming the service and the `lerd service start` that installs it. Every framework spells it differently (Laravel `migrate`, Symfony `doctrine:migrations:migrate`, Drupal `updb`), so nothing but the definition can say; a framework that declares none, or names a command it does not have, gets a finding with no fix rather than a button that maps to nothing.

Each check carries a `name` (a stable id), a `type` that selects the evaluator, an optional `label` for display, an optional `detail` that overrides the generated message, an optional `severity`, an optional `fix`, and an optional `check`.

`check` takes the same rule shape as a worker's or a command's, so `composer: <package>`, `file: <path>`, or `missing_file: <path>`. A check whose rule fails is dropped rather than run, which is what a check about an optional package wants: NativePHP's desktop runtime has nothing to say on a Laravel project that never installed it, and a permanently green row is clutter.

A top-level `cache_command` names the console subcommand that clears the framework's compiled caches, `cr` for Drupal, `cache:clear` for Symfony, `optimize:clear` for Laravel. lerd runs it through `console` after rewriting a project's database connection: a framework caches the container definitions built from that configuration, and one built against the old database survives the swap and answers every request with an error about something it can no longer find. It runs only when a database key's value actually changed, and only when the project's dependencies are installed.

`fix` names one of the framework's own `commands:` entries, by `name`. That indirection is the whole design: the doctor never grows its own mutation endpoints, it just points at a command the framework already exposes, and the UI renders a Fix button that runs it. A `fix` naming a command that does not exist, or one whose `check` rule failed, simply renders no button, and nothing validates the reference, so check your spelling. Five universal keys are also accepted, for the fixes that are not framework-specific: `composer_install`, `composer_update`, `npm_install`, `npm_audit_fix` and `vhost_regenerate`. The first four run in the site's container like any command; `vhost_regenerate` rewrites the site's vhost on the host and reloads nginx, and is the fix the vhost check carries.

The Fix button runs the command through the same gate as everywhere else, so a fix pointing at a `confirm: true` command still asks first, and the doctor re-checks only once the command has actually run.

There are four check types, each with its own fields.

`env_key_set` fails when a single env key is empty. It takes `env_key`, the key to read.

```yaml
- name: mailer_dsn
  type: env_key_set
  label: Mailer
  env_key: MAILER_DSN
  detail: MAILER_DSN is empty, so no mail will be sent.
```

`env_combo` catches a combination of env values that is individually legal but collectively a footgun, the classic being debug mode left on in production. It takes `when` and `warn_if`, both maps of key to expected value, and only triggers when every pair in both maps matches. Values are compared truthily, so a `warn_if` of `true` matches `1`, `on` and `yes` as well.

```yaml
- name: app_debug
  type: env_combo
  label: Debug Mode
  when: { APP_ENV: production }
  warn_if: { APP_DEBUG: true }
  detail: APP_DEBUG is on in production, which leaks stack traces.
```

`symlink` checks that a path is a symlink, for the likes of Laravel's `public/storage`. It takes `link`, the path that should be one, and `target`, the directory it should point into. The check skips itself entirely when `target` does not exist, since the link is meaningless then, and `requires_dir` adds a second directory that must exist for the check to apply at all.

`command` runs a console command inside the site's container and judges the result. It takes `command`, and `fail_if_output_contains`, a plain substring that marks the finding as triggered when it appears in the output. `timeout` caps the run in seconds, defaulting to 25. `unknown_on_error: true` is the important one: when the command cannot run at all, because the app is wedged or the database is unreachable, the check reports "unknown" instead of failing, so a down app does not turn the whole panel red with checks that never actually ran.

`fail_if_error_contains` is the escape hatch from that. Some commands exit non-zero for the very condition the check exists to catch: `php artisan migrate:status` fails with "Migration table not found" on a database that has never been migrated, which is the normal state of a freshly linked project and exactly what `fix: migrate` resolves. A substring named here is matched against the output of a non-zero run and reports the finding with its fix, ahead of `unknown_on_error`. Anything else still degrades to "unknown", so that bucket keeps meaning genuine connectivity problems.

```yaml
- name: migrations
  type: command
  label: Migrations
  command: php artisan migrate:status
  fail_if_output_contains: "Pending"
  fail_if_error_contains: "Migration table not found"
  unknown_on_error: true
  timeout: 30
  fix: migrate
```

`severity` overrides the status a triggered check reports, and takes `warn` or `fail`. The default differs by type, which is not something you would guess: a `command` check defaults to `fail`, and the other three default to `warn`. So a pending-migrations check is a failure unless you say otherwise, while a missing symlink is a warning. An unrecognised severity is ignored rather than rejected, falling back to the type default.

An unknown `type` is skipped rather than treated as an error, so a definition using a check type a newer lerd added still loads on an older binary; the new check just does not run.

## PHP ini for the CLI

A project can already raise php.ini settings for its **web** requests by shipping a `.user.ini` in the document root, which PHP-FPM reads per directory. Magento does exactly that, with `memory_limit = 756M`.

The **CLI SAPI never reads `.user.ini`**, not even from inside the document root. So a framework whose commands need more than PHP's 128M default has nowhere to say so, and Magento's `setup:upgrade` and `deploy:mode:set` die with an allocation failure deep inside `symfony/cache` that never mentions memory.

`php.cli_ini` fills that gap. Each directive is passed as `-d name=value` to every PHP process lerd starts for that project: the `php` shim (and therefore `lerd artisan`, `lerd run`, a `vendor/bin` binary, and a `command`-type doctor check), and the `setup:` steps and the workers, which exec in the container directly. Directives are sorted, so the argv is stable, and they are prepended, so a `-d` you type yourself lands later and wins.

Workers get the directives too. They exec their command straight from a systemd unit, and Magento cannot even bootstrap at PHP's 128M default, so a cron or consumer worker without them simply crash-loops. That makes the value a definition author's responsibility: give it a bounded `memory_limit` rather than `-1`, because a worker runs until you stop it. A worker whose command is not a `php` invocation, a host-side `npm run dev`, is left alone.

Composer is the one place a `-d` cannot reach: its scripts, Symfony Flex's auto-scripts among them, start the container's `php` themselves. So a declared `memory_limit` is also handed to every composer run for the project, `lerd new` included, as `COMPOSER_MEMORY_LIMIT`, the setting those scripts pass on. Composer itself also takes that value instead of raising itself to 1536M, so a declared value below 1536M is sent as 1536M. A `COMPOSER_MEMORY_LIMIT` already set in your shell wins.

Set only what the CLI needs. Copying a framework's web values across is a trap: CLI `max_execution_time` defaults to `0`, meaning unlimited, so applying a web value of `600` would cap a long install at ten minutes.

`PHP_VALUE`-style directives can set `auto_prepend_file`, which makes every PHP process execute a file from the repo, so `cli_ini` is honoured only from the trusted store and from a user overlay. An embedded `framework_def` in a project's `.lerd.yaml` has it stripped.

## Running tests

`test` says how a project's tests run, and is what `lerd test` and the MCP `test` tool use. A composer package declares it for its own runner:

```yaml
package: pestphp/pest
test:
  command: php vendor/bin/pest       # the whole suite
  filter: --filter={filter}          # what narrows it to tests by name (optional)
  over:                              # packages it is built on, whose runner it replaces (optional)
    - phpunit/phpunit
```

`command` is split on spaces with no shell and must start with `php`, so it runs wherever the site's PHP does; anything else is refused with a message naming it. A test file or folder is appended to it. Without `filter`, asking for tests by name is refused rather than running everything.

A framework can declare `test` too, optionally behind a `check:`, and it wins over the packages when the check passes. Laravel declares `php artisan test` this way, on projects that have `nunomaduro/collision`. A project on no framework still gets its package's runner. A user overlay's `test` replaces the store's, and one in a project's embedded `framework_def` is dropped. When nothing declares a runner, `lerd test` runs the framework console's own `test` command.

## Arguments for a composer binary

`lerd wp`, `lerd drush`, `lerd pest` and the rest come from the same place: an unknown subcommand that matches a file in the project's `vendor/bin` is run there, in the site's container, on the site's PHP.

Some of those binaries need a flag before they will do anything at all. wp-cli refuses to start as root, and lerd's containers run as root, so every single `lerd wp` would otherwise have to carry `--allow-root`. The flag cannot be set anywhere else: wp-cli marks it `'file' => false` in its config spec, so no `wp-cli.yml` can hold it, and there is no environment variable for it.

`vendor_bin_args` lets the definition carry it instead, keyed by the binary's name:

```yaml
vendor_bin_args:
  wp:
    - --allow-root
```

The arguments go in front of whatever you typed, which is where wp-cli and its lookalikes read global parameters. An argument you typed yourself is not added a second time, so `lerd wp --allow-root core version` stays exactly as written.

Injecting arguments into a binary steers a command the project does not own, so, like host workers and `requires:`, `vendor_bin_args` is honoured only from the trusted store and from a user overlay. An embedded `framework_def` in a project's `.lerd.yaml` has it stripped.

Plenty of WordPress sites never touch composer, so they have no `vendor/bin/wp` at all. `vendor_bin_tools` names a lerd tool that stands in for the binary when the project lacks it:

```yaml
vendor_bin_tools:
  wp: wp-cli
```

The tool itself, its version, download URL and sha256, is pinned in lerd's tools manifest beside composer, not in the definition. The first `lerd wp` fetches it into `~/.local/share/lerd/phars/`, refuses it unless the bytes match the pinned sha256, and runs it on the site's PHP with `vendor_bin_args` in front; later runs reuse that copy. From then on it shows on the dashboard's Tools page, where a newer pin is offered as an update like composer's. A project's own `vendor/bin/wp` always wins.

The first run also writes a `wp` shim into lerd's bin dir, which is on your PATH, so plain `wp` works in the site too. It is skipped when you already have a `wp` of your own on PATH.

A name this lerd ships no on-demand tool for is refused with a message naming it rather than guessed at. A tool is code lerd downloads and runs, so `vendor_bin_tools` is honoured only from the trusted store and from a framework you define yourself in `~/.config/lerd/frameworks/`, never from a project's embedded `framework_def`. An overlay on a store framework does not add to it.

When a definition declares `vendor_bin_args` for a binary but neither the project nor a phar provides it, `lerd <name>` says which file is missing and how to install it instead of reporting an unknown command.

A binary whose `vendor/bin` entry is a shell wrapper rather than a PHP script, which is what wp-cli and drush both ship, is executed directly in the container instead of being handed to `php`. Nothing in the definition has to say so; lerd reads the shebang.

## Required services

Most frameworks run against whatever services the project happens to reference. A few cannot start at all without one. Magento 2.4 removed the MySQL catalog search engine, so a store without OpenSearch or Elasticsearch fails partway through `setup:install` with a stack trace that never mentions the search engine.

A definition lists those in `requires:`, naming service presets. On `lerd link` each one is resolved from the service store, installed if it is not already, started, and appended to the project's `.lerd.yaml` so the requirement travels with the repo. Re-linking does not duplicate an entry, and a name the service store does not know is reported and skipped rather than written into the project's committed config.

The site doctor reports the same thing after the fact: a required service that is not installed is a failure, since the app cannot boot, and one that is installed but stopped is a warning, since starting it is a single command.

A required service pulls an image and runs a container, so, like host workers and `nginx.snippet`, `requires:` is honoured only from the trusted store and from a user overlay. An embedded `framework_def` in a project's `.lerd.yaml` has it stripped.

## Framework nginx config

Most frameworks route every request through a single front controller, which lerd's generic `location /` already handles. A few need paths that the generic rules would otherwise swallow: Magento keeps `setup/` outside the document root and generates `/static/` and `/media/` on demand through `pub/static.php` and `pub/get.php`.

The optional `nginx.snippet` is raw nginx config, spliced into the site's server block **before** lerd's `location /` and `location ~ \.php$`. Placement matters, because nginx picks the first matching regex location in declaration order, so a framework block always gets first refusal on the paths it claims.

Three placeholders are expanded before the config is written:

| Placeholder | Expands to |
|---|---|
| `{{root}}` | the project root |
| `{{public}}` | the document root (project root joined with `public_dir`) |
| `{{fpm}}` | the site's PHP-FPM container name |

The two path placeholders expand to nginx variables, `${lerd_root}` and `${lerd_public}`, which lerd declares at the top of the server block with the real paths. A project can live under a path with a space in it, and nginx splits a directive on whitespace: a literal path would turn `root` into three arguments and nginx would reject the whole config, taking every other site on the machine down with it. Quoting the value would fix a standalone `root {{root}};` but not a path used mid-token, as in `alias {{public}}/static/;`, since nginx will not glue a quoted token to a bare one. A variable is resolved after tokenizing, so it works in both positions. Write the placeholders exactly where you would write the path and lerd handles the rest.

A snippet that passes requests to PHP should assign `{{fpm}}` to a variable first, `set $myfpm "{{fpm}}";` then `fastcgi_pass $myfpm:9000;`, exactly as the generated vhost does. nginx resolves a literal upstream name once when the config loads and caches it for the life of the process, so a container that comes back on a new address is never picked up.

A git worktree of the site gets the same block, expanded against its own checkout: `{{root}}` and `{{public}}` point at the worktree's directory, not the parent's, so a branch serves its own `setup/`, `/static/` and `/media/` paths.

The snippet must have balanced braces, since an unbalanced one would close the enclosing `server` block and start declaring its own. Balance alone is not enough, because a `}` followed by a `server {` still balances, so the values substituted into the placeholders are rejected too if they contain `{`, `}`, `;`, `#`, or a newline. A snippet failing either check is dropped and the site renders without it, rather than risking an nginx config that fails to load for every site.

Snippets are only honoured from the framework store and from user-defined definitions: an embedded `framework_def` in a project's `.lerd.yaml` is untrusted input, so its `nginx` block is stripped, the same way its host workers and command-type doctor checks are.

`nginx.fastcgi_params` passes server variables to PHP without taking over the PHP location. Each entry becomes a `fastcgi_param` in lerd's own `location ~ \.php$`, after the params lerd sets, so profiling, `LERD_SITE` and the forwarded headers all stay in place. Values take `{{root}}` and `{{public}}`, expanded to the site's path (a worktree's own path on a worktree vhost). Testbench uses it to tell the skeleton under `vendor/` where the package lives:

```yaml
nginx:
  fastcgi_params:
    TESTBENCH_WORKING_PATH: "{{root}}"
```

A name must be a plain identifier and a value must not contain `{`, `}`, `;`, `#`, `$` or a newline once expanded, since nginx would read a `$` as one of its own variables; an entry failing either is dropped with a warning and the others still render. Like the snippet, the params are stripped from an embedded `framework_def`. An older lerd ignores the key, so a definition that needs it simply behaves on that binary as it did before the key existed.

An app whose router owns its `.php` URLs needs no snippet at all. `front_controller: true` makes `index.php` the only script nginx runs: a request for any other `.php` file is rewritten onto it, with the original URL still in `REQUEST_URI`, and `PATH_INFO` is split off for URLs like `/index.php/api/status`. GLPI 11 is the case it exists for, where `/front/central.php` is a route rather than a file on disk. It is plain routing rather than raw config, so unlike the snippet it is kept in an embedded `framework_def`, and a project can also set it on its own in `.lerd.yaml` (see [nginx overrides](nginx-overrides.md#a-single-front-controller)).

This is distinct from the per-site [nginx override](nginx-overrides.md) in `custom.d/`, which you author yourself and which is included at the *end* of the server block. Use the framework snippet for what every site of that framework needs; use the override for what one site needs.

## Framework detection

Framework detection only runs during `lerd link`, `lerd init`, `lerd env`, `lerd setup`, and `lerd park`. All other commands read the saved framework from the site registry, and fall back to detecting one for a site whose registry entry holds no framework, so a site registered before its definition existed picks it up on the next read rather than needing a relink. A project that names a framework no definition can be found for keeps that name: it is registered and labelled as what it says it is, without the public dir or PHP range a definition would have supplied.

Detection order:

1. **Laravel** (built-in): checks for `artisan` file or `laravel/framework` in `composer.json`
2. **Local definitions**: iterates user-defined and store-installed YAML files, applying detection rules
3. **Framework store** (interactive): checks the store index and prompts to install, or fetches silently when `.lerd.yaml` specifies the framework name

The first match wins. Detection rules are OR-based, any single matching rule is enough.

A framework built on another one matches that one's rules as well: a Sulu project ships `symfony.lock` like any Symfony app. Such a definition declares `based_on: symfony`, on the YAML and on its entry in the store's `index.json`, since the index is all lerd has when the definition is not on disk yet. When both match, the one naming the other in `based_on` wins, whatever order they were found in. A binary that predates the key ignores it and keeps picking whichever matched first.

A `package:` rule matches a dependency in the project's own manifest: `package.json` (dependencies and devDependencies), `requirements.txt`, `pyproject.toml`, `Gemfile`, `Cargo.toml` or `go.mod` (the modules it requires directly, by module path). It detects nothing in a project that has a `composer.json`, where such a package is part of the frontend and PHP still serves the site, though a worker's or a command's `check` may use it there. Any other file name matches nothing, with a message naming it.

## Frameworks that are not PHP

A definition with a `dev_server:` describes a project lerd serves as a [host-proxy site](host-proxy.md), in any language. Its env wiring, commands and doctor checks work as they do for a PHP framework:

```yaml
name: acmejs
label: AcmeJS
public_dir: .
composer: "false"
detect:
  - package: {file: package.json, name: "@acme/core"}
dev_server:
  command: npm run dev
  port: 3000
  move_port: true
  create: npx --yes @acme/cli new
env:
  file: .env
  format: dotenv
  services:
    redis:
      detect:
        - key: REDIS_URL
      vars:
        - REDIS_URL=redis://lerd-redis:6379/0
workers:
  queue:
    label: Queue
    command: npm run queue
    host: true
commands:
  - name: lint
    label: Lint
    command: npm run lint
```

A project of such a framework needs no `proxy:` block in `.lerd.yaml`: `lerd link` runs the declared command on the declared port and env keys, after asking once to approve the command. A `proxy:` block only overrides, and whatever it leaves out still comes from the definition, so a workspace can set its own `command` alone. `lerd init` and the dashboard's site wizard write a block only when the answers differ from the definition. A parked folder leaves such a project alone, since starting a host command needs your approval. A lerd that predates this needs the block, which `lerd init` writes.

- **Detect with `package:`, never `file:`.** A lerd that predates `dev_server` ignores it, so a `file:` rule would make that lerd serve the project as PHP. It also ignores `package:`, so it leaves the project unrecognised.
- **Workers need `host: true`.** There is no container to run one in, so any other worker is refused when it is started.
- **`create`** goes under `dev_server`, since an older lerd would run the top-level one and link the result as PHP. It runs on the host from the parent directory, with the project's name as its last argument. The tool has to be installed there: until the program `create` runs and the one the dev command starts are both found on the host, `lerd new` and the dashboard's create step leave the framework out of their list, and naming it with `--framework` says which one is missing.
- **Reloading on save** is the dev command's own doing. A server that does not watch its files, such as `cargo run`, needs a command that does. For Rust, the catalog's `rust` plugin adds one: `lerd rust:dev`.

`move_port: true` says the server binds the port lerd injects, so lerd may start it on another one: see [Ports](host-proxy.md#ports). A definition from a cloned project's `.lerd.yaml` cannot declare a `dev_server`.

### Servers that compile first

A server that has to be compiled before it answers (Rust, Go, Java, .NET) declares its build step, so its site shows what it is doing instead of a 502:

```yaml
dev_server:
  command: cargo run
  port: 3000
  build:
    command: cargo build
    watch: [src, Cargo.toml]
    page: compiling
```

- **`command`** runs in the project before the dev server starts, but only when a file under `watch` changed since the last build. A site waking from idle-suspend with nothing changed starts on what it built; one whose watched files changed while it slept wakes onto the build page and rebuilds.
- **`watch`** lists paths inside the project, files or directories. A path that does not exist is skipped, so one list fits a single crate and a workspace alike. Leave out what the build writes itself, such as `Cargo.lock` or `go.sum`: the sources are read before the build runs, so a file it rewrites would count as a change and build again on the next start.
- **`output`** names, as regular expressions, the lines of the dev command's own output that `start` and end (`done`, or `failed`, all three required since a failed rebuild prints no done line) a build, for a command that rebuilds by itself such as `cargo watch` or `air`. Lerd then follows those rebuilds as it does its own: the Build tab shows their output, the Proxy badge spins, and a wake after one does not build the same sources again. Matched against each line with terminal colours removed. A definition with `output` keeps lerd as the dev command's parent rather than handing the process over.
- **`page`** is the page shown while the server's port does not answer. `compiling` is the only one, and the default. It says Compiling until the first build succeeds, Rebuilding after that, Build failed with the compiler's last lines when the build broke, Dev server stopped when the server was stopped by hand, and Dev server keeps exiting when it built but crashes at start-up, such as on a failed migration.

A failed build is not compiled again on every restart. The server stays down until the next save to a watched file, or for a minute, after which lerd tries again: a build can fail on its environment, such as a database it reaches, with no source changed. The build's output shows in the site's Build tab in the dashboard, and the Proxy badge on its overview says when it is building, never on the build page itself, since `lerd share` serves that page to the internet. A request the running server drops or times out keeps nginx's own 502 or 504. Lerd reads `build` each time the server starts and each time the page is asked for, so a definition that gains or drops it reaches sites linked before the change without a re-link. A value this lerd does not know, such as another `page`, is refused by name and the site keeps nginx's own 502.

### Restarts with no dropped requests

A server whose own watcher restarts it after a change (`cargo watch`, `air`, `dotnet watch`) refuses requests while the new build starts. If the server can take its listening socket from its parent, lerd holds the socket instead, and requests wait in it until the server is back:

```yaml
dev_server:
  command: cargo watch -x run
  port: 3000
  socket:
    mode: inherit
    check:
      package: {file: Cargo.toml, name: listenfd}
```

- **`mode: inherit`** hands the socket on file descriptor 3 with `LISTEN_FDS=1`. That is systemd's convention minus `LISTEN_PID`, which is left unset so a watcher between lerd and the server passes the socket through, as `systemfd --no-pid` does. `inherit` is the only mode, and `socket: inherit` is short for the block with no `check`.
- **`check`** is a rule like a worker's: the socket is held only for a project that matches it. An app has to be written to look for the socket, for Rust with the `listenfd` crate, and one that binds the port itself would find it taken. Libraries that insist on `LISTEN_PID`, such as Go's `go-systemd/activation`, refuse the socket behind a watcher; such an app reads it itself, in Go with `net.FileListener(os.NewFile(3, ""))` when `LISTEN_FDS` is set.
- **The address** is the port and host lerd injects into the command. A proxy with `inject_host: false` gets no socket, since the server picks its own address.

A site whose socket lerd holds gets a 120 second proxy timeout and a 75 second connect timeout, so a request waits through a short rebuild. While the socket is held the port always accepts, so a request that waits out the timeout, because the build failed or is still running, gets a Not answering page pointing at the dev server's log rather than a bare 504. Without `socket`, a restart shows the Rebuilding page instead. Lerd's own restarts of the server (a restart, a wake from idle) close the socket.

### Workers and Vite on a dev-server site

A dev-server site's workers run on the host like its server. A worker with a `proxy:` (`upstream: host`), such as Reverb on `/app` and `/apps`, is routed on the site's own domain, and a Vite worker gets its dev server location there too, so `laravel-vite-plugin`'s hot file points the browser through nginx exactly as on a PHP site.

### The runtime it needs

A framework served by its own dev server can name the language toolchain it needs, so a machine without it is offered an install instead of a framework it cannot run:

```yaml
dev_server:
  command: cargo run
  runtime: {name: rust, label: Rust, binary: [cargo]}
```

- **`name`** is the tool as mise knows it (`rust`, `go`, `python`, `ruby`), and **`version`** what to install, `latest` when left out.
- **`binary`** lists the programs that each mean the runtime is there, looked for on the PATH and in the toolchain directories the dev server runs with.

When none of them is found and it is what the create or dev command lacks, the create step keeps the framework, says what it needs, and installs it with `mise use -g` through the mise lerd ships, holding Create until it is there. `lerd runtime:install <name>` does the same from the terminal, `lerd new` names that command when the runtime is missing, `lerd runtime:list` shows each runtime the definitions declare and whether it is installed, `lerd runtime:remove <name>` takes one lerd's mise installed back off once no linked site runs on it, and `lerd runtime:use <name> <version>` makes another version mise holds the global default, or with `--site` followed by a site's name or one of its domains pins it in that project's `.tool-versions`. The dashboard lists the same runtimes under **System → Runtimes**, with the version mise installed and buttons to install or update it. An AI assistant reaches the same commands through the [MCP](../features/mcp.md) `runtime` tool's `lang_list`, `lang_install` and `lang_use` actions. Only a runtime an installed definition declares can be installed this way, and `name@version` picks between two definitions that ask for different versions. Linking an existing project whose runtime is missing asks to install it on a terminal and otherwise prints the command, the site doctor fails it with an Install button, and the site's page names the runtime instead of showing a 502.

### Suggested build tools

A definition can list tools that make builds faster or restarts smoother. The site doctor reports each one as a warning, never a failure, and never edits the project:

```yaml
dev_server:
  tools:
    - name: cargo-watch
      binary: [cargo-watch]
      why: rebuilds and restarts the server when you save
      install: cargo install --locked cargo-watch
    - name: a faster linker
      binary: [mold]
      why: links the server in a fraction of the time; your package manager has it
      snippet:
        files: [.cargo/config.toml, ~/.cargo/config.toml]
        contains: fuse-ld=mold
        content: |
          [target.x86_64-unknown-linux-gnu]
          rustflags = ["-C", "link-arg=-fuse-ld=mold"]
```

- **`binary`** lists the executables that provide the tool; any one installed counts. Lerd looks on the PATH and in the toolchain directories the dev server runs with, such as `~/.cargo/bin`.
- **`install`** is the command that installs the tool, shown while none of them is installed. When its first word, such as `cargo`, is installed and it does not start with `sudo`, the doctor also offers to run it, on the host in the project's folder. Leave it out for a tool only a system package manager provides, and say so in `why`.
- **`snippet`** is for a tool that only helps once configured. When it is installed but no file in `files` holds `contains`, the doctor prints `content` and the first file to add it to. A path starting `~/` is in the user's home, so a setting made for every project counts too, and the doctor offers to add `content` to that file when it does not already declare the snippet's table, which TOML would refuse twice. It never writes the project's own file.

## Document root detection

If no framework matches and no `--public-dir` is specified, lerd tries these candidate directories in order, accepting the first that contains an `index.php`:

`public` → `web` → `webroot` → `pub` → `www` → `htdocs` → `.` (project root)

Serving a site resolves the root again from three places, in this order: the `public_dir` the project commits in its `.lerd.yaml`, the root recorded for the site when it was linked, and the framework definition's `public_dir`. The recorded one gives way to the definition's in one case, when it holds no `index.php` and the definition's does. A root lerd guessed is only as good as the moment it was guessed in, and a project linked before `composer install` has an empty document root to walk, so the guess lands on the project root and would otherwise pin the site there long after the real root appeared.

## Log viewer

Frameworks can define application log file locations so they appear in the UI's **App Logs** tab. The tab only appears when matching log files actually exist on disk; for example, WordPress defines `wp-content/debug.log` but the tab stays hidden until `WP_DEBUG_LOG` is enabled. Custom frameworks can add their own:

```yaml
logs:
  - path: "var/log/*.log"
    format: raw
```

The `path` is a glob relative to the project root. The `format` controls parsing:

| Format | Description |
|---|---|
| `monolog` | Monolog format: `[date] channel.LEVEL: message {context}` with stacktrace grouping |
| `raw` | Plain text, each line shown as a separate entry (default) |

The App Logs tab is the first tab in the site detail view. When the UI opens it automatically selects the site with the most recent log activity, so you immediately see logs from the project you last visited in your browser.

Features:

- **File selector**: switch between available log files (e.g. `laravel.log`, `worker.log`), sorted by modification time with the newest file pre-selected
- **Paged loading**: the newest entries load first and older ones arrive a page at a time as you scroll up, so a log of hundreds of megabytes opens as quickly as a small one
- **Search**: filter the loaded entries by message, level, date, or stacktrace content
- **Expandable entries**: click any entry to expand and see the full detail and stacktrace
- **Auto-refresh**: polls every 5 seconds while the tab is active, keeping the expanded entry open
- **Color-coded levels**: entries are color-coded by severity (red for ERROR/CRITICAL/EMERGENCY/ALERT, yellow for WARNING, blue for INFO/NOTICE, grey for DEBUG)

To customise Laravel's log paths (e.g. add a custom channel log):

```yaml
# ~/.config/lerd/frameworks/laravel.yaml
name: laravel
logs:
  - path: "storage/logs/*.log"
    format: monolog
  - path: "storage/logs/custom/*.log"
    format: monolog
```

---

See also: [Frameworks](frameworks.md) for the store and commands; [Framework workers](framework-workers.md) for worker lifecycle.
