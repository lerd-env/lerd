---
title: "Upgrade MySQL and PostgreSQL versions locally"
description: "Upgrade a local MySQL, MariaDB or PostgreSQL server to a newer version. Lerd dumps your databases first and restores them into the new one."
---

# Service updates

Lerd watches Docker Hub / GHCR for newer images of every running default service and surfaces three escalation tiers depending on what kind of jump is needed:

| Tier | When it fires | What it does | Risk |
|---|---|---|---|
| **Update** (green) | A newer image exists in the same major / minor line as configured by the preset's `update_strategy` (`patch` / `minor`) | Pull, rewrite quadlet, restart | None, same data format |
| **Upgrade** (amber) | A newer same-major tag exists outside the safe-update strategy (e.g. mailpit, rustfs rolling re-pulls) | Same as Update, but the user's accepting potential format changes | Up to the user, no migration |
| **Migrate** (violet) | The service family has a registered SQL-based migrator (mysql, mariadb, postgres) and a newer same-major tag exists | Dump current data, swap data dir, start new image, restore the dump | Safest path for cross-version moves; pre-migrate dump and data dir are preserved |

Default services declare their policy in their preset YAML. The most common combination, `update_strategy: minor`, `allow_major_upgrade: false`, `track_latest: true`, applies to mysql, postgres, redis, meilisearch.

## Update, same-major patches

Click the green **Update → \<tag\>** button in the dashboard, run `lerd service update <name>`, or call MCP `service_control(action: "update", name)`. Lerd queries the registry for the newest tag matching the preset's `update_strategy`, applies the same digest comparison the rolling-tag flow uses (suppresses no-op updates), pulls, persists the chosen image, and restarts the unit. The previous image is recorded so a rollback button appears next to the version label.

To apply every pending safe update at once, use **Update all** on the services dashboard or run `lerd service update --all`. Each outdated service is updated in turn, and a failure is reported without stopping the others. Cross-strategy upgrades and migrations are never part of it.

For services on rolling tags (`mailpit:latest`, `rustfs:latest`), Update only fires when the local manifest digest differs from the registry's, re-pulling the same `:latest` digest doesn't surface a phantom badge.

## Upgrade, same-major across minor lines

Some services have a "patch" `update_strategy` (Meilisearch is the canonical example because every minor breaks data-dir compatibility). For those, `MaybeNewerTag` only suggests within the current minor; cross-minor jumps surface as the cross-strategy *Upgrade* offer.

The Upgrade button is amber to flag that the user takes responsibility for any format change. **It's only shown when a SQL migrator is NOT registered for the family**: otherwise the safer Migrate button replaces it.

Cross-major boundaries (e.g. mysql 8 → 9, postgres 16 → 17) are not surfaced as upgrades by default. To opt in for a specific preset, set `allow_major_upgrade: true` in the YAML, but consider the alternates picker first (one canonical service, several side-by-side alternates with their own data dirs), which is the safer way to try a major upgrade without touching the running data.

### Meilisearch across minor lines

An existing Meilisearch install stays on the minor it runs: neither `lerd update` nor `lerd service update meilisearch` moves it to a newer line. A fresh install lands on the newest v1 tag, or on v1.60 when the registry can't be reached.

A newer binary can't open the old data dir, so move an existing install up yourself, in one of two ways.

**Keep the data.** Meilisearch v1.51 and later upgrade a data dir in place when started with `--upgrade-db` (`MEILI_UPGRADE_DB=true`). lerd has no setting that passes it to the service, so run it once in a throwaway container while the service is stopped:

```bash
lerd service stop meilisearch
podman run --rm -e MEILI_UPGRADE_DB=true \
  -v "${XDG_DATA_HOME:-$HOME/.local/share}/lerd/data/meilisearch:/meili_data:z" \
  docker.io/getmeili/meilisearch:v1.60
# Ctrl-C once the log shows "Task queue upgraded" and "Server listening"
lerd service update meilisearch v1.60
lerd service start meilisearch
```

