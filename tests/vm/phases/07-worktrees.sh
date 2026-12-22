#!/usr/bin/env bash
# Phase 7, git worktrees, through the wrapper, bare git and MCP.
source "$(dirname "$0")/../lib.sh"
need_demo_mysql
cd "$DEMO_DIR" || exit 1
name=$(site_name "$DEMO_DIR")
scheme=https
[ "$(tld)" = localhost ] && scheme=http
parent_url="$scheme://$(site_host "$DEMO_DIR")"
tag=$(date +%s | tail -c 5)
x=vmx$tag y=vmy$tag i=vmi$tag
wt() { printf '%s/%s-%s' "$DEMO_DIR" "$(basename "$DEMO_DIR")" "$1"; }
wt_url() { printf '%s://%s' "$scheme" "$(site_host "$(wt "$1")")"; }
db=$(grep '^DB_DATABASE=' .env | cut -d= -f2)
# The site's own database container: phase 5 may have moved it off lerd-mysql.
dbc=$(grep '^DB_HOST=' .env | cut -d= -f2)
case $dbc in lerd-*) ;; *) dbc=lerd-mysql ;; esac
mysql_q() { podman exec "$dbc" mysql -h127.0.0.1 -uroot -plerd -N -e "$1" 2>/dev/null; }
git rev-parse --git-dir >/dev/null 2>&1 || { git init -q && git add -A && git -c user.email=t@t -c user.name=t commit -qm init; }

# The questions come after the dependency install, so wait for them.
prompts=$(PTY_ENTER_AT='frontend assets' PTY_UNTIL='database|isolat' pty_output 300 lerd worktree add -b "vmp$tag")
echo "$prompts"
check "7.1 the wrapper prompts for DB isolation and the frontend build" bash -c 'grep -qiE "database|isolat" <<<"$1" && grep -qiE "build|asset|vite" <<<"$1"' _ "$prompts"
lerd worktree remove --force "$(wt "vmp$tag")" </dev/null >/dev/null 2>&1
git branch -q -D "vmp$tag" 2>/dev/null

check "lerd worktree add -b $x" lerd worktree add -b "$x"
check "7.2 the checkout lands inside the project and the parent stays clean" bash -c "test -d '$(wt "$x")' && ! git status --porcelain | grep -q '$x'"
check "7.9 lerd worktree wait returns once settled" lerd worktree wait "$(wt "$x")" --timeout 10m
check "7.3 dependencies install, env is seeded, a vhost appears" bash -c "test -d '$(wt "$x")/vendor' && test -f '$(wt "$x")/.env' && ls ~/.local/share/lerd/nginx/conf.d | grep -q '$x'"
check_out "7.4 lerd sites lists the worktree site" "$x" lerd sites
expect_200 7.5 "$(wt_url "$x")"
check_out "7.7 with a shared DB the worktree uses the parent's schema" "^DB_DATABASE=$db\$" grep ^DB_DATABASE= "$(wt "$x")/.env"
(cd "$(wt "$x")" && lerd worker start vite </dev/null >/dev/null 2>&1)
check_out "7.8 [partial] the worktree's asset worker is its own unit on its own port" "lerd-vite-$name-.*$x" bash -c "systemctl --user list-units 'lerd-vite-*' --no-legend"

mkdir -p "$(wt "$x")/emptypkg"
check "7.10 [partial] a worktree whose package.json declares nothing settles" bash -c "cd '$(wt "$x")' && lerd worktree wait '$(wt "$x")' --timeout 3m"

bare_since=$(date '+%Y-%m-%d %H:%M:%S')
git worktree add -q "$(wt "$y")" -b "$y"
check "7.11 lerd worktree setup finishes a plain git worktree" bash -c "cd '$(wt "$y")' && lerd worktree setup --db share"
check_not "7.34 the watcher sets a plain git worktree up under its branch, never as detached" 'Worktree added: detached' journalctl --user -u lerd-watcher --since "$bare_since" --no-pager -o cat
# Setup waits on the watcher's install lock; where /home is a link the two spelled the path apart.
check "7.30 lerd worktree setup returns only once the worktree's own npm install is done" bash -c "cd '$(wt "$y")' && test node_modules/.package-lock.json -nt package-lock.json"
expect_200 "7.12 [partial]" "$(wt_url "$y")"

check "stop and start" bash -c 'lerd stop && lerd start'
expect_200 "$(wt_url "$x")"
expect_200 "7.13 [partial]" "$(wt_url "$y")"

