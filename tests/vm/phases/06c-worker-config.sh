#!/usr/bin/env bash
# Phase 6c, worker definitions and options: unlinked clones, Vite again,
# worker_options, packages and overlays, and who owns .lerd.yaml.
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

api() { curl -s -X "$1" -H 'X-Lerd-CSRF: 1' "http://127.0.0.1:7073$2"; }
clone=$HOME/lerd-vm-unlinked
rm -rf "$clone" && git clone -q "$DEMO_DIR" "$clone" 2>/dev/null
# A committed project carries its .lerd.yaml; this demo's is untracked.
cp "$DEMO_DIR/.lerd.yaml" "$clone/" 2>/dev/null
# The plan's case is a .lerd.yaml that names its framework.
grep -q '^framework:' "$clone/.lerd.yaml" 2>/dev/null || echo 'framework: laravel' >>"$clone/.lerd.yaml"
check_out "6.28 an unlinked clone gets its worker commands with the link hint" 'lerd link' bash -c "cd '$clone' && lerd queue:start"
rm -rf "$clone"
todo "6.29 requires_service refuses and orders after the service" "needs a store worker that declares requires_service"
todo "6.30 a dev_server worker serves through its proxy" "needs a framework whose definition declares dev_server"
todo "6.31 dev_server_port held and released" "as 6.15"
todo "6.32 two dev_server sites do not collide" "as 6.15"
check "vite starts again" lerd worker start vite
# Vite answers once it has booted; give it the seconds a user would.
wait_for 60 bash -c "[ \"\$(curl -ks -o /dev/null -w '%{http_code}' '$url/@lerd-vite/@vite/client')\" = 200 ]"
expect_200 "6.33 [partial]" "$url/@lerd-vite/@vite/client"
lerd worker stop vite </dev/null >/dev/null 2>&1
todo "6.34 a Vite+ starter kit serves /@vite/client on the site domain" "needs a vp dev starter kit scaffold"

check "lerd queue:start --tries 5" lerd queue:start --tries 5
check_out "6.35 a passed flag is written under worker_options" 'tries' bash -c "sed -n '/worker_options/,/^[a-z]/p' .lerd.yaml"
lerd queue:start --tries 3 </dev/null >/dev/null 2>&1
check_not "6.36 a value equal to the default is not stored" 'tries' bash -c "sed -n '/worker_options/,/^[a-z]/p' .lerd.yaml"
check_out "6.37 a value carrying whitespace is refused" 'whitespace|space|invalid' lerd queue:start --queue "a b"
todo "6.38 the dashboard gear offers one field per option" "dashboard; the API route for worker options is not wired into this script yet"

# A second queue worker added from the dashboard, through the same site actions it posts.
post() { curl -s -X POST -H 'X-Lerd-CSRF: 1' -H 'Content-Type: application/json' -d "$2" "http://127.0.0.1:7073/api/sites/$(site_host "$DEMO_DIR")/$1"; }
check_out "6.72 the dashboard adds a project worker" '"ok":true' post worker:add '{"name":"vmlong","label":"VM long","command":"php artisan queue:work --queue=vmlong"}'
check_out "6.72 it lands in .lerd.yaml" 'queue:work --queue=vmlong' cat .lerd.yaml
check_out "6.72 a name the site already has is refused" 'already has a worker' post worker:add '{"name":"vmlong","command":"php artisan queue:work"}'
check "lerd worker start vmlong" lerd worker start vmlong
post worker:vmlong:edit '{"command":"php artisan queue:work --queue=vmlong --timeout=600"}' >/dev/null
check_out "6.72 editing a running project worker restarts it on the new command" 'active.*timeout=600' bash -c "systemctl --user is-active lerd-vmlong-$name; systemctl --user cat lerd-vmlong-$name | grep ExecStart"
post worker:vmlong:remove >/dev/null
check_out "6.72 removing it stops it and forgets it" 'gone' bash -c "! systemctl --user is-active -q lerd-vmlong-$name && ! grep -q vmlong .lerd.yaml && echo gone"
skip "6.39 lerd workers mode" "macOS only"
skip "6.49 workers run under lerd-supervisor, not one launchd job each" "macOS only"
skip "6.50 a supervisor killed outright adopts its running workers" "macOS only"
skip "6.51 an on-failure worker stays down after a clean exit" "macOS only"
skip "6.52 an upgrade moves launchd worker plists to lerd-supervisor" "macOS only"
skip "6.53 workers wait for their services after a wake from sleep" "macOS only"
skip "6.54 a supervisor restart keeps its workers running" "macOS only"
skip "6.55 a wake leaves a hand-stopped service down" "macOS only"
skip "6.56 services run straight through podman, not launchd" "macOS only"
skip "6.57 native PHP pools run under lerd-supervisor" "macOS only"
skip "6.58 lerd-supervisor is lerd's only launchd job" "macOS only"

