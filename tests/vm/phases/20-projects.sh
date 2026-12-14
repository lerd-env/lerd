#!/usr/bin/env bash
# Phase 20, projects: the apps of one repository linked from its root, the
# entry on the project's domain and the other apps under it.
source "$(dirname "$0")/../lib.sh"
need_lerd
root=$PROJECTS/vmproj
t=$(tld)
rm -rf "$root"
mkdir -p "$root/apps/edge" "$root/apps/web" "$root/apps/server/public"
cat >"$root/.lerd.yaml" <<'YAML'
project: vmproj
apps:
  edge:
    path: apps/edge
    entry: true
  web:
    path: apps/web
  server:
    path: apps/server
YAML
port=8788
for app in edge web; do
	cat >"$root/apps/$app/server.js" <<JS
require('http').createServer((q, r) => r.end('$app ' + q.headers.host)).listen(process.env.PORT, process.env.HOST);
JS
	printf '{"name":"%s","scripts":{"dev":"node server.js"}}\n' "$app" >"$root/apps/$app/package.json"
	printf 'proxy:\n  command: npm run dev\n  port: %s\n' "$port" >"$root/apps/$app/.lerd.yaml"
	port=$((port + 1))
done
printf '<?php echo getenv("LERD_INSTANCE") ?: "none";\n' >"$root/apps/server/public/index.php"
printf 'public_dir: public\ninstances:\n  eu: {}\n' >"$root/apps/server/.lerd.yaml"
cd "$root" || exit 1
body() { curl -k -s --max-time 30 "http://$1/"; }

check "20.1 lerd link at the root links every app" bash -c 'lerd link --yes </dev/null >/dev/null 2>&1'
check_out "20.1 [partial] each app is named for the project" "vmproj-edge.*vmproj-server.*vmproj-web" bash -c 'lerd sites | grep vmproj- | awk "{print \$1 == \"↳\" ? \$3 : \$1}" | sort | tr "\n" " "'
check_out "20.1 [partial] the entry answers on the project's domain" "^edge vmproj\.$t$" body "vmproj.$t"
check_out "20.2 another app answers under the project's domain" "^web web\.vmproj\.$t$" body "web.vmproj.$t"
check_out "20.2 [partial] an app's instance answers under the app's name, as that instance" "^eu$" body "eu.server.vmproj.$t"
check "20.3 each app's .lerd.yaml carries its domain in the project" bash -c "grep -q '^  - vmproj$' apps/edge/.lerd.yaml && grep -q '^  - server.vmproj$' apps/server/.lerd.yaml"
check_out "20.4 lerd link inside an app keeps its name and domain" "vmproj-server +server\.vmproj\.$t" bash -c "cd apps/server && lerd link --yes </dev/null >/dev/null 2>&1; lerd sites | grep vmproj-server"
check_out "20.5 lerd group remove in an app refuses and names the project" 'app of project "vmproj"' bash -c 'cd apps/server && lerd group remove </dev/null 2>&1'
check "20.6 lerd pause at the root pauses every app" bash -c "lerd pause </dev/null >/dev/null 2>&1 && [ \"\$(lerd sites | grep vmproj- | grep -c paused)\" = 3 ]"
check "20.6 [partial] lerd unpause at the root brings them back" bash -c "lerd unpause </dev/null >/dev/null 2>&1 && [ \"\$(lerd sites | grep vmproj- | grep -c paused)\" = 0 ]"
cp .lerd.yaml /tmp/lerd-vm-project.yaml
sed -i '/^  web:$/,/^    path: apps\/web$/d' .lerd.yaml
check_out "20.7 an app taken out of apps: goes back to a domain of its own" "^vmproj-web +web\.$t" bash -c "lerd link --yes </dev/null >/dev/null 2>&1; lerd sites | grep vmproj-web"
cp /tmp/lerd-vm-project.yaml .lerd.yaml
lerd link --yes </dev/null >/dev/null 2>&1
sleep 35 # the watcher learns a newly linked root on its 30-second sweep
sed -i '/^  web:$/,/^    path: apps\/web$/d' .lerd.yaml
check "20.9 the watcher applies an edit to apps: without a lerd link" wait_for 60 bash -c "lerd sites | grep -Eq '^vmproj-web +web\.$t'"
cp /tmp/lerd-vm-project.yaml .lerd.yaml && rm -f /tmp/lerd-vm-project.yaml
check "20.9 [partial] and puts a listed app back under the project" wait_for 60 bash -c "lerd sites | grep -Eq 'grp vmproj-web +web\.vmproj\.$t'"
check "20.8 lerd unlink at the root unlinks every app" bash -c "lerd unlink </dev/null >/dev/null 2>&1 && ! lerd sites | grep -q vmproj-"
check "20.8 [partial] and leaves each app's domain in its .lerd.yaml" bash -c "grep -q '^  - web.vmproj$' apps/web/.lerd.yaml"
cd "$PROJECTS" && rm -rf "$root"
