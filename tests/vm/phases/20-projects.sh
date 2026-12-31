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
    env_overrides:
      WEB_ORIGIN: "{{web.url}}"
      EU_HOST: "{{server.eu.domain}}"
  web:
    path: apps/web
  server:
    path: apps/server
    env_overrides:
      APP_URL: "{{edge.url}}"
YAML
port=8788
for app in edge web; do
	cat >"$root/apps/$app/server.js" <<JS
require('http').createServer((q, r) => r.end(q.url === '/values' ? process.env.WEB_ORIGIN + ' ' + process.env.EU_HOST : '$app ' + q.headers.host)).listen(process.env.PORT, process.env.HOST);
JS
	printf '{"name":"%s","scripts":{"dev":"node --env-file=.env server.js"}}\n' "$app" >"$root/apps/$app/package.json"
	printf 'APP=%s\n' "$app" >"$root/apps/$app/.env"
	printf 'proxy:\n  command: npm run dev\n  port: %s\n' "$port" >"$root/apps/$app/.lerd.yaml"
	port=$((port + 1))
done
printf '<?php echo getenv("LERD_INSTANCE") ?: "none";\n' >"$root/apps/server/public/index.php"
printf 'public_dir: public\ninstances:\n  eu: {}\n' >"$root/apps/server/.lerd.yaml"
printf '<?php echo getenv("APP_URL");\n' >"$root/apps/server/public/app-url.php"
printf 'APP_URL=http://server.vmproj.%s\n' "$t" >"$root/apps/server/.env"
cd "$root" || exit 1
body() { curl -k -s --max-time 30 "http://$1/"; }

check "20.1 lerd link at the root links every app" bash -c 'lerd link --yes </dev/null >/dev/null 2>&1'
check_out "20.1 [partial] each app is named for the project" "vmproj-edge.*vmproj-server.*vmproj-web" bash -c 'lerd sites | grep vmproj- | awk "{print \$1 == \"↳\" ? \$3 : \$1}" | sort | tr "\n" " "'
check_out "20.1 [partial] the entry answers on the project's domain" "^edge vmproj\.$t$" body "vmproj.$t"
check_out "20.2 another app answers under the project's domain" "^web web\.vmproj\.$t$" body "web.vmproj.$t"
check_out "20.2 [partial] an app's instance answers under the app's name, as that instance" "^eu$" body "eu.server.vmproj.$t"
check_out "20.10 the root's values reach the entry's .env" "^WEB_ORIGIN=\"?http://web\.vmproj\.$t\"?$" grep '^WEB_ORIGIN=' apps/edge/.env
check_out "20.10 [partial] and its running dev server, an instance's domain among them" "^http://web\.vmproj\.$t eu\.server\.vmproj\.$t$" curl -s --max-time 30 "http://vmproj.$t/values"
# Securing web moves its URL, which the entry's value names.
secured_value_restarts() {
	local before
	before=$(systemctl --user show lerd-app-vmproj-edge -p ActiveEnterTimestampMonotonic --value)
	lerd secure vmproj-web </dev/null >/dev/null 2>&1 || return 1
	grep -Eq "^WEB_ORIGIN=\"?https://web\.vmproj\.$t\"?$" apps/edge/.env || return 1
	sleep 3
	[ "$(systemctl --user show lerd-app-vmproj-edge -p ActiveEnterTimestampMonotonic --value)" != "$before" ] &&
		curl -s --max-time 30 "http://vmproj.$t/values" | grep -q "^https://web\.vmproj\.$t "
}
if [ "$t" = localhost ]; then
	skip "20.11 securing an app rewrites the entry's value and restarts its dev server" "the guest serves .localhost over http"
else
	check "20.11 securing an app rewrites the entry's value and restarts its dev server" secured_value_restarts
	lerd unsecure vmproj-web </dev/null >/dev/null 2>&1