# Only the remove's own window: the stop/start above restarts the queue by design.
t=$(journal_now)
check "lerd worktree remove the bare one" lerd worktree remove "$(wt "$y")"
check_out "7.14 [partial] units stop before git and nothing restart-loops" '^0$' bash -c "sleep 10; journalctl --user --since '$t' -u 'lerd-*' | grep -c 'Scheduled restart' || true"

check "an isolated worktree: add" lerd worktree add -b "$i"
lerd worktree wait "$(wt "$i")" --timeout 10m </dev/null >/dev/null 2>&1
check "lerd db:isolate --source main" bash -c "cd '$(wt "$i")' && lerd db:isolate --source main"
idb=$(grep '^DB_DATABASE=' "$(wt "$i")/.env" | cut -d= -f2)
check "the isolated schema exists" bash -c "podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null | grep -qx '$idb'"
check "the worktree env points at it" bash -c "[ '$idb' != '$db' ]"
check "db_isolated is in the worktree's .lerd.local.yaml" grep -q 'db_isolated: true' "$(wt "$i")/.lerd.local.yaml"
check_not "7.6 the committed .lerd.yaml is untouched" 'lerd.yaml' git -C "$(wt "$i")" status --porcelain
check_out "7.17 db:isolate --source main clones into <parent_db>_<branch>" "^${db}_" echo "$idb"
check "7.18 a bare db:isolate starts the schema empty" bash -c "cd '$(wt "$i")' && lerd db:share && lerd db:isolate && [ \"\$(podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=\"$idb\"' 2>/dev/null)\" = 0 ]"
check "7.20 lerd db:share puts the worktree back on the parent's schema" bash -c "cd '$(wt "$i")' && lerd db:share && grep -q '^DB_DATABASE=$db\$' .env"
expect_200 "$(wt_url "$i")"
# What the local file holds once lerd removed its last key.
echo '{}' >"$(wt "$i")/.lerd.local.yaml"
check "isolate again from main" bash -c "cd '$(wt "$i")' && lerd db:isolate --source main"
check "7.33 an emptied .lerd.local.yaml is written back as plain YAML, not in braces" grep -qx 'db_isolated: true' "$(wt "$i")/.lerd.local.yaml"
check "7.19 db:isolate --source <branch> clones from another isolated worktree" bash -c "cd '$(wt "$x")' && lerd db:isolate --source '$i' && grep -q '^DB_DATABASE=${db}_' .env"
(cd "$(wt "$x")" && lerd db:share </dev/null >/dev/null 2>&1)
# Each isolate or share restarts the worktree's Vite worker, and systemd allows
# five starts in ten seconds unless lerd clears its counter first.
vite_unit=$(systemctl --user list-units 'lerd-vite-*' --no-legend --plain | awk '{print $1}' | grep -m1 -- "$x")
check "7.38 isolating and sharing three times in a row keeps the worktree's Vite worker running" bash -c "cd '$(wt "$x")' && for n in 1 2 3; do lerd db:isolate && lerd db:share || exit 1; done; systemctl --user is-active --quiet '$vite_unit'"
orig_port=$(podman port "$dbc" 3306/tcp 2>/dev/null | head -1 | awk -F: '{print $NF}')
check "lerd service port ${dbc#lerd-} 3317" lerd service port "${dbc#lerd-}" 3317
# On the container runtime the env names lerd-mysql:3306 inside the network,
# so moving the published port changes nothing; parent and worktree must agree.
check "7.21 [partial] after a port move the worktree's DB settings still match the parent's" bash -c "[ \"\$(grep -E '^DB_(HOST|PORT)=' '$(wt "$x")/.env')\" = \"\$(grep -E '^DB_(HOST|PORT)=' .env)\" ]"
expect_200 "$(wt_url "$x")"
lerd service port "${dbc#lerd-}" "${orig_port:-3306}" </dev/null >/dev/null 2>&1
expect_200 "$(wt_url "$x")"

check "remove the isolated one keeping its database" lerd worktree remove "$(wt "$i")"
check "7.15 [partial] the preserved schema is still there to reuse" bash -c "podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null | grep -qx '$idb'"
lerd worktree add "$(wt "$i")" "$i" </dev/null >/dev/null 2>&1
lerd worktree wait "$(wt "$i")" --timeout 10m </dev/null >/dev/null 2>&1
check_out "7.16 removing with drop-database on drops the schema" 'isolated_db_dropped\\?": ?true' mcp_call worktree "{\"action\":\"remove\",\"site\":\"$name\",\"branch\":\"$i\",\"keep_db\":false,\"force\":true}"
check_not "the schema is gone" "^$idb\$" bash -c "podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null"