mkdir -p "$HOME/.config/lerd/frameworks"
cat >"$HOME/.config/lerd/frameworks/laravel.yaml" <<'YAML'
name: laravel
workers:
  vmprobe:
    label: VM probe
    command: php artisan about
YAML
check_out "6.41 an overlay that only adds a worker keeps detection and lists it" 'vmprobe' bash -c 'lerd worker list; lerd sites | grep -i laravel'
todo "6.42 package vs version file vs overlay precedence" "needs a package declaration colliding with a version file"
rm -f "$HOME/.config/lerd/frameworks/laravel.yaml"

# Two host workers and a container worker on one command in one directory, and
# a host worker wrapped in sh -c: a stop takes only what its own tag marks.
cat >"$HOME/.config/lerd/frameworks/laravel.yaml" <<'YAML'
name: laravel
workers:
  vmtwin-a:
    command: php -r 'sleep(600);'
    host: true
  vmtwin-b:
    command: php -r 'sleep(600);'
    host: true
  vmwrapped:
    command: sh -c "FOO=bar php -r 'sleep(600);'"
    host: true
  vmboxed:
    command: php -r 'sleep(600);'
YAML
# Units, not the phase's $name, which check's own local shadows in these.
twin_a=lerd-vmtwin-a-$name twin_b=lerd-vmtwin-b-$name wrapped=lerd-vmwrapped-$name boxed=lerd-vmboxed-$name
tagged() { podman ps --format '{{.Names}}' | grep -E '^lerd-php[0-9]+-fpm$' | while read -r c; do podman exec "$c" sh -c 'for f in /proc/[0-9]*/environ; do tr "\0" "\n" <"$f" 2>/dev/null | grep -qxF "LERD_WORKER=$1" && echo "$f"; done' sh "$1"; done | grep -c .; }
running() { for u; do [ "$(tagged "$u")" -gt 0 ] || return 1; done; }
gone() { for u; do [ "$(tagged "$u")" = 0 ] || return 1; done; }
# only_stopped <stopped unit> <units still running...>
only_stopped() { gone "$1" && shift && running "$@"; }
for w in vmtwin-a vmtwin-b vmwrapped vmboxed; do lerd worker start "$w" </dev/null >/dev/null 2>&1; done
check "the four workers run in the container" wait_for 60 running "$twin_a" "$twin_b" "$wrapped" "$boxed"
lerd worker stop vmtwin-a </dev/null >/dev/null 2>&1
check "6.62 stopping a worker leaves another with the same command running" only_stopped "$twin_a" "$twin_b" "$wrapped" "$boxed"
lerd worker stop vmwrapped </dev/null >/dev/null 2>&1
check "6.62 a worker wrapped in sh -c leaves nothing behind when stopped" only_stopped "$wrapped" "$twin_b" "$boxed"
lerd worker stop vmtwin-b </dev/null >/dev/null 2>&1
check "6.62 a container worker on the same command outlives every host worker's stop" running "$boxed"
lerd worker stop vmboxed </dev/null >/dev/null 2>&1
rm -f "$HOME/.config/lerd/frameworks/laravel.yaml"
skip "6.63 a wrapped worker comes back once after its exec dies and stops clean" "macOS only"
if [ "${RUN_TIER3:-}" = 1 ]; then
	gw=$(ip route | awk '/^default/ {print $3; exit}')
	dev=$(ip route | awk '/^default/ {print $5; exit}')
	sudo ip route del default
	check_out "6.43 offline, a never-fetched version falls back to a cached file" 'queue' lerd worker list
	sudo ip route add default via "$gw" dev "$dev"
else
	skip "6.43 offline fallback to a cached definition" "tier 3, set RUN_TIER3=1"