fi
check_out "20.12 lerd sites lists the apps under a row naming the project" "^project vmproj +vmproj-edge " bash -c 'lerd sites | grep -A1 "^project vmproj" | tr "\n" " "'
check_out "20.24 lerd project list at the root lists the apps, the entry first" "^ +edge +apps/edge +vmproj\\.$t +entry .* server +apps/server +server\\.vmproj\\.$t .* web +apps/web +web\\.vmproj\\.$t" bash -c 'lerd project list </dev/null | tr "\\n" " "'
check_out "20.13 an app's instance takes the root's value over its own URL" "^http://vmproj\.$t$" curl -s --max-time 30 "http://eu.server.vmproj.$t/app-url.php"
check "20.3 each app's .lerd.yaml carries its domain in the project" bash -c "grep -q '^  - vmproj$' apps/edge/.lerd.yaml && grep -q '^  - server.vmproj$' apps/server/.lerd.yaml"
check_out "20.4 lerd link inside an app keeps its name and domain" "vmproj-server +server\.vmproj\.$t" bash -c "cd apps/server && lerd link --yes </dev/null >/dev/null 2>&1; lerd sites | grep vmproj-server"
check_out "20.5 lerd group remove in an app refuses and names the project" 'app of project "vmproj"' bash -c 'cd apps/server && lerd group remove </dev/null 2>&1'
check "20.6 lerd pause at the root pauses every app" bash -c "lerd pause </dev/null >/dev/null 2>&1 && [ \"\$(lerd sites | grep vmproj- | grep -c paused)\" = 3 ]"
check "20.6 [partial] lerd unpause at the root brings them back" bash -c "lerd unpause </dev/null >/dev/null 2>&1 && [ \"\$(lerd sites | grep vmproj- | grep -c paused)\" = 0 ]"
ui=http://127.0.0.1:7073/api/sites/web.vmproj.$t
# lerd reports the resolved path; on bazzite /home is a link to /var/home.
check_out "20.15 the dashboard's project names the entry and the full path of the root .lerd.yaml" "\"root\":\"$(readlink -f "$root")/\\.lerd\\.yaml\".*\"name\":\"edge\",\"site\":\"vmproj-edge\",\"path\":\"apps/edge\",\"entry\":true" curl -s "$ui/project"
check_out "20.15 [partial] a value saved there is written to the root and reaches the entry's .env" '"ok": ?true' curl -s -X POST -H X-Lerd-CSRF:1 -H Content-Type:application/json -d '{"values":{"WEB_ORIGIN":"{{web.url}}","EU_HOST":"{{server.eu.domain}}","API":"{{server.url}}"}}' "$ui/project:values?name=edge"
check_out "20.15 [partial] and the link applies it" "^API=\"?http://server\\.vmproj\\.$t\"?$" grep '^API=' apps/edge/.env
dashboard_entry() {
	curl -s --max-time 300 -X POST -H X-Lerd-CSRF:1 "$ui/project:entry?name=web" | grep -Eq '"ok": ?true' &&
		wait_for 60 bash -c "[ \"\$(curl -k -s --max-time 30 http://vmproj.$t/)\" = 'web vmproj.$t' ]" &&
		wait_for 60 bash -c "[ \"\$(curl -k -s --max-time 30 http://edge.vmproj.$t/)\" = 'edge edge.vmproj.$t' ]"
}
check "20.15 [partial] Make entry moves the entry of the linked project to web, the old entry under it" dashboard_entry
cli_entry() {
	lerd project entry edge --yes </dev/null >/dev/null 2>&1 &&
		wait_for 60 bash -c "[ \"\$(curl -k -s --max-time 30 http://vmproj.$t/)\" = 'edge vmproj.$t' ]" &&
		wait_for 60 bash -c "[ \"\$(curl -k -s --max-time 30 http://web.vmproj.$t/)\" = 'web web.vmproj.$t' ]"
}
check "20.22 lerd project entry at the root moves the entry back" cli_entry
cp .lerd.yaml /tmp/lerd-vm-project.yaml
sed -i -e '/^  web:$/,/^    path: apps\/web$/d' -e '/WEB_ORIGIN/d' .lerd.yaml
check_out "20.7 an app taken out of apps: goes back to a domain of its own" "^vmproj-web +web\.$t" bash -c "lerd link --yes </dev/null >/dev/null 2>&1; lerd sites | grep vmproj-web"
cp /tmp/lerd-vm-project.yaml .lerd.yaml
lerd link --yes </dev/null >/dev/null 2>&1
sleep 35 # the watcher learns a newly linked root on its 30-second sweep
sed -i -e '/^  web:$/,/^    path: apps\/web$/d' -e '/WEB_ORIGIN/d' .lerd.yaml
check "20.9 the watcher applies an edit to apps: without a lerd link" wait_for 60 bash -c "lerd sites | grep -Eq '^vmproj-web +web\.$t'"
cp /tmp/lerd-vm-project.yaml .lerd.yaml && rm -f /tmp/lerd-vm-project.yaml
check "20.9 [partial] and puts a listed app back under the project" wait_for 60 bash -c "lerd sites | grep -Eq 'grp vmproj-web +web\.vmproj\.$t'"
check "20.8 lerd unlink at the root unlinks every app" bash -c "lerd unlink </dev/null >/dev/null 2>&1 && ! lerd sites | grep -q vmproj-"
check "20.8 [partial] and leaves each app's domain in its .lerd.yaml" bash -c "grep -q '^  - web.vmproj$' apps/web/.lerd.yaml"
# The run goes on in lerd-ui, so the check waits for it to end, not for the sites.
dashboard_link() {
	curl -s -X POST -H X-Lerd-CSRF:1 -H Content-Type:application/json -d "{\"kind\":\"link\",\"dir\":\"$root\"}" http://127.0.0.1:7073/api/runs >/dev/null &&
		wait_for 120 bash -c "! curl -s 'http://127.0.0.1:7073/api/runs?dir=$root' | grep -q '\"status\":\"running\"'" &&
		curl -s "http://127.0.0.1:7073/api/runs?dir=$root" | grep -q '"status":"done"' &&
		[ "$(lerd sites | grep -c vmproj-)" = 3 ]
}
check "20.16 the dashboard links the project's root as lerd link does there" dashboard_link
check_out "20.16 [partial] with the entry on the project's domain" "^edge vmproj\\.$t$" body "vmproj.$t"
lerd unlink </dev/null >/dev/null 2>&1
printf 'instances:\n  web: {}\n' >>apps/edge/.lerd.yaml
check_out "20.14 lerd link at the root refuses an app an instance of the entry answers as, before linking any" "an instance of the entry app edge serves.* 0 ?$" bash -c 'lerd link --yes </dev/null 2>&1; lerd sites | grep -c vmproj-'
cd "$PROJECTS" && rm -rf "$root"