The data dir is now one v1.60 can open, so the update starts the service normally, with every index and document still there. The last line clears the pause `lerd service stop` set, so the next `lerd start` brings search back up.

**Start over.** Give the service an empty data dir and rebuild the indexes from the app:

```bash
lerd service update meilisearch v1.60
lerd service reinstall meilisearch --reset-data   # renames the old data dir aside
```

The update may report success, but the service stops a moment later, since v1.60 can't open the old data dir. The new image is kept either way, so run the reinstall next: it starts v1.60 on an empty data dir. Then rebuild the indexes, with Laravel Scout `php artisan scout:sync-index-settings` and `php artisan scout:import "App\Models\Post"` for each model, or your app's own reindex command.

::: warning Meilisearch v1.42
v1.42 has a typo-tolerance regression. A typo query (`radiatr`) stops matching a word once a later document-addition task adds another document containing that word; exact and prefix queries keep working. An app that indexes in batches or syncs documents as they change loses typo matching. v1.60 does not have the bug, but upgrading an index v1.42 wrote keeps the damage, and so does importing the same documents again. Empty each index first (`php artisan scout:flush "App\Models\Post"`, then `scout:import`), or start over as shown above.
:::

## Migrate, automated dump + restore

For mysql, mariadb, and postgres, the violet **Migrate → \<tag\>** button runs the full SQL migration:

```
0. Start the engine if it is not running (a service no site uses is auto-stopped)
1. Dump current data via the running container's native tool
   (mysqldump --all-databases / pg_dumpall) → ~/.local/share/lerd/backups/<svc>-<ts>.sql
2. Stop the unit
3. Move the on-disk data dir aside as <name>.pre-migrate-<ts> (preserved, NOT deleted)
4. Pull the target image
5. Persist the new image and regenerate the quadlet
6. Start the new container, wait for the service-specific readiness probe
7. Pipe the dump into the new container to restore
```

If anything fails before step 5, the data dir is restored and the unit goes back on the old image. If a step after that fails, both the dump file and the old data dir stay on disk so the user can recover by hand.

```bash
# Migrate mysql to a specific 9.x tag (one major above the running 8.x)
lerd service migrate mysql 9.7

# Postgres takes the major version label; lerd resolves the compound image
# tag for you (18 becomes postgis/postgis:18-3.6-alpine)
lerd service migrate postgres 18
```

`<version>` is a preset version label as shown in `lerd service list` or the install picker. lerd looks it up in the preset and substitutes the right registry image, so you never have to type a compound tag like `18-3.6-alpine` or `pg18`. An argument that matches no preset version is used verbatim as the image tag, which still lets you pin an exact patch release.

```jsonc
// MCP
{"tool": "service_control", "args": {"action": "migrate", "name": "mysql", "tag": "9.0"}}
```

The Migrate flow is **only registered for SQL databases** because their dumps are stable text formats, every newer mysql/postgres/mariadb can replay any older version's `mysqldump` / `pg_dumpall` output. Engines whose dumps are version-specific binaries (Meilisearch, Elasticsearch, MongoDB) are intentionally **not** auto-migrated; lerd surfaces the Migrate button only when it has a tested handler. For those, follow the upstream migration guide manually.

### What the dump contains

