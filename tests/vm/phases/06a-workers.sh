#!/usr/bin/env bash
# Phase 6a, site workers: queue, schedule, Vite, Horizon, Reverb, self-heal,
# and a site's workers going to sleep and waking.
source "$(dirname "$0")/../lib.sh"
need_demo_mysql
cd "$DEMO_DIR" || exit 1
name=$(site_name "$DEMO_DIR")
scheme=https
[ "$(tld)" = localhost ] && scheme=http
url="$scheme://$(site_host "$DEMO_DIR")"
unit_active() { [ "$(systemctl --user is-active "$1" 2>/dev/null)" = active ]; }
# A phase starts from a working site: bring the schema up to date first.
lerd artisan migrate --force </dev/null >/dev/null 2>&1
jobs_left() { [ "$(lerd artisan tinker --execute='echo DB::table("jobs")->count();' 2>/dev/null | tail -1)" = 0 ]; }

check "lerd queue:start" lerd queue:start
check "a job is dispatched" lerd artisan tinker --execute='Illuminate\Support\Facades\Artisan::queue("inspire");'
check "the queue worker runs it" wait_for 60 jobs_left
check "lerd queue:stop" lerd queue:stop
check "6.1 queue:start runs a dispatched job and queue:stop stops it" bash -c "! systemctl --user is-active --quiet lerd-queue-$name"
check "lerd schedule:start" lerd schedule:start
check "lerd schedule:stop" lerd schedule:stop
check "6.2 schedule:start / stop" bash -c "! systemctl --user is-active --quiet lerd-schedule-$name"
check_out "6.3 lerd worker list shows the framework's workers" 'queue.*schedule|schedule.*queue' bash -c 'lerd worker list | tr "\n" " "'
check "lerd worker start vite" lerd worker start vite
check "vite is running" wait_for 30 unit_active "lerd-vite-$name"
check "lerd worker stop vite" lerd worker stop vite
check "6.4 worker start/stop for a non-queue worker" bash -c "! systemctl --user is-active --quiet lerd-vite-$name"
# NixOS keeps bash in its profiles, not /usr/bin, so a host worker's PATH must
# carry them. The guest fakes the system profile and drops it again after.
if [ "$(uname)" != Linux ] || [ -e /run/current-system ] || ! sudo -n mkdir -p /run/current-system/sw/bin 2>/dev/null; then
	skip "6.69 a NixOS profile dir joins a host worker's PATH" "needs Linux, passwordless sudo and no real NixOS profile"
else
	lerd worker start vite >/dev/null 2>&1
	check "6.69 a NixOS profile dir joins a host worker's PATH" grep -q '/usr/bin:/bin:/run/current-system/sw/bin' "$HOME/.config/systemd/user/lerd-vite-$name.service"
	lerd worker stop vite >/dev/null 2>&1
	sudo -n rm -rf /run/current-system
fi

# Horizon and Reverb commands come from the package definitions once a project
# requires the package. Horizon supersedes the plain queue worker, so they get
# a throwaway project of their own rather than changing demo.
wk=$PROJECTS/vmworkers
# Phase 10 run alone scaffolds it with Horizon only, so Reverb decides.
if ! grep -q laravel/reverb "$wk/composer.json" 2>/dev/null; then
	rm -rf "${PROJECTS:?}/vmworkers"
	check "scaffold the throwaway project" bash -c "cd '$PROJECTS' && lerd new vmworkers && cd vmworkers && lerd setup --all --skip-open"
	check "require laravel/horizon" bash -c "cd '$wk' && lerd composer require laravel/horizon -W --no-interaction && lerd artisan horizon:install --no-interaction"
	check "require laravel/reverb" bash -c "cd '$wk' && lerd composer require laravel/reverb -W --no-interaction"
	# reverb:install asks a question no flag answers off a terminal, so do what
	# it does: publish the config and give the app its keys.
	(cd "$wk" && lerd artisan vendor:publish --tag=reverb-config --no-interaction </dev/null >/dev/null 2>&1)
	for kv in REVERB_APP_ID=vm REVERB_APP_KEY=vmkey REVERB_APP_SECRET=vmsecret REVERB_HOST=localhost REVERB_PORT=8080 REVERB_SCHEME=http BROADCAST_CONNECTION=reverb; do
		grep -q "^${kv%%=*}=" "$wk/.env" && sed -i "s|^${kv%%=*}=.*|$kv|" "$wk/.env" || echo "$kv" >>"$wk/.env"
	done
