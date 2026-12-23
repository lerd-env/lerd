#!/usr/bin/env bash
# Phase 15, plugins. Stands on its own: it installs the build in ~/rc when lerd
# is gone (a full run reaches it after phase 13's uninstall) and links a plain
# PHP site of its own, so `vm.sh run <guest> 15` works on any guest.
source "$(dirname "$0")/../lib.sh"
need_lerd

SITE_DIR=$PROJECTS/vmplugsite
W=$HOME/lerd-vm/plugins-work
PDIR=$HOME/.local/share/lerd/plugins
DATA=$HOME/.local/share/lerd/plugin-data
UI=http://127.0.0.1:7073
CATPORT=18765
SHARE_BINARY=$HOME/.local/bin/lerd-vmshare-test

# A run left half way leaves plugins, a service and a catalog server behind.
cleanup() {
	for p in vmplug vmcopy vmbroken vmsvc vmcat vmnew vmsched vmterm vmshare vmmail vmproc vmsite vmweb vmbak; do lerd plugin remove "$p" </dev/null >/dev/null 2>&1; done
	rm -f "$SHARE_BINARY"
	if [ -d "$PROJECTS/vmsitegone" ]; then
		(cd "$PROJECTS/vmsitegone" && lerd unlink </dev/null >/dev/null 2>&1)
		rm -rf "${PROJECTS:?}/vmsitegone"
	fi
	lerd service remove vmplugcache </dev/null >/dev/null 2>&1
	lerd service remove vmplugweb --purge </dev/null >/dev/null 2>&1
	pkill -f "http.server $CATPORT" 2>/dev/null
	if [ -f "$HOME/.config/systemd/user/lerd-ui.service.d/vm-catalog.conf" ]; then
		rm -f "$HOME/.config/systemd/user/lerd-ui.service.d/vm-catalog.conf"
		systemctl --user daemon-reload && systemctl --user restart lerd-ui
	fi
}
cleanup
rm -rf "$HOME/lerd-vm/plugins-work"
mkdir -p "$W" "$SITE_DIR"

