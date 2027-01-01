#!/usr/bin/env bash
# Phase 8, site lifecycle and sharing.
source "$(dirname "$0")/../lib.sh"
need_demo_mysql
cd "$DEMO_DIR" || exit 1
# site_url <dir>: the site's URL on the scheme it is actually served on.
site_url() {
	local n tls
	n=$(site_name "$1")
	tls=$(lerd sites 2>/dev/null | awk -v n="$n" '$1 == n { print $5; exit }')
	if [ "$tls" = Yes ]; then printf 'https://%s' "$(site_host "$1")"; else printf 'http://%s' "$(site_host "$1")"; fi
}
name=$(site_name "$DEMO_DIR")
url=$(site_url "$DEMO_DIR")
scheme=${url%%://*}
lan_ip=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i <= NF; i++) if ($i == "src") print $(i + 1)}')
api=http://127.0.0.1:7073/api

# site_entry <name>: the site's registry entry as JSON, for before/after diffs.
site_entry() {
	python3 - "$1" <<'EOF'
import json, os, sys, yaml
path = os.path.expanduser("~/.local/share/lerd/sites.yaml")
for s in (yaml.safe_load(open(path)) or {}).get("sites", []):
    if s.get("name") == sys.argv[1]:
        print(json.dumps(s, sort_keys=True))
EOF
}

# nginx_with <site> <text>: runs lerd nginx edit --location with an editor
# that appends text to the override, the way a user would type it.
nginx_with() {
	local site=$1 text=$2 ed=/tmp/lerd-vm-editor.sh
	printf '#!/bin/sh\nprintf "%%s\\n" %q >> "$1"\n' "$text" >"$ed"
	chmod +x "$ed"
	EDITOR=$ed VISUAL=$ed lerd nginx edit --location "$site"
}

lerd queue:start </dev/null >/dev/null 2>&1
lerd schedule:start </dev/null >/dev/null 2>&1
at_most_one_reload() { local n; n=$(reloads_since "$1"); echo "reloads=$n"; [ "$n" -le 1 ]; }
t=$(journal_now)
check_out "8.1 [partial] lerd pause swaps in the landing page" 'paused' bash -c "lerd pause '$name' && curl -sk '$url'"
check "pause stops both workers with one daemon-reload" at_most_one_reload "$t"
expect_200 "$url"
check_not "pause stops the site's workers" '^active$' systemctl --user is-active "lerd-queue-$name"
# The page runs on the site's address, and reloads only when it may read this answer.
check_out "8.2 [partial] the landing page may read the answer to its Resume" "allow-origin: $url.*\"ok\":true" curl -s -i -X POST -H "Origin: $url" -H 'Sec-Fetch-Site: cross-site' "http://127.0.0.1:7073/api/sites/$(site_host "$DEMO_DIR")/unpause"
lerd pause "$name" </dev/null >/dev/null 2>&1
t=$(journal_now)
check "lerd unpause" lerd unpause "$name"
check "unpause starts both workers with one daemon-reload" at_most_one_reload "$t"
expect_200 8.2 "$url"
check "unpause restarts the workers" wait_for 30 systemctl --user is-active "lerd-queue-$name"
check "and the schedule" wait_for 30 systemctl --user is-active "lerd-schedule-$name"
check "lerd restart" lerd restart "$name"
expect_200 8.3 "$url"

check "lerd domain add foo" lerd domain add foo
expect_200 8.4 "$scheme://$(host foo)"
check "lerd domain add bar.$(tld) (already carries the TLD)" lerd domain add "bar.$(tld)"
expect_200 "$scheme://bar.$(tld)"
check_not "8.16 the TLD is not doubled" "\.$(tld)\.$(tld)" bash -c "lerd domain list; lerd sites"
check "lerd domain remove foo" lerd domain remove foo
check "lerd domain remove bar.$(tld)" lerd domain remove "bar.$(tld)"

cp .lerd.yaml /tmp/lerd-vm-lerd.yaml 2>/dev/null || : >/tmp/lerd-vm-lerd.yaml
python3 - <<'EOF'
import yaml
cfg = yaml.safe_load(open(".lerd.yaml")) or {}
cfg["domains"] = list(dict.fromkeys((cfg.get("domains") or []) + ["baz.test"]))
yaml.safe_dump(cfg, open(".lerd.yaml", "w"), sort_keys=False)
EOF
lerd link </dev/null >/dev/null 2>&1
check_out "8.17 a domain declared in .lerd.yaml is registered once, TLD applied once" '^1$' bash -c "lerd domain list | grep -c 'baz\.test\b'; lerd domain list | grep -q 'baz\.test\.test' && echo doubled"
cp /tmp/lerd-vm-lerd.yaml .lerd.yaml
rm -f /tmp/lerd-vm-lerd.yaml
lerd domain remove baz.test </dev/null >/dev/null 2>&1
lerd link </dev/null >/dev/null 2>&1

check "lerd unlink" lerd unlink
check_not "8.5 unlink stops serving it (no stale 200)" '^200$' code "$url"
check "lerd link again" lerd link
expect_200 "$url"

park=$HOME/ParkVM
mkparked() { mkdir -p "$park/$1/public" && echo '{}' >"$park/$1/composer.json" && echo "<?php echo 'ok';" >"$park/$1/public/index.php"; }
mkparked parkone
check "lerd park picks up existing projects" bash -c "lerd park $park && lerd sites | grep -q parkone"
# lerd park only edits the config; the watcher takes the new directory up on
# its next pass, every 5 seconds, so a project made sooner raises no event.
sleep 6
mkparked parktwo
check "8.6 [partial] a project created in a parked directory is picked up" wait_for 90 bash -c 'lerd sites | grep -q parktwo'
check "unlink a site inside the parked directory" bash -c "cd $park/parkone && lerd unlink"
check "link it again" bash -c "cd $park/parkone && lerd link"
check "it is back in lerd sites" bash -c 'lerd sites | grep -q parkone'
check "and in the dashboard" wait_for 15 bash -c "curl -s $api/sites | grep -q parkone"
expect_200 8.8 "$(site_url "$park/parkone")"
check "lerd unpark" lerd unpark "$park"
check_not "8.7 unpark unlinks them" 'parkone|parktwo' lerd sites

