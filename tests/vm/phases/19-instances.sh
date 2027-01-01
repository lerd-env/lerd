#!/usr/bin/env bash
# Phase 19, instances: one checkout served as the app itself, the main, and as
# more sites beside it, each with its own domain, values, database and workers.
source "$(dirname "$0")/../lib.sh"
need_demo_mysql
cd "$DEMO_DIR" || exit 1
# Instances need the FPM runtime, and phase 10 can leave the demo on FrankenPHP.
lerd runtime fpm </dev/null >/dev/null 2>&1
site=$(site_name "$DEMO_DIR")
host=$(site_host "$DEMO_DIR")
scheme=https
[ "$(tld)" = localhost ] && scheme=http
tag=$(date +%s | tail -c 5)
dbc=$(db_container "$DEMO_DIR")
mysql_q() { podman exec "$dbc" mysql -h127.0.0.1 -uroot -plerd -N -e "$1" 2>/dev/null; }
cp .lerd.yaml /tmp/lerd-vm-lerd.yaml 2>/dev/null || : >/tmp/lerd-vm-lerd.yaml
# A page that prints what an instance's request sees.
printf '<?php echo getenv("LERD_INSTANCE"), "|", getenv("VM_REGION"), "|", getenv("DB_DATABASE"), "|", getenv("LERD_BRANCH");\n' >public/vm-instance.php
seen() { curl -k -s --max-time 30 "$scheme://$1/vm-instance.php"; }
printf '<?php echo getenv("REDIS_PREFIX"), "|", getenv("CACHE_PREFIX");\n' >public/vm-prefix.php

check "19.1 lerd instance add writes the instance into .lerd.yaml" bash -c "lerd instance add eu --env VM_REGION=eu </dev/null && lerd instance add us --env VM_REGION=us </dev/null && grep -q '^instances:' .lerd.yaml"
check_out "19.1 [partial] lerd instance list names both" "eu.*us|us.*eu" bash -c 'lerd instance list | tr "\n" " "'
expect_200 19.2 "$scheme://eu.$host/"
expect_200 "19.2 [partial]" "$scheme://us.$host/"
check_out "19.3 each instance's request carries its own instance, values and database" "^eu\|eu\|${site//./_}_eu\|" seen "eu.$host"
check_out "19.3 [partial] the other instance sees its own" "^us\|us\|${site//./_}_us\|" seen "us.$host"
check_out "19.4 each instance has its own Redis and cache prefix" "^$site@eu[-_]database[-_]\|$site@eu[-_]cache" curl -k -s --max-time 30 "$scheme://eu.$host/vm-prefix.php"
check_out "19.4 [partial] the other instance's prefix is its own" "^$site@us[-_]database[-_]\|$site@us[-_]cache" curl -k -s --max-time 30 "$scheme://us.$host/vm-prefix.php"
check_out "19.5 the bare domain still serves the app, as the main and no instance" "^\|\|\|$" seen "$host"
check "19.6 each instance's database exists" bash -c "mysql_q() { podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e \"\$1\" 2>/dev/null; }; mysql_q 'SHOW DATABASES' | grep -qx '${site//./_}_eu' && mysql_q 'SHOW DATABASES' | grep -qx '${site//./_}_us'"
check_out "19.6 [partial] an instance naming another's database is refused" "instances eu and zz name the same database ${site//./_}_eu.*yaml-unchanged" bash -c "lerd instance add zz --database '${site//./_}_eu' </dev/null 2>&1; grep -q '^  zz:' .lerd.yaml || echo yaml-unchanged"
if [ "$scheme" = https ]; then
	check_out "19.7 the site's certificate covers a domain under an instance" "DNS:\*\.eu\.$host" bash -c "echo | openssl s_client -connect 127.0.0.1:443 -servername 'x.eu.$host' 2>/dev/null | openssl x509 -noout -ext subjectAltName"
else
	skip "19.7 the site's certificate covers a domain under an instance" "the guest serves .localhost over http"
fi

check_out "19.8 the console without -i runs as the main" "^main:$" bash -c "lerd artisan tinker --execute 'echo \"main:\".getenv(\"LERD_INSTANCE\");' </dev/null 2>/dev/null | tail -1"
check "19.9 lerd artisan -i eu migrate reaches the eu database" bash -c "lerd artisan -i eu migrate --force </dev/null >/dev/null 2>&1 && podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e \"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='${site//./_}_eu' AND table_name='migrations'\" 2>/dev/null | grep -qx 1"
check_out "19.10 the framework's test command takes no instance" "test" bash -c 'lerd artisan -i eu test </dev/null 2>&1 | head -5'
# omarchy skips .bashrc over ssh, so the php shim is named by its folder.
shims=$HOME/.local/share/lerd/bin
check_out "19.34 php runs as the instance LERD_INSTANCE names" "^eu$" bash -c "LERD_INSTANCE=eu $shims/php -r 'echo getenv(\"LERD_INSTANCE\");' </dev/null 2>/dev/null | tail -1"
check_out "19.35 the doctor checks the picked instance" '"checks":' curl -s "http://127.0.0.1:7073/api/sites/$host/doctor?instance=eu"
check_out "19.35 [partial] and refuses one the site lacks" '"error":.*zz' curl -s "http://127.0.0.1:7073/api/sites/$host/doctor?instance=zz"