- **mysql / mariadb**: `mysqldump -uroot -plerd --all-databases --single-transaction --routines --triggers --events --quick`. All databases, stored procedures, triggers, and event scheduler entries. Excludes the `information_schema` and `performance_schema` (they're rebuilt by mysql at first start).
- **postgres**: `pg_dumpall --clean --if-exists -U postgres`. All databases, roles, and tablespaces. The `--clean --if-exists` flags make the dump replayable against a fresh data dir without errors on objects that don't yet exist.

### Recovery if a migration fails

The pre-migrate data dir lives at `~/.local/share/lerd/data/<svc>.pre-migrate-<ts>/`, the dump file at `~/.local/share/lerd/backups/<svc>-<ts>.sql`. To go back:

```bash
lerd service stop <svc>
mv ~/.local/share/lerd/data/<svc> ~/.local/share/lerd/data/<svc>.failed-migrate
mv ~/.local/share/lerd/data/<svc>.pre-migrate-<ts> ~/.local/share/lerd/data/<svc>
# edit ~/.config/lerd/config.yaml: set the image back to the old version
lerd service start <svc>
```

## Rollback, undo the last update

Every successful Update / Upgrade records the previous image in `~/.config/lerd/config.yaml` (or the custom service YAML). The grey **Rollback → \<tag\>** button swaps back to it, pulling first if the image isn't local anymore. A second rollback returns to the post-update image, the swap is symmetric, so you can flip-flop while debugging.

```bash
lerd service rollback redis
```

Rollback uses no dump-and-restore: it's a pure image swap. Rollback is refused after a Migrate, running the previous binary against the freshly-migrated data dir would corrupt it. The Rollback button is hidden in that case (the API exposes `can_rollback: false`), and the CLI prints an error pointing at the pre-migrate backup directory for manual recovery.

## Configuration knobs

Per-preset YAML flags that shape the update flow:

```yaml
name: mysql
default: true
update_strategy: minor          # patch | minor | rolling | none
track_latest: true              # fresh installs resolve newest current upstream
allow_major_upgrade: false      # NewestStable stays in current major when false
```

- `update_strategy: patch`: same major.minor only (1.7 → 1.7.6 OK; 1.7 → 1.8 rejected). Use for engines where minor bumps break data.
- `update_strategy: minor`: same major (8.0 → 8.4 OK; 8.x → 9.x rejected). Default for SQL databases.
- `update_strategy: rolling`: no version comparison; surfaces an Update only when the local image digest differs from the remote tag's digest.
- `update_strategy: none`: disables Update suggestions entirely. Useful for hand-rolled custom services where lerd shouldn't second-guess the user.
- `track_latest: true`: fresh installs (no saved image pin) resolve the actual newest tag from the registry instead of using the YAML's `image:` baseline. Existing users with a saved pin are untouched. Falls back to the YAML image if the registry is unreachable.
- `allow_major_upgrade: true`: `NewestStable` is allowed to cross the numeric major boundary (so postgres 16 → 17 would surface as an Upgrade). Off by default; major upgrades are usually a maintainer judgment call, not a user-time impulse.

## CLI reference

```bash
lerd service list                            # Update column shows badges
lerd service update <name>                   # safe in-strategy patch
lerd service update <name> <tag>             # explicit upgrade target
lerd service update --all                    # safe update for every outdated service
lerd service migrate <name> <version>        # SQL dump + restore
lerd service rollback <name>                 # toggle back to previous image
```

## MCP

The `service` tool covers every service operation through its `action` argument:

```jsonc
{"tool": "service", "args": {"action": "check_updates"}}                 // scan all active defaults
{"tool": "service", "args": {"action": "check_updates", "name": "mysql"}}

{"tool": "service", "args": {"action": "update",   "name": "mysql"}}
{"tool": "service", "args": {"action": "update",   "name": "mysql", "tag": "8.4.9"}}
{"tool": "service", "args": {"action": "migrate",  "name": "mysql", "tag": "9.0"}}
{"tool": "service", "args": {"action": "rollback", "name": "mysql"}}
```

## Backups directory

Every migration writes a dump file under `~/.local/share/lerd/backups/`, named `<service>-<ts>.{sql,dump}`. Lerd never auto-deletes these, you remove them manually after verifying the new container is correct:

```bash
ls -la ~/.local/share/lerd/backups/
rm ~/.local/share/lerd/backups/<old-dump>
```

The pre-migrate data dirs live alongside the active data dirs at `~/.local/share/lerd/data/<svc>.pre-migrate-<ts>/`. Same convention, clean up by hand once verified.
