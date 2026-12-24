#!/usr/bin/env bash
# Phase 5, services and database operations, on demo from phase 2.
source "$(dirname "$0")/../lib.sh"
need_demo
cd "$DEMO_DIR" || exit 1
name=$(site_name "$DEMO_DIR")
host=$(site_host "$DEMO_DIR")
url="https://$host"
[ "$(tld)" = localhost ] && url="http://$host"

api() { curl -s -X "$1" -H 'X-Lerd-CSRF: 1' "http://127.0.0.1:7073$2"; }
# mcp_call <tool> <json-args>: one tools/call over lerd's MCP stdio server.
mcp_call() {
	python3 - "$1" "$2" <<'PY'
import json, subprocess, sys
p = subprocess.Popen(["lerd", "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
def send(o):
    p.stdin.write(json.dumps(o) + "\n"); p.stdin.flush()
send({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "vm", "version": "1"}}})
p.stdout.readline()
send({"jsonrpc": "2.0", "method": "notifications/initialized"})
send({"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": sys.argv[1], "arguments": json.loads(sys.argv[2])}})
print(p.stdout.readline())
p.stdin.close(); p.terminate()
PY
}
# pty_run <seconds> <input> <cmd...>: a command on a terminal, input typed after a second.
pty_run() {
	python3 - "$@" <<'PY'
import os, pty, select, sys, time
secs, text = float(sys.argv[1]), sys.argv[2].encode().decode("unicode_escape").encode()
pid, fd = pty.fork()
if pid == 0:
    os.execvp(sys.argv[3], sys.argv[3:])
out, start, sent = b"", time.time(), False
while time.time() < start + secs:
    if not sent and time.time() > start + 1.5:
        os.write(fd, text); sent = True
    r, _, _ = select.select([fd], [], [], 0.3)
    if r:
        try: out += os.read(fd, 65536)
        except OSError: break
try: os.kill(pid, 9)
except ProcessLookupError: pass
sys.stdout.write(out.decode(errors="replace"))
PY
}
mailpit_web() { podman port lerd-mailpit 8025/tcp 2>/dev/null | grep -m1 -o '127\.0\.0\.1:[0-9]*'; }

check_out "5.1 lerd service preset lists presets and service search filters" 'mysql.*redis' bash -c 'lerd service preset | tr "\n" " "; lerd service search redis'
check "5.63 the default services are cached from the store" bash -c 'cd ~/.local/share/lerd/service-presets && ls mysql.yaml redis.yaml .defaults-cached'
check "5.2 lerd service start mysql comes up" lerd service start mysql
wait_for 60 podman exec lerd-mysql mysql -h127.0.0.1 -uroot -plerd -e 'SELECT 1'
check_out "5.3 and with the binary log off" '^0$' bash -c "podman exec lerd-mysql mysql -h127.0.0.1 -uroot -plerd -N -e 'SELECT @@log_bin' 2>/dev/null"
# A fresh Laravel defaults to SQLite, which lerd rightly leaves alone; switch
# the project to MySQL the way a user would before checking the wiring.
sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mysql/' .env
check_out "5.4 lerd env wires DB_* from the preset" '^DB_HOST=(lerd-mysql|127\.0\.0\.1)' bash -c 'lerd env >/dev/null 2>&1; grep ^DB_HOST= .env'
db=$(grep '^DB_DATABASE=' .env | cut -d= -f2)
dbs="podman exec lerd-mysql mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null"
check_out "5.5 lerd db:create creates the database" "^$db\$" bash -c "lerd db:create '$db' >/dev/null 2>&1; $dbs"
# A fresh Laravel's phpunit.xml runs the tests on in-memory SQLite, so no twin.
check_not "5.5 and no _testing twin while the tests run on SQLite" "^${db}_testing\$" bash -c "$dbs"
cp phpunit.xml /tmp/lerd-vm-phpunit.xml
sed -i '/DB_CONNECTION\|DB_DATABASE/d' phpunit.xml
check_out "5.5 tests that use the database get the _testing twin" '^vmtwin_testing$' bash -c "lerd db:create vmtwin >/dev/null 2>&1; $dbs"
podman exec lerd-mysql mysql -h127.0.0.1 -uroot -plerd -e 'DROP DATABASE IF EXISTS vmtwin; DROP DATABASE IF EXISTS vmtwin_testing' >/dev/null 2>&1
mv /tmp/lerd-vm-phpunit.xml phpunit.xml
check "5.6 migrations run against the service" lerd artisan migrate --force
mkdir -p routes && grep -q vm-dbcheck routes/web.php || echo "Route::get('/vm-dbcheck', fn () => DB::table('migrations')->count());" >>routes/web.php
check_out "5.7 a route that hits the database answers 200" '^200 [1-9]' bash -c "curl -sk -w '%{http_code} ' -o /tmp/lerd-vm-db '$url/vm-dbcheck'; cat /tmp/lerd-vm-db"