fi
wurl="$scheme://$(site_host "$wk")"
sed -i 's/^QUEUE_CONNECTION=.*/QUEUE_CONNECTION=redis/' "$wk/.env"
check "lerd horizon:start" bash -c "cd '$wk' && lerd horizon:start"
expect_200 "$wurl/horizon"
# Watch mode needs chokidar, as lerd says when it is missing.
(cd "$wk" && lerd npm install -D chokidar </dev/null >/dev/null 2>&1)
check "lerd horizon:reload on" bash -c "cd '$wk' && lerd horizon:reload on"
check "lerd horizon:reload off" bash -c "cd '$wk' && lerd horizon:reload off"
check "6.5 Horizon starts, its dashboard answers, reload toggles, stop" bash -c "cd '$wk' && lerd horizon:stop"
check "lerd reverb:start" bash -c "cd '$wk' && lerd reverb:start"
port=$(grep -m1 '^REVERB_PORT=' "$wk/.env" | cut -d= -f2)
key=$(grep -m1 '^REVERB_APP_KEY=' "$wk/.env" | cut -d= -f2)
# Reverb runs inside the PHP container and is reached through the site's own
# domain, which is where a browser's WebSocket goes too.
ws_up() { [ "$(curl -sk -o /dev/null -w '%{http_code}' --max-time 5 --http1.1 -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "$wurl/app/$key")" = 101 ]; }
wait_for 30 ws_up
check_out "6.6 a WebSocket client connects to Reverb" '^HTTP/1.1 101' bash -c "curl -sk -i -N --max-time 5 --http1.1 -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' '$wurl/app/$key' | head -1"
check "lerd reverb:stop" bash -c "cd '$wk' && lerd reverb:stop"

lerd queue:start </dev/null >/dev/null 2>&1
pid=$(systemctl --user show -p MainPID --value "lerd-queue-$name")
[ -n "$pid" ] && [ "$pid" != 0 ] && kill "$pid"
check "6.7 self-heal restarts a killed worker" wait_for 60 unit_active "lerd-queue-$name"