echo 'vm-include' >vm-include.txt
grep -q '^vm-include.txt$' .gitignore 2>/dev/null || echo 'vm-include.txt' >>.gitignore
echo 'tools: {}' >mise.toml
grep -q '^mise.toml$' .gitignore || echo 'mise.toml' >>.gitignore
cp .lerd.yaml /tmp/lerd-vm-lerd.yaml
printf 'worktree_include:\n  - vm-include.txt\n  - mise.toml\n' >>.lerd.yaml
check "a worktree with worktree_include" lerd worktree add -b "vmw$tag"
lerd worktree wait "$(wt "vmw$tag")" --timeout 10m </dev/null >/dev/null 2>&1
check "7.22 paths under worktree_include are copied in" test -f "$(wt "vmw$tag")/vm-include.txt"
check "7.23 [partial] a gitignored mise.toml reaches the new worktree" test -f "$(wt "vmw$tag")/mise.toml"
lerd worktree remove --force "$(wt "vmw$tag")" </dev/null >/dev/null 2>&1
cp /tmp/lerd-vm-lerd.yaml .lerd.yaml
rm -f /tmp/lerd-vm-lerd.yaml vm-include.txt mise.toml

todo "7.24 a SQLite project's worktree gets its own database file" "needs the SQLite project fixture"
check_out "7.25 MCP worktree add returns ready with setup done" 'ready\\?": ?true' mcp_call worktree "{\"action\":\"add\",\"site\":\"$name\",\"branch\":\"vmm$tag\",\"base\":\"HEAD\"}"
expect_200 "$(wt_url "vmm$tag")"
todo "7.26 worktree.migrations picks share / clone / empty with its reason" "needs branches that add or lack migrations"
todo "7.35 a long branch's isolated schema stays within the identifier limit" "needs a site whose database name is 13 characters or longer"

# Two branches cut to one name: each serves its own checkout on its own database,
# and an assistant removing the second must leave the first.
long="vml$tag/ticket-1234-implement-the-new-checkout-flow-for"
for b in paypal stripe; do
	check "a long branch: add $b" lerd worktree add -b "$long-$b" "$DEMO_DIR-$b$tag"
	(cd "$DEMO_DIR-$b$tag" && lerd db:isolate --source main </dev/null >/dev/null 2>&1)
	echo "$b$tag" >"$DEMO_DIR-$b$tag/public/which.txt"
done
# From the env: lerd sites shortens a domain this long.
long_url() { grep '^APP_URL=' "$DEMO_DIR-$1$tag/.env" | cut -d= -f2; }
long_db() { grep '^DB_DATABASE=' "$DEMO_DIR-$1$tag/.env"; }
check_out "7.36 the first of two lookalike branches serves its own checkout" "^paypal$tag\$" curl -sk "$(long_url paypal)/which.txt"
check_out "7.36 [partial] so does the second" "^stripe$tag\$" curl -sk "$(long_url stripe)/which.txt"
check "7.36 [partial] each has a database of its own" bash -c '[ "$1" != "$2" ] && [ "$1" != "DB_DATABASE=$3" ] && [ "$2" != "DB_DATABASE=$3" ]' _ "$(long_db paypal)" "$(long_db stripe)" "$db"
mcp_call worktree "{\"action\":\"remove\",\"site\":\"$name\",\"branch\":\"$long-stripe\",\"keep_db\":false,\"force\":true}"
check "7.37 removing the second over MCP leaves the first and its database" bash -c "[ ! -d '$DEMO_DIR-stripe$tag' ] && [ -d '$DEMO_DIR-paypal$tag' ] && podman exec '$dbc' mysql -h127.0.0.1 -uroot -plerd -N -e 'SHOW DATABASES' 2>/dev/null | grep -qx '$(long_db paypal | cut -d= -f2)'"
(cd "$DEMO_DIR-paypal$tag" && lerd db:share </dev/null >/dev/null 2>&1)
lerd worktree remove --force "$DEMO_DIR-paypal$tag" </dev/null >/dev/null 2>&1
git branch -q -D "$long-paypal" "$long-stripe" 2>/dev/null