# write_plugin <dir> <plugin.yaml body> [file body...]: a folder plugin; extra
# arguments come in pairs of a relative path and its body, made executable.
write_plugin() {
	local dir=$1
	mkdir -p "$dir/bin"
	printf '%s' "$2" >"$dir/plugin.yaml"
	shift 2
	while [ $# -ge 2 ]; do
		mkdir -p "$(dirname "$dir/$1")"
		printf '%s' "$2" >"$dir/$1"
		chmod +x "$dir/$1"
		shift 2
	done
}
mcp_tools() {
	printf '%s\n%s\n' \
		'{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"lerd-vm","version":"1"}}}' \
		'{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | timeout 60 lerd mcp 2>/dev/null | grep '"id":2'
}
export -f mcp_tools
# manager <python expression on p>: prints the vmplug row of the plugin
# manager's answer when the expression holds for it.
manager() {
	python3 -c "import json,sys
p = next((x for x in json.load(sys.stdin) if x['name'] == 'vmplug'), {})
print(json.dumps(p)) if ($1) else sys.exit(1)" <<<"$(curl -fsS "$UI/api/plugin-manager")"
}

check "15.1 lerd plugin new writes a plugin" lerd plugin new vmplug
check_out "15.1 lerd plugin list shows it loaded" 'vmplug +0\.1\.0' lerd plugin list

# The site is linked after the plugin exists, so its site.linked hook fires.
printf '<!doctype html><html><head><title>vmplug</title></head><body>plugins</body></html>\n' >"$SITE_DIR/index.php"
check "15.7 [partial] the plugin's site gets linked" bash -c "cd '$SITE_DIR' && lerd link"
host=$(site_host "$SITE_DIR")
name=$(site_name "$SITE_DIR")
check_out "15.7 the site.linked hook wrote to the plugin's data folder" "site\.linked .*\"site\":\"$name\"" cat "$DATA/vmplug/events.log"
check_out "15.7 the hook's run is logged as ok" 'site\.linked bin/on-event: ok' cat "$DATA/vmplug/hooks.log"
check_out "15.32 [partial] the dashboard serves a file from the plugin's data folder as a download" 'attachment; filename=events\.log' \
	curl -fsS -D - -o /dev/null "$UI/api/plugin-files/vmplug?path=events.log"
check_out "15.32 [partial] and refuses a path that climbs out of it" '^400$' \
	curl -s -o /dev/null -w '%{http_code}' "$UI/api/plugin-files/vmplug?path=../plugins/vmplug/plugin.yaml"

check_out "15.2 the CLI command gets the site inside the project" "Hello from vmplug, $name! \(via cli\)" \
	bash -c "cd '$SITE_DIR' && lerd vmplug:greet"
check_out "15.3 the API endpoint answers with the site" "Hello from vmplug, $name! \(via api\)" \
	curl -fsS "$UI/api/plugins/vmplug/greet?site=$name"
check_out "15.4 the MCP tool is listed" '"name":"vmplug_greet"' mcp_tools
check_out "15.4 the MCP tool answers" "Hello from vmplug, $name! \(via mcp\)" mcp_call vmplug_greet "{\"site\":\"$name\"}"
check_out "15.5 [partial] the plugin MCP tool returns the guide" 'Building a lerd plugin' mcp_call plugin '{"action":"guide"}'

# An AGENTS.md an older lerd wrote its whole guide into, beside the user's own notes.
printf '# house rules\n\n<!-- lerd:begin -->\nold lerd guide\n<!-- lerd:end -->\n' >"$SITE_DIR/AGENTS.md"
check "15.6 [partial] lerd mcp:inject runs in the project" lerd mcp:inject --path "$SITE_DIR"
check "15.6 [partial] plugins.md sits beside lerd's skill" test -s "$SITE_DIR/.claude/skills/lerd/plugins.md"
check "15.6 [partial] the plugin's own skill is written" test -s "$SITE_DIR/.claude/skills/lerd-vmplug/SKILL.md"
check "15.6 [partial] Codex, Gemini and Copilot get the skill in .agents" test -s "$SITE_DIR/.agents/skills/lerd/SKILL.md"
check "15.6 [partial] lerd's old block leaves AGENTS.md" bash -c "! grep -q 'lerd:begin' '$SITE_DIR/AGENTS.md'"
check "15.6 [partial] the user's own AGENTS.md text stays" grep -q 'house rules' "$SITE_DIR/AGENTS.md"
rm -f "$SITE_DIR/AGENTS.md"

(cd "$SITE_DIR" && lerd plugin page vmplug on </dev/null >/dev/null 2>&1)
check_out "15.8 the page script is in the site's HTML" '_lerd/plugins/vmplug/page\.js' curl -s "http://$host/"
expect_200 "15.8" "http://$host/_lerd/plugins/vmplug/page.js"
check_out "15.9 a page's call reaches the endpoint for the site" "Hello from vmplug, $name! \(via api\)" \
	curl -s -H 'Sec-Fetch-Site: same-origin' "http://$host/_lerd/plugins/vmplug/api/greet"
check_out "15.9 the same call from another site's page is refused" '^403$' \
	curl -s -o /dev/null -w '%{http_code}' -H 'Sec-Fetch-Site: cross-site' "http://$host/_lerd/plugins/vmplug/api/greet"
(cd "$SITE_DIR" && lerd plugin page vmplug off </dev/null >/dev/null 2>&1)
check_not "15.8 off takes the script out again" '_lerd/plugins/vmplug/page\.js' curl -s "http://$host/"

check "15.10 [partial] lerd plugin card switches the card on" bash -c "cd '$SITE_DIR' && lerd plugin card vmplug on"
check_out "15.10 the dashboard's API reports the card on" '"name":"vmplug"[^}]*"kind":"overview_card","on":true' \
	curl -fsS "$UI/api/page-plugins?site=$name"
expect_200 "15.10" "$UI/plugins/vmplug/ui/card.html"

check "15.11 the plugin manager lists what it adds and its icon" \
	manager "'overview_card' in p.get('adds', []) and p.get('icon') == '/plugins/vmplug/ui/icon.svg'"

cp -a "$PDIR/vmplug" "$W/vmcopy"
sed -i 's/^name: vmplug$/name: vmcopy/' "$W/vmcopy/plugin.yaml"
check "15.12 installing from a folder copies the plugin in" lerd plugin install "$W/vmcopy"
check "15.12 [partial] the copy is installed apart from its folder" test -f "$PDIR/vmcopy/plugin.yaml"
check_out "15.12 a second install of the same name is refused" 'already installed' lerd plugin install "$W/vmcopy"
lerd plugin remove vmcopy </dev/null >/dev/null 2>&1

other=macos
[ "$(uname -s)" = Darwin ] && other=linux
write_plugin "$W/vmphp" $'api_version: 1\nname: vmphp\ncommands:\n  - {name: x, run: bin/x}\n' bin/x $'#!/usr/bin/env php\n<?php echo 1;\n'
write_plugin "$W/vmplat" "api_version: 1"$'\n'"name: vmplat"$'\n'"platforms: [$other]"$'\n'
write_plugin "$W/vmnew" $'api_version: 1\nname: vmnew\nlerd: ">=99.0"\n'
write_plugin "$W/vmreq" $'api_version: 1\nname: vmreq\nrequires: [vm-missing-tool]\n'
write_plugin "$W/vmclash" $'api_version: 1\nname: vmclash\n'
mkdir -p "$W/vmclash/services"
printf 'name: redis\nimage: docker.io/library/redis:7.4\n' >"$W/vmclash/services/redis.yaml"
check_out "15.13 a PHP script is refused by name" 'php' lerd plugin install "$W/vmphp"
check_out "15.13 a platform this is not is refused by name" "runs only on $other" lerd plugin install "$W/vmplat"
# A dev build loads every plugin on purpose, so only a release build can refuse one.
# Dev is what plugins.Compatible calls it: past a tag, dirty, or no version number.
ver=$(lerd --version | awk '{print $3}')
if ! echo "$ver" | grep -Eq '^v?[0-9]+\.[0-9]+' || echo "$ver" | grep -Eq -- '-[0-9]+-g[0-9a-f]+(-dirty)?$|-dirty$'; then
	check "15.13 a dev build installs a plugin bound to a newer lerd" lerd plugin install "$W/vmnew"
	lerd plugin remove vmnew </dev/null >/dev/null 2>&1
else
	check_out "15.13 a newer lerd bound is refused by name" '99\.0' lerd plugin install "$W/vmnew"
fi
check_out "15.13 a missing requirement is refused by name" 'vm-missing-tool' lerd plugin install "$W/vmreq"
check_out "15.13 a service name lerd has is refused by name" 'already has: .*redis' lerd plugin install "$W/vmclash"
check_not "15.13 none of them was installed" 'vmphp|vmplat|vmnew|vmreq|vmclash' lerd plugin list

mkdir -p "$PDIR/vmbroken"
printf 'api_version: 1\nname: vmbroken\nhooks:\n  site.exploded: bin/x\n' >"$PDIR/vmbroken/plugin.yaml"
check_out "15.14 a broken manifest is listed with its reason" 'vmbroken.*site\.exploded' lerd plugin list
check_out "15.14 the other plugins keep working" "Hello from vmplug, $name!" bash -c "cd '$SITE_DIR' && lerd vmplug:greet"
check_out "15.5 the plugin MCP tool's list names the broken plugin's reason" 'site\.exploded' mcp_call plugin '{"action":"list"}'
lerd plugin remove vmbroken </dev/null >/dev/null 2>&1

# greet without a site exits 2, which the endpoint answers with a 500.
check_out "15.15 [partial] a failing endpoint answers 500" '^500$' \
	curl -s -o /dev/null -w '%{http_code}' "$UI/api/plugins/vmplug/greet"
check "15.15 it is recorded as the plugin's last failure" manager "p.get('failure', {}).get('what') == 'greet'"
check_out "15.28 the plugin MCP tool's failures shows it" 'what.*greet' mcp_call plugin '{"action":"failures","name":"vmplug"}'
check_out "15.28 and refuses a path for a name" 'not a plugin name' mcp_call plugin '{"action":"failures","name":"../config"}'

# A service the plugin ships, on a redis image the guest already has when it can.
img=$(podman images --format '{{.Repository}}:{{.Tag}}' 2>/dev/null | grep -m1 '^docker.io/library/redis:')
if [ -z "$img" ] && hub_limited; then
	skip "15.16 a plugin's service" "Docker Hub refuses this network's pulls and no redis image is cached"
else
	img=${img:-docker.io/library/redis:7.4-alpine}
	write_plugin "$W/vmsvc" $'api_version: 1\nname: vmsvc\n'
	mkdir -p "$W/vmsvc/services"
	printf 'name: vmplugcache\nimage: %s\nports:\n  - "16399:6379"\ndata_dir: /data\ndescription: A cache the vmsvc plugin ships\n' "$img" >"$W/vmsvc/services/vmplugcache.yaml"
	printf '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" onload="alert(1)"><path d="M1 1h22v22H1z" fill="red"/></svg>' >"$W/vmsvc/services/vmplugcache.svg"
	check "15.16 [partial] the plugin with a service installs" lerd plugin install "$W/vmsvc"
	check_out "15.16 its service shows up in lerd service preset" 'vmplugcache' lerd service preset
	check_out "15.31 the service's mark is served, cleaned of its colour and handler" '^vmplugcache=yes onload=0 fill=0$' bash -c "curl -s http://127.0.0.1:7073/api/services/icons | python3 -c 'import json,sys; m=json.load(sys.stdin).get(\"vmplugcache\",\"\"); print(\"vmplugcache=\"+(\"yes\" if \"M1 1h22v22H1z\" in m else \"no\"), \"onload=%d\" % m.count(\"onload\"), \"fill=%d\" % m.count(\"fill=\"))'"
	check "15.16 [partial] the service installs" lerd service preset vmplugcache
	check "15.16 [partial] the service starts" lerd service start vmplugcache
	check_out "15.16 the service is marked as the plugin's" 'vmplugcache.*\[plugin vmsvc\]' lerd service list
	check "15.16 the service answers" wait_for 60 bash -c 'podman exec lerd-vmplugcache redis-cli ping | grep -q PONG'
	check "15.16 [partial] the plugin is removed" lerd plugin remove vmsvc
	check_not "15.16 removing the plugin removed its service" 'vmplugcache' lerd service list
	check_not "15.16 and its unit is stopped" '^active' systemctl --user is-active lerd-vmplugcache
	check "15.16 its data is kept" test -d "$HOME/.local/share/lerd/data/vmplugcache"
	lerd service remove vmplugcache --purge </dev/null >/dev/null 2>&1
fi

# A local catalog: a git repository of the plugin and an index naming one commit.
cp -a "$PDIR/vmplug" "$W/catrepo"
sed -i 's/^name: vmplug$/name: vmcat/' "$W/catrepo/plugin.yaml"
git -C "$W/catrepo" init -q && git -C "$W/catrepo" add -A && git -C "$W/catrepo" -c user.email=t@t -c user.name=t commit -qm one
first=$(git -C "$W/catrepo" rev-parse HEAD)
echo later >"$W/catrepo/LATER" && git -C "$W/catrepo" add -A && git -C "$W/catrepo" -c user.email=t@t -c user.name=t commit -qm two
second=$(git -C "$W/catrepo" rev-parse HEAD)
mkdir -p "$W/catindex"
index() { printf '{"plugins":[{"name":"vmcat","description":"Lane catalog plugin","repo":"file://%s","commit":"%s"}]}\n' "$W/catrepo" "$1" >"$W/catindex/index.json"; }
index "$first"
(cd "$W/catindex" && setsid python3 -m http.server "$CATPORT" --bind 127.0.0.1 </dev/null >/dev/null 2>&1 &)
wait_for 10 curl -fsS "http://127.0.0.1:$CATPORT/index.json" >/dev/null
export LERD_PLUGIN_CATALOG=http://127.0.0.1:$CATPORT/index.json
# A run before this one cached its own copy of this index for a day; age it.
touch -d '2 days ago' "$HOME"/.local/share/lerd/plugin-catalog-*.json 2>/dev/null
check_out "15.17 lerd plugin search lists the local index's plugin" 'vmcat' lerd plugin search
check "15.17 [partial] lerd plugin install puts it in" lerd plugin install vmcat
check "15.17 the approved commit and nothing newer" bash -c "test -f '$PDIR/vmcat/plugin.yaml' && test ! -e '$PDIR/vmcat/LATER'"
index "$second"
# The index is cached for a day; age the copy so the next read fetches it.
touch -d '2 days ago' "$HOME"/.local/share/lerd/plugin-catalog-*.json
check "15.17 [partial] lerd plugin update moves to the newly approved commit" lerd plugin update vmcat
check "15.17 the update brought the new commit's files" test -f "$PDIR/vmcat/LATER"
lerd plugin remove vmcat </dev/null >/dev/null 2>&1

# Suggestions: the dashboard points at a catalog plugin whose suggest_for names a
# package the site requires, and stops once the project no longer requires it.
printf '{"plugins":[{"name":"vmcat","repo":"file://%s","commit":"%s","suggest_for":{"packages":["vmlane/suggested"]}}]}\n' "$W/catrepo" "$second" >"$W/catindex/index.json"
dropin=$HOME/.config/systemd/user/lerd-ui.service.d/vm-catalog.conf
mkdir -p "$(dirname "$dropin")"
printf '[Service]\nEnvironment=LERD_PLUGIN_CATALOG=%s\n' "$LERD_PLUGIN_CATALOG" >"$dropin"
touch -d '2 days ago' "$HOME"/.local/share/lerd/plugin-catalog-*.json
systemctl --user daemon-reload && systemctl --user restart lerd-ui
wait_for 30 curl -fsS "$UI/api/sites" >/dev/null
printf '{"require":{"vmlane/suggested":"*"}}\n' >"$SITE_DIR/composer.json"
check_out "15.18 a catalog plugin suggested for a package the site requires is offered" '"vmcat"' curl -fsS "$UI/api/plugin-suggestions?site=$name"
rm -f "$SITE_DIR/composer.json"
check_not "15.18 and not once the project stops requiring it" '"vmcat"' curl -fsS "$UI/api/plugin-suggestions?site=$name"
rm -f "$dropin"
systemctl --user daemon-reload && systemctl --user restart lerd-ui
wait_for 30 curl -fsS "$UI/api/sites" >/dev/null
unset LERD_PLUGIN_CATALOG
pkill -f "http.server $CATPORT" 2>/dev/null

# Schedules: nothing runs until the user allows it, then lerd-ui runs it about
# once a minute, and off stops it again. Lerd checks once a minute, hence the waits.
write_plugin "$W/vmsched" $'api_version: 1\nname: vmsched\nschedules:\n  - {name: tick, every: 1m, run: bin/tick}\n' \
	bin/tick $'#!/bin/sh\necho "$LERD_SCHEDULE $LERD_SURFACE" >>"$LERD_PLUGIN_DATA/ticks"\necho ticked\n'
ticks=$DATA/vmsched/ticks
rm -f "$ticks" "$DATA/vmsched/schedule.log"
check "15.21 [partial] a plugin with a schedule installs" lerd plugin install "$W/vmsched"
check_out "15.21 its schedule waits for an answer" 'Waiting for your answer' lerd plugin schedule vmsched
sleep 75
check "15.21 nothing runs before it is allowed" test ! -e "$ticks"
check "15.21 [partial] lerd plugin schedule on allows it" lerd plugin schedule vmsched on
check "15.21 it runs with its name and the schedule surface" wait_for 150 grep -qx 'tick schedule' "$ticks"
check "15.21 its output lands in schedule.log" wait_for 10 grep -q ticked "$DATA/vmsched/schedule.log"
check "15.21 it runs again once its interval has passed" wait_for 150 bash -c "[ \$(wc -l <'$ticks') -ge 2 ]"
check_out "15.21 lerd plugin schedule reports it allowed" 'Allowed' lerd plugin schedule vmsched
check "15.21 [partial] off stops it" lerd plugin schedule vmsched off
before=$(wc -l <"$ticks")
sleep 130
check "15.21 nothing runs after off" test "$(wc -l <"$ticks")" -le "$((before + 1))"
lerd plugin remove vmsched </dev/null >/dev/null 2>&1
check "15.21 [partial] it installs again" lerd plugin install "$W/vmsched"
check_out "15.21 removing the plugin forgot the answer" 'Waiting for your answer' lerd plugin schedule vmsched
lerd plugin remove vmsched </dev/null >/dev/null 2>&1

# A terminal endpoint: keystrokes typed over the websocket reach the shell in
# the site's folder, and closing the terminal stops it.
write_plugin "$W/vmterm" $'api_version: 1\nname: vmterm\napi:\n  - {path: sh, run: bin/sh, pty: true}\n' \
	bin/sh $'#!/bin/sh\necho $$ >"$LERD_PLUGIN_DATA/pid"\nexec /bin/sh\n'
# term_roundtrip <site>: opens the terminal for the site, types a sum and pwd,
# and prints what came back, as a browser's socket would. The site comes as an
# argument: check_out's own local name would shadow the script's.
term_roundtrip() {
	python3 - "$1" <<'PY'
import base64, os, socket, sys, time
s = socket.create_connection(("127.0.0.1", 7073), timeout=10)
key = base64.b64encode(os.urandom(16)).decode()
s.sendall(f"GET /api/plugins/vmterm/sh?site={sys.argv[1]}&cols=80&rows=24 HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: {key}\r\n\r\n".encode())
head = b""
while b"\r\n\r\n" not in head:
    head += s.recv(1)
if b" 101 " not in head.split(b"\r\n")[0]:
    sys.exit("handshake: " + head.decode(errors="replace"))
keys = b"echo sum-$((20+22)); pwd; echo end-$((1+1))\r"
s.sendall(bytes([0x82, 0x80 | len(keys), 1, 2, 3, 4]) + bytes(b ^ (1, 2, 3, 4)[i % 4] for i, b in enumerate(keys)))
out, end = b"", time.time() + 10
while b"end-2" not in out:
    if time.time() > end:
        break
    out += s.recv(65536)
print(out.decode(errors="replace"))
bye = b'{"type":"close"}'
s.sendall(bytes([0x81, 0x80 | len(bye), 1, 2, 3, 4]) + bytes(b ^ (1, 2, 3, 4)[i % 4] for i, b in enumerate(bye)))
s.close()
PY
}
check "15.22 [partial] a plugin with a terminal installs" lerd plugin install "$W/vmterm"
check_out "15.22 keystrokes over its websocket reach the shell" 'sum-42' term_roundtrip "$name"
check_out "15.22 the shell runs in the site's folder" "$SITE_DIR" term_roundtrip "$name"
check "15.22 closing the terminal stops the shell" wait_for 10 bash -c "! kill -0 \$(cat '$DATA/vmterm/pid') 2>/dev/null"
check_out "15.22 a plain GET lists the site's terminals, none once closed" '^\[\]$' curl -fsS "$UI/api/plugins/vmterm/sh?site=$name"
lerd plugin remove vmterm </dev/null >/dev/null 2>&1

# A share tool: it fetches the site through the proxy lerd hands it, announces
# a URL, and keeps a child running that stopping the share has to take down.
write_plugin "$W/vmshare" $'api_version: 1\nname: vmshare\nrequires: [curl]\nshare_tools:\n  - name: tunnel\n    label: VM Share\n    run: bin/share\n    binary: lerd-vmshare-test\n    install_url: https://vmshare.example/install\n    options:\n      - {key: region, label: Region, type: text}\n      - {key: token, label: Token, type: secret}\n' \
	bin/share $'#!/bin/sh\necho "$LERD_OPTION_REGION $LERD_OPTION_TOKEN" >"$LERD_PLUGIN_DATA/options"\nlerd-vmshare-test -fsS -o "$LERD_PLUGIN_DATA/page" "http://127.0.0.1:$LERD_PORT/" || exit $?\nsleep 300 &\necho $! >"$LERD_PLUGIN_DATA/pid"\necho "{\\"lerd_url\\":\\"https://$LERD_SITE.vmshare.example\\"}"\nwait\n'
check "15.23 [partial] a plugin with a share tool installs" lerd plugin install "$W/vmshare"
check_out "15.23 the share menu lists the unavailable tool with its install hint" \
	'"name":"vmshare:tunnel"[^}]*"binary":"lerd-vmshare-test","installed":false,"install_url":"https://vmshare\.example/install"' \
	curl -fsS "$UI/api/share-tools"
missing_share_tool='vmshare:tunnel requires.*lerd-vmshare-test.*https://vmshare\.example/install'
check_out "15.23 the dashboard rejects starting a share without the binary" "\"error\":\"$missing_share_tool" \
	curl -s -X POST -H "X-Lerd-CSRF: 1" "$UI/api/sites/$host/tunnel:start?tool=vmshare:tunnel"
check_out "15.23 the CLI rejects starting a share without the binary" "$missing_share_tool" \
	lerd share --tool vmshare:tunnel "$name"
check_out "15.23 the CLI rejects setting the unavailable tool as the default" "$missing_share_tool" \
	lerd share:tool vmshare:tunnel
mkdir -p "$(dirname "$SHARE_BINARY")"
printf '#!/bin/sh\nexec curl "$@"\n' >"$SHARE_BINARY"
chmod +x "$SHARE_BINARY"
check_out "15.23 the share menu enables the tool once the binary is installed" \
	'"name":"vmshare:tunnel"[^}]*"binary":"lerd-vmshare-test","installed":true' curl -fsS "$UI/api/share-tools"
check "15.23 [partial] lerd share:option stores a setting" lerd share:option vmshare:tunnel region eu-vm
check_out "15.23 [partial] the dashboard saves a secret setting" '"ok": ?true' \
	curl -s -X POST -H "X-Lerd-CSRF: 1" -d '{"tool":"vmshare:tunnel","options":{"token":"vm-s3cret"}}' "$UI/api/share-tools"
check_out "15.23 the share menu shows the setting and marks the secret set" '"key":"region"[^}]*"value":"eu-vm","set":true},\{"key":"token"[^}]*"set":true' curl -fsS "$UI/api/share-tools"
check_not "15.23 the secret never leaves through the API" 'vm-s3cret' curl -fsS "$UI/api/share-tools"
check_out "15.23 lerd share:option shows the secret only as set" 'token +\(set\)' lerd share:option vmshare:tunnel
check_out "15.23 [partial] starting it from the dashboard answers ok" '"ok": ?true' curl -s -X POST -H "X-Lerd-CSRF: 1" "$UI/api/sites/$host/tunnel:start?tool=vmshare:tunnel"
check_out "15.23 the site reports the URL the plugin announced" "\"tunnel_url\":\"https://$name\\.vmshare\\.example\"" curl -fsS "$UI/api/sites"
check_out "15.23 the proxy it was handed serves the site" 'plugins</body>' cat "$DATA/vmshare/page"
check_out "15.23 it gets its settings as LERD_OPTION_ variables" '^eu-vm vm-s3cret$' cat "$DATA/vmshare/options"
check_out "15.23 [partial] stopping it answers ok" '"ok": ?true' curl -s -X POST -H "X-Lerd-CSRF: 1" "$UI/api/sites/$host/tunnel:stop"
check "15.23 stopping it stops what the plugin started" wait_for 10 bash -c "test -s '$DATA/vmshare/pid' && ! kill -0 \$(cat '$DATA/vmshare/pid') 2>/dev/null"
check "15.23 [partial] lerd share:tool takes it as the default" lerd share:tool vmshare:tunnel
check_out "15.23 lerd share:tool reports it" '^vmshare:tunnel$' lerd share:tool
lerd share:tool auto </dev/null >/dev/null 2>&1
# The same tool from a terminal: the dashboard shows it as a CLI share, and
# stopping it there takes down the plugin's child as well.
rm -f "$DATA/vmshare/pid"
setsid lerd share --tool vmshare:tunnel "$name" </dev/null >"$W/cli-share.log" 2>&1 &
cli_share=$!
check "15.23 lerd share --tool shows on the dashboard as a CLI share" wait_for 30 bash -c "curl -fsS '$UI/api/sites' | grep -q '\"tunnel_url\":\"https://$name\\.vmshare\\.example\",\"tunnel_tool\":\"vmshare:tunnel\",\"tunnel_external\":true'"
check_out "15.23 [partial] stopping the CLI share from the dashboard answers ok" '"ok": ?true' curl -s -X POST -H "X-Lerd-CSRF: 1" "$UI/api/sites/$host/tunnel:stop"
check "15.23 the CLI share ends" wait_for 10 bash -c "! kill -0 $cli_share 2>/dev/null"
check "15.23 and what the plugin started ends with it" wait_for 10 bash -c "test -s '$DATA/vmshare/pid' && ! kill -0 \$(cat '$DATA/vmshare/pid') 2>/dev/null"
# Ended in the terminal instead: the dashboard has to drop it without a dashboard action.
cli_seen="curl -fsS '$UI/api/sites' | grep -q '\"tunnel_url\":\"https://$name\\.vmshare\\.example\",\"tunnel_tool\":\"vmshare:tunnel\",\"tunnel_external\":true'"
setsid lerd share --tool vmshare:tunnel "$name" </dev/null >"$W/cli-share.log" 2>&1 &
cli_share=$!
check "15.23 a CLI share shows on the dashboard within seconds" wait_for 5 bash -c "$cli_seen"
kill -TERM "$cli_share" 2>/dev/null
# Gone means the dashboard answered without it, not that it failed to answer.
cli_gone="s=\$(curl -fsS '$UI/api/sites') && ! grep -q '\"tunnel_url\":\"https://$name\\.vmshare\\.example\"' <<<\"\$s\""
check "15.23 ending it in the terminal clears it from the dashboard" wait_for 5 bash -c "$cli_gone"
lerd plugin remove vmshare </dev/null >/dev/null 2>&1

write_plugin "$W/vmmail" 'api_version: 1
name: vmmail
notifications: true
provides:
  mail_notification: bin/mail
' bin/mail '#!/bin/sh
echo "$1 $LERD_MAIL" >>"$LERD_PLUGIN_DATA/mails"
'
rm -f "$DATA/vmmail/mails"
check "15.24 [partial] a plugin providing mail_notification installs" lerd plugin install "$W/vmmail"
lerd service start mailpit </dev/null >/dev/null 2>&1
mailpit_at() { podman port lerd-mailpit "$1/tcp" 2>/dev/null | grep -m1 -o '[0-9]*$'; }
wait_for 30 curl -fsS "http://127.0.0.1:$(mailpit_at 8025)/api/v1/info"
# A plugin preset's declared domain is served once installed; Mailpit's image is
# here now, so its web UI stands in for any HTTP service a plugin ships.
write_plugin "$W/vmweb" $'api_version: 1\nname: vmweb\n'
mkdir -p "$W/vmweb/services"
printf 'name: vmplugweb\nimage: docker.io/axllent/mailpit:latest\nports:\n  - "18925:8025"\ndomain: vmplugweb\ndescription: A web UI the vmweb plugin ships\n' >"$W/vmweb/services/vmplugweb.yaml"
check "15.30 [partial] the plugin with a web service installs" lerd plugin install "$W/vmweb"
check "15.30 [partial] its service installs" lerd service preset vmplugweb
check "15.30 [partial] its service starts" lerd service start vmplugweb
check "15.30 the plugin service answers on the domain its preset declares" wait_for 60 curl -skf "https://vmplugweb.$(tld)/api/v1/info"
lerd plugin remove vmweb </dev/null >/dev/null 2>&1
lerd service remove vmplugweb --purge </dev/null >/dev/null 2>&1
send_mail() {
	# python, not curl: silverblue's curl is built without smtp.
	python3 -I -c 'import smtplib, sys
smtplib.SMTP("127.0.0.1", int(sys.argv[1])).sendmail("vm@example.test", ["vm@example.test"],
    "From: vm@example.test\r\nTo: vm@example.test\r\nSubject: %s\r\n\r\nhi\r\n" % sys.argv[2])' "$(mailpit_at 1025)" "$1"
}
# Subjects carry the run's pid, since the bell keeps what earlier runs sent.
bell_has="curl -fsS '$UI/api/notifications' | grep -q"
check "15.24 [partial] Mailpit takes a mail" send_mail "vmmail-before-$$"
check "15.24 lerd announces it while the plugin is not allowed to" wait_for 10 bash -c "$bell_has vmmail-before-$$"
check "15.24 and the plugin is not run" test ! -e "$DATA/vmmail/mails"
check "15.24 [partial] the plugin is allowed to notify" lerd plugin notifications vmmail on
# Mailpit reports one mail a second.
sleep 2
check "15.24 [partial] Mailpit takes another" send_mail "vmmail-after-$$"
check "15.24 the plugin is run for it" wait_for 10 test -s "$DATA/vmmail/mails"
check_out "15.24 once, with that mail's id" "^1 send vmmail-after-$$\$" bash -c "
	read -r action id <'$DATA/vmmail/mails'
	echo \$(wc -l <'$DATA/vmmail/mails') \$action \$(curl -fsS http://127.0.0.1:$(mailpit_at 8025)/api/v1/message/\$id | python3 -c 'import json,sys; print(json.load(sys.stdin)[\"Subject\"])')"
check "15.24 and lerd leaves it to the plugin" bash -c "bell=\$(curl -fsS '$UI/api/notifications') && ! grep -q vmmail-after-$$ <<<\"\$bell\""
lerd plugin remove vmmail </dev/null >/dev/null 2>&1

# A long-lived process: nothing runs until the plugin starts it, lerd keeps it
# running, and stopping or removing the plugin takes it down with its unit.
write_plugin "$W/vmproc" $'api_version: 1\nname: vmproc\nrequires: [curl]\ncommands:\n  - {name: api, run: bin/api}\nprocesses:\n  - {name: server, run: bin/server}\n' \
	bin/server $'#!/bin/sh\necho "$LERD_PROCESS $LERD_SURFACE $(pwd)" >"$LERD_PLUGIN_DATA/env"\necho $$ >"$LERD_PLUGIN_DATA/pid"\nexec sleep 600\n' \
	bin/api $'#!/bin/sh\nexec curl -fsS -X "$1" -H "X-Lerd-Plugin-Token: $LERD_API_TOKEN" "$LERD_API_URL/api/plugin-processes$2"\n'
check "15.27 [partial] a plugin with a process installs" lerd plugin install "$W/vmproc"
check "15.27 nothing runs before it is started" test ! -e "$DATA/vmproc/pid"
check_out "15.27 a start the user has not allowed is refused" 'lerd plugin process on vmproc' lerd plugin process start vmproc server
check "15.27 [partial] lerd plugin process on allows it" lerd plugin process on vmproc
check "15.27 [partial] the plugin starts it through the API with its token" lerd vmproc:api POST /server/start
# readlink: on bazzite /home links to /var/home, and pwd prints the resolved path.
check "15.27 it runs in the plugin's folder with its name" wait_for 15 grep -qx "server process $(readlink -f "$PDIR")/vmproc" "$DATA/vmproc/env"
check_out "15.27 lerd plugin process status shows it active" 'server +active' lerd plugin process status vmproc
check_out "15.27 lerd status lists it" 'vmproc/server' lerd status
check_out "15.27 the dashboard's services list carries it for the Workers card" '"plugin_process":"vmproc/server"' curl -fsS "$UI/api/services"
check_out "15.27 the API lists it" '"name":"server","state":"active"' lerd vmproc:api GET ""
first=$(cat "$DATA/vmproc/pid")
kill -9 "$first" 2>/dev/null
check "15.27 lerd starts it again when it dies" wait_for 20 bash -c "test \"\$(cat '$DATA/vmproc/pid')\" != '$first' && kill -0 \$(cat '$DATA/vmproc/pid')"
check "15.27 [partial] lerd plugin process stop stops it" lerd plugin process stop vmproc server
check "15.27 the process ends" wait_for 15 bash -c "! kill -0 \$(cat '$DATA/vmproc/pid') 2>/dev/null"
check_out "15.27 its unit is gone" 'server +inactive' lerd plugin process status vmproc
check "15.27 [partial] lerd plugin process start starts it again" lerd plugin process start vmproc server
check "15.27 [partial] lerd plugin process off takes the allowance back" lerd plugin process off vmproc
check "15.27 and stops it" wait_for 15 bash -c "! kill -0 \$(cat '$DATA/vmproc/pid') 2>/dev/null"
check "15.27 [partial] allowed and started once more" bash -c "lerd plugin process on vmproc && lerd plugin process start vmproc server"
check "15.27 [partial] removing the plugin" lerd plugin remove vmproc
check "15.27 stops its process" wait_for 15 bash -c "! kill -0 \$(cat '$DATA/vmproc/pid') 2>/dev/null"

# A site process: one unit per site the plugin starts it for, which pauses,
# sleeps and unlinks with that site.
write_plugin "$W/vmsite" $'api_version: 1\nname: vmsite\nprocesses:\n  - {name: tunnel, run: bin/tunnel, site: true}\n  - {name: hub, run: bin/tunnel}\n' \
	bin/tunnel $'#!/bin/sh\nk=${LERD_SITE:-hub}\necho "$LERD_SITE $LERD_DOMAIN" >"$LERD_PLUGIN_DATA/env-$k"\necho $$ >"$LERD_PLUGIN_DATA/pid-$k"\nexec sleep 600\n'
siteproc_up() { kill -0 "$(cat "$DATA/vmsite/pid-$1" 2>/dev/null)" 2>/dev/null; }
siteproc_down() { ! siteproc_up "$1"; }
check "15.29 [partial] a plugin with a site process installs" lerd plugin install "$W/vmsite"
check "15.29 [partial] allowed to run in the background" lerd plugin process on vmsite
check_out "15.29 a start without a site is refused" 'runs for a site' lerd plugin process start vmsite tunnel
check "15.29 [partial] started for the site" lerd plugin process start vmsite tunnel --site "$name"
check "15.29 it gets its site" wait_for 15 grep -qx "$name $host" "$DATA/vmsite/env-$name"
check_out "15.29 lerd plugin process status names the site" "tunnel +$name +active" lerd plugin process status vmsite
check_out "15.29 lerd status lists it" "vmsite/tunnel@$name" lerd status
check_out "15.29 the site's Workers card lists it" '"label":"vmsite/tunnel"' curl -fsS "$UI/api/sites"
toggle() { curl -s -X POST -H "X-Lerd-CSRF: 1" "$UI/api/sites/$host/worker:plugin-vmsite-tunnel:$1"; }
check_out "15.29 [partial] its switch on the card stops it" '"ok": ?true' toggle stop
check "15.29 the switch's stop ends it" wait_for 15 siteproc_down "$name"
check_out "15.29 [partial] and its switch starts it again" '"ok": ?true' toggle start
check "15.29 the switch's start runs it" wait_for 15 siteproc_up "$name"
check "15.29 [partial] lerd pause" lerd pause "$name"
check "15.29 pausing the site stops it" wait_for 15 siteproc_down "$name"
check_out "15.29 and removes its unit" 'tunnel +inactive' lerd plugin process status vmsite
check_out "15.29 a start for the paused site is refused" 'paused' lerd plugin process start vmsite tunnel --site "$name"
check "15.29 [partial] lerd unpause" lerd unpause "$name"
check "15.29 unpausing brings it back" wait_for 15 siteproc_up "$name"
check "15.29 [partial] a process that belongs to no site is started" lerd plugin process start vmsite hub
check "15.29 [partial] lerd idle on with a 1m timeout, services sleeping too" bash -c "lerd idle on && lerd idle timeout 1m && lerd idle services on"
check "15.29 it sleeps with its idle site" wait_for 150 siteproc_down "$name"
check "15.29 the one that belongs to no site sleeps once every site is idle" wait_for 150 siteproc_down hub
curl -ks -o /dev/null "http://$host/"
check "15.29 a request to the site wakes it" wait_for 60 siteproc_up "$name"
check "15.29 and wakes the one that belongs to no site" wait_for 60 siteproc_up hub
check "15.29 the one that belongs to no site sleeps again" wait_for 150 siteproc_down hub
check "15.29 [partial] lerd idle off" bash -c "lerd idle services off; lerd idle off"
check "15.29 turning idle off wakes it" wait_for 60 siteproc_up hub
gone=$PROJECTS/vmsitegone
mkdir -p "$gone" && echo '<?php echo 1;' >"$gone/index.php"
check "15.29 [partial] a second site is linked" bash -c "cd '$gone' && lerd link"
gname=$(site_name "$gone")
check "15.29 [partial] started for the second site too" lerd plugin process start vmsite tunnel --site "$gname"
check "15.29 it runs beside the first" wait_for 15 siteproc_up "$gname"
check "15.29 [partial] the second site is unlinked" bash -c "cd '$gone' && lerd unlink </dev/null"
check "15.29 unlinking stops its process" wait_for 15 siteproc_down "$gname"
check "15.29 and leaves the first site's running" siteproc_up "$name"
rm -rf "${gone:?}"
check "15.29 [partial] removing the plugin" lerd plugin remove vmsite
check "15.29 stops the site's process" wait_for 15 siteproc_down "$name"

# A backup plugin round-trips a bucket through lerd's own export and import
# with its token, never touching the service's files.
write_plugin "$W/vmbak" $'api_version: 1\nname: vmbak\ncommands:\n  - {name: bak, usage: round-trip a bucket, run: bin/bak}\n' bin/bak '#!/bin/sh
set -e
H="X-Lerd-Plugin-Token: $LERD_API_TOKEN"
B="$LERD_API_URL/api/entities/rustfs/buckets"
cd "$LERD_PLUGIN_DATA" && rm -rf seed && mkdir seed && echo kept >seed/vm-backup.txt
tar -C seed -czf seed.tar.gz .
curl -fsS -H "$H" -F name=vmbaksrc -F file=@seed.tar.gz "$B/import" | grep -q "\"ok\":true"
curl -fsS -H "$H" -o out.tar.gz "$B/export?name=vmbaksrc"
curl -fsS -H "$H" -F name=vmbakcopy -F file=@out.tar.gz "$B/import" | grep -q "\"ok\":true"
curl -fsS -H "$H" -o copy.tar.gz "$B/export?name=vmbakcopy"
tar -xzOf copy.tar.gz ./vm-backup.txt
'
check "15.33 [partial] rustfs starts" bash -c "lerd service start rustfs </dev/null"
check "15.33 [partial] rustfs answers" wait_for 60 curl -sf -o /dev/null "$UI/rustfs/console/"
check "15.33 [partial] a backup plugin installs" lerd plugin install "$W/vmbak"
check_out "15.33 it exports a bucket and imports it into a new one with its token" '^kept$' lerd vmbak:bak
for b in vmbaksrc vmbakcopy; do
	curl -s -X POST -H 'Sec-Fetch-Site: same-origin' -H 'Content-Type: application/json' -d "{\"name\":\"$b\"}" "$UI/api/entities/rustfs/buckets/delete" >/dev/null
done
lerd plugin remove vmbak </dev/null >/dev/null 2>&1

check "15.19 [partial] lerd plugin remove takes the plugin away" lerd plugin remove vmplug
check "15.19 its data folder is kept" test -s "$DATA/vmplug/events.log"
check "15.6 [partial] lerd mcp:eject runs once the plugin is gone" lerd mcp:eject --path "$SITE_DIR"
check "15.6 the removed plugin's skill is taken away" test ! -e "$SITE_DIR/.claude/skills/lerd-vmplug/SKILL.md"

check "15.20 lerd plugin search against plugins.lerd.sh answers" lerd plugin search
expect_200 "15.20" "http://$host/"
cleanup