check_out "19.41 [partial] an exported LERD_INSTANCE does not stop PHP outside a site" "^PHP " env LERD_INSTANCE=eu bash -c "cd ~ && $shims/php -v </dev/null 2>&1"
check_out "19.41 lerd site:doctor -i checks the instance" "\"checks\":" bash -c 'lerd site:doctor -i eu --json </dev/null 2>/dev/null'
check_out "19.41 [partial] and refuses one the site lacks" 'no instance "zz"' bash -c 'lerd site:doctor -i zz </dev/null 2>&1'

check "lerd worker start queue" bash -c 'lerd worker start queue </dev/null >/dev/null 2>&1'
check "19.11 lerd worker start queue starts the main's queue and leaves the instances' stopped" bash -c "systemctl --user is-active -q 'lerd-queue-$site' && ! systemctl --user is-active -q 'lerd-queue-$site-eu' && ! systemctl --user is-active -q 'lerd-queue-$site-us'"
check "19.11 [partial] -i starts each instance's own copy" bash -c "lerd worker start queue -i eu </dev/null >/dev/null 2>&1 && lerd worker start queue -i us </dev/null >/dev/null 2>&1 && systemctl --user is-active -q 'lerd-queue-$site-eu' && systemctl --user is-active -q 'lerd-queue-$site-us'"
# Starting them rewrote the overrides, which restarts the queues once, so the
# two left running get the time to come back.
stop_one_queue() {
	lerd worker stop queue -i eu </dev/null >/dev/null 2>&1 || return 1
	wait_for 30 bash -c "systemctl --user is-active -q 'lerd-queue-$site-us' && systemctl --user is-active -q 'lerd-queue-$site'" || return 1
	! systemctl --user is-active -q "lerd-queue-$site-eu"
}
check "19.12 stopping one instance's queue leaves the other and the main's running" stop_one_queue
# A start of the whole site leaves the copy an instance started itself running.
start_keeps_own_copy() {
	lerd worker start queue -i eu </dev/null >/dev/null 2>&1 || return 1
	lerd worker start queue </dev/null >/dev/null 2>&1 || return 1
	wait_for 30 systemctl --user is-active -q "lerd-queue-$site-eu"
}
check "19.12 [partial] a start of the whole site keeps the copy eu started itself" start_keeps_own_copy
# lerd-ui samples once a minute, so the history has the eu queue within two.
check "19.51 [partial] the stats and their history name an instance's worker by its instance" wait_for 150 bash -c "for u in /api/stats /api/stats/history?range=15m; do curl -s \"http://127.0.0.1:7073\$u\" | python3 -c '
import json,sys
d=json.load(sys.stdin)
rows=d.get(\"containers\") or d.get(\"series\") or []
sys.exit(0 if any(r[\"name\"]==\"lerd-queue-$site-eu\" and r.get(\"instance\")==\"eu\" for r in rows) else 1)' || exit 1; done"
check "19.13 lerd worker stop queue stops the main's queue and every instance's copy" bash -c "lerd worker stop queue </dev/null >/dev/null 2>&1 && ! systemctl --user is-active -q 'lerd-queue-$site-us' && ! systemctl --user is-active -q 'lerd-queue-$site'"

# The add migrates the new database and starts no worker: a new instance's
# workers wait to be started, though the main runs its queue.
add_migrates_starts_none() {
	lerd instance add ap >/tmp/lerd-vm-add.log 2>&1 || return 1
	mysql_q "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='${site//./_}_ap' AND table_name='migrations'" | grep -qx 1 || return 1
	! systemctl --user is-active -q "lerd-queue-$site-ap"
}
lerd worker start queue </dev/null >/dev/null 2>&1
check "19.14 lerd instance add migrates the new instance's database and starts no worker" add_migrates_starts_none
lerd instance remove ap </dev/null >/dev/null 2>&1
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_ap\`"

# clone-main copies the main's rows, so the copy's migrations table matches the main's.
add_clones_main() {
	lerd instance add cm --db clone-main >/tmp/lerd-vm-add.log 2>&1 || return 1
	local main copy
	main=$(mysql_q "SELECT COUNT(*) FROM \`${site//./_}\`.migrations")
	copy=$(mysql_q "SELECT COUNT(*) FROM \`${site//./_}_cm\`.migrations")
	[ -n "$main" ] && [ "$main" -gt 0 ] && [ "$main" = "$copy" ]
}
check "19.36 lerd instance add --db clone-main copies the main's database" add_clones_main
lan_port_of() { lerd lan:share -i "$1" </dev/null 2>&1 | grep -Eo 'http://[0-9.]+:[0-9]+' | head -1 | grep -Eo '[0-9]+$'; }
eu_port=$(lan_port_of eu)
cm_port=$(lan_port_of cm)
check_out "19.37 lerd lan:share -i eu serves eu on a port of its own" "^eu\|eu\|" curl -s --max-time 30 "http://127.0.0.1:$eu_port/vm-instance.php"
lerd instance remove cm </dev/null >/dev/null 2>&1
check "19.37 [partial] removing an instance closes its port and leaves eu's open" bash -c "[ -n '$cm_port' ] && [ '$cm_port' != '$eu_port' ] && ! curl -s --max-time 5 -o /dev/null 'http://127.0.0.1:$cm_port/' && curl -s --max-time 30 -o /dev/null 'http://127.0.0.1:$eu_port/'"
lerd lan:unshare -i eu </dev/null >/dev/null 2>&1
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_cm\`"

# A plugin is told which instance its tab is on, and the lerd commands it runs follow.
lerd plugin remove vminst </dev/null >/dev/null 2>&1
lerd plugin new vminst </dev/null >/dev/null 2>&1
cat >"$HOME/.local/share/lerd/plugins/vminst/bin/greet" <<'SH'
#!/bin/sh
echo 'SELECT DATABASE();' | "$LERD_BIN" db:shell 2>/dev/null | tail -1
SH
plugin_db() { curl -s --max-time 60 "http://127.0.0.1:7073/api/plugins/vminst/greet?site=$site&instance=$1"; }
check_out "19.38 a plugin called for eu reaches eu's database" "^${site//./_}_eu$" plugin_db eu
check_out "19.38 [partial] and one called for no instance the app's own" "^${site//./_}$" plugin_db ""
check_out "19.38 [partial] an instance the site does not declare is refused" 'no instance "zz"' plugin_db zz
lerd plugin remove vminst </dev/null >/dev/null 2>&1
check_out "19.39 lerd shell -i eu runs what is typed in it as eu" "as:eu" pty_answers '❯=echo as:$LERD_INSTANCE' 'as:[a-z]*\r=exit' -- lerd shell -i eu

# George's bug: two instances on one Redis took each other's jobs. Each job
# leaves a file named for the instance whose worker ran it.
jobs_stay_home() {
	# Both queues up, so a dead qa worker cannot pass for qb's jobs staying home.
	# The add rewrote .lerd.yaml, which restarts the queues once, five seconds apart.
	wait_for 30 bash -c "systemctl --user is-active -q 'lerd-queue-$site-qa' && systemctl --user is-active -q 'lerd-queue-$site-qb'" || return 1
	rm -f storage/logs/vm-ran-*
	lerd artisan -i qb tinker --execute 'foreach (range(1, 6) as $n) { App\Jobs\VmMark::dispatch($n); }' >/dev/null 2>&1 || return 1
	for _ in $(seq 30); do
		[ "$(ls storage/logs | grep -c '^vm-ran-')" -ge 6 ] && break
		sleep 1
	done
	sleep 2
	[ "$(ls storage/logs | grep -c '^vm-ran-qb-')" = 6 ] && [ "$(ls storage/logs | grep -c '^vm-ran-qa-')" = 0 ]
}
lerd service start redis </dev/null >/dev/null 2>&1
mkdir -p app/Jobs
cat >app/Jobs/VmMark.php <<'PHP'
<?php

namespace App\Jobs;

use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class VmMark implements ShouldQueue
{
    use Queueable;

    public function __construct(public int $n) {}

    public function handle(): void
    {
        touch(storage_path('logs/vm-ran-'.getenv('LERD_INSTANCE').'-'.getenv('LERD_BRANCH').'-'.$this->n));
    }
}
PHP
cp app/Jobs/VmMark.php /tmp/lerd-vm-VmMark.php
for i in qa qb; do lerd instance add "$i" --env QUEUE_CONNECTION=redis --env REDIS_HOST=lerd-redis </dev/null >/dev/null 2>&1; lerd worker start queue -i "$i" </dev/null >/dev/null 2>&1; done
check "19.15 jobs dispatched from one instance on Redis all run on its own worker" jobs_stay_home
lerd worker stop queue </dev/null >/dev/null 2>&1
for i in qa qb; do lerd instance remove "$i" </dev/null >/dev/null 2>&1; done
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_qa\`; DROP DATABASE IF EXISTS \`${site//./_}_qb\`"
rm -f app/Jobs/VmMark.php storage/logs/vm-ran-*
rmdir app/Jobs 2>/dev/null

check_out "19.16 the dashboard lists the instances" '"instances":\[\{"name":"eu"' curl -s http://127.0.0.1:7073/api/sites
check_out "19.16 [partial] MCP site list reports them" 'instances' mcp_call site '{"action":"list"}'
mcp_instance() {
	mcp_call site "{\"action\":\"instance_add\",\"site\":\"$site\",\"name\":\"mc\"}" >/dev/null
	lerd instance list | grep -q '^  mc ' || return 1
	mcp_call site "{\"action\":\"instance_remove\",\"site\":\"$site\",\"name\":\"mc\"}" >/dev/null
	! lerd instance list | grep -q '^  mc '
}
check "19.42 MCP adds and removes an instance as lerd instance does" mcp_instance
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_mc\`"
ui="curl -s -X POST -H X-Lerd-CSRF:1 http://127.0.0.1:7073/api/sites/$host"
# The start saves its choice in .lerd.local.yaml, which restarts the queue once, five seconds apart.
starts_eu_alone() {
	$ui/'worker:queue:start?instance=eu' | grep -q '"ok":true' || return 1
	sleep 3
	wait_for 15 systemctl --user is-active -q "lerd-queue-$site-eu" || return 1
	! systemctl --user is-active -q "lerd-queue-$site-us" && ! systemctl --user is-active -q "lerd-queue-$site"
}
check "19.17 the dashboard starts one instance's queue and leaves the other's stopped" starts_eu_alone
check "19.17 [partial] eu's start is kept in its worker_overrides, so lerd start runs eu's queue and not us's" bash -c "grep -q 'queue: true' .lerd.local.yaml && lerd start </dev/null >/dev/null 2>&1 && sleep 3 && systemctl --user is-active -q 'lerd-queue-$site-eu' && ! systemctl --user is-active -q 'lerd-queue-$site-us'"
$ui/'worker:queue:stop?instance=eu' >/dev/null
check "19.18 Manage Domains adds and removes an instance as lerd instance does" bash -c "$ui/'instance:add?name=dash' | grep -q '\"ok\":true' && lerd instance list | grep -q '^  dash ' && $ui/'instance:remove?name=dash' | grep -q '\"ok\":true' && ! lerd instance list | grep -q '^  dash '"
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_dash\`"

# Each instance's values name its URL. Declining the TLD rewrite keeps the
# sites on .test, so only the toggle's own HTTPS drop and restore rewrite them.
envdir="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/lerd/env"
dns_round_trip() {
	pty_answers 'Rewrite domains.*\?=n' 'desktop app.*\?=n' 'MCP.*\?=n' 'already have .* installed.*\?=*n' -- lerd dns:disable >/dev/null 2>&1 || return 1
	grep -Eq "^APP_URL=\"?http://eu\.$host\"?$" "$envdir/$site@eu.env" || return 1
	lerd dns:enable </dev/null >/dev/null 2>&1 || return 1
	grep -Eq "^APP_URL=\"?https://eu\.$host\"?$" "$envdir/$site@eu.env" &&
		grep -Eq "^APP_URL=\"?https://us\.$host\"?$" "$envdir/$site@us.env"
}
if [ "$scheme" = https ]; then
	check "19.19 a DNS off and on round trip rewrites each instance's APP_URL" dns_round_trip
else
	skip "19.19 a DNS off and on round trip rewrites each instance's APP_URL" "a .localhost install has no lerd DNS to turn off"
fi

git rev-parse --git-dir >/dev/null 2>&1 || { git init -q && git add -A && git -c user.email=t@t -c user.name=t commit -qm init; }
git add -A >/dev/null 2>&1 && git -c user.email=t@t -c user.name=t commit -qm "vm instances" >/dev/null 2>&1
b=vmi$tag
check "a worktree of an app with instances" lerd worktree add -b "$b"
lerd worktree wait "$DEMO_DIR/$(basename "$DEMO_DIR")-$b" --timeout 10m </dev/null >/dev/null 2>&1
expect_200 19.20 "$scheme://$b.eu.$host/"
check_out "19.20 [partial] it runs as the instance, on the worktree" "^eu\|eu\|.*\|$b$" seen "$b.eu.$host"
wt="$DEMO_DIR/$(basename "$DEMO_DIR")-$b"
slug=$(basename "$wt" | tr . -)
# feat.eu.<host> is not under the worktree's own feat.<host>, so Vite has to be
# told of it. Vite answers once it has booted.
vite_serves() { wait_for 60 bash -c "[ \"\$(curl -ks --max-time 10 -o /dev/null -w '%{http_code}' '$scheme://$1/@lerd-vite/@vite/client')\" = 200 ]"; }
(cd "$wt" && lerd worker start vite) </dev/null >/dev/null 2>&1
check "19.40 [partial] a worktree's Vite serves its assets to <branch>.eu" vite_serves "$b.eu.$host"
(cd "$wt" && lerd worker stop vite) </dev/null >/dev/null 2>&1
lerd worker start vite </dev/null >/dev/null 2>&1
lerd instance add vo --domain "vm-own-$tag" </dev/null >/dev/null 2>&1
check "19.40 a running Vite serves its assets to an instance added on a domain of its own" vite_serves "vm-own-$tag.$(tld)"
lerd worker stop vite </dev/null >/dev/null 2>&1
lerd instance remove vo </dev/null >/dev/null 2>&1
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_vo\`"
check_out "19.21 an instance whose database is the worktree's copy of eu's is refused" "would be both" bash -c "cd '$wt' && lerd db:isolate </dev/null >/dev/null 2>&1 && cd '$DEMO_DIR' && lerd instance add 'eu-$b' </dev/null 2>&1"
# gethostbyname hands back the name itself when nothing resolves it.
container_resolves() {
	local h ip
	for h in "eu.$host" "$b.$host" "$b.eu.$host"; do
		ip=$(lerd php -r "echo gethostbyname('$h');" </dev/null 2>/dev/null)
		[ -n "$ip" ] && [ "$ip" != "$h" ] || { echo "$h does not resolve"; return 1; }
	done
}
check "19.34 PHP in the container resolves an instance's, a worktree's and a worktree instance's domain" container_resolves

# The worktree runs the queue as itself and once per instance. Jobs dispatched
# by a request to <branch>.eu run there, as eu on that branch.
wt_queue_per_instance() {
	# 19.21's db:isolate left the worktree's copies empty, so a dispatch would fail.
	for i in eu us; do (cd "$wt" && lerd artisan -i "$i" migrate --force </dev/null >/dev/null 2>&1) || return 1; done
	(cd "$wt" && lerd worker start queue </dev/null >/dev/null 2>&1) || return 1
	systemctl --user is-active -q "lerd-queue-$site-eu-$slug" && systemctl --user is-active -q "lerd-queue-$site-us-$slug" || return 1
	systemctl --user is-active -q "lerd-queue-$site-$slug" || return 1
	mkdir -p "$wt/app/Jobs" && cp /tmp/lerd-vm-VmMark.php "$wt/app/Jobs/VmMark.php"
	cat >"$wt/public/vm-dispatch.php" <<'PHP'
<?php
require __DIR__.'/../vendor/autoload.php';
$app = require __DIR__.'/../bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();
App\Jobs\VmMark::dispatch((int) $_GET['n']);
echo 'queued ', (int) $_GET['n'];
PHP
	rm -f "$wt"/storage/logs/vm-ran-*
	# A whole line, so an error page that quotes the source line never passes.
	for n in 1 2 3; do curl -k -s --max-time 30 "$scheme://$b.eu.$host/vm-dispatch.php?n=$n" | grep -qx "queued $n" || return 1; done
	for _ in $(seq 30); do
		[ "$(ls "$wt/storage/logs" | grep -c "^vm-ran-eu-$b-")" -ge 3 ] && return 0
		sleep 1
	done
	return 1
}
check "19.22 a worktree runs the queue as itself and once per instance, and runs a job dispatched from <branch>.eu there" wt_queue_per_instance
rm -f "$wt/public/vm-dispatch.php"

# A copy the worktree missed, dropped and gone from the registry, is made again
# on the watcher's next pass over the app's files.
reg="${XDG_DATA_HOME:-$HOME/.local/share}/lerd/worktree-dbs.yaml"
copy_filled() {
	copy="${site//./_}_eu_$b"
	mysql_q "SHOW DATABASES" | grep -qx "$copy" || return 1
	mysql_q "DROP DATABASE \`$copy\`"
	sed -i "/^[[:space:]]*- $copy\$/d" "$reg"
	! grep -q "$copy" "$reg" || return 1
	cat .lerd.yaml >/tmp/lerd-vm-same.yaml && cp /tmp/lerd-vm-same.yaml .lerd.yaml
	wait_for 60 bash -c "podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null | grep -qx '$copy' && grep -q '$copy' '$reg'"
}
check "19.23 an isolated worktree gets back a missed copy of an instance's database on the watcher's next pass" copy_filled

# A failed add warns and keeps the instance served. The migration fails while
# vm-fail exists, so once it is gone, lerd setup migrates the instance.
touch vm-fail
cat >database/migrations/2099_01_01_000000_vm_fail.php <<'PHP'
<?php

use Illuminate\Database\Migrations\Migration;

return new class extends Migration
{
    public function up(): void
    {
        if (getenv('LERD_INSTANCE') === 'zz' && file_exists(base_path('vm-fail'))) {
            throw new RuntimeException('vm: failing the add');
        }
    }
};
PHP
failed_add() {
	lerd instance add zz >/tmp/lerd-vm-add.log 2>&1 || return 1
	grep -q 'setup failed' /tmp/lerd-vm-add.log && grep -q "rerun 'lerd setup'" /tmp/lerd-vm-add.log
}
check "19.24 a lerd instance add whose migration fails warns and keeps the instance" failed_add
check_out "19.24 [partial] it is served as zz" "^zz\|" seen "zz.$host"
rm -f vm-fail
lerd setup --all </dev/null >/dev/null 2>&1
check "19.24 [partial] lerd setup then migrates it" bash -c "podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SELECT migration FROM \`${site//./_}_zz\`.migrations' 2>/dev/null | grep -q vm_fail"
rm -f database/migrations/2099_01_01_000000_vm_fail.php
lerd instance remove zz </dev/null >/dev/null 2>&1
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_zz\`"

(cd "$wt" && lerd db:share </dev/null >/dev/null 2>&1)
lerd worktree remove --force "$wt" </dev/null >/dev/null 2>&1
check "19.25 lerd worktree remove stops the worktree's instance units and removes them" bash -c "! systemctl --user is-active -q 'lerd-queue-$site-eu-$slug' && [ -z \"\$(systemctl --user list-unit-files 'lerd-queue-$site-*-$slug.service' --no-legend)\" ]"
git branch -q -D "$b" 2>/dev/null

check "19.26 lerd instance remove stops serving it and keeps its database without a terminal" bash -c "lerd instance remove us </dev/null >/dev/null 2>&1 && ! ls ~/.local/share/lerd/nginx/conf.d | grep -q 'instance-us' && podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null | grep -qx '${site//./_}_us'"
lerd instance remove eu </dev/null >/dev/null 2>&1
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_eu\`; DROP DATABASE IF EXISTS \`${site//./_}_us\`"
cp /tmp/lerd-vm-lerd.yaml .lerd.yaml && rm -f /tmp/lerd-vm-lerd.yaml /tmp/lerd-vm-same.yaml /tmp/lerd-vm-VmMark.php public/vm-instance.php public/vm-prefix.php
lerd link </dev/null >/dev/null 2>&1
# The native PHP runtime keeps an instance's values in lerd's run directory and
# loads them for requests, the console and workers, and still refuses env_provider.
# A job leaves a file named for the instance and values its worker ran with.
native_worker_runs_as_eu() {
	rm -f storage/logs/vm-ran-*
	lerd artisan -i eu tinker --execute 'App\Jobs\VmMark::dispatch(1);' >/dev/null 2>&1 || return 1
	for _ in $(seq 30); do
		[ -e storage/logs/vm-ran-eu-1 ] && break
		sleep 1
	done
	[ -e storage/logs/vm-ran-eu-1 ] && [ "$(cat storage/logs/vm-ran-eu-1)" = eu ]
}
if [ "$(uname)" = Darwin ] && lerd php:runtime 2>/dev/null | grep -q 'runtime: native'; then
	printf '<?php echo getenv("LERD_INSTANCE"), "|", getenv("VM_REGION"), "|", getenv("DB_DATABASE"), "|", getenv("LERD_BRANCH");\n' >public/vm-instance.php
	mkdir -p app/Jobs
	cat >app/Jobs/VmMark.php <<'PHP'
<?php

namespace App\Jobs;

use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class VmMark implements ShouldQueue
{
    use Queueable;

    public function __construct(public int $n) {}

    public function handle(): void
    {
        file_put_contents(storage_path('logs/vm-ran-'.getenv('LERD_INSTANCE').'-'.$this->n), getenv('VM_REGION'));
    }
}
PHP
	lerd instance add eu --env VM_REGION=eu --env QUEUE_CONNECTION=database </dev/null >/dev/null 2>&1
	check "19.27 on native PHP an instance's values are a file only you can read" bash -c "[ \"\$(stat -f %Lp ~/.local/share/lerd/run/env/'$site@eu.env')\" = 600 ]"
	check_out "19.27 [partial] and a request on its domain runs as it" "^eu\|eu\|${site//./_}_eu\|" seen "eu.$host"
	check_out "19.28 on native PHP the console without -i runs as the main" "^main:$" bash -c "lerd artisan tinker --execute 'echo \"main:\".getenv(\"LERD_INSTANCE\");' </dev/null 2>/dev/null | tail -1"
	check_out "19.28 [partial] and runs as the instance with -i" "^eu$" bash -c "lerd artisan -i eu tinker --execute 'echo getenv(\"VM_REGION\");' </dev/null 2>/dev/null | tail -1"
	lerd worker start queue -i eu </dev/null >/dev/null 2>&1
	check "19.29 on native PHP a job dispatched as an instance runs on its worker, as it" native_worker_runs_as_eu
	lerd worker stop queue </dev/null >/dev/null 2>&1
	rm -f app/Jobs/VmMark.php storage/logs/vm-ran-* public/vm-instance.php
	rmdir app/Jobs 2>/dev/null
	cp .lerd.yaml /tmp/lerd-vm-native.yaml
	printf 'env_provider: echo VM_SECRET=1\n' >>.lerd.yaml
	check_out "19.30 on native PHP an env_provider is still refused" "env_provider is not supported on the native PHP runtime" bash -c 'lerd env --yes </dev/null 2>&1'
	cp /tmp/lerd-vm-native.yaml .lerd.yaml && rm -f /tmp/lerd-vm-native.yaml
	lerd instance remove eu </dev/null >/dev/null 2>&1
	mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_eu\`"
	lerd link </dev/null >/dev/null 2>&1
else
	for c in "19.27 native instance values" "19.28 native console runs as the main" "19.29 native instance worker" "19.30 native env_provider refused"; do
		skip "$c" "the native PHP runtime is macOS only"
	done
fi
# The guest calls lerd-ui at its own LAN address, so the request is not from
# loopback: without full access the host-action gate refuses before any auth.
lan_ip=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i <= NF; i++) if ($i == "src") print $(i + 1)}')
remote_instance() {
	local before
	before=$(md5sum .lerd.yaml)
	curl -s --max-time 30 -X POST -H 'X-Lerd-CSRF: 1' "http://$lan_ip:7073/api/sites/$host/instance:$1?name=$2"
	[ "$(md5sum .lerd.yaml)" = "$before" ] && echo "lerd.yaml unchanged"
}
if [ -n "$lan_ip" ]; then
	lerd remote-control full-access off </dev/null >/dev/null 2>&1
	check_out "19.31 a remote session without full access cannot add an instance" 'only available from the lerd host.*lerd\.yaml unchanged' remote_instance add vmremote
	check_out "19.31 [partial] nor remove one" 'only available from the lerd host.*lerd\.yaml unchanged' remote_instance remove eu
else
	skip "19.31 a remote session without full access cannot add an instance" "the guest has no LAN address"
fi
expect_200 19.32 "$scheme://$host/"

# A worktree and an instance on one name. The watcher is what serves a worktree
# and applies a changed .lerd.yaml, so each step waits for the page to answer.
cl="cl$tag"
cwt="$DEMO_DIR/$(basename "$DEMO_DIR")-$cl"
on_worktree() { wait_for 60 bash -c "curl -k -s --max-time 10 '$scheme://$1/vm-instance.php' | grep -Eq '^\|.*\|$cl\$'"; }
on_instance() { wait_for 60 bash -c "curl -k -s --max-time 10 '$scheme://$1/vm-instance.php' | grep -Eq '^$cl\|.*\|\$'"; }
wt_url_is() { wait_for 60 grep -Eq "^APP_URL=\"?$scheme://$1\"?\$" "$cwt/.env"; }
printf '<?php echo getenv("LERD_INSTANCE"), "|", getenv("DB_DATABASE"), "|", getenv("LERD_BRANCH");\n' >public/vm-instance.php
git add -A >/dev/null 2>&1 && git -c user.email=t@t -c user.name=t commit -qm "vm clash" >/dev/null 2>&1
lerd instance add "$cl" </dev/null >/dev/null 2>&1
check_out "19.43 [partial] a worktree on an instance's name says where it answers" "$cl-wt\.$host" lerd worktree add -b "$cl"
lerd worktree wait "$cwt" --timeout 10m </dev/null >/dev/null 2>&1
check "19.43 a worktree on an instance's name answers on <branch>-wt" on_worktree "$cl-wt.$host"
check "19.43 [partial] the instance keeps its own address" on_instance "$cl.$host"
check_out "19.43 [partial] the dashboard lists the worktree on that address" "\"domain\":\"$cl-wt\.$host\"" curl -s http://127.0.0.1:7073/api/sites
clash_db_apart() {
	(cd "$cwt" && lerd db:isolate </dev/null >/dev/null 2>&1) || return 1
	grep -Eq "^DB_DATABASE=\"?${site//./_}_${cl}_wt\"?\$" "$cwt/.env" || return 1
	(cd "$cwt" && lerd db:share </dev/null >/dev/null 2>&1) || return 1
	mysql_q 'SHOW DATABASES' | grep -qx "${site//./_}_$cl"
}
check "19.43 [partial] its isolated database is not the instance's, which outlives it" clash_db_apart
(cd "$cwt" && lerd db:isolate </dev/null >/dev/null 2>&1)
lerd instance remove "$cl" </dev/null >/dev/null 2>&1
check "19.45 [partial] the worktree moves back once the instance is removed" on_worktree "$cl.$host"
check "19.45 [partial] with its env URL" wt_url_is "$cl.$host"
clash_db_kept() {
	(cd "$cwt" && lerd db:isolate </dev/null >/dev/null 2>&1) || return 1
	grep -Eq "^DB_DATABASE=\"?${site//./_}_${cl}_wt\"?\$" "$cwt/.env"
}
check "19.45 [partial] and isolating it again keeps the database it has" clash_db_kept
(cd "$cwt" && lerd db:share </dev/null >/dev/null 2>&1)
check_out "19.44 an instance on a name a worktree answers on is refused" "already answers on $cl\.$host" lerd instance add "$cl"
cp .lerd.yaml /tmp/lerd-vm-clash.yaml
sed -i '/^instances:/d' .lerd.yaml && printf 'instances:\n  %s: {}\n' "$cl" >>.lerd.yaml
check "19.45 [partial] a pulled instance takes the worktree's address" on_instance "$cl.$host"
check "19.45 the worktree moves to <branch>-wt" on_worktree "$cl-wt.$host"
check "19.45 [partial] with its env URL" wt_url_is "$cl-wt.$host"
lerd instance remove "$cl" </dev/null >/dev/null 2>&1
lerd worktree remove --force "$cwt" </dev/null >/dev/null 2>&1
# An edit undone before the watcher's 2 s debounce ends. It has to have recorded
# the list before it, hence the pauses.
undone_edit() {
	sleep 5
	cp .lerd.yaml /tmp/lerd-vm-undone.yaml
	lerd instance "$1" "$cl" </dev/null >/dev/null 2>&1
	cp /tmp/lerd-vm-undone.yaml .lerd.yaml && rm -f /tmp/lerd-vm-undone.yaml
	sleep 5
}
main_answers() { wait_for 30 bash -c "curl -k -s --max-time 10 '$scheme://$1/vm-instance.php' | grep -Eq '^\|.*\|\$'"; }
undone_edit add
check "19.50 [partial] an instance added and undone at once is no longer served" main_answers "$cl.$host"
lerd instance add "$cl" </dev/null >/dev/null 2>&1
undone_edit remove
check "19.50 one removed and put back at once is served again" on_instance "$cl.$host"
lerd instance remove "$cl" </dev/null >/dev/null 2>&1
cp /tmp/lerd-vm-clash.yaml .lerd.yaml && rm -f /tmp/lerd-vm-clash.yaml public/vm-instance.php
mysql_q "DROP DATABASE IF EXISTS \`${site//./_}_$cl\`"
# Skeletons, not real apps: what each framework's PHP would read is the check.
scratch_instance() { # name, files written by the caller in the current dir
	mkdir -p public && echo "<?php echo getenv('LERD_INSTANCE').'|'.getenv('DB_DATABASE').'|'.getenv('database.default.database');" >public/index.php
	lerd link --yes "$1" </dev/null >/dev/null 2>&1
	lerd instance add eu </dev/null 2>&1
}
mkdir -p "$PROJECTS/vminstsqlite" && cd "$PROJECTS/vminstsqlite" && touch artisan && printf '{"require":{"laravel/framework":"^13.0"}}' >composer.json && printf 'DB_CONNECTION=sqlite\n' >.env
scratch_instance vminstsqlite >/dev/null
check_out "19.46 an instance of a new SQLite app gets a file of its own" '^eu\|database/database_eu\.sqlite\|' sh -c "test -f database/database_eu.sqlite && curl -s --max-time 30 http://eu.vminstsqlite.$(tld)/"
lerd unlink </dev/null >/dev/null 2>&1
mkdir -p "$PROJECTS/vminstwp" && cd "$PROJECTS/vminstwp" && touch wp-login.php && printf "<?php\ndefine( 'DB_NAME', 'vminstwp' );\ndefine( 'DB_HOST', 'lerd-mysql' );\n" >wp-config.php
check_out "19.47 an app whose database is set in a PHP file is refused" 'the database is set in wp-config\.php' scratch_instance vminstwp
lerd unlink </dev/null >/dev/null 2>&1
mkdir -p "$PROJECTS/vminstci" && cd "$PROJECTS/vminstci" && touch spark && printf '{"require":{"codeigniter4/framework":"^4.0"}}' >composer.json && printf 'database.default.DBDriver=MySQLi\ndatabase.default.hostname=lerd-mysql\ndatabase.default.database=vminstci\n' >.env
scratch_instance vminstci >/dev/null
check_out "19.48 an instance reads setting names that hold dots" '^eu\|\|vminstci_eu$' curl -s --max-time 30 "http://eu.vminstci.$(tld)/"
lerd unlink </dev/null >/dev/null 2>&1
mysql_q 'DROP DATABASE IF EXISTS vminstci_eu'
mkdir -p "$PROJECTS/vminstci3/system/core" && cd "$PROJECTS/vminstci3" && printf "<?php\nconst CI_VERSION = '3.1.13';\n" >system/core/CodeIgniter.php
check_out "19.49 an app whose database lerd cannot find is added with a warning" "may use the main's database" scratch_instance vminstci3
lerd unlink </dev/null >/dev/null 2>&1
cd "$PROJECTS" && rm -rf "$PROJECTS/vminstsqlite" "$PROJECTS/vminstwp" "$PROJECTS/vminstci" "$PROJECTS/vminstci3"