for b in "$x" "vmm$tag" "vmw$tag"; do lerd worktree remove --force "$(wt "$b")" </dev/null >/dev/null 2>&1; done
git branch -q -D "$x" "$y" "$i" "vmm$tag" "vmw$tag" 2>/dev/null
expect_200 7.27 "$parent_url"
# A branch requiring a newer installed PHP than the site runs: the switch moves
# the site onto it before composer install. Phase 4 leaves 8.3 and 8.5 built.
# --force: the demo's lock can already need more than 8.3 (Symfony 8.2 wants 8.4.1).
api() { curl -s -X "$1" -H 'X-Lerd-CSRF: 1' "http://127.0.0.1:7073$2"; }
home=$(git symbolic-ref --short HEAD) was=$(cat .php-version 2>/dev/null)
check_out "the site starts on 8.3" 'PHP +8\.3' bash -c 'lerd isolate 8.3 --force </dev/null >/dev/null 2>&1; lerd which'
git switch -q -c "vmphp$tag" && python3 -c 'import json; f="composer.json"; d=json.load(open(f)); d.setdefault("require", {})["php"]=">=8.5"; json.dump(d, open(f, "w"), indent=4)' && git -c user.email=t@t -c user.name=t commit -qm "require php 8.5" composer.json && git switch -q "$home"
check_out "7.28 a branch switch moves the site onto the PHP the branch requires before composer" 'PHP switched to 8\.5' api POST "/api/sites/branch-switch?domain=$(site_host "$DEMO_DIR")&branch=vmphp$tag&composer=1"
check_out "the site now runs 8.5" 'PHP +8\.5' lerd which
expect_200 "7.28 [partial]" "$parent_url"
git switch -q "$home" && git checkout -q -- .php-version .lerd.yaml && git branch -q -D "vmphp$tag"
lerd isolate "${was:-8.3}" </dev/null >/dev/null 2>&1

# nvm gets no npm shim in lerd's bin dir, so a worktree's npm has to go through
# the manager. A fresh install marker shows npm ci ran rather than being seeded.
node_manager() { lerd node:manager </dev/null 2>/dev/null | awk '/manager:/ {print $NF}'; }
if [ -s "$HOME/.nvm/nvm.sh" ]; then
	manager_before=$(node_manager)
	# Under mise or fnm npm already worked, so 7.29 means nothing unless nvm is active.
	if lerd node:manager nvm </dev/null >/dev/null 2>&1 && [ "$(node_manager)" = nvm ]; then
		git worktree add -q "$(wt "vmn$tag")" -b "vmn$tag"
		check_not "with nvm, lerd worktree setup runs npm without a failure" 'failed|timed out' bash -c "cd '$(wt "vmn$tag")' && lerd worktree setup --db share --build script:build"
		check "7.29 with nvm, a worktree's npm install and asset build run" bash -c "cd '$(wt "vmn$tag")' && test node_modules/.package-lock.json -nt package-lock.json && test -f public/build/manifest.json"
		lerd worktree remove --force "$(wt "vmn$tag")" </dev/null >/dev/null 2>&1
		git branch -q -D "vmn$tag" 2>/dev/null
	else
		_fail "7.29 with nvm, a worktree's npm install and asset build run" "lerd node:manager nvm did not make nvm the manager"
	fi
	lerd node:manager "${manager_before:-mise}" </dev/null >/dev/null 2>&1
else
	skip "7.29 with nvm, a worktree's npm install and asset build run" "nvm is not installed; phase 2 installs it"
fi

