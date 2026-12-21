#!/usr/bin/env bash
# Phase 6b, sleeping services: idle-suspend of mysql and friends, waking them,
# pins, and the snapshot a sleeping database takes.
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

# Sleeping services. The plan wants a mysql site on https, which need_demo_mysql gave.
api() { curl -s -X "$1" -H 'X-Lerd-CSRF: 1' "http://127.0.0.1:7073$2"; }
# flagged <svc>: listed as sleeping, by its exact name, since \bmysql\b also
# matches mysql-9-7. asleep also wants it down: a woken service is up and
# serving a moment before its flag clears.
flagged() { lerd idle status 2>/dev/null | grep -E '^Services:' | grep -Eq "sleeping: (.*, )?$1(,|\$)"; }
asleep() { flagged "$1" && ! systemctl --user is-active --quiet "lerd-$1"; }
export -f flagged asleep
vhost=$HOME/.local/share/lerd/nginx/conf.d/$(site_host "$DEMO_DIR").conf
watcher_log() { journalctl --user -u lerd-watcher --since "$1" --no-pager -o cat 2>/dev/null; }
# cold <args...>: one request to the sleeping site, never following a redirect.
cold() { curl -sk -o /dev/null -w '%{http_code} %{time_total}' --max-time 90 "$@"; }
expect_200 "$url"
check "lerd idle on" lerd idle on
check "lerd idle timeout 1m" lerd idle timeout 1m
check "lerd idle services on" lerd idle services on
# Services go to sleep one after another, so wait for the last one.
# A custom container is a site's own (phase 8's ccapp on a used guest), not a service.
only_core() { ! podman ps --format '{{.Names}}' | grep -Ev '^lerd-(nginx|dns|php[0-9]+-fpm|custom-.*)$'; }
check "mysql goes to sleep" wait_for 240 asleep mysql
check "6.11 [partial] only nginx, dns and php-fpm keep running" wait_for 60 only_core
svc_json() { api GET /api/services | python3 -c 'import json,sys; print([s.get(sys.argv[2]) for s in json.load(sys.stdin) if s["name"]==sys.argv[1]])' "$1" "$2"; }
# The dashboard's snapshot can trail the flag file by a few seconds.
svc_asleep() { svc_json "$1" idle_suspended | grep -q True; }
wait_for 10 svc_asleep mysql
check_out "6.11 [partial] the dashboard API marks mysql idle_suspended" '\[True\]' svc_json mysql idle_suspended
check_out "6.11 [partial] the vhost is switched to the waking one" '_lerd/wake' cat "$vhost"
# On Linux everything idle-suspend frees is the host's, so none of it is the VM's.
mysql_freed() { local f; f=$(svc_json mysql idle_freed); [[ $f =~ \'bytes\':\ [1-9] ]] && [[ $f != *in_vm_bytes* ]]; }
check "6.70 [partial] the dashboard API carries what mysql held before it slept" wait_for 10 mysql_freed
r=$(cold "$url")
echo "--- cold GET: $r"
[ "${r%% *}" = 200 ] && _pass "6.12 a cold GET answers 200 with no redirect in ${r#* }s" || _fail "6.12 a cold GET answers 200 with no redirect" "got $r"

wait_for 240 asleep mysql
r=$(cold -X POST -d a=1 "$url")
echo "--- cold POST: $r"
case ${r%% *} in 200 | 405 | 419) _pass "6.13 a cold POST reaches the app (${r%% *})" ;; *) _fail "6.13 a cold POST reaches the app" "got $r" ;; esac

# An unregistered subdomain only the vhost's wildcard serves. --resolve keeps the
# check off the guest's DNS, which on a .localhost install has no such name.
wait_for 240 asleep mysql
sub=tenant.$(site_host "$DEMO_DIR")
# The waking page is a 200 too, so the body has to be the app's.
r=$(curl -sk -w '\n%{http_code}' --max-time 90 --resolve "$sub:443:127.0.0.1" --resolve "$sub:80:127.0.0.1" "$scheme://$sub")
if [ "${r##*$'\n'}" = 200 ] && ! grep -q '<title>Waking up' <<<"$r"; then
	_pass "6.12 a cold GET on an unregistered subdomain answers the app's page"
else
	_fail "6.12 a cold GET on an unregistered subdomain answers the app's page" "got ${r##*$'\n'}, title $(grep -o '<title>[^<]*' <<<"$r" | head -1)"
fi
check "6.12 and wakes mysql" unit_active lerd-mysql

# 6.14 races the stop: the request goes out the moment mysql is listed asleep.
lerd artisan migrate:status </dev/null >/dev/null 2>&1
for _ in $(seq 1500); do flagged mysql && break; sleep 0.2; done
since=$(date '+%F %T')
r=$(cold "$url")
echo "--- request during the stop: $r"
[ "${r%% *}" = 200 ] && _pass "6.14 a request while mysql is stopping answers 200" || _fail "6.14 a request while mysql is stopping answers 200" "got $r"
check_out "6.14 the watcher woke mysql straight away" 'resumed services:.*mysql' watcher_log "$since"

wait_for 240 asleep mysql
check "lerd stop" lerd stop
check "lerd start" lerd start
check "6.15 services stay asleep across lerd stop && start" asleep mysql
expect_200 "6.15" "$url"

wait_for 240 asleep mysql
lerd install </dev/null >/dev/null 2>&1
check_out "6.16 lerd install keeps the waking vhost" '_lerd/wake' cat "$vhost"
expect_200 "6.16" "$url"

wait_for 240 asleep mysql
check "6.17 the framework console wakes its database" lerd artisan migrate:status
r=$(cold "$url")
[ "${r%% *}" = 200 ] && _pass "6.17 the next page load is warm (${r#* }s)" || _fail "6.17 the next page load is warm" "got $r"

# adminer administers mysql, so opening it has to wake both.
lerd service preset adminer </dev/null >/dev/null 2>&1
lerd service start adminer </dev/null >/dev/null 2>&1
dash() { curl -sL -H 'Accept: text/html' --max-time 90 "http://127.0.0.1:7073/_svc/adminer/"; }
dash_up() { dash | grep -qi 'adminer' && ! dash | grep -q '<title>Waking up'; }
check "adminer and mysql go to sleep" wait_for 300 bash -c "asleep adminer && asleep mysql"
check_out "6.18 [partial] a sleeping dashboard answers the waking page first" '<title>Waking up' dash
check "6.18 [partial] then the dashboard itself" wait_for 90 dash_up
check "6.18 [partial] adminer wakes its databases with it" unit_active lerd-mysql

# Typesense Dashboard runs on its own port, so lerd wakes it and hands the frame
# on. Its login is tried once, so typesense has to be serving by then.
lerd service preset typesense </dev/null >/dev/null 2>&1
lerd service preset typesense-dashboard </dev/null >/dev/null 2>&1
lerd service start typesense-dashboard </dev/null >/dev/null 2>&1
hand_on() { curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -H 'Accept: text/html' --max-time 90 "http://127.0.0.1:7073/_svc/typesense-dashboard/"; }
handed_on() { [ "$(hand_on | cut -d' ' -f1)" = 302 ]; }
typesense_serves() { [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-TYPESENSE-API-KEY: lerd' http://127.0.0.1:8108/collections)" = 200 ]; }
check "typesense and its dashboard go to sleep" wait_for 300 bash -c "asleep typesense && asleep typesense-dashboard"
check_out "6.68 [partial] a sleeping dashboard on its own port answers the waking page" '^200 ' hand_on
check "6.68 [partial] then sends the frame on to its port" wait_for 90 handed_on
check "6.68 [partial] typesense serves by the time the frame is sent on" typesense_serves

# The dashboard overlay's heartbeat is a keepalive every few seconds.
wait_for 240 asleep mysql
api POST "/api/dashboard/keepalive?name=mysql" >/dev/null
check "a keepalive wakes mysql" wait_for 60 unit_active lerd-mysql
end=$((SECONDS + 100))
while [ $SECONDS -lt $end ]; do
	api POST "/api/dashboard/keepalive?name=mysql" >/dev/null
	sleep 10
done
check "6.19 an open dashboard keeps mysql awake past the timeout" bash -c '! flagged mysql'
check "6.19 mysql sleeps once the dashboard closes" wait_for 240 asleep mysql

api POST "/api/dashboard/keepalive?name=mysql" >/dev/null
wait_for 60 bash -c "! flagged mysql"
db_count() { api GET /api/databases | python3 -c 'import json,sys; print([len(e.get("databases") or []) for e in json.load(sys.stdin) if e["service"]=="mysql"])'; }
check_out "6.20 [partial] a sleeping engine's databases list once it wakes" '\[[1-9]' db_count

wait_for 240 asleep mysql
check "lerd service pin mysql" lerd service pin mysql
lerd artisan migrate:status </dev/null >/dev/null 2>&1
sleep 150
check "6.22 [partial] a pinned service stays awake past the timeout" unit_active lerd-mysql
check "lerd service unpin mysql" lerd service unpin mysql

check "mysql sleeps after the unpin" wait_for 240 asleep mysql
check "lerd service stop mysql" lerd service stop mysql
curl -sk -o /dev/null --max-time 30 "$url"
sleep 5
check "6.23 a sleeping service stopped by hand stays stopped" bash -c '! systemctl --user is-active --quiet lerd-mysql'
lerd service start mysql </dev/null >/dev/null 2>&1

# A pin from the CLI reaches the dashboard's services list at once, rather than
# when its cached copy runs out minutes later. The first read fills that cache.
# A bad response or a missing service fails either way, never passing as unpinned.
kept_awake_is() { api GET /api/services | python3 -c 'import json,sys; s=next(s for s in json.load(sys.stdin) if s["name"]==sys.argv[1]); sys.exit(0 if (sys.argv[2] in (s.get("kept_awake_by") or [])) == (sys.argv[3]=="yes") else 1)' "$1" "$2" "$3"; }
api GET /api/services >/dev/null
check "lerd idle pin" lerd idle pin "$name"
check "6.48 the services list names the pinned site keeping mysql awake" wait_for 10 kept_awake_is mysql "$name" yes
check "lerd idle unpin" lerd idle unpin "$name"
check "6.48 and drops it once unpinned" wait_for 10 kept_awake_is mysql "$name" no

# lerd env's record of what it wired must not outlive the env on a container
# site: with MAIL_HOST commented out, a pin no longer keeps mailpit awake.
# Phase 5 removes mailpit (5.26), so it is put back first.
lerd service start mailpit </dev/null >/dev/null 2>&1
wired_record() { awk -v n="$1" '$0 ~ "- name: "n"$" {f=1; next} f && /- name: / {f=0} f' "$HOME/.local/share/lerd/sites.yaml"; }
check_out "the site's wired record lists mailpit" 'mailpit$' wired_record "$name"
cp .env .env.vm-bak
sed -i 's/^MAIL_HOST=/#MAIL_HOST=/' .env
api GET /api/services >/dev/null
check "lerd idle pin" lerd idle pin "$name"
check "6.24 a stale wired record does not keep mailpit awake" wait_for 10 kept_awake_is mailpit "$name" no
site_services() { api GET /api/sites | python3 -c 'import json,sys; print([s.get("services") for s in json.load(sys.stdin) if s["name"]==sys.argv[1]])' "$1"; }
overview_drops() { ! site_services "$1" | grep -q "'$2'"; }
export -f site_services overview_drops api
# The sites snapshot catches up a moment after the env change, as the list above.
check "6.24 and the Overview drops mailpit" wait_for 10 overview_drops "$name" mailpit
check "lerd idle unpin" lerd idle unpin "$name"
mv .env.vm-bak .env
touch .env

wait_for 240 asleep mysql
check "lerd idle services off" lerd idle services off
check "6.25 idle services off wakes mysql" wait_for 60 unit_active lerd-mysql
check "6.25 the real vhost is back" wait_for 30 bash -c "! grep -q _lerd/wake '$vhost'"
expect_200 "6.25" "$url"

# 6.21 last: it turns snapshots on and restarts the watcher.
# The empty listing is two lines too, so count the snapshot rows.
snap_count() { lerd db snapshots </dev/null 2>/dev/null | grep -c '^auto-'; }
export -f snap_count
check "lerd idle services on" lerd idle services on
lerd artisan tinker --execute='DB::table("migrations")->insert(["migration" => "vm_snap_'"$RANDOM"'", "batch" => 99]);' </dev/null >/dev/null 2>&1
check "mysql sleeps after the change" wait_for 240 asleep mysql
# The rest of that tick's services may still be going down. A watcher restart
# midway finds one flagged but up, wakes it as stale, and mysql with it.
check "the services sleeping with it are down too" wait_for 120 only_core
check "lerd db snapshot:auto on, covering every site" lerd db snapshot:auto on --every 1m --selection opt-out
before=$(snap_count)
since=$(date '+%F %T')
systemctl --user restart lerd-watcher
wait_for 120 bash -c "[ \$(snap_count) -gt $before ]"
check "6.21 a sleeping database with changes gets its snapshot" bash -c "[ \$(snap_count) -gt $before ]"
check "6.21 mysql goes back to sleep after the dump" wait_for 60 bash -c "! systemctl --user is-active --quiet lerd-mysql"
watcher_log "$since"
before=$(snap_count)
systemctl --user restart lerd-watcher
sleep 30
check "6.21 a second pass with nothing changed takes no snapshot" bash -c "[ \$(snap_count) -eq $before ]"
check "lerd db snapshot:auto off" lerd db snapshot:auto off
lerd idle services off </dev/null >/dev/null 2>&1
check "lerd idle off" lerd idle off