# Ctrl+C partway through a park, sent to the whole group as a terminal does.
# A background job starts with SIGINT ignored, so python puts the default back.
# After it, a watcher restart and a composer.json write would link the rest if
# the directory were still parked.
intr=$HOME/ParkIntr
for i in $(seq 1 30); do mkdir -p "$intr/intr$i/public" && echo '{}' >"$intr/intr$i/composer.json" && echo "<?php echo 'ok';" >"$intr/intr$i/public/index.php"; done
setsid python3 -c 'import os,signal,sys; signal.signal(signal.SIGINT, signal.SIG_DFL); os.execvp("lerd", ["lerd","park",sys.argv[1]])' "$intr" </dev/null >/dev/null 2>&1 &
intr_pid=$!
for _ in $(seq 1 240); do lerd sites 2>/dev/null | grep -q 'intr[0-9]' && break; sleep 0.25; done
kill -INT -- -"$intr_pid"
wait "$intr_pid"
systemctl --user restart lerd-watcher
echo '{}' >"$intr/intr30/composer.json"
check_not "8.49 an interrupted park leaves the directory unparked and none of its sites linked" 'intr[0-9]' bash -c 'sleep 15; lerd sites'
lerd unpark "$intr" </dev/null >/dev/null 2>&1
rm -rf "$intr"

# Groups need a second site on the same database engine as demo.
grp=$PROJECTS/grp
if [ ! -d "$grp/vendor" ]; then
	rm -rf "${PROJECTS:?}/grp"
	check "scaffold the group's secondary" bash -c "cd '$PROJECTS' && lerd new grp && cd grp && lerd setup --all --skip-open"
