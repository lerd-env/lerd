---
title: Instances
description: Run one checkout as several full sites, each with its own domain, database, workers and values
---

# Instances

One codebase is sometimes deployed several times, such as a Laravel app that runs once per region or once per brand. Instances give it the same shape locally: one checkout runs as several sites, and each instance has its own domain, database, workers and values.

The instances share the checkout. They therefore share `vendor/`, `node_modules/`, the PHP and Node versions, the framework and the dev server. An app without `instances:` behaves as it always has.

## Declaring instances

Instances are declared in the app's `.lerd.yaml`. A top-level key describes the checkout and sets the default for every instance, and a key under an instance replaces that default.

```yaml
php_version: "8.5"
framework: laravel
services: [postgres, redis]
workers: [queue, schedule]          # the default for all instances

instances:
  us:
    db: { database: acme_us }
  eu:
    db: { database: acme_eu }
    workers: [horizon, schedule]    # replaces the default list
    env_overrides:
      APP_REGION: eu
```

An instance name is a DNS label: lowercase letters, digits and hyphens. An instance may set:

| Key | What it does |
| --- | --- |
| `domains` | The instance's domains, written like the top-level `domains`. The default is the name under the app's domain, such as `eu.acme.test` |
| `db` | The instance's database, as `database`, on the app's own database service. `db.service` is refused |
| `workers` | The workers the instance runs, in place of the top-level list |
| `env_overrides` | Values set on the instance's requests, workers and commands |

`lerd instance add <name>` declares a new instance in the committed `.lerd.yaml`, serves it and sets it up. It creates the instance's database, serves its domain, runs the framework's setup steps that act on an instance, such as Laravel's migration, as the new instance, and only then starts its workers, so a queue never starts on empty tables. When a setup step fails, lerd warns and keeps the instance, served and with its workers. Fix the failure and rerun `lerd setup`, which runs those steps once per instance. It takes `--domain`, `--database` and `--env KEY=VALUE`, each repeatable where it makes sense, and it checks the instance as lerd would resolve it, so it refuses what a link would then ignore. `lerd instance remove <name>` takes an instance out of `.lerd.yaml` and stops serving it: its server blocks go, and a secured app's certificate is reissued without its domains. An instance that `.lerd.local.yaml` also declares is refused, since it would stay; remove it there. `lerd instance list` shows the instances and their domains. An edit to `instances:` that lerd did not make, such as a pull that adds, removes or renames one, is applied by the watcher the same way: the vhosts, the values and the databases follow, a changed `db.database` creates the database it now names, and a removed instance's workers stop. The watcher runs no migration: migrate an instance it added with `lerd setup` or `lerd artisan -i <name> migrate`.

```bash
lerd instance add ap --database acme_ap --env APP_REGION=ap
```

`lerd link` lists the instances it found. An instance whose name, domain, database name or `env_overrides` key lerd cannot use is ignored with a warning that names it.

`.lerd.local.yaml` can change single fields of an instance, such as one value under its `env_overrides`, and the committed fields stay.

## Serving the instances

Each instance is served on its own domains, and every request names its instance to PHP as `LERD_INSTANCE`, next to `LERD_SITE`. The app's own domain no longer boots the app, since a request there would belong to no instance. It serves a page that lists the instances and links to each.

lerd's containers resolve every instance domain, and each worktree's, to nginx, so PHP can call another instance, or itself on a branch, by its URL.

A secured app covers its instances with its own certificate. After you add an instance with a domain outside the app's domain, run `lerd link` again so the certificate carries it. A TLD change moves the instances' declared domains to the new TLD in the certificate too.

A worktree cannot take an instance's name as its branch label, since both would answer on the same domain. Pausing the app pauses every instance. An instance domain that another linked site already serves stays with that site. lerd refuses one of the app's own domains, which serve the page that lists the instances, and a domain that another instance, of this app or another, already declares.

## Values of an instance

Each instance's requests get values on top of the checkout's env file: the app's base URL on the instance's domain, the project's `env_overrides` except its database connection keys, which never pick an instance's database, the framework definition's `instance_env`, such as Laravel's cache paths per instance, then the instance's own `env_overrides`. A later one wins. `env_overrides` values take <code v-pre>{{instance}}</code> for the instance's name and <code v-pre>{{domain}}</code> for its domain, and an instance's own also take <code v-pre>{{instance_key}}</code>, its key in this checkout, such as `acme@eu`.