host=$(site_host "$DEMO_DIR")
cp .lerd.yaml /tmp/lerd-vm-lerd.yaml && cp .env /tmp/lerd-vm-env
printf 'env_overrides:\n  APP_URL: "{{scheme}}://app.{{domain}}"\n  SESSION_DOMAIN: ".{{domain}}"\n  VM_ASSET_URL: "{{scheme}}://cdn.{{domain}}"\n  VM_BRANCH_DB: "{{parent}}_{{branch}}"\n' >>.lerd.yaml
check "7.31 lerd env applies env_overrides to the main checkout, less a {{branch}} value" bash -c "lerd env >/dev/null 2>&1 && grep -qx 'SESSION_DOMAIN=.$host' .env && ! grep -q '^VM_BRANCH_DB=' .env"
check "a worktree with env_overrides" lerd worktree add -b "vmo$tag"
check "7.31 [partial] the worktree resolves both for its own domain" bash -c "grep -qx 'SESSION_DOMAIN=.vmo$tag.$host' '$(wt "vmo$tag")/.env' && grep -q '^VM_BRANCH_DB=.*_vmo$tag\$' '$(wt "vmo$tag")/.env'"
check "7.31 [partial] lerd env inside the worktree keeps the URL env_overrides gives it" bash -c "cd '$(wt "vmo$tag")' && lerd env >/dev/null 2>&1 && grep -qx 'APP_URL=$scheme://app.vmo$tag.$host' .env"
if [ "$scheme" = https ]; then
	check "7.31 [partial] lerd unsecure moves an env_overrides value to http in the main checkout" bash -c "lerd unsecure >/dev/null 2>&1 && grep -qx 'VM_ASSET_URL=http://cdn.$host' .env"
	check "7.31 [partial] and moves the worktree's env_overrides URL to http at once" grep -qx "APP_URL=http://app.vmo$tag.$host" "$(wt "vmo$tag")/.env"
	(cd "$(wt "vmo$tag")" && lerd env:override APP_URL=http://localhost:8000 && lerd env) </dev/null >/dev/null 2>&1
	check "7.31 [partial] a URL the worktree's own override file pins survives lerd secure and unsecure" bash -c "pinned() { grep -qx 'APP_URL=http://localhost:8000' '$(wt "vmo$tag")/.env'; }; pinned && lerd secure >/dev/null 2>&1 && pinned && lerd unsecure >/dev/null 2>&1 && pinned"
	lerd secure </dev/null >/dev/null 2>&1
fi
lerd worktree remove --force "$(wt "vmo$tag")" </dev/null >/dev/null 2>&1
git branch -q -D "vmo$tag" 2>/dev/null
key=$(grep '^APP_KEY=' .env)
printf '  APP_KEY: ""\n' >>.lerd.yaml
check "7.31 [partial] an empty APP_KEY in env_overrides leaves the main checkout's key in place" bash -c "[ -n '${key#APP_KEY=}' ] && lerd env >/dev/null 2>&1 && grep -Fqx '$key' .env"
printf '  DB_CONNECTION: vmskipped\n' >>.lerd.yaml
check_out "7.31 [partial] lerd env skips a connection key env_overrides sets in the main checkout" 'DB_CONNECTION, skipped in the main checkout' bash -c "lerd env 2>&1; ! grep -q '^DB_CONNECTION=vmskipped' .env"
cp /tmp/lerd-vm-lerd.yaml .lerd.yaml && cp /tmp/lerd-vm-env .env
rm -f /tmp/lerd-vm-lerd.yaml /tmp/lerd-vm-env

# A site at admin.<name> next to one at <name>: removing the outer site's worktree
# and unlinking it must leave the inner site's worktree serving its own checkout.
nest=$PROJECTS/vmnest$tag
for s in outer inner; do
	mkdir -p "$nest/$s/public" && echo "<?php echo '$s-main';" >"$nest/$s/public/index.php"
	git -C "$nest/$s" init -q && git -C "$nest/$s" add -A && git -C "$nest/$s" -c user.email=t@t -c user.name=t commit -qm init
done
(cd "$nest/outer" && lerd link "vmnest$tag") </dev/null >/dev/null 2>&1
(cd "$nest/inner" && lerd link "admin.vmnest$tag") </dev/null >/dev/null 2>&1
confd=~/.local/share/lerd/nginx/conf.d
inner_wt=$(host "vmnb$tag.admin.vmnest$tag") outer_wt=$(host "vmnc$tag.vmnest$tag")
git -C "$nest/inner" worktree add -q "$nest/inner-vmnb$tag" -b "vmnb$tag"
echo "<?php echo 'inner-branch';" >"$nest/inner-vmnb$tag/public/index.php"
git -C "$nest/outer" worktree add -q "$nest/outer-vmnc$tag" -b "vmnc$tag"
check "the nested and outer worktree vhosts appear" wait_for 120 test -f "$confd/$inner_wt.conf" -a -f "$confd/$outer_wt.conf"
# The vhost file lands before nginx reloads it, so wait until it serves the branch.
check "and the nested worktree serves its branch" wait_for 30 bash -c "[ \"\$(curl -k -s --max-time 10 http://$inner_wt)\" = inner-branch ]"
git -C "$nest/outer" worktree remove --force "$nest/outer-vmnc$tag"
wait_for 120 test ! -f "$confd/$outer_wt.conf"
check_out "7.32 [partial] removing the outer site's worktree leaves the nested site's worktree serving its branch" '^inner-branch$' curl -k -s --max-time 30 "http://$inner_wt"
(cd "$nest/outer" && lerd unlink) </dev/null >/dev/null 2>&1
check_out "7.32 unlinking the outer site leaves the nested site's worktree serving its branch" '^inner-branch$' curl -k -s --max-time 30 "http://$inner_wt"
git -C "$nest/inner" worktree remove --force "$nest/inner-vmnb$tag" 2>/dev/null
(cd "$nest/inner" && lerd unlink) </dev/null >/dev/null 2>&1
rm -rf "$nest"
