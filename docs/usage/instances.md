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
| `db` | The instance's database, as `service` and `database` |
| `workers` | The workers the instance runs, in place of the top-level list |
| `env_overrides` | Values set on the instance's requests, workers and commands |

`lerd link` lists the instances it found. An instance whose name, domain, database name or `env_overrides` key lerd cannot use is ignored with a warning that names it.

`.lerd.local.yaml` can change single fields of an instance, such as one value under its `env_overrides`, and the committed fields stay.

## Serving the instances

Each instance is served on its own domains, and every request names its instance to PHP as `LERD_INSTANCE`, next to `LERD_SITE`. The app's own domain no longer boots the app, since a request there would belong to no instance. It serves a page that lists the instances and links to each.

A secured app covers its instances with its own certificate. After you add an instance with a domain outside the app's domain, run `lerd link` again so the certificate carries it. A TLD change moves the instances' declared domains to the new TLD in the certificate too.

A worktree cannot take an instance's name as its branch label, since both would answer on the same domain. Pausing the app pauses every instance, and an instance domain that another linked site already serves stays with that site.

## What instances need

Instances run on the shared PHP-FPM runtime, where one pool serves all of them and each request carries its instance. lerd refuses `instances:` on a FrankenPHP site, a custom container and a host-proxy site, and says which runtime is in the way. On macOS, the native PHP runtime refuses `instances:` as it refuses `env_provider`, since both reach PHP through a file the FPM containers mount.

A project on SQLite keeps its database in a file, so each instance must name its own file under its `env_overrides`, such as `DB_DATABASE: database/eu.sqlite`. lerd refuses instances that name no file or share one, since they would otherwise share one database with no warning.