# Two workers, so a site going to sleep or waking is a batch.
lerd schedule:start </dev/null >/dev/null 2>&1
# idle_logged <time> <suspended|resumed> <site>: the watcher logged the site
# going to sleep or waking since then. Unit state alone races a worker that
# is mid-restart, which reads as not active before idle-suspend ever acts. The
# site is passed in because check's own local $name shadows the global one.
idle_logged() { journalctl --user -u lerd-watcher --since "$1" --no-pager -o cat 2>/dev/null | grep -q "^\[idle\] $2 $3:"; }
# one_reload_per_batch <time>: the watcher paid at most one daemon-reload for
# each site or service batch it put to sleep or woke since then. The CLI's own
# reloads (schedule:start just before) are not the watcher's to count.
one_reload_per_batch() {
	local reloads batches
	reloads=$(reloads_since "$1" lerd-watcher)
	batches=$(journalctl --user -u lerd-watcher --since "$1" --no-pager -o cat 2>/dev/null | grep -cE '^\[idle\] (suspended|resumed) ')
	echo "reloads=$reloads batches=$batches"
	[ "$batches" -gt 0 ] && [ "$reloads" -le "$batches" ]
}
check "lerd idle on" lerd idle on
check "lerd idle timeout 1m" lerd idle timeout 1m
t=$(journal_now)
check "workers suspend after the timeout" wait_for 150 idle_logged "$t" suspended "$name"
check_not "the queue is down" '^active$' systemctl --user is-active "lerd-queue-$name"
check_not "and the schedule with it" '^active$' systemctl --user is-active "lerd-schedule-$name"
check "a site's workers sleep with one daemon-reload" one_reload_per_batch "$t"
site_freed() { python3 -c 'import json,sys; s=[x for x in json.load(sys.stdin) if x["name"]==sys.argv[1]]; sys.exit(0 if s and (s[0].get("idle_freed") or {}).get("bytes", 0) > 0 else 1)' "$1" <<<"$(curl -s -H 'X-Lerd-CSRF: 1' http://127.0.0.1:7073/api/sites)"; }
check "6.70 [partial] the dashboard API carries what the site's workers held before they slept" wait_for 10 site_freed "$name"
t=$(journal_now)
wake_ms=$(( $(date +%s%N) / 1000000 ))
curl -ks -o /dev/null "$url"
check "6.8 hitting the site resumes them" wait_for 60 idle_logged "$t" resumed "$name"
host=$(site_host "$DEMO_DIR")
recent_cold_is() { python3 -c 'import json,sys; want=sys.argv[2]=="true"; rows=[r for r in json.load(sys.stdin).get("recent",[]) if r["at_millis"]>=int(sys.argv[1])]; sys.exit(0 if any(r.get("cold") is want for r in rows) else 1)' "$1" "$2" <<<"$(curl -s -H 'X-Lerd-CSRF: 1' "http://127.0.0.1:7073/api/sites/$host/analytics?range=1h")"; }
check "6.73 the waking request is marked cold in Recent requests" wait_for 15 recent_cold_is "$wake_ms" true
check "the queue is back" wait_for 30 unit_active "lerd-queue-$name"
check "and the schedule" wait_for 30 unit_active "lerd-schedule-$name"
check "they wake with one daemon-reload" one_reload_per_batch "$t"
warm_ms=$(( $(date +%s%N) / 1000000 ))
expect_200 "$url"
check "6.73 the following request is warm" wait_for 15 recent_cold_is "$warm_ms" false
check "lerd idle pin" lerd idle pin "$name"
check_out "6.9 [partial] idle status reports the pinned site" "$name.*pin" bash -c 'lerd idle status | tr "\n" " "'
check "lerd idle unpin" lerd idle unpin "$name"
check "lerd idle off" lerd idle off
check "6.10 lerd idle off resumes everything" wait_for 30 unit_active "lerd-queue-$name"

# An app's scheduler writing its SQLite database is not someone coding: with
# the WAL written every 15s the site still sleeps, and a migration save wakes it.
check "lerd idle on" lerd idle on
(for _ in $(seq 12); do date >>"$DEMO_DIR/database/lane.sqlite-wal"; sleep 15; done) &
wal_writer=$!
t=$(journal_now)
check "6.66 SQLite writes leave the site to sleep" wait_for 150 idle_logged "$t" suspended "$name"
kill "$wal_writer" 2>/dev/null
rm -f "$DEMO_DIR/database/lane.sqlite-wal"
t=$(journal_now)
mkdir -p "$DEMO_DIR/database/migrations"
echo '<?php' >"$DEMO_DIR/database/migrations/2099_01_01_000000_lane_touch.php"
check "6.66 and a migration save wakes it" wait_for 60 idle_logged "$t" resumed "$name"
rm -f "$DEMO_DIR/database/migrations/2099_01_01_000000_lane_touch.php"
check "lerd idle off" lerd idle off

# A worker started while the site sleeps is not on its suspended list, and
# used to keep running for good because the engine believed the site asleep.
lerd schedule:stop </dev/null >/dev/null 2>&1
check "lerd idle on" lerd idle on
t=$(journal_now)
check "the queue alone goes to sleep" wait_for 150 idle_logged "$t" suspended "$name"
t=$(journal_now)
lerd schedule:start </dev/null >/dev/null 2>&1
check "6.44 a worker started while the site sleeps is put to sleep too" wait_for 150 idle_logged "$t" suspended "$name"
check_not "the schedule is down" '^active$' systemctl --user is-active "lerd-schedule-$name"
# Pausing a sleeping site hands its sleeping workers to the pause, so turning
# idle off must not wake them while the site stays paused.
check "lerd pause a sleeping site" lerd pause "$name"
check "lerd idle off" lerd idle off
sleep 10
check_not "6.45 idle off leaves a paused site's workers asleep" '^active$' systemctl --user is-active "lerd-queue-$name"
check "lerd unpause" lerd unpause "$name"
check "and unpause brings them back" wait_for 30 unit_active "lerd-queue-$name"
# A worker that runs behind a pause, however it got there, is swept up.
check "lerd pause" lerd pause "$name"
lerd queue:start </dev/null >/dev/null 2>&1
unit_down() { ! unit_active "$1"; }
check "6.46 the watcher stops a worker running on a paused site" wait_for 180 unit_down "lerd-queue-$name"
check "lerd unpause" lerd unpause "$name"
check "and unpause brings it back" wait_for 30 unit_active "lerd-queue-$name"
# The restart command leaves its note in the cache the new .env names, which the
# running worker does not read, so a change of cache used to leave it running.
store=$(sed -n 's/^CACHE_STORE=//p' .env)
other=file; [ "$store" = file ] && other=database
queue_unit=lerd-queue-$name # check has a name of its own, so a helper it runs can't read $name
queue_pid() { systemctl --user show -p MainPID --value "$queue_unit"; }
# The unpause just above restarts the queue itself, so wait until that is over.
queue_steady() { local p; p=$(queue_pid); sleep 10; [ "$p" != 0 ] && [ "$p" = "$(queue_pid)" ]; }
check "the queue has settled" wait_for 6 queue_steady
old_pid=$(queue_pid)
queue_replaced() { local p; p=$(queue_pid); [ "$p" != 0 ] && [ "$p" != "$old_pid" ]; }
sed -i "s/^CACHE_STORE=.*/CACHE_STORE=$other/" .env
check "6.67 [partial] a .env change that moves the cache restarts the queue" wait_for 60 queue_replaced
old_pid=$(queue_pid)
sed -i "s/^CACHE_STORE=.*/CACHE_STORE=$store/" .env
check "and moving it back restarts it again" wait_for 60 queue_replaced
# A folder deleted and put back at the same path, as a fresh clone does, used
# to lose its watch until the watcher restarted, also while a worker still runs
# in the old one (the holder here). The rescan runs every 30s.
lerd queue:stop </dev/null >/dev/null 2>&1
(cd "$DEMO_DIR" && exec sleep 120) &
holder=$!
cd / && cp -a "$DEMO_DIR" "$DEMO_DIR.copy" && rm -rf "$DEMO_DIR" && mv "$DEMO_DIR.copy" "$DEMO_DIR" && cd "$DEMO_DIR" || exit 1
lerd queue:start </dev/null >/dev/null 2>&1
check "the queue runs from the recreated folder" wait_for 30 unit_active "$queue_unit"
sleep 35
old_pid=$(queue_pid)
sed -i "s/^CACHE_STORE=.*/CACHE_STORE=$other/" .env
check "6.71 a .env change in a recreated site folder still restarts the queue" wait_for 60 queue_replaced
old_pid=$(queue_pid)
sed -i "s/^CACHE_STORE=.*/CACHE_STORE=$store/" .env
check "and moving it back restarts it again" wait_for 60 queue_replaced
kill "$holder" 2>/dev/null
todo "6.47 after a reboot a PHP version only a paused site uses is stopped" "needs a reboot"

check_out "6.26 [partial] queue:start's flags match its tune_command placeholders" '--tries' lerd queue:start --help
check_out "6.27 [partial] a worker with a reload variant gets its reload toggle" 'reload' bash -c "cd '$wk' && lerd horizon:reload --help"
check_out "6.40 [partial] lerd framework list prints the store's packages" 'horizon' bash -c "cd '$wk' && lerd framework list"