fi
check "queue back on" lerd queue:start
expect_200 "$url"
# The stats cache refreshes every 30s, so wait for a read after the queue came back.
worker_row="\"lerd-queue-$name\"[^}]*\"kind\":\"worker\",\"site\":\"$name\",\"worker\":\"queue\""
wait_for 60 bash -c "curl -s http://127.0.0.1:7073/api/stats | grep -q '$worker_row'"
check_out "6.59 the stats API tags the site's worker and lerd's own daemon" 'worker=ok.*lerd=ok' bash -c "s=\$(curl -s http://127.0.0.1:7073/api/stats); grep -q '$worker_row' <<<\"\$s\" && echo worker=ok; grep -q '\"lerd-ui\"[^}]*\"kind\":\"lerd\"' <<<\"\$s\" && echo lerd=ok"

# Toggling a worker is one developer's choice: it goes to the untracked
# .lerd.local.yaml and the committed .lerd.yaml stays the team's default.
committed=$(sha256sum .lerd.yaml 2>/dev/null)
check "lerd worker start schedule" lerd worker start schedule
check "6.60 a started worker is wanted without touching .lerd.yaml" bash -c "grep -qx '  - schedule' .lerd.yaml || grep -q 'schedule: true' .lerd.local.yaml"
check "lerd worker stop schedule" lerd worker stop schedule
check "6.60 starting and stopping workers leaves .lerd.yaml as it was" bash -c "[ \"\$(sha256sum .lerd.yaml 2>/dev/null)\" = '$committed' ]"
# Setup can start a worker before git or .lerd.yaml exist; the start must
# write the file rather than be dropped. Both are set aside to get there.
mv .lerd.yaml .lerd.yaml.vm-bak
mv .git .git.vm-bak
lerd worker stop queue </dev/null >/dev/null 2>&1
check "lerd worker start queue with no .lerd.yaml" lerd worker start queue
check_out "6.61 a worker started with no .lerd.yaml writes it with the worker listed" '^  - queue$' cat .lerd.yaml
mv .git.vm-bak .git
mv .lerd.yaml.vm-bak .lerd.yaml
lerd worker start queue </dev/null >/dev/null 2>&1
# MCP's framework worker actions take the CLI's worker path, so schedule_start
# writes the very unit lerd worker start does: a timer or a service, as the
# definition gives it, and schedule_stop takes it down.
# Where /home links to /var/home, the CLI keeps the spelling it ran from and MCP the registered one.
sched_unit() { systemctl --user cat "lerd-schedule-$name.timer" "lerd-schedule-$name.service" 2>/dev/null | sed 's#/var/home/#/home/#g'; }
sched_up() { systemctl --user is-active -q "lerd-schedule-$1.timer" || systemctl --user is-active -q "lerd-schedule-$1.service"; }
lerd worker start schedule </dev/null >/dev/null 2>&1
cli_unit=$(sched_unit)
lerd worker stop schedule </dev/null >/dev/null 2>&1
mcp_call worker "{\"action\":\"schedule_start\",\"site\":\"$name\"}" >/dev/null
check "6.64 MCP schedule_start runs the unit lerd worker start writes" bash -c "[ -n \"\$1\" ] && [ \"\$1\" = \"\$2\" ]" _ "$cli_unit" "$(sched_unit)"
check "6.64 [partial] and it is running" wait_for 30 sched_up "$name"
mcp_call worker "{\"action\":\"schedule_stop\",\"site\":\"$name\"}" >/dev/null
check "6.64 [partial] MCP schedule_stop stops it" bash -c "! systemctl --user is-active -q 'lerd-schedule-$name.timer' && ! systemctl --user is-active -q 'lerd-schedule-$name.service'"
# requires_service reads QUEUE_CONNECTION as dotenv does, so an inline comment
# after redis still holds the queue back until redis runs.
redis_was=$(podman inspect -f '{{.State.Running}}' lerd-redis 2>/dev/null)
qc=$(grep -m1 '^QUEUE_CONNECTION=' .env)
lerd worker stop queue </dev/null >/dev/null 2>&1
lerd service stop redis </dev/null >/dev/null 2>&1
sed -i 's/^QUEUE_CONNECTION=.*/QUEUE_CONNECTION=redis # was database/' .env
check_out "6.65 a queue on redis named with an inline comment waits for redis" 'needs the redis service' bash -c 'lerd worker start queue </dev/null 2>&1'
sed -i "s/^QUEUE_CONNECTION=.*/${qc:-QUEUE_CONNECTION=database}/" .env
[ "$redis_was" = true ] && lerd service start redis </dev/null >/dev/null 2>&1
lerd worker start queue </dev/null >/dev/null 2>&1