fi
(cd "$grp" && lerd link </dev/null >/dev/null 2>&1)
# Sharing needs both sites on a database server; a file database is refused.
sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mysql/' "$DEMO_DIR/.env"
(cd "$DEMO_DIR" && lerd env </dev/null >/dev/null 2>&1)
(cd "$grp" && sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mysql/' .env && lerd env </dev/null >/dev/null 2>&1)
# A switch to MySQL needs that database created and migrated, as a user would.
(cd "$grp" && lerd db:create "$(grep '^DB_DATABASE=' .env | cut -d= -f2)" </dev/null >/dev/null 2>&1 && lerd artisan migrate --force </dev/null >/dev/null 2>&1)
check "lerd group add $name admin" bash -c "cd $grp && lerd group add '$name' admin"
expect_200 "$scheme://admin.$(site_host "$DEMO_DIR")"
check "lerd group db share" bash -c "cd $grp && lerd group db share"
check "lerd group db separate" bash -c "cd $grp && lerd group db separate"
check_out "lerd group list" "admin" lerd group list
check "lerd group remove" bash -c "cd $grp && lerd group remove"
check_out "8.9 [partial] group remove restores a standalone domain" 'grp' bash -c "cd $grp && lerd which"

ws=vmws$$
check "lerd workspace add" lerd workspace add "$ws"
check "lerd workspace assign" lerd workspace assign "$name" "$ws"
check "the dashboard groups the site under it" bash -c "curl -s $api/workspaces | grep -q '$ws'"
check "lerd workspace move" lerd workspace move "$ws" 0
check "lerd workspace rename" lerd workspace rename "$ws" "${ws}b"
check_out "lerd workspace list shows it" "${ws}b" lerd workspace list
check "lerd workspace rm" lerd workspace rm "${ws}b"
check_not "8.10 [partial] the dashboard no longer has it" "${ws}" curl -s "$api/workspaces"

share_out=$(lerd lan:share </dev/null 2>&1)
echo "$share_out"
lan_url=$(grep -Eo 'http://[0-9.]+:[0-9]+' <<<"$share_out" | head -1)
check_out "lan:share prints a URL and a QR" '█|▀|▄' echo "$share_out"
lan_port=${lan_url##*:}
expect_200 "http://$lan_ip:$lan_port"
check_not "8.11 assets load from the LAN address (URL rewriting)" "https?://$(site_host "$DEMO_DIR")" curl -s "http://$lan_ip:$lan_port"
check "lerd lan:unshare" lerd lan:unshare
check_out "8.12 lan:unshare releases the port" '^000$' code "http://$lan_ip:$lan_port"

# A secured Inertia starter with Ziggy, shared on the LAN over plain http.
inert=$PROJECTS/inert
# Each step runs on its own and into the log, so one that fails is named
# rather than silently skipping the link after it.
if [ ! -d "$inert" ]; then
	(cd "$PROJECTS" && lerd composer create-project laravel/react-starter-kit inert --no-interaction </dev/null 2>&1 | tail -5)
	(cd "$inert" && lerd composer require tightenco/ziggy --no-interaction </dev/null 2>&1 | tail -5)
	grep -q '@routes' "$inert/resources/views/app.blade.php" || sed -i 's|<head>|<head>\n        @routes|' "$inert/resources/views/app.blade.php"
	(cd "$inert" && lerd link </dev/null 2>&1 | tail -5)
	(cd "$inert" && lerd setup --all --skip-open </dev/null 2>&1 | tail -5)
fi
(cd "$inert" && lerd link </dev/null >/dev/null 2>&1)
(cd "$inert" && lerd secure </dev/null >/dev/null 2>&1)
ishare=$(cd "$inert" && lerd lan:share </dev/null 2>&1 | tee /dev/stderr | grep -Eo 'http://[0-9.]+:[0-9]+' | head -1)
echo "inert share -> ${ishare:-none}"
iport=${ishare##*:}
jar=/tmp/lerd-vm-jar
rm -f "$jar"
page=$(curl -s -c "$jar" "http://$lan_ip:$iport/login")
check_not "Ziggy's routes point at the LAN address, not https" '"url":"https://|^no page$' echo "${page:-no page}"
xsrf=$(awk '$6 == "XSRF-TOKEN" {print $7}' "$jar" | python3 -c 'import sys, urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))')
post=$(curl -s -o /dev/null -w '%{http_code}' -b "$jar" -c "$jar" -H "X-XSRF-TOKEN: $xsrf" -H 'X-Inertia: true' -H 'Accept: text/html' \
	--data 'email=nobody%40example.com&password=wrong' "http://$lan_ip:$iport/login")
echo "login post -> $post"
check_not "8.13 a form post over the LAN share is not refused with 419" '^(419|000)$' echo "$post"
(cd "$inert" && lerd lan:unshare </dev/null >/dev/null 2>&1)
rm -f "$jar"

check "lerd lan:expose" lerd lan:expose
check_out "lan:status reports exposed" 'expos' lerd lan:status
for addr in 127.0.0.1 "$lan_ip"; do
	check_out "8.46 nginx answers on IPv4 $addr while exposed" '^[1-5][0-9][0-9]$' \
		curl -s -o /dev/null -w '%{http_code}' --retry 10 --retry-connrefused "http://$addr/"
done
claim_roundtrip() {
	local back
	back=$(curl -s -o /dev/null -w '%{redirect_url}' "http://127.0.0.1:7073/_lerd/claim?next=/_svc/x/")
	curl -s -o /dev/null -w '%{redirect_url}' "$back"
}
check_out "8.39 a claim redeemed on lerd.localhost lands back on the vhost" '^http://lerd\.localhost/_svc/x/$' claim_roundtrip
check "lan:services on" lerd lan:services on
check "lan:services off" lerd lan:services off
check "lerd lan:unexpose" lerd lan:unexpose
check_out "8.14 [partial] lan:status reports loopback only" 'loopback|not exposed|unexposed' lerd lan:status

check_out "lerd remote-setup prints a one-time code" '[A-Za-z0-9]{8}' lerd remote-setup
check "lerd remote-setup --revoke" lerd remote-setup --revoke
check_out "remote-control full-access on" 'on|enabled' lerd remote-control full-access on
check_out "remote-control full-access status" 'on|enabled' lerd remote-control full-access status
check "remote-control full-access off" lerd remote-control full-access off
check_out "8.15 [partial] full-access status reports off" 'off|disabled' lerd remote-control full-access status
lerd lan:unexpose </dev/null >/dev/null 2>&1

check "lerd share:tool pinggy" lerd share:tool pinggy
check_out "share:tool records it" 'pinggy' lerd share:tool
check_out "share:token reports the providers" 'ngrok|pinggy' lerd share:token
check_out "share:domain reports the base domain" '.' lerd share:domain
# A file in the site's RustFS bucket, linked from a page, for 8.33.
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
bucket=$(sed -n 's/^AWS_BUCKET="\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' .env | head -1)
echo shared-from-the-bucket >/tmp/lerd-vm-share.txt
curl -s -o /dev/null --aws-sigv4 'aws:amz:us-east-1:s3' --user lerd:lerdpassword -T /tmp/lerd-vm-share.txt "http://localhost:9000/$bucket/vm-share.txt"
grep -q vm-storage routes/web.php || echo "Route::get('/vm-storage', fn () => '<img src=\"'.config('filesystems.disks.s3.url').'/vm-share.txt\">');" >>routes/web.php
share_log=/tmp/lerd-vm-share.log
(setsid lerd share </dev/null >"$share_log" 2>&1 &)
public=""
for _ in $(seq 60); do
	# pinggy prints its dashboard link before the tunnel's own URLs
	public=$(grep -Eo 'https://[a-zA-Z0-9.-]+pinggy[a-zA-Z0-9.-]*' "$share_log" | grep -v '^https://dashboard\.' | head -1)
	[ -n "$public" ] && break
	sleep 1
done
check_not "8.18 lerd share uses the recorded tool without asking" '\[y/N\]|\[Y/n\]|choose a' cat "$share_log"
expect_200 8.19 "${public:-https://no-public-url.invalid}"
file_url=$(curl -sk --max-time 30 "${public:-https://no-public-url.invalid}/vm-storage" | grep -Eo 'https://[^"]+/vm-share\.txt' | head -1)
echo "bucket file -> ${file_url:-none}"
check_out "8.34 a bucket file linked from the page is served through the share" "^https://${public#https://}/__lerd_vite__/[0-9]+/$bucket/vm-share\.txt shared-from-the-bucket$" bash -c "printf '%s ' '$file_url'; curl -sk --max-time 30 '$file_url'"
rm -f /tmp/lerd-vm-share.txt
pkill -f 'lerd share' 2>/dev/null
lerd share:tool auto </dev/null >/dev/null 2>&1
rm -f "$share_log"

check "lerd stripe:config" lerd stripe:config --path /stripe/webhook --secret-env-key STRIPE_SECRET
grep -q '^STRIPE_SECRET=' .env || echo 'STRIPE_SECRET=sk_test_vmdummy' >>.env
check "lerd stripe:listen starts the listener" lerd stripe:listen
sleep 5
check_not "the listener does not fail on a missing flag" 'must specify|--events' bash -c "journalctl --user -u 'lerd-stripe-$name*' --since '-1min'"
check_out "the unit is the listener, running" '^(active|activating)$' bash -c "systemctl --user is-active \$(systemctl --user list-units 'lerd-stripe-$name*' --no-legend --plain | awk '{print \$1; exit}')"
check "lerd stripe:listen --thin-events" lerd stripe:listen --thin-events v2.core.account.updated
check_out "the listener switches to thin events only" '--skip-verify --events v2\.core\.account\.updated ' systemctl --user show "lerd-stripe-$name" -p ExecStart
check "lerd stripe:listen --thin-path" lerd stripe:listen --thin-path /stripe/thin
check_out "a thin path forwards both kinds" '--all-snapshot --events v2\.core\.account\.updated --forward-thin-to https?://[^ ]+/stripe/thin ' systemctl --user show "lerd-stripe-$name" -p ExecStart
# The dummy key is refused only once the CLI has accepted the flags. The
# listener retries every 5s, so the last 7s hold a run with these flags alone.
sleep 8
check_out "the Stripe CLI accepts the two routes" 'Authorization failed' journalctl --user -u "lerd-stripe-$name" --since -7s --no-pager -o cat
check_out "one route for both kinds is refused" 'same route' bash -c 'lerd stripe:listen --thin-path /stripe/webhook 2>&1 || true'
check "lerd stripe:config --thin-events '' clears them" lerd stripe:config --thin-events ''
check_not "no thin settings are left" 'thin_' cat .lerd.yaml
check "8.20 lerd stripe:listen stop" lerd stripe:listen stop
skip "stripe webhooks reaching the app" "needs a real Stripe test key"

check "lerd nginx edit adds a location-scope block" nginx_with "$name" 'add_header X-Lerd-VM location always;'
# nginx edit returns a moment before the reload serves, so allow it a few seconds.
has_header() { curl -skI "$url" | grep -qi 'x-lerd-vm: location'; }
check "the block is served" wait_for 10 has_header
check "lerd restart" lerd restart "$name"
check_out "the block survives a restart" 'x-lerd-vm: location' curl -skI "$url"
check "lerd nginx reset --location" lerd nginx reset --location "$name"
check "reset puts it back" wait_for 10 bash -c "! curl -skI '$url' | grep -qi x-lerd-vm"
expect_200 "8.22 [partial]" "$url"
broken=$(nginx_with "$name" 'bogus_vm_directive on;' 2>&1)
echo "$broken"
check_out "the error names the directive and its line" 'bogus_vm_directive.*:[0-9]+' echo "$broken"
check_out "8.23 a broken directive is rolled back" 'rolled back' echo "$broken"
check_not "the broken override did not stay" 'bogus_vm_directive' lerd nginx show --location "$name"
expect_200 "$url"
lerd nginx reset --location "$name" </dev/null >/dev/null 2>&1
rm -f /tmp/lerd-vm-editor.sh

# Registry-only state survives a re-link: share a LAN port and pause first.
lerd lan:share </dev/null >/dev/null 2>&1
lerd pause "$name" </dev/null >/dev/null 2>&1
before=$(site_entry "$name")
lerd link </dev/null >/dev/null 2>&1
after=$(site_entry "$name")
echo "before: $before"
echo "after:  $after"
check "8.24 a re-link keeps everything only the registry knew" python3 -c "
import json, sys
b, a = json.loads(sys.argv[1]), json.loads(sys.argv[2])
lost = {k: v for k, v in b.items() if k not in ('framework', 'framework_version') and a.get(k) != v}
print('changed:', lost)
sys.exit(1 if lost else 0)" "$before" "$after"
lerd unpause "$name" </dev/null >/dev/null 2>&1
lerd lan:unshare </dev/null >/dev/null 2>&1
expect_200 "$url"

# A Sail-shaped project imported into lerd's services.
sail=$PROJECTS/sailapp
if [ ! -d "$sail" ]; then
	(cd "$PROJECTS" && lerd new sailapp </dev/null >/dev/null 2>&1)
fi
(cd "$sail" && lerd link </dev/null >/dev/null 2>&1)
if ! ls "$sail"/*compose.y*ml >/dev/null 2>&1; then
	(cd "$sail" && lerd composer require laravel/sail --dev --no-interaction </dev/null >/dev/null 2>&1
		lerd artisan sail:install --with=mysql --no-interaction </dev/null >/dev/null 2>&1)
fi
# The import needs a compose provider, as its documented prerequisites say.
if ! podman compose version >/dev/null 2>&1; then
	if have dnf; then sudo dnf install -y -q podman-compose >/dev/null 2>&1; elif have apt-get; then sudo apt-get install -y -qq podman-compose >/dev/null 2>&1; fi
fi
check "a compose provider is available" podman compose version
skip "8.25 lerd sail / lerd import sail" "skipped by the maintainer for this release"

# A non-PHP project served from its own Containerfile.
cc=$PROJECTS/ccapp
write_ccapp "$cc"
check "a Containerfile.lerd project links" bash -c "cd $cc && lerd link"
expect_200 "$(site_url "$cc")"
check "lerd rebuild" bash -c "cd $cc && lerd rebuild"
# The rebuilt container takes a moment to answer.
wait_for 60 bash -c "[ \"\$(curl -ks -o /dev/null -w '%{http_code}' '$(eval echo "$(site_url "$cc")")')\" = 200 ]"
expect_200 8.26 "$(site_url "$cc")"

# ssl under container: on an app that answers plain HTTP fails nginx's TLS
# handshake, and lerd names the setting rather than blaming the app.
printf 'container:\n  port: 8000\n  ssl: true\n' >"$cc/.lerd.yaml"
check_out "8.37 [partial] lerd link says the app serves HTTPS" 'app serves HTTPS' bash -c "cd $cc && lerd link"
expect_code "8.37 [partial]" "$(site_url "$cc")" 502
check_out "8.37 site:doctor names container.ssl on the 502" 'container\.ssl' bash -c "cd $cc && lerd site:doctor"
printf 'container:\n  port: 8000\n' >"$cc/.lerd.yaml"
check "the site re-links without ssl" bash -c "cd $cc && lerd link"
wait_for 60 bash -c "[ \"\$(curl -ks -o /dev/null -w '%{http_code}' '$(eval echo "$(site_url "$cc")")')\" = 200 ]"
expect_200 "$(site_url "$cc")"

# A build context of its own: podman's cache decides what is out of date, and
# the container restarts only when the image changed.
ctx=$PROJECTS/ccbuild
mkdir -p "$ctx/.lerd"
printf 'FROM docker.io/library/busybox:latest\nCOPY index.html /srv/\nCMD ["httpd", "-f", "-p", "8000", "-h", "/srv"]\n' >"$ctx/.lerd/Containerfile"
printf 'container:\n  port: 8000\n  containerfile: .lerd/Containerfile\n  build_context: .lerd\n' >"$ctx/.lerd.yaml"
echo 'notes.txt' >"$ctx/.lerd/.containerignore"
echo 'first image' >"$ctx/.lerd/index.html"
check "a build_context project links" bash -c "cd $ctx && lerd link"
ctx_url=$(site_url "$ctx")
ctx_name=$(site_name "$ctx")
ctx_unit=lerd-custom-$ctx_name
ctx_serves() { curl -ks --max-time 10 "$ctx_url" | grep -qx "$1"; }
check "the first image is served" wait_for 60 ctx_serves 'first image'

ctx_id=$(podman inspect -f '{{.Id}}' "$ctx_unit" 2>/dev/null)
echo 'ignored' >"$ctx/.lerd/notes.txt"
check "link after an ignored edit" bash -c "cd $ctx && lerd link"
check "8.27 an ignored edit leaves the container alone" test -n "$ctx_id" -a "$(podman inspect -f '{{.Id}}' "$ctx_unit" 2>/dev/null)" = "$ctx_id"
echo 'second image' >"$ctx/.lerd/index.html"
check "link after a context edit" bash -c "cd $ctx && lerd link"
check "8.27 a context edit reaches the page" wait_for 60 ctx_serves 'second image'

# The table row starts with the site's name.
ctx_row() { lerd sites | grep "^$ctx_name "; }
ctx_failed() { ctx_row | grep -q 'build failed'; }
ctx_clean() { ctx_row | grep -qv 'build failed'; }
check "8.28 no failed build is shown before one" ctx_clean
cp "$ctx/.lerd/Containerfile" "$ctx/Containerfile.good"
echo 'RUN false' >>"$ctx/.lerd/Containerfile"
check "8.28 a failing build fails the link" bash -c "cd $ctx && ! lerd link"
check "8.28 lerd sites shows the failed build" ctx_failed
check "8.28 the previous image keeps serving" wait_for 60 ctx_serves 'second image'
cp "$ctx/Containerfile.good" "$ctx/.lerd/Containerfile"
check "link after fixing the build" bash -c "cd $ctx && lerd link"
check "8.28 a good build clears the mark" ctx_clean
check "8.28 the fixed site is served" wait_for 60 ctx_serves 'second image'

# Running the wizard again keeps what it does not ask about.
init_defaults() { (cd "$ctx" && pty_defaults 300 lerd init --fresh); }
check "lerd init --fresh with every default" init_defaults
check_out "8.38 [partial] lerd init --fresh keeps containerfile and build_context" 'containerfile: \.lerd/Containerfile.*build_context: \.lerd' cat "$ctx/.lerd.yaml"
check "8.38 the site still serves after lerd init --fresh" wait_for 60 ctx_serves 'second image'
check "unlink the build_context site" bash -c "cd $ctx && lerd unlink"

# trust_ca on one image of each family, with the HTTPS client it ships.
# trust_ca_site <family> <image> <client...>: links a site on the image and
# fetches both URLs with the client. The first fetch is without trust_ca, so a
# client that checks no certificates cannot pass.
trust_ca_site() {
	local family=$1 image=$2 dir=$PROJECTS/ccca-$1 unit id
	shift 2
	mkdir -p "$dir"
	printf 'FROM %s\nCMD ["sleep", "infinity"]\n' "$image" >"$dir/Containerfile.lerd"
	printf 'container:\n  port: 8000\n' >"$dir/.lerd.yaml"
	check "$family image links" bash -c "cd $dir && lerd link"
	unit=lerd-custom-$(site_name "$dir")
	check "$family container runs" wait_for 60 podman exec "$unit" true
	check "$family refuses the lerd certificate without trust_ca" bash -c '! "$@"' _ podman exec "$unit" "$@" "$ca_other"
	printf 'container:\n  port: 8000\n  trust_ca: true\n' >"$dir/.lerd.yaml"
	check "$family relink with trust_ca" bash -c "cd $dir && lerd link"
	check "$family container runs again" wait_for 60 podman exec "$unit" true
	id=$(podman inspect -f '{{.Id}}' "$unit" 2>/dev/null)
	check "$family relink with nothing changed" bash -c "cd $dir && lerd link"
	check "8.29 $family container is left alone by that" test -n "$id" -a "$(podman inspect -f '{{.Id}}' "$unit" 2>/dev/null)" = "$id"
	check "8.29 $family reaches a secured site" podman exec "$unit" "$@" "$ca_other"
	check "8.29 $family reaches a public site" podman exec "$unit" "$@" https://example.com
	check "unlink the $family site" bash -c "cd $dir && lerd unlink"
}
if [ "$(tld)" = localhost ]; then
	skip "8.29 trust_ca on a Debian, an Alpine and a Fedora image" "a .localhost install has no HTTPS"
else
	# The other site must be secured, so demo is put on https when it was not.
	[ "$scheme" = https ] || check "demo is secured for trust_ca" lerd secure "$name"
	ca_other=https://$(site_host "$DEMO_DIR")
	trust_ca_site debian docker.io/library/php:8.4-cli curl -fsS -o /dev/null
	trust_ca_site alpine docker.io/library/alpine:3 wget -q -O /dev/null
	trust_ca_site fedora registry.fedoraproject.org/fedora:43 curl -fsS -o /dev/null
	[ "$scheme" = https ] || lerd unsecure "$name" </dev/null
fi

# Composer in a custom container uses the user's own composer home, so a login in
# the global auth.json works there. The login is a made-up host, removed again.
cch=$PROJECTS/cccomposer
cch_php() { printf 'FROM docker.io/library/php:8.4-cli\nCMD ["sleep", "infinity"]\n' >"$cch/Containerfile.lerd"; }
mkdir -p "$cch"
cch_php
printf 'container:\n  port: 8000\ncustom_workers:\n  tick:\n    label: Tick\n    command: sleep 100000\n    restart: always\n' >"$cch/.lerd.yaml"
check "a custom container with PHP links" bash -c "cd $cch && lerd link"
cch_unit=lerd-custom-$(site_name "$cch")
cch_quadlet=${XDG_CONFIG_HOME:-$HOME/.config}/containers/systemd/$cch_unit.container
cch_home=$(cd "$DEMO_DIR" && lerd composer config --global home </dev/null 2>/dev/null | tail -1)
cch_mounted() { podman inspect -f '{{range .Mounts}}{{println .Destination}}{{end}}' "$cch_unit" 2>/dev/null | grep -qx "$cch_home"; }
cch_unmounted() { podman exec "$cch_unit" true && ! cch_mounted; }
# cch_strip: the container as a lerd without this mount left it, running.
cch_strip() {
	sed -i "\\|^Volume=$cch_home:|d" "$cch_quadlet"
	systemctl --user daemon-reload && systemctl --user restart "$cch_unit" && wait_for 60 cch_unmounted
}
(cd "$DEMO_DIR" && lerd composer config --global http-basic.vm-private.test vm vm-pass) </dev/null >/dev/null 2>&1
check "the container with PHP runs" wait_for 60 podman exec "$cch_unit" true
check_out "8.50 [partial] composer in a custom container reads the global auth.json" 'http-basic\.vm-private\.test' bash -c "cd $cch && lerd composer config --global --list"
# With autostart off nothing but the restart itself brings the worker back.
cch_worker=lerd-tick-$(site_name "$cch")
cch_auto=$(lerd autostart status </dev/null 2>&1 | grep -qi 'disabled' && echo off || echo on)
lerd autostart disable </dev/null >/dev/null 2>&1
check "a worker runs in the container" bash -c "cd $cch && lerd worker start tick"
check "the mount is taken away" cch_strip
check "the worker runs before lerd link" wait_for 30 systemctl --user is-active --quiet "$cch_worker"
check "lerd link with the mount missing" bash -c "cd $cch && lerd link"
check "8.50 [partial] lerd link brings the mount back into the running container" wait_for 60 cch_mounted
check "8.50 [partial] the worker is running after lerd link" wait_for 30 systemctl --user is-active --quiet "$cch_worker"
check "the mount is taken away again" cch_strip
check "the worker runs before lerd install" wait_for 30 systemctl --user is-active --quiet "$cch_worker"
check "lerd install with the mount missing" lerd install --unattended
check "8.50 [partial] lerd install brings the mount back into the running container" wait_for 60 cch_mounted
check "8.50 [partial] the worker is running after lerd install" wait_for 30 systemctl --user is-active --quiet "$cch_worker"
[ "$cch_auto" = off ] || lerd autostart enable </dev/null >/dev/null 2>&1
check "the worker stops" bash -c "cd $cch && lerd worker stop tick"
# COMPOSER_HOME exported in one shell only: a write without it keeps the mount.
cch_shell=$HOME/lerd-vm-composer-home
check "lerd link with COMPOSER_HOME set" bash -c "cd $cch && COMPOSER_HOME=$cch_shell lerd link"
rm -rf "${cch_shell:?}"
check "lerd restart after a composer home was deleted" bash -c "cd $cch && lerd restart"
check "8.51 [partial] the container runs without the deleted composer home" bash -c "sleep 3; podman exec $cch_unit true && ! podman exec $cch_unit test -d $cch_shell"
check "lerd link with COMPOSER_HOME set again" bash -c "cd $cch && COMPOSER_HOME=$cch_shell lerd link"
check "lerd link without COMPOSER_HOME" bash -c "cd $cch && lerd link"
check "8.50 [partial] the shell's COMPOSER_HOME stays mounted" wait_for 60 bash -c "podman exec $cch_unit test -d $cch_shell"
check "8.50 [partial] next to the default one" wait_for 60 cch_mounted
# cch_forget: no image, and nothing that remembers whether it carried PHP.
cch_forget() {
	systemctl --user stop "$cch_unit"
	podman rmi -f "$cch_unit:local"
	rm -f "${XDG_DATA_HOME:-$HOME/.local/share}/lerd/container-tools/$(site_name "$cch").json"
	sed -i "\\|^Volume=$cch_home:|d" "$cch_quadlet"
	systemctl --user daemon-reload && ! podman image exists "$cch_unit:local"
}
for cch_cmd in "install --unattended" start; do
	check "the image is gone before lerd $cch_cmd" cch_forget
	# shellcheck disable=SC2086
	check "lerd $cch_cmd builds the missing image" lerd $cch_cmd
	check "8.50 [partial] lerd $cch_cmd mounts the composer home of the image it built" wait_for 90 cch_mounted
done
printf 'FROM docker.io/library/busybox:latest\nCMD ["sleep", "infinity"]\n' >"$cch/Containerfile.lerd"
check "lerd rebuild on an image without PHP" bash -c "cd $cch && lerd rebuild"
check "8.50 [partial] an image without PHP does not get the composer home" wait_for 60 cch_unmounted
cch_php
check "lerd rebuild on an image with PHP again" bash -c "cd $cch && lerd rebuild"
check "8.50 an image with PHP gets the composer home again" wait_for 60 cch_mounted
printf 'FROM docker.io/library/php:8.4-cli\nUSER www-data\nCMD ["sleep", "infinity"]\n' >"$cch/Containerfile.lerd"
check "lerd rebuild on an image with its own user" bash -c "cd $cch && lerd rebuild"
check "8.51 [partial] an image with its own user does not get the composer home" wait_for 60 cch_unmounted
cch_php
check "lerd rebuild on an image running as root" bash -c "cd $cch && lerd rebuild"
cch_pause_auto=$(lerd autostart status </dev/null 2>&1 | grep -qi 'disabled' && echo off || echo on)
lerd autostart enable </dev/null >/dev/null 2>&1
check "the custom container is paused" bash -c "cd $cch && lerd pause"
check "lerd rebuild on the paused site" bash -c "cd $cch && lerd rebuild"
check "8.51 [partial] a rebuild leaves the paused container off the boot target" bash -c "test -s $cch_quadlet && ! grep -q WantedBy $cch_quadlet"
check "the custom container is unpaused" bash -c "cd $cch && lerd unpause"
check "8.51 unpause puts it back on the boot target" grep -q WantedBy "$cch_quadlet"
[ "$cch_pause_auto" = on ] || lerd autostart disable </dev/null >/dev/null 2>&1
(cd "$DEMO_DIR" && lerd composer config --global --unset http-basic.vm-private.test) </dev/null >/dev/null 2>&1
check "unlink the site with PHP" bash -c "cd $cch && lerd unlink"
rm -rf "$cch_shell"

# Deleting a site's folder on unlink. Each folder is new to this run (mkdir
# without -p fails on one that exists), so cleanup removes only what it made.
mkdeletable() { mkdir -p "$1/public" && echo '{}' >"$1/composer.json" && echo "<?php echo 'ok';" >"$1/public/index.php"; }
run_id=$(date +%s)$$
delpark=$HOME/lerd-vm-delete-$run_id
holder=$HOME/lerd-vm-holder-$run_id
made=()
if mkdir "$delpark" && made+=("$delpark") && mkdir "$holder" && made+=("$holder"); then
	mkdeletable "$delpark/gone"
	# lerd sites prints the resolved path (Bazzite's /home is a link), so the
	# searches use it, resolved once while the folder still exists.
	gone_path=$(realpath -m "$delpark/gone")
	lerd park "$delpark" </dev/null >/dev/null 2>&1
	check "the parked site to delete is linked" wait_for 90 bash -c "lerd sites | grep -qF '$gone_path'"
	gone=$(site_name "$delpark/gone")
	check_out "8.30 unlink --delete-files with no terminal asks for --yes" 'pass --yes' lerd unlink "$gone" --delete-files
	check "8.30 the site stays linked with its folder on disk" bash -c "lerd sites | grep -qF '$gone_path' && test -d '$delpark/gone'"
	check "8.31 unlink --delete-files --yes deletes the folder" bash -c "lerd unlink '$gone' --delete-files --yes && test ! -e '$delpark/gone'"
	check_not "8.31 and drops it from lerd sites" "$gone_path" lerd sites

	mkdeletable "$holder"
	mkdir "$holder/inner"
	(cd "$holder" && lerd link </dev/null >/dev/null 2>&1)
	lerd park "$holder/inner" </dev/null >/dev/null 2>&1
	held=$(site_name "$holder")
	check_out "8.32 unlink --delete-files refuses a site holding a parked directory" 'holds a folder lerd mounts' lerd unlink "$held" --delete-files --yes
	expect_200 8.32 "$(site_url "$holder")"
	lerd unpark "$holder/inner" </dev/null >/dev/null 2>&1

	mkdeletable "$holder/admin"
	(cd "$holder/admin" && lerd link </dev/null >/dev/null 2>&1)
	admin=$(site_name "$holder/admin")
	check_out "8.33 unlink --delete-files refuses a site holding another linked site" 'holds the linked site' lerd unlink "$held" --delete-files --yes
	check "8.33 and leaves both folders in place" test -d "$holder/admin/public"
	lerd unlink "$admin" </dev/null >/dev/null 2>&1
	lerd unlink "$held" </dev/null >/dev/null 2>&1
	lerd unpark "$delpark" </dev/null >/dev/null 2>&1
else
	check "8.30 the run's own test folders could be created" false
fi

# A hand-written .lerd.local.yaml in a monorepo's subfolder has no .git of its
# own beside it, and still stays out of git status once the project is linked.
mono=$HOME/lerd-vm-mono-$run_id
if mkdir "$mono" && made+=("$mono") && git -C "$mono" init -q; then
	mkdeletable "$mono/apps/api"
	echo 'db_isolated: false' >"$mono/apps/api/.lerd.local.yaml"
	# git status is captured first, so a git that fails cannot read as the file being hidden.
	local_status="out=\$(git -C '$mono/apps/api' status --porcelain --untracked-files=all) || exit 2; grep -q lerd.local.yaml <<<\"\$out\""
	check "8.36 the local file shows in git status before the link" bash -c "$local_status"
	check "lerd link in the subfolder project" bash -c "cd '$mono/apps/api' && lerd link </dev/null"
	check "8.36 [partial] a subfolder project's .lerd.local.yaml stays out of git status" bash -c "$local_status; test \$? -eq 1"
	lerd unlink "$(site_name "$mono/apps/api")" </dev/null >/dev/null 2>&1
else
	check "8.36 the run's monorepo folder could be created" false
fi
for dir in ${made[@]+"${made[@]}"}; do rm -rf "$dir"; done

# lerd-nginx mounts nginx.conf as one file, and the mount stays on the file it
# started with, so a start that rewrites it with nginx up must keep that file.
nginx_conf=$HOME/.local/share/lerd/nginx/nginx.conf
nginx_conf_inode=$(stat -c %i "$nginx_conf")
check "lerd start" lerd start
check "8.35 [partial] lerd start rewrites nginx.conf without replacing it" test "$(stat -c %i "$nginx_conf")" = "$nginx_conf_inode"
check "8.35 [partial] and nginx still reloads" podman exec lerd-nginx nginx -s reload

# A public share only binds a port here, so this needs no tunnel and no account.
# The dashboard holds the listeners, so it shares, pauses and resumes the site.
cd "$DEMO_DIR" || exit 1
swt="vms$(date +%s | tail -c 5)"
swt_dir="$DEMO_DIR/$(basename "$DEMO_DIR")-$swt"
dash() { curl -s --max-time 120 -X POST -H X-Lerd-CSRF:1 "$api/$1" | grep -q '"ok":true'; }
share_base() { curl -s -X POST -H X-Lerd-CSRF:1 -H 'Content-Type: application/json' -d "{\"public_base_domain\":\"$1\"}" "$api/share-tools" | grep -q '"ok":true'; }
swt_port() { site_entry "$(site_name "$DEMO_DIR")" | python3 -c 'import json, sys; print(next(iter((json.load(sys.stdin).get("worktree_public_ports") or {}).values()), ""))'; }
resumed_share() {
	local port
	dash "sites/$host_name/public:share?branch=$swt" || return 1
	port=$(swt_port)
	[ -n "$port" ] && curl -s --max-time 30 -o /dev/null "http://127.0.0.1:$port/" || return 1
	dash "sites/$host_name/pause" || return 1
	! curl -s --max-time 10 -o /dev/null "http://127.0.0.1:$port/" || return 1
	dash "sites/$host_name/unpause" || return 1
	[ "$(swt_port)" = "$port" ] && wait_for 30 curl -s --max-time 10 -o /dev/null "http://127.0.0.1:$port/"
}
host_name=$(site_host "$DEMO_DIR")
lerd worktree add -b "$swt" </dev/null >/dev/null 2>&1
lerd worktree wait "$swt_dir" --timeout 10m </dev/null >/dev/null 2>&1
check "a public base domain is set" share_base dev.example.com
check "8.40 resuming a paused site opens its worktree's public share again on the same port" resumed_share
dash "sites/$host_name/public:unshare?branch=$swt"
share_base ""
lerd worktree remove --force "$swt_dir" </dev/null >/dev/null 2>&1
git branch -q -D "$swt" 2>/dev/null
expect_200 "$url"

check_out "lerd domain add refuses a shell character" 'invalid domain' lerd domain add 'x$y'
odd_yaml=$PROJECTS/vmoddyaml
mkdir -p "$odd_yaml/public" && echo "<?php echo 'ok';" >"$odd_yaml/public/index.php"
printf 'domains:\n  - x$y\n' >"$odd_yaml/.lerd.yaml"
check_out "lerd link refuses one declared in .lerd.yaml" 'invalid domain' bash -c "cd '$odd_yaml' && lerd link"
check_not "8.41 neither domain is registered" 'x\$y' grep -F 'x$y' "$HOME/.local/share/lerd/sites.yaml"
rm -rf "${PROJECTS:?}/vmoddyaml"

odd_dir="$PROJECTS/vm odd (copy)"
mkdir -p "$odd_dir/public" && echo "<?php echo 'ok';" >"$odd_dir/public/index.php"
check "a folder with parentheses in its name links" bash -c "cd '$odd_dir' && lerd link"
check_out "and leaves them out of its domain" '^vm-odd-copy\.' site_host "$odd_dir"
expect_200 8.42 "$(site_url "$odd_dir")"
(cd "$odd_dir" && lerd unlink </dev/null >/dev/null 2>&1)
rm -rf "${PROJECTS:?}/vm odd (copy)"

# A site linked before lerd refused such a domain keeps it in the registry.
old_dir=$PROJECTS/vmolddomain
old_fw=$HOME/.config/lerd/frameworks/vmolddomain.yaml
mkdir -p "$old_dir/public" && echo "<?php echo 'ok';" >"$old_dir/public/index.php"
touch "$old_dir/vmolddomain.txt"
cat >"$old_fw" <<'EOF'
name: vmolddomain
label: Old domain
public_dir: public
detect:
  - file: vmolddomain.txt
commands:
  - name: hello
    label: Hello
    command: echo ran for {{domain}}
EOF
(cd "$old_dir" && lerd link </dev/null >/dev/null 2>&1)
check_out "a command gets the site's domain" 'ran for vmolddomain\.' bash -c "cd '$old_dir' && lerd run hello"
sed -i 's/- vmolddomain\.\(test\|localhost\)$/- x$(id>marker).\1/' "$HOME/.local/share/lerd/sites.yaml"
check_out "an older lerd's domain is in the registry" 'id>marker' grep -F 'x$(id>marker)' "$HOME/.local/share/lerd/sites.yaml"
check_out "the command still runs" 'ran for' bash -c "cd '$old_dir' && lerd run hello"
check "8.43 without running what the domain holds" test ! -e "$old_dir/marker"
sed -i 's/- x$(id>marker)\./- vmolddomain./' "$HOME/.local/share/lerd/sites.yaml"
(cd "$old_dir" && lerd unlink </dev/null >/dev/null 2>&1)
rm -f "$old_fw"
rm -rf "${PROJECTS:?}/vmolddomain"

# A port someone else holds is refused before nginx is touched.
python3 -m http.server 18443 --bind 127.0.0.1 >/dev/null 2>&1 &
holder=$!
wait_for 10 curl -s -o /dev/null http://127.0.0.1:18443/
check_out "8.44 a taken port is refused and nginx stays on its ports" 'already in use.*HTTPS: 443' bash -c 'lerd nginx:ports 18080 18443 2>&1; lerd nginx:ports'
kill "$holder"
wait "$holder" 2>/dev/null
check "lerd nginx:ports moves nginx to high ports" lerd nginx:ports 18080 18443
port_suffix=:18443
[ "${url%%:*}" = http ] && port_suffix=:18080
expect_200 "8.44" "$url$port_suffix"
if [ "${url%%:*}" = https ]; then
	check_out "8.44 plain HTTP redirects to the new HTTPS port" "https://$host_name:18443" curl -s --max-time 10 -o /dev/null -w '%{redirect_url}' "http://$host_name:18080"
fi
moved_url=$(sed -n 's/^APP_URL=//p' "$DEMO_DIR/.env" | tr -d '"')
check "8.44 APP_URL names the new port" test "$moved_url" = "$url$port_suffix"
check_out "8.44 the site's own PHP reaches it at that address" '^200' lerd php -r 'stream_context_set_default(["ssl" => ["verify_peer" => false, "verify_peer_name" => false]]); echo substr(get_headers($argv[1])[0], 9, 3);' "$url$port_suffix"
check_out "8.44 the dashboard answers on the new port" '^200$' curl -s --max-time 10 -o /dev/null -w '%{http_code}' http://lerd.localhost:18080/
check_out "8.44 and gives sites the port to open on" '"url_port":18' curl -s --max-time 10 http://127.0.0.1:7073/api/sites
check "lerd nginx:ports default brings 80 and 443 back" lerd nginx:ports default
check "8.44 APP_URL drops the port again" grep -qE "^APP_URL=\"?$url\"?\$" "$DEMO_DIR/.env"
expect_200 "$url"

check_out "the dashboard refuses a LAN share of a branch without a worktree" 'no worktree for branch' curl -s --max-time 30 -X POST -H X-Lerd-CSRF:1 "$api/sites/$(site_host "$DEMO_DIR")/lan:share?branch=vmnobranch"
check_not "8.45 and records no port for it" vmnobranch cat "$HOME/.local/share/lerd/worktree-lan-shares.yaml"

# start_job_peak <since>: the most lerd units whose start job finished inside
# any 150ms window. Fired at once they tipped the session bus over its fd limit.
# lerd-ui and lerd-watcher start outside the queue, since they report ready.
start_job_peak() {
	journalctl --user --since "$1" -o json --no-pager 2>/dev/null | python3 -c '
import json, sys
done = []
for line in sys.stdin:
    d = json.loads(line)
    u = d.get("USER_UNIT", "")
    if d.get("JOB_TYPE") == "start" and d.get("JOB_RESULT") == "done" and u.startswith("lerd-") and u not in ("lerd-ui.service", "lerd-watcher.service"):
        done.append((int(d["__REALTIME_TIMESTAMP"]), u))
done.sort()
peak = 0
for i, (t, _) in enumerate(done):
    peak = max(peak, len({u for s, u in done[i:] if s - t < 150000}))
print("starts=%d peak=%d" % (len(done), peak))
'
}
lerd stop </dev/null >/dev/null 2>&1
t=$(journal_now)
lerd start </dev/null >/dev/null 2>&1
check_out "8.47 lerd start brings units up one at a time, never a burst" 'starts=[1-9][0-9]* peak=[12]$' start_job_peak "$t"
expect_200 "$url"
# A disk that filled up under the image store keeps failing builds after the
# space is back. The disk is a small XFS image on a tmpfs, never the guest's own.
have mkfs.xfs || sudo apt-get install -y -qq xfsprogs >/dev/null 2>&1 || sudo dnf install -y -q xfsprogs >/dev/null 2>&1 || sudo pacman -S --noconfirm --needed xfsprogs >/dev/null 2>&1
lw=/tmp/lerd-vm-lostwrite
lw_conf=$lw/storage.conf
lw_run=/run/user/$(id -u)/lerd-vm-lostwrite
# lw_mount: every step must work, or the fill below would land on the guest's disk.
lw_mount() {
	mkdir -p "$lw/host" "$lw/disk" &&
		sudo mount -t tmpfs -o size=200M,mode=1777 tmpfs "$lw/host" &&
		truncate -s 1G "$lw/host/disk.raw" && mkfs.xfs -q "$lw/host/disk.raw" &&
		sudo mount -o loop "$lw/host/disk.raw" "$lw/disk" && sudo chown "$(id -u)" "$lw/disk"
}
lw_unmount() {
	local m
	for m in "$lw/disk/storage/overlay" "$lw/disk" "$lw/host"; do
		if mountpoint -q "$m"; then sudo umount "$m" || return 1; fi
	done
	rm -rf "$lw" "$lw_run"
}
if ! have mkfs.xfs; then
	skip "8.48 a build recovers after a write to the image store's disk failed" "no mkfs.xfs on this guest"
elif ! lw_mount; then
	_fail "8.48 a build recovers after a write to the image store's disk failed" "could not mount the throwaway disk"
	lw_unmount
else
	need_ccapp
	printf '[storage]\ndriver = "overlay"\ngraphroot = "%s/disk/storage"\nrunroot = "%s"\n' "$lw" "$lw_run" >"$lw_conf"
	# Podman only insists on the refused mount once a build here has worked with it.
	CONTAINERS_STORAGE_CONF=$lw_conf podman build -q -t vm-lostwrite -f "$PROJECTS/ccapp/Containerfile.lerd" "$PROJECTS/ccapp"
	sync -f "$lw/disk"
	dd if=/dev/zero of="$lw/disk/junk" bs=1M count=400 status=none
	sync
	rm -f "$lw/disk/junk"
	sudo mount -o remount,size=1200M "$lw/host"
	# WSL's kernel rides out the lost write, and then there is nothing to recover from.
	if CONTAINERS_STORAGE_CONF=$lw_conf podman build -q -f "$PROJECTS/ccapp/Containerfile.lerd" "$PROJECTS/ccapp" >/dev/null 2>&1; then
		skip "8.48 a build recovers after a write to the image store's disk failed" "builds still work here after the full disk"
	else
		check_out "8.48 a build recovers after a write to the image store's disk failed" 'retrying the build.*rebuilt-ok' env CONTAINERS_STORAGE_CONF="$lw_conf" bash -c "cd '$PROJECTS/ccapp' && lerd rebuild && echo rebuilt-ok"
	fi
	lw_unmount
fi