# A project started from a site: the main app at the repository's root, linked
# first as any site, then the other apps added to it.
mono=$PROJECTS/vmmono
rm -rf "$mono"
mkdir -p "$mono/public" "$mono/apps/api/public" "$mono/apps/web/public" "$mono/apps/edge"
printf '<?php echo "main " . $_SERVER["HTTP_HOST"];\n' >"$mono/public/index.php"
for app in api web; do
	printf '<?php echo "%s " . $_SERVER["HTTP_HOST"];\n' "$app" >"$mono/apps/$app/public/index.php"
done
git -C "$mono" init -q
cd "$mono" || exit 1
lerd link --yes </dev/null >/dev/null 2>&1
started() {
	lerd project add api apps/api </dev/null >/dev/null 2>&1 &&
		grep -q '^project: vmmono$' .lerd.yaml &&
		[ "$(body "vmmono.$t")" = "main vmmono.$t" ] &&
		[ "$(body "api.vmmono.$t")" = "api api.vmmono.$t" ]
}
check "20.17 lerd project add in a site starts a project with it as the entry on its domain" started
check_out "20.17 [partial] the site keeps its name as the entry" "^vmmono +vmmono\.$t" bash -c 'lerd sites | grep -E "^vmmono "'
taken_over() {
	(cd apps/web && lerd link --yes </dev/null >/dev/null 2>&1) &&
		lerd project add web apps/web </dev/null >/dev/null 2>&1 &&
		lerd sites | grep -Eq "grp web +web\.vmmono\.$t" &&
		[ "$(body "web.vmmono.$t")" = "web web.vmmono.$t" ]
}
check "20.18 an app already linked on its own is taken over under its own name" taken_over
values_set() {
	lerd project values web API_URL={{api.url}} </dev/null >/dev/null 2>&1 &&
		grep -Eq "API_URL: ['\"]?\{\{api\.url\}\}" .lerd.yaml &&
		[ "$(lerd project values web </dev/null)" = "API_URL={{api.url}}" ]
}
check "20.25 lerd project values sets an app's value in the root and lists it" values_set
# A value naming api would keep api in the project, so it goes again: KEY= drops it.
check "20.25 [partial] KEY= drops the value" bash -c 'lerd project values web API_URL= </dev/null >/dev/null 2>&1 && ! grep -q API_URL .lerd.yaml'
# A host-proxy app, added without a terminal: --yes approves its dev command.
mkdir -p apps/orders
printf '{"name":"orders","private":true,"scripts":{"start:dev":"node server.js"},"dependencies":{"@nestjs/core":"^12.0.0"}}\n' >apps/orders/package.json
printf 'require("http").createServer((q,s)=>s.end("orders")).listen(process.env.PORT||3000);\n' >apps/orders/server.js
proxy_added() {
	lerd project add --yes orders apps/orders </dev/null >/dev/null 2>&1 &&
		wait_for 60 bash -c "[ \"\$(curl -s --max-time 10 http://orders.vmmono.$t/)\" = orders ]"
}
check "20.26 lerd project add --yes adds a host-proxy app, which answers under the project" proxy_added
lerd project remove orders </dev/null >/dev/null 2>&1
lerd unlink vmmono-orders </dev/null >/dev/null 2>&1
rm -rf apps/orders
check_out "20.19 lerd project remove gives an app a domain of its own" "^vmmono-api +api\.$t" bash -c "lerd project remove api </dev/null >/dev/null 2>&1; lerd sites | grep vmmono-api"
# --all secures the entry too, so the check reads lerd sites, not the bodies.
setup_root() {
	lerd unlink </dev/null >/dev/null 2>&1 &&
		lerd setup --all --skip-open </dev/null >/dev/null 2>&1 &&
		lerd sites | grep -Eq "^vmmono +vmmono\.$t" &&
		lerd sites | grep -Eq "grp web +web\.vmmono\.$t"
}
check "20.21 lerd setup at a project's root links every app, as lerd link there does" setup_root
lerd unlink </dev/null >/dev/null 2>&1
lerd unlink vmmono-api </dev/null >/dev/null 2>&1
rm -rf .lerd.yaml public apps/web/.lerd.yaml
printf '#!/usr/bin/env php\n' >apps/edge/artisan
check_out "20.20 [partial] the dashboard's link wizard names the apps before the root is linked" '"monorepo_apps":\["apps/edge"\]' curl -s "http://127.0.0.1:7073/api/project/questions?dir=$mono"
check_out "20.20 lerd link at a monorepo's root names its apps and points to lerd project add" "This folder holds an app, in apps/edge: link it there as the main app.*lerd project add" bash -c 'lerd link --yes </dev/null 2>&1 | tr "\n" " "'
check "20.27 and links nothing there" bash -c '! lerd sites | grep -Eq "^vmmono +"'
# Named, the root links as a plain site; a root file written by hand takes it over.
lerd link vmmono --yes </dev/null >/dev/null 2>&1
printf 'project: vmmono\napps:\n  edge:\n    path: apps/edge\n    entry: true\n' >.lerd.yaml
root_taken() {
	lerd link --yes </dev/null >/dev/null 2>&1 &&
		lerd sites | grep -Eq "^vmmono-edge +vmmono\\.$t" &&
		! lerd sites | grep -Eq "^vmmono +"
}
check "20.23 lerd link at a root linked as a plain site unlinks it and links the apps" root_taken
lerd unlink </dev/null >/dev/null 2>&1
cd "$PROJECTS" && rm -rf "$mono"