check "lerd service start redis" lerd service start redis
check_out "5.8 redis wiring lands and the cache driver works" '^vm-ok$' bash -c "lerd env >/dev/null 2>&1; sed -i 's/^CACHE_STORE=.*/CACHE_STORE=redis/' .env; lerd artisan tinker --execute='Cache::put(\"vm\", \"vm-ok\"); echo Cache::get(\"vm\");' | tail -1"
check "lerd service start mailpit" lerd service start mailpit
expect_200 5.9 "http://$(mailpit_web)"

# Take mailpit's web port while it is down: it has to move, not restart-loop.
old_web=$(mailpit_web | cut -d: -f2)
lerd service stop mailpit </dev/null >/dev/null 2>&1
python3 -m http.server "$old_web" --bind 127.0.0.1 >/dev/null 2>&1 &
squatter=$!
sleep 1
lerd service start mailpit </dev/null >/dev/null 2>&1
new_web=$(mailpit_web | cut -d: -f2)
kill "$squatter" 2>/dev/null
# An active unit is not yet a listening Mailpit; the checks below wait for it.
wait_for 30 curl -sf "http://127.0.0.1:$new_web/api/v1/info"
check_out "5.10 mailpit moved off the taken port and runs" "moved=yes active=active" bash -c "echo moved=$([ -n "$new_web" ] && echo yes) active=\$(systemctl --user is-active lerd-mailpit)"
# The dashboard reaches Mailpit through its own proxy, not by port.
expect_200 5.10 "http://127.0.0.1:7073/_svc/mailpit/"
# Through nginx with the browser's Origin, the way the embedded dashboard calls
# it: Mailpit refuses an Origin that is not the Host it receives.
dash_mailpit() {
	curl -s -o /dev/null -w '%{http_code}' --max-time 3 --resolve lerd.localhost:80:127.0.0.1 -H 'Origin: http://lerd.localhost' "$@"
}
check_out "5.48 mailpit embedded on lerd.localhost answers its API and opens its websocket" '^api=200 ws=101 cors=0$' bash -c "
	$(declare -f dash_mailpit)
	since=\$(date +%s)
	api=\$(dash_mailpit http://lerd.localhost/_svc/mailpit/api/v1/info)
	ws=\$(dash_mailpit -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' http://lerd.localhost/_svc/mailpit/api/events)
	echo api=\$api ws=\$ws cors=\$(podman logs --since \$since lerd-mailpit 2>&1 | grep -c '\[cors\]')"
# A service on its own domain passes the upgrade too, so a WebSocket server is reachable there.
lerd service domain mailpit vmmail </dev/null >/dev/null 2>&1
check_out "5.58 mailpit on its own domain opens its websocket" '^101$' curl -sk -o /dev/null -w '%{http_code}' --max-time 3 -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "https://vmmail.$(tld)/api/events"
lerd service domain mailpit --remove </dev/null >/dev/null 2>&1

check_out "lerd service preset spamassassin" "Installed preset|already" lerd service preset spamassassin
check "lerd service start spamassassin" lerd service start spamassassin
check_out "spamassassin is wired into mailpit" 'SPAMASSASSIN' bash -c "podman inspect lerd-mailpit --format '{{range .Config.Env}}{{println .}}{{end}}'"
# Starting spamassassin restarts mailpit to wire it in, and its SMTP port opens a
# moment after the unit is active, so the mail waits for it and is polled for.
wait_for 30 bash -c "curl -sf http://\$(podman port lerd-mailpit 8025/tcp | grep -m1 -o '127\.0\.0\.1:[0-9]*')/api/v1/info"
# A subject of this run's own, so a mail an earlier run left is never found instead.
sa_subject=vm-sa-$(date +%s)
lerd artisan tinker --execute="Mail::raw('vm spam check', fn (\$m) => \$m->to('vm@example.test')->subject('$sa_subject'));" </dev/null >/dev/null 2>&1
sa_msg() { python3 -c 'import json,sys; print(json.load(sys.stdin)["messages"][0]["ID"])' 2>/dev/null <<<"$(curl -s "http://$(mailpit_web)/api/v1/search?query=subject:$sa_subject&limit=1")"; }
wait_for 15 sa_msg
msg=$(sa_msg)
check_out "5.11 a caught message shows a SpamAssassin score, and removing it unwires mailpit" '"Score".*unwired' bash -c "curl -s 'http://$(mailpit_web)/api/v1/message/$msg/sa-check'; lerd service remove spamassassin >/dev/null 2>&1; podman inspect lerd-mailpit --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -q SPAMASSASSIN || echo unwired"

lerd dump on </dev/null >/dev/null 2>&1
# Removing spamassassin just restarted mailpit, so this mail waits for it too.
wait_for 30 bash -c "curl -sf http://\$(podman port lerd-mailpit 8025/tcp | grep -m1 -o '127\.0\.0\.1:[0-9]*')/api/v1/info"
view_subject=vm-view-$(date +%s)
lerd artisan tinker --execute="Mail::send('welcome', [], fn (\$m) => \$m->to('vm@example.test')->subject('$view_subject'));" </dev/null >/dev/null 2>&1
view_msg() { python3 -c 'import json,sys; print(json.load(sys.stdin)["messages"][0]["ID"])' 2>/dev/null <<<"$(curl -s "http://$(mailpit_web)/api/v1/search?query=subject:$view_subject&limit=1")"; }
wait_for 15 view_msg
msg=$(view_msg)
check_out "5.12 a Laravel mail carries X-Lerd-View naming its Blade view" 'X-Lerd-View.*welcome' bash -c "curl -s 'http://$(mailpit_web)/api/v1/message/$msg/headers' | tr -d '\n'"
lerd dump off </dev/null >/dev/null 2>&1
# The guest has no dashboard open, so only lerd-ui itself can have kept the mail.
in_bell() { api GET /api/notifications | python3 -c 'import json,sys; print(" ".join(("read" if e["read"] else "unread")+":"+e["notification"].get("title","") for e in json.load(sys.stdin)))'; }
wait_for 15 bash -c "$(declare -f api in_bell); in_bell | grep -q '$view_subject'"
systemctl --user restart lerd-ui
wait_for 30 curl -sf http://127.0.0.1:7073/api/notifications
check_out "5.50 a mail caught with no dashboard open waits in the bell, unread, across a lerd-ui restart" "unread:New email: $view_subject" in_bell

check_out "5.13 lerd service list shows status, version and the Update column" 'Version.*Status.*Update' lerd service list
check "lerd service port mysql 3397" lerd service port mysql 3397
check_out "5.14 [partial] the published port moves and .env follows" '^DB_PORT=3397|DB_HOST=lerd-mysql' bash -c 'grep -E "^DB_(PORT|HOST)=" .env'
# A port move reruns env only for loopback sites; a service domain reruns it for every site on mysql.
sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mariadb/' .env
check "lerd service domain mysql vmdriver" lerd service domain mysql vmdriver
check "lerd service domain mysql --remove" lerd service domain mysql --remove
check_out "5.52 the env runs behind a service domain keep the site's mariadb driver" '^DB_CONNECTION=mariadb$' grep '^DB_CONNECTION=' .env
sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mysql/' .env
expect_200 "$url/vm-dbcheck"

# An external server on 3306 shares lerd mysql's container port, so a site whose
# PHP runs on the host keeps 3306 rather than taking mysql's published 3397.
ext=$PROJECTS/vmextdb
# lerd's own mysql shim runs inside lerd's MySQL container, where a server bound
# to the host's loopback is out of reach, so only a native client counts.
ext_client() {
	local p
	p=$(tr ':' '\n' <<<"$PATH" | grep -vx "$HOME/.local/share/lerd/bin" | paste -sd:)
	PATH=$p command -v mariadb || PATH=$p command -v mysql
}
ext_client >/dev/null || {
	if have apt-get; then sudo -n apt-get install -y -qq mariadb-client
	elif have dnf; then sudo -n dnf install -y -q mariadb
	elif have pacman; then sudo -n pacman -S --noconfirm --needed mariadb-clients; fi
} >/dev/null 2>&1
if ! ext_client >/dev/null; then
	skip "5.51 db:use keeps an external server's port" "no MariaDB or MySQL client on this guest"
elif hub_limited; then
	skip "5.51 db:use keeps an external server's port" "Docker Hub is rate-limiting this network (HTTP 429)"
else
	podman run -d --replace --name vmextdb -p 127.0.0.1:3306:3306 -e MARIADB_ROOT_PASSWORD=vmext docker.io/library/mariadb:11 >/dev/null 2>&1
	# Over TCP: a first boot answers on the socket from a temporary server with
	# networking off, then restarts, and a connection then gets reset.
	check "the external server answers on 3306" wait_for 120 podman exec vmextdb mariadb -h127.0.0.1 -P3306 -uroot -pvmext -e 'SELECT 1'
	mkdir -p "$ext"
	printf '#!/usr/bin/env php\n' >"$ext/artisan"
	echo '{"require":{"laravel/framework":"^13.0"}}' >"$ext/composer.json"
	printf 'APP_KEY=base64:dm1leHRkYnZtZXh0ZGJ2bWV4dGRidm1leHRkYnZtZXg=\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3397\nDB_DATABASE=vmextdb\nDB_USERNAME=root\nDB_PASSWORD=lerd\n' >"$ext/.env"
	printf 'proxy:\n  command: python3 -m http.server 43620\n  port: 43620\n' >"$ext/.lerd.yaml"
	check "a Laravel project links as a host-proxy site" bash -c "cd '$ext' && lerd link --yes"
	# A site on that server before lerd knows it: the run says what it leaves behind.
	exd=$PROJECTS/vmextdb-fpm
	mkdir -p "$exd"
	cp "$ext/artisan" "$ext/composer.json" "$exd/"
	printf 'APP_KEY=base64:dm1leHRkYnZtZXh0ZGJ2bWV4dGRidm1leHRkYnZtZXg=\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3306\nDB_DATABASE=vmextkeep\nDB_USERNAME=root\nDB_PASSWORD=vmext\n' >"$exd/.env"
	check "a Laravel project on its own database server links" bash -c "cd '$exd' && lerd link --yes"
	check_out "5.62 lerd env says the data stays on the server it leaves" 'Nothing was copied' bash -c "cd '$exd' && lerd env 2>&1"
	(cd "$exd" && lerd env:restore) >/dev/null 2>&1
	check "lerd service external adds the server on 3306" bash -c "printf vmext | lerd service external vmextdb --engine mariadb --host 127.0.0.1 --port 3306 --user root --password-stdin --tools '$(dirname "$(ext_client)")'"
	check_out "5.51 db:use onto an external server on 3306 keeps that port on a host-proxy site" '^DB_HOST=127\.0\.0\.1 DB_PORT=3306$' bash -c "cd '$ext' && lerd db:use vmextdb >/dev/null 2>&1; echo \$(grep -E '^DB_(HOST|PORT)=' .env)"
	# The same server for a site whose PHP runs in a container:
	# db:use logs in from there before it changes anything.
	podman run -d --replace --name vmextdb -p 3306:3306 -e MARIADB_ROOT_PASSWORD=vmext docker.io/library/mariadb:11 >/dev/null 2>&1
	check "the external server answers beyond 127.0.0.1" wait_for 120 podman exec vmextdb mariadb -h127.0.0.1 -P3306 -uroot -pvmext -e 'SELECT 1'
	cp "$exd/.env" "$HOME/rc/.env"
	podman exec vmextdb mariadb -uroot -pvmext -e "ALTER USER 'root'@'%' IDENTIFIED BY 'moved'" >/dev/null 2>&1
	check_out "5.61 db:use refuses a login the server turns away" 'Access denied' bash -c "cd '$exd' && ! lerd db:use vmextdb 2>&1"
	check "5.61 and leaves the env as it was" cmp "$exd/.env" "$HOME/rc/.env"
	podman exec vmextdb mariadb -uroot -pvmext -e "ALTER USER 'root'@'%' IDENTIFIED BY 'vmext'" >/dev/null 2>&1
	check_out "5.62 the site goes back to its own database there" '^DB_DATABASE=vmextkeep$' bash -c "cd '$exd' && lerd db:use vmextdb >/dev/null 2>&1; grep -E '^DB_DATABASE=' .env"
	rm -f "$HOME/rc/.env"
	(cd "$exd" && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmextdb-fpm"
	(cd "$ext" && lerd unlink) </dev/null >/dev/null 2>&1
	lerd service remove vmextdb </dev/null >/dev/null 2>&1
	podman rm -f vmextdb >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmextdb"
fi

# A redis server lerd does not run: added after a PING, then picked by a site.
if hub_limited; then
	skip "5.54 service use points a site at an external redis server" "Docker Hub is rate-limiting this network (HTTP 429)"
else
	exr=$PROJECTS/vmextredis
	podman run -d --replace --name vmextredis -p 127.0.0.1:6390:6379 docker.io/library/redis:7-alpine redis-server --requirepass vmext >/dev/null 2>&1
	check "the external redis answers on 6390" wait_for 60 podman exec vmextredis redis-cli -a vmext ping
	mkdir -p "$exr"
	printf '#!/usr/bin/env php
' >"$exr/artisan"
	echo '{"require":{"laravel/framework":"^13.0"}}' >"$exr/composer.json"
	printf 'APP_KEY=base64:dm1leHRkYnZtZXh0ZGJ2bWV4dGRidm1leHRkYnZtZXg=\nDB_CONNECTION=sqlite\nREDIS_HOST=127.0.0.1\nREDIS_PORT=6379\nCACHE_STORE=redis\n' >"$exr/.env"
	printf 'proxy:\n  command: python3 -m http.server 43621\n  port: 43621\n' >"$exr/.lerd.yaml"
	check "a Laravel project links as a host-proxy site" bash -c "cd '$exr' && lerd link --yes"
	check "5.54 lerd service external refuses a wrong redis password" bash -c "! printf typo | lerd service external vmextredis --engine redis --port 6390 --password-stdin"
	check "5.54 lerd service external adds the redis server after a PING" bash -c "printf vmext | lerd service external vmextredis --engine redis --port 6390 --password-stdin"
	check_out "5.54 service use points a site at an external redis server" '^REDIS_HOST=127\.0\.0\.1 REDIS_PASSWORD=vmext REDIS_PORT=6390$' bash -c "cd '$exr' && lerd service use vmextredis >/dev/null 2>&1; echo \$(grep -E '^REDIS_(HOST|PORT|PASSWORD)=' .env | sort)"
	check_out "5.55 the MCP service tool has no external action" 'unknown action' mcp_call service '{"action":"external","name":"vmextmcp","engine":"redis","port":"6390"}'
	check "5.55 lerd service external adds a second name for the redis server" bash -c "printf vmext | lerd service external vmextmcp --engine redis --port 6390 --password-stdin"
	check_out "5.55 the MCP service tool points the site at it" 'now uses vmextmcp' mcp_call service "{\"action\":\"use\",\"name\":\"vmextmcp\",\"path\":\"$exr\"}"
	# The same server, on 127.0.0.1 only, is out of reach for PHP in a container.
	exc=$PROJECTS/vmextredis-fpm
	mkdir -p "$exc"
	cp "$exr/artisan" "$exr/composer.json" "$exr/.env" "$exc/"
	printf 'services:\n  - redis\n' >"$exc/.lerd.yaml"
	check "a Laravel project links with its PHP in a container" bash -c "cd '$exc' && lerd link --yes"
	cp "$exc/.env" "$exc/.lerd.yaml" "$HOME/rc/"
	check_out "5.60 service use refuses a server that only listens on 127.0.0.1" 'set bind to 0\.0\.0\.0' bash -c "cd '$exc' && ! lerd service use vmextredis"
	check "5.60 and leaves the project as it was" bash -c "cmp '$exc/.env' ~/rc/.env && cmp '$exc/.lerd.yaml' ~/rc/.lerd.yaml"
	rm -f "$HOME/rc/.env" "$HOME/rc/.lerd.yaml"
	podman run -d --replace --name vmextredis -p 6390:6379 docker.io/library/redis:7-alpine redis-server --requirepass vmext >/dev/null 2>&1
	check "the external redis answers again" wait_for 60 podman exec vmextredis redis-cli -a vmext ping
	check_out "5.60 and takes it once it listens on 0.0.0.0" 'now uses vmextredis' bash -c "cd '$exc' && lerd service use vmextredis"
	(cd "$exc" && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmextredis-fpm"
	(cd "$exr" && lerd unlink) </dev/null >/dev/null 2>&1
	lerd service remove vmextmcp </dev/null >/dev/null 2>&1
	lerd service remove vmextredis </dev/null >/dev/null 2>&1
	podman rm -f vmextredis >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmextredis"
fi

# The loopback rewrite moves lerd-<service> hosts, never a domain that only contains lerd-.
lp=$PROJECTS/vm-lerd-app
mkdir -p "$lp"
printf '#!/usr/bin/env php\n' >"$lp/artisan"
echo '{"require":{"laravel/framework":"^13.0"}}' >"$lp/composer.json"
printf 'APP_KEY=base64:dm1leHRkYnZtZXh0ZGJ2bWV4dGRidm1leHRkYnZtZXg=\nAPP_URL=http://localhost\nDB_CONNECTION=sqlite\n' >"$lp/.env"
printf 'proxy:\n  command: python3 -m http.server 43622\n  port: 43622\n' >"$lp/.lerd.yaml"
check "a project named vm-lerd-app links as a host-proxy site" bash -c "cd '$lp' && lerd link --yes"
lhost=$(site_host "$lp")
check "5.57 lerd env keeps lerd- inside a host-proxy site's own domain" bash -c "cd '$lp' && lerd env --yes </dev/null >/dev/null 2>&1; grep -Eq '^APP_URL=https?://$lhost\$' .env"
(cd "$lp" && lerd unlink) </dev/null >/dev/null 2>&1
rm -rf "${PROJECTS:?}/vm-lerd-app"
lerd service port mysql 3306 </dev/null >/dev/null 2>&1
check_out "5.15 lerd service expose publishes an extra port" '33061' bash -c 'lerd service expose mysql 33061:3306 >/dev/null 2>&1; podman port lerd-mysql'
lerd service expose mysql 33061:3306 --remove </dev/null >/dev/null 2>&1
pins=$HOME/.local/share/lerd/pinned-services.yaml
check_out "5.16 lerd service pin persists across a restart, and unpin" 'pinned.*unpinned' bash -c "lerd service pin redis >/dev/null; lerd stop >/dev/null 2>&1; lerd start >/dev/null 2>&1; grep -q redis '$pins' && echo pinned; lerd service unpin redis >/dev/null; grep -q redis '$pins' 2>/dev/null || echo unpinned"
update_out=$(lerd service update mysql </dev/null 2>&1)
echo "$update_out"
expect_200 5.17 "$url/vm-dbcheck"
if grep -qiE 'up to date|already|no update|nothing to update' <<<"$update_out"; then
	todo "5.18 lerd service rollback mysql swaps back" "no newer mysql image today, so update changed nothing to roll back"
else
	check "lerd service rollback mysql" lerd service rollback mysql
	expect_200 5.18 "$url/vm-dbcheck"
fi
out=$(lerd service migrate mysql 9.7 </dev/null 2>&1)
echo "$out"
check_out "5.19 service migrate keeps the dump and the old data dir under backups" 'dump=.*olddata=' bash -c 'echo dump=$(ls ~/.local/share/lerd/backups/mysql-*.sql 2>/dev/null | tail -1) olddata=$(ls -d ~/.local/share/lerd/backups/mysql* ~/.local/share/lerd/data/mysql.pre-migrate-* 2>/dev/null | grep -v "\.sql$" | tail -1)'
expect_200 "$url/vm-dbcheck"
ver_before=$(podman inspect lerd-redis --format '{{.ImageName}}')
check_out "5.20 [partial] lerd service reinstall redis comes back at the same version" "^$ver_before\$" bash -c "lerd service reinstall redis >/dev/null 2>&1; podman inspect lerd-redis --format '{{.ImageName}}'"

check "lerd service remove mailpit" lerd service remove mailpit
check_not "5.21 a removed service stays removed through start, install and link" 'lerd-mailpit' bash -c 'lerd start >/dev/null 2>&1; lerd install >/dev/null 2>&1; lerd link >/dev/null 2>&1; podman ps --format "{{.Names}}"'
# An orphan is a running service container whose definition is gone.
lerd service add --name vmghost --image docker.io/library/nginx:alpine </dev/null >/dev/null 2>&1
lerd service start vmghost </dev/null >/dev/null 2>&1
wait_for 30 bash -c 'podman ps --format "{{.Names}}" | grep -qx lerd-vmghost'
rm -f "$HOME/.config/lerd/services/vmghost.yaml"
# The stats endpoint samples on an interval, so wait for a sample taken after the
# definition was removed, not merely one that lists the container.
wait_for 60 bash -c "curl -s http://127.0.0.1:7073/api/stats | grep -q '\"lerd-vmghost\"[^}]*\"orphaned\":true'"
check_out "5.46 an orphaned service container shows and its trash action removes it" 'orphan=true.*gone' bash -c "curl -s http://127.0.0.1:7073/api/stats | grep -q '\"lerd-vmghost\"[^}]*\"orphaned\":true' && echo orphan=true; curl -s -X POST -H 'X-Lerd-CSRF: 1' http://127.0.0.1:7073/api/services/vmghost/remove >/dev/null; test -e ~/.config/containers/systemd/lerd-vmghost.container || echo gone"
lerd service start mailpit </dev/null >/dev/null 2>&1

cp .env /tmp/lerd-vm-env
check_out "a plus on an env-only service records it without rewiring" '"ok": ?true' api POST "/api/sites/$host/service:declare?name=redis"
check_out "5.22 the Overview X takes redis off the site, back to the example values" '"ok": ?true.*REDIS_HOST=127' bash -c "curl -s -X POST -H 'X-Lerd-CSRF: 1' 'http://127.0.0.1:7073/api/sites/$host/service:remove?name=redis'; grep ^REDIS_HOST= .env"
expect_200 "$url"
cp /tmp/lerd-vm-env .env
expect_200 "$url"

lerd service start rustfs </dev/null >/dev/null 2>&1
expect_200 "5.23 [partial]" "http://127.0.0.1:7073/rustfs/console/"
skip "the console is already logged in on the bucket clicked" "a browser session, phase 10's browser pass"
todo "5.47 RustFS's console loads straight after the service starts" "no check yet"

lerd service start postgres </dev/null >/dev/null 2>&1
lerd service preset phpmyadmin </dev/null >/dev/null 2>&1
# Installed the way the dashboard does: /api/services is a snapshot that a
# preset installed from the CLI, which starts no unit, does not refresh.
curl -s -N -X POST -H 'X-Lerd-CSRF: 1' http://127.0.0.1:7073/api/services/presets/adminer >/dev/null
check_out "5.24 [partial] postgres opens Adminer and MySQL the higher admin_rank" '"postgres"[^]]*adminer|adminer[^]]*postgres' bash -c "curl -s http://127.0.0.1:7073/api/services | tr -d ' \n'"
skip "5.25 pgAdmin over plain http keeps its session" "a browser session, phase 10's browser pass"
if getenforce 2>/dev/null | grep -q Enforcing; then
	# A host with its own mysqldump (Bazzite ships MariaDB's) gets no shim until
	# asked, so ask, and call the shim by path so the host's never answers.
	shim=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/bin/mysqldump
	[ -x "$shim" ] || lerd shims add mysqldump </dev/null >/dev/null 2>&1
	check "5.26 mysqldump --result-file through the shim writes the file under SELinux" bash -c "rm -f ~/lerd-vm-dump.sql; '$shim' --result-file ~/lerd-vm-dump.sql '$db' && test -s ~/lerd-vm-dump.sql"
else
	skip "5.26 mysqldump under SELinux" "Fedora or Silverblue only; SELinux is not enforcing here"
fi

check_not "5.27 lerd service remove mailpit stops and removes it cleanly" 'lerd-mailpit' bash -c 'lerd service remove mailpit >/dev/null 2>&1; podman ps -a --format "{{.Names}}"'
# Keep a named service-wide snapshot to restore after the purge below.
lerd db:snapshot vm-before-purge -s mysql -A </dev/null >/dev/null 2>&1
check_out "5.28 service remove --purge renames the data dir aside" 'mysql\.pre-remove-' bash -c 'lerd service remove mysql --purge >/dev/null 2>&1; ls ~/.local/share/lerd/data/'
check_out "5.29 site:doctor names the missing database" 'mysql' bash -c 'lerd site:doctor 2>&1 | grep -A2 "✗ Database"'
lerd service start mysql </dev/null >/dev/null 2>&1
check "restore the snapshot taken before the purge" lerd db:restore vm-before-purge -s mysql -A --force
lerd env </dev/null >/dev/null 2>&1
expect_200 5.30 "$url/vm-dbcheck"

lerd service domain rustfs rustfs </dev/null >/dev/null 2>&1
# The site has to use RustFS before lerd env wires its domain in.
python3 - <<'PY'
import yaml
cfg = yaml.safe_load(open(".lerd.yaml")) or {}
svcs = cfg.get("services") or []
if "rustfs" not in [x if isinstance(x, str) else x.get("name") for x in svcs]:
    svcs.append("rustfs")
cfg["services"] = svcs
yaml.safe_dump(cfg, open(".lerd.yaml", "w"), sort_keys=False)
PY
lerd env </dev/null >/dev/null 2>&1
check_out "5.31 the service answers a browser preflight on its own domain" '^access-control-allow-origin: https?://' bash -c "curl -sk -o /dev/null -D - -X OPTIONS -H 'Origin: https://$(site_host "$DEMO_DIR")' -H 'Access-Control-Request-Method: GET' https://rustfs.$(tld)/"
check_out "and lerd env writes that domain into the site" 'rustfs\.' grep -E '^AWS_(ENDPOINT|URL)=' .env
check_not "5.32 [partial] site:doctor calls the site wired" '✗ Service Wiring' lerd site:doctor

check "lerd db:export" lerd db:export -o /tmp/lerd-vm-dump.sql
check "5.33 lerd db:import round trips" lerd db:import /tmp/lerd-vm-dump.sql
rm -f /tmp/lerd-vm-dump.sql
lerd artisan migrate --force </dev/null >/dev/null 2>&1
lerd db:snapshot before-change </dev/null >/dev/null 2>&1
check_out "5.35 Settings > Snapshots lists it with the engine it lives on" 'before-change-[0-9-]*","created":"[^"]*","service":"[a-z0-9-]+"' api GET /api/snapshots
lerd artisan tinker --execute='DB::table("migrations")->delete();' </dev/null >/dev/null 2>&1
check_out "5.34 snapshot, change, restore, list and rm" 'restored=[1-9].*listed.*removed' bash -c 'lerd db:restore before-change --force >/dev/null 2>&1; echo restored=$(lerd artisan tinker --execute="echo DB::table(\"migrations\")->count();" | tail -1); lerd db:snapshots | grep -q before-change && echo listed; lerd db:snapshot:rm before-change >/dev/null 2>&1; lerd db:snapshots | grep -q before-change || echo removed'
lerd db:snapshot mcp-restore </dev/null >/dev/null 2>&1
lerd artisan tinker --execute='DB::table("migrations")->delete();' </dev/null >/dev/null 2>&1
mcp_call db "{\"action\":\"restore\",\"path\":\"$PWD\",\"name\":\"mcp-restore\"}" >/dev/null 2>&1
check_out "5.56 [partial] MCP restore puts the rows back" '^[1-9]' bash -c 'lerd artisan tinker --execute="echo DB::table(\"migrations\")->count();" </dev/null | tail -1'
check_out "5.56 [partial] MCP restore_status says done" 'done: restore of snapshot' mcp_call db "{\"action\":\"restore_status\",\"path\":\"$PWD\"}"
lerd db:snapshot:rm mcp-restore </dev/null >/dev/null 2>&1
check_out "5.36 [partial] db:snapshot:auto on, per site, and keep" 'enabled' bash -c "lerd db:snapshot:auto on >/dev/null 2>&1; lerd db:snapshot:auto site '$name' on >/dev/null 2>&1; lerd db:snapshot:auto status; lerd db:snapshot vm-keep >/dev/null 2>&1; lerd db:snapshot:keep vm-keep >/dev/null 2>&1 && echo kept"
db_name=$(grep -E '^DB_DATABASE=' .env | cut -d= -f2)
check_out "5.37 a database no site points at opts in by itself" '^- +vmlegacy +mysql' bash -c "lerd db:snapshot:auto database mysql vmlegacy on >/dev/null 2>&1; lerd db:snapshot:auto status"
check_out "and a site's own database is refused with the site named" "belongs to site $name" bash -c "lerd db:snapshot:auto database mysql '$db_name' on 2>&1; true"
lerd db:snapshot:auto database mysql vmlegacy off </dev/null >/dev/null 2>&1
lerd db:snapshot:auto off </dev/null >/dev/null 2>&1
shell_out=$(pty_run 8 'SELECT 42 AS vm_answer;\nexit\n' lerd db:shell)
check_out "5.38 lerd db:shell opens an interactive shell" 'vm_answer' printf '%s' "$shell_out"
if lerd service list 2>/dev/null | grep -q '^mysql-9-7'; then
	check "lerd db:move to mysql-9-7" lerd db:move --from mysql --to mysql-9-7 --site "$name" --force
	check_out "db:move repoints .env" 'lerd-mysql-9-7|3307|3308' grep -E '^DB_(HOST|PORT)=' .env
	expect_200 5.39 "$url/vm-dbcheck"
	lerd db:move --from mysql-9-7 --to mysql --site "$name" --force </dev/null >/dev/null 2>&1
else
	lerd service preset mysql --version 9.7 </dev/null >/dev/null 2>&1
	check "lerd db:move to mysql-9-7" lerd db:move --from mysql --to mysql-9-7 --site "$name" --force
	expect_200 5.39 "$url/vm-dbcheck"
	lerd db:move --from mysql-9-7 --to mysql --site "$name" --force </dev/null >/dev/null 2>&1
fi
check_out "5.40 db:extension lists and adds one" 'pg_trgm' bash -c "lerd db:extension list -s postgres -d postgres; lerd db:extension add pg_trgm -s postgres -d postgres >/dev/null 2>&1; lerd db:extension list -s postgres -d postgres | grep pg_trgm"
mkdir -p "$HOME/.local/share/lerd/data/minio/vmbucket" && echo vm >"$HOME/.local/share/lerd/data/minio/vmbucket/vm.txt"
check_out "5.41 lerd minio:migrate moves a MinIO volume onto RustFS" 'vm.txt' bash -c 'lerd minio:migrate >/dev/null 2>&1; ls ~/.local/share/lerd/data/rustfs/vmbucket/'

# A rerun finds the image from the last pass, and then there is no pull to announce.
lerd service remove memcached </dev/null >/dev/null 2>&1
podman images --format '{{.Repository}}:{{.Tag}}' | grep /memcached: | xargs -r podman rmi -f >/dev/null 2>&1
lerd service preset memcached </dev/null >/dev/null 2>&1
# The pull, and its notice, come with the first start.
out=$(lerd service start memcached </dev/null 2>&1)
echo "$out"
if hub_limited; then skip "5.42 download size named" "Docker Hub is rate-limiting this network (HTTP 429), so no size can be read"; else
	check_out "5.42 [partial] an install that pulls names the image and its size first" 'will download 1 image \(~|Nothing to download|already' printf '%s' "$out"
fi
if hub_limited; then skip "5.43 download size named" "Docker Hub is rate-limiting this network (HTTP 429), so no size can be read"; else
	check_out "5.43 the dashboard estimate names the image and size, and a stored image needs no click" '"image":"[^"]+","bytes":[1-9].*"local":true' bash -c "curl -s 'http://127.0.0.1:7073/api/image-estimate?preset=typesense'; curl -s 'http://127.0.0.1:7073/api/image-estimate?service=mysql&action=reinstall'"
fi
if hub_limited; then skip "5.44 download size named" "Docker Hub is rate-limiting this network (HTTP 429), so no size can be read"; else
	check_out "5.44 MCP answers with the image and size instead of downloading" 'image.*(MiB|MB|GiB|bytes)' mcp_call service '{"action":"preset_install","name":"typesense"}'
fi
check_not "the MCP call downloaded nothing" 'typesense' bash -c "podman images --format '{{.Repository}}'"
expect_200 "$url"
todo "5.45 a removed service a site still lists stays gone and shows Not installed" "no check yet"

lerd service stop memcached </dev/null >/dev/null 2>&1
check_not "5.49 [partial] removing a stopped service does not say it stops it" 'stopping lerd-memcached' lerd service remove memcached

# Hand the next phase a working site: the purge above left a fresh, empty
# MySQL, so recreate the schema whatever the checks above found.
lerd service start mysql </dev/null >/dev/null 2>&1
lerd db:create "$db" </dev/null >/dev/null 2>&1
check "the site's schema is back for the next phase" lerd artisan migrate --force
expect_200 "$url"
# A mistyped name is refused, not reported as done or remembered as removed.
check_out "5.53 service remove refuses a name lerd never installed" 'unknown service "msyql"' bash -c '! lerd service remove msyql'
check_out "5.53 and so does service stop" 'unknown service "msyql"' bash -c '! lerd service stop msyql'
check "5.53 neither records the name" bash -c '! grep -qx -- "- msyql" ~/.local/share/lerd/removed-services.yaml ~/.local/share/lerd/paused-services.yaml 2>/dev/null'
check_out "5.59 lerd service exec passes output and the exit code through" 'vm-exec rc=7' bash -c 'lerd service exec mysql -- sh -c "echo vm-exec; exit 7"; echo "rc=$?"'
check_out "5.59 and refuses a service lerd never installed" 'unknown service "msyql"' bash -c '! lerd service exec msyql -- true'
reclaim