Instances share the app's Redis, so the framework's `instance_env` gives each one its own Redis, cache and Horizon prefix, built from <code v-pre>{{instance_key}}</code>, such as `acme@eu-database-`. A job dispatched from `eu` then runs only on `eu`'s worker, against `eu`'s database, and one instance's cache never answers another's. The [framework definitions](framework-definitions.md#yaml-schema) list every placeholder.

The values travel the way an [`env_provider`](php.md#keeping-secrets-off-disk-env-provider) does: lerd writes them to a file of the instance's own in tmpfs, and the PHP prepend loads it before the framework boots. On macOS's native PHP runtime, where PHP runs on the Mac and there is no tmpfs to share with it, the file sits under lerd's run directory, `~/.local/share/lerd/run/env`, readable by you alone. The values are not secret, and requests, workers and console commands load them there as they do in a container. A variable the process already has still wins. With a provider, lerd runs it once per instance with the instance in its environment, and the instance's values follow its output. `lerd env`, `lerd start` and `lerd instance add` write the files, and `lerd instance remove` drops the instance's. Since the values carry the instance's URL, lerd rewrites them too when the app is secured or unsecured, when its primary domain changes and when the TLD moves. They carry the checkout's database connection too, such as its `DATABASE_URL`, so the watcher rewrites them when the checkout's `.env` changes, before it restarts the workers.

Dumps carry the instance in `ctx.instance`, and request grouping and search use it, so one instance's requests never merge into another's. Logs stay with the checkout.

## Workers of an instance

Each instance runs its own copy of the app's workers, as its own unit named `lerd-<worker>-<site>-<instance>`, with `LERD_INSTANCE` set, so its queue works its own database with its own values. An instance's `workers:` list, when it has one, replaces the top-level list for that instance; an instance without one runs exactly the top-level list, and `workers: []` runs none. `lerd start` restores the top-level workers and every worker an instance's list names, each on the instances that run it, and stops the copy of an instance whose list has dropped the worker. A worker the instances share, such as Vite, runs once for the app: the framework definition marks it `per_instance: false`, and a worker that runs on the host always runs once. A worker's `when_env` conditions read the instance's values before the checkout's `.env`, so an instance whose `env_overrides` set `QUEUE_CONNECTION: redis` runs Horizon while another instance does not.

A change to the checkout's `.env` or `composer.lock` restarts each instance's queue, as it restarts an app's own.

`lerd worker start queue` and `lerd worker stop queue` act on every instance, as `lerd start`, `lerd pause` and the idle engine do. A start that one instance refuses, such as Horizon on an instance off Redis, still starts the others and names the instance it refused. A start that replaces another worker, as Horizon replaces the queue, keeps that worker on for the instances that still run it. On an instance that runs both, the one whose definition declares `conflicts_with` wins: `lerd start`, `lerd link` and a runtime switch leave the other down there, as starting the winner stops it. A start without `-i` adds the worker to the top-level list, so every instance without a list of its own runs it, and clears any choice one instance made for it. A restore, such as `lerd start`, `lerd link` or a PHP runtime switch, keeps those choices. `-i` narrows them to one and changes no list: it records the choice under that instance's `worker_overrides` in `.lerd.local.yaml`, so `lerd start` keeps it. After `lerd worker stop queue` turned the queue off for the site, `lerd worker start queue -i eu` starts `eu`'s copy alone, and the other instances stay stopped, then and after `lerd start`:

```yaml
# .lerd.local.yaml
worker_overrides:
  queue: false
instances:
  eu:
    worker_overrides:
      queue: true
```

An instance's `worker_overrides` win over its own `workers:` list, or the top-level one it inherits, and over the top-level `worker_overrides`. A top-level `worker_overrides` entry set to `false` also takes the worker off an instance's own `workers:` list. lerd drops an entry that matches what the instance would run without it. The dashboard, the TUI and `lerd worker list` still show a copy a saved choice stopped, with its toggle and its logs, as they show a site's stopped worker. An entry that holds only `worker_overrides` declares no instance, and `lerd instance remove`, or a pull that removes the instance, drops it with the instance. An instance declared only in `.lerd.local.yaml` takes no `-i` choice: set its `workers:` list there instead. A worktree records no such choice, as it runs its lists as they are:

```bash
lerd worker stop queue -i eu     # us keeps running
lerd queue:start -i eu
```

A worker served on its own subdomain, such as Reverb's, is served under each instance's domain, `ws.eu.acme.test`, on the port its instance's values name, from its `env_overrides` or the framework's `instance_env`. lerd refuses to start an instance's copy that would share a port with another, and says which key to set. `lerd instance remove` stops the instance's workers and drops their vhosts.

## Databases of an instance

On a database server, each instance has a database of its own: the one its `db.database` names, else `<site>_<instance>`, such as `acme_eu`. lerd hands the name to the instance's processes through the framework's database key, `DB_DATABASE` for Laravel, or inside its connection URL, `DATABASE_URL` for Symfony, so the checkout's `.env` keeps the app's own. `lerd env` and `lerd instance add` create it beside the app's database. An instance's `env_overrides` cannot set a database connection key, such as `DB_DATABASE` or `DB_HOST`, since lerd creates only the database that `db.database` names; lerd refuses the instances and points to `db.database`. Two instances may not name the same database through `db.database`, nor may one name the app's own, since removing one would drop the other's; lerd refuses them and names both. The site doctor reports an instance's database the server lacks, as it does the app's, and its fix creates it.

`lerd db:shell`, `db:import`, `db:export` and the snapshot commands take `-i` and act on that instance's database. On an app with instances they refuse without one, as the console does, unless `-d` names a database or `-A` takes every one. In a worktree they do the same, and `-i` reaches the instance's database as that worktree uses it: its copy when the worktree has a database of its own, else the instance's.

```bash
lerd db:export -i eu -o eu.sql
lerd db:snapshot -i us before-import
```

`lerd instance remove` asks whether to drop the instance's database and the copies worktrees made of it, keeping them by default, as `lerd worktree remove` does for a worktree's. A worktree's copy lives on the service that worktree recorded, so lerd names that service and drops the copy there. Without a terminal it keeps them and prints the `DROP DATABASE` commands.

## Worktrees of an app with instances

A worktree of an app with instances is served the way the app is. Its own domain lists the instances, and each instance answers under the worktree's label, `feat.eu.acme.test`, with `LERD_INSTANCE` and `LERD_BRANCH` set. The app's certificate already covers those names, since it carries each instance domain with its wildcard. Requests to those names count as the worktree's, in its request stats and for idle-suspend. Pausing the app serves the paused page on those names too, and when the app drops its instances the worktree's own domain serves the app again and the instance names stop answering.

Each instance has a values file per checkout. In a worktree, the instance's URL names the worktree's domain, and `env_overrides` values that take <code v-pre>{{branch}}</code> apply. A provider runs in the worktree, with `LERD_BRANCH` in its environment. A worktree's processes never read the main checkout's values. An instance whose values a checkout lacks, because a provider failed there or `lerd env` has not run since a reboot, stops with an error that names the instance and the worktree, rather than run as no instance against the checkout's own database. `lerd artisan -i eu` in a worktree runs as that worktree's `eu`.

A worktree with a database of its own gets a copy of each instance's database too, named `<instance database>_<branch>`, such as `acme_eu_feat`, and cloned from the instance's own when you clone from main. Adding an instance later gives each such worktree a copy of the new instance's database. lerd refuses a name that two checkouts would hold on the same database service, such as instance `eu-feat`'s `acme_eu_feat` beside worktree `feat`'s copy of `eu`'s, whichever comes second, since removing one would drop the other. `lerd worktree remove` drops the copies with the worktree's own database, and `lerd instance remove` asks once about the instance's database and its copies in every worktree. A plugin in charge of worktree databases makes one database per worktree, so it cannot isolate a worktree of an app with instances.

A worker you start in a worktree runs once per instance there, as unit `lerd-<worker>-<site>-<instance>-<worktree>`, with `LERD_INSTANCE`, `LERD_BRANCH` and the worktree's values of that instance, so a job dispatched from `feat.eu.acme.test` runs in the worktree as `eu`. An instance whose own `workers:` list leaves the worker out does not run it there, and the worktree's copy of the worker as no instance stops. `-i` narrows the start or stop to one instance, as it does on the main checkout. `lerd worktree remove` stops these units with the worktree's others. A worktree's units must not be anyone else's: `lerd worktree add` and the MCP `worktree` tool's `add` refuse a directory named `eu`, whose units would be instance `eu`'s, and `lerd instance add` refuses instance `eu-feat` beside worktree `feat`, whose copy of `eu` runs under that name, or an instance whose worktree units another site, or a worktree of another site, already runs. A worktree that collides anyway, such as one made with a plain `git worktree add` into a directory named `eu`, is left out of the instances alone: lerd warns and names it, it runs no instance's workers, serves no instance domain and gets no instance database copies, and the main checkout and every other worktree keep their instances. The same holds across apps: a worktree of another app, made with a plain `git worktree add`, whose units would be an instance's, such as app `acme-app`'s worktree `feat` beside `acme`'s instance `app-feat`, is left out with a warning and runs no workers. `acme` keeps its instance, even when that worktree is the older one. A worktree that shares the main checkout's database also shares its jobs table when the queue uses the database driver, so the worktree's `eu` worker and the main checkout's `eu` worker take jobs from the same table; give the worktree a database of its own, or a Redis queue, to keep them apart.

Linking or setting up the app again rewrites each worktree's instance vhosts, so `lerd setup` brings back one that is missing, such as `feat.eu.acme.test`. A worktree with a database of its own that lacks an instance's copy, because the instance was added while the watcher was down, gets it on the watcher's next pass. A change of DNS mode or of the app's group rewrites each instance's values, whose URL names the domain.

## Running a command as an instance

A command that boots the app needs to know which instance it is, since each has its own database and values. The console, Tinker, the dashboard's Tinker and the MCP `exec` tool's `artisan` and `console` actions take one, and refuse to run without it on an app with instances, listing the names, so a migration never reaches the wrong database by accident.

```bash
lerd artisan -i eu migrate
lerd artisan --instance=us tinker
```

`-i` comes first, before the console's own arguments, which lerd hands to the console untouched. Without it, lerd reads `LERD_INSTANCE` from your shell, so `export LERD_INSTANCE=eu` makes a terminal work on one instance. A site without instances ignores that variable, so an export meant for one project changes nothing in another.

Everything else belongs to the checkout and takes no instance: `lerd php`, Composer, npm and `lerd test`. The framework's own test command, such as `lerd artisan test`, runs without one even when your shell exports `LERD_INSTANCE`, since PHPUnit keeps a variable the process already has, and a suite run as an instance would reach that instance's database. `-i` on it is refused.

## The dashboard, the TUI and MCP

A site with instances shows a stacked icon beside its worktree icon in the dashboard's site list. Its instances sit in the active checkout's tab, next to the branch name: pick one and the URL bar, the worker toggles, the logs and Tinker follow it, the first until you pick another. A worktree's tab serves the same instances under its own label, so picking `us` on `feat` opens `feat.us.acme.test`. A worktree left out of the instances serves none of them, so its tab shows no instances and its own URL. A worker's toggle shows and starts or stops the picked instance's copy, in a worktree's tab its worktree copy, as `lerd worker start <name> -i <instance>` does there, and a worker the picked instance does not run has no toggle. The logs keep one tab per worker that streams the picked instance's copy. Adding and removing an instance lives in Manage Domains, behind the Run as separate instances toggle, and the + beside the instances in the main tab opens it; it runs the same steps as `lerd instance add` and `lerd instance remove`, showing an add's setup and migration output as it runs, and a removal from the dashboard keeps the instance's databases, as one without a terminal does. The TUI follows the same shape: the site view shows an instances row under the branches once there are two or more, `i` picks the next instance, and the URL, the worker rows, their toggles and the log targets follow it. Each instance's copy of a worker keeps its own row in the TUI's services pane, where start, stop and restart act on that copy alone.

MCP's `site` `list` reports each site's `instances`, and the `logs` tool lists an instance's copy of a worker as `worker:<name>@<instance>`. The `db` tool's `export`, `import`, snapshot and extension actions take `instance` and refuse without one on an app with instances, as the CLI does, and the `worker` tool's `start` and `stop`, and its `queue_*`, `horizon_*`, `reverb_*` and `schedule_*` actions, take `instance` to act on one copy. Its `list` reports each instance's copy of a worker its values allow under `instances`, with the copy's unit and whether it runs.

## What instances need

Instances run on the shared PHP-FPM runtime, where one pool serves all of them and each request carries its instance. lerd refuses `instances:` on a FrankenPHP site, a custom container and a host-proxy site, and says which runtime is in the way. On macOS, the native PHP runtime serves instances, but it still refuses an `env_provider`, whose output is secret and would have to sit on disk there.

A project on SQLite keeps its database in a file, so each instance must name its own file under its `env_overrides`, such as `DB_DATABASE: database/eu.sqlite`. lerd refuses instances that name no file or share one, since they would otherwise share one database with no warning.

An instance's workers are named after the app and the instance, so an instance `eu` of `acme` is refused while a site named `acme-eu` is linked, since both would claim `lerd-queue-acme-eu`. The same holds across instances: `acme`'s instance `eu-x` and `acme-eu`'s instance `x` would both claim `lerd-queue-acme-eu-x`, so lerd refuses them. An instance's values are keyed `<site>@<instance>`, so lerd refuses instances on a site whose name holds `@`, and refuses `acme`'s instance `eu` while a site named `acme@eu` is linked.
