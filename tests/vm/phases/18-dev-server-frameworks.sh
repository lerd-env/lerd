#!/usr/bin/env bash
# Phase 18, frameworks served by their own dev server. Stands on its own: needs
# only lerd, and writes the definitions it uses as user definitions.
source "$(dirname "$0")/../lib.sh"
need_lerd
mkdir -p "$PROJECTS" "$HOME/.config/lerd/frameworks"
api=http://127.0.0.1:7073/api
# Another user's lerd holding the ports would fail every check below.
serving() { curl -s "$api/sites" | grep -q '"' && systemctl --user is-active -q lerd-nginx lerd-ui; }
wait_for 60 serving || {
	_fail "setup: this user's lerd is not serving (ss -ltnp, another user's lerd?)"
	exit 1
}
DEFS=$HOME/.config/lerd/frameworks
SITES=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/sites.yaml
CONFD=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/nginx/conf.d
UNITS=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
# npm 10 crashes resolving Nest's optional peers without this.
export npm_config_legacy_peer_deps=true
# ssh runs a non-interactive shell, and Debian's .bashrc returns before lerd's PATH line.
export PATH=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/bin:$PATH
idle_was=$(lerd idle status </dev/null 2>/dev/null | grep -oE 'timeout [0-9hms]+' | cut -d' ' -f2)
idle_on=$(lerd idle status </dev/null 2>/dev/null | grep -c 'Idle-suspend: enabled')

# define <name> <manifest> <package> <dev command> <port> <worker> <check> [extra yaml]
# Detects on <package>-vmlane, which only detects() writes: the real package may
# belong to another definition. The apps name their framework themselves.
define() {
	cat >"$DEFS/vm$1.yaml" <<YAML
name: vm$1
label: VM $1
public_dir: .
composer: "false"
detect:
  - package: {file: $2, name: "$3-vmlane"}
dev_server:
  command: $4
  port: $5
  move_port: true
${8:+  $8}
env:
  file: .env
  format: dotenv
  url_key: APP_URL
  services:
    redis:
      detect:
        - key: REDIS_URL
      vars:
        - REDIS_URL=redis://lerd-redis:6379/0
workers:
  tick:
    label: Tick
    command: $6
    host: true
  boxed:
    label: Boxed
    command: $6
  vite:
    label: Vite
    command: vite
    host: true
commands:
  - name: check
    label: Check
    command: $7
doctor:
  checks:
    - name: app_boots
      type: command
      command: $7
      timeout_seconds: 120
YAML
}

# body <dir>: what the site answers, past the waking page and a booting server.
body() {
	local r
	for _ in $(seq 60); do
		r=$(curl -s --max-time 20 "http://$(site_host "$1")/")
		case $r in *"Waking up"* | *"502 Bad"* | *"<title>Compiling"* | *"<title>Rebuilding"* | "") sleep 1 ;; *) break ;; esac
	done
	printf '%s\n' "$r"
}
answers() { body "$1" | grep -q -- "$2"; }
unit() { printf 'lerd-app-%s' "$(site_name "$1")"; }
declared_port() { grep -oE 'port: [0-9]+' "$1/.lerd.yaml" | grep -oE '[0-9]+'; }
registry_port() { awk -v n="$(site_name "$1")" '$2 == "name:" { hit = ($3 == n) } hit && $1 == "host_port:" { print $2; exit }' "$SITES"; }
# on_port <dir> <port>: the registry, nginx and the server's unit all say port.
on_port() {
	[ "$(registry_port "$1")" = "$2" ] &&
		grep -Eq "proxy_pass [^;]*:$2;" "$CONFD/$(site_host "$1").conf" &&
		grep -q "PORT=$2 " "$UNITS/$(unit "$1").service"
}
# moved <dir>: all three agree on a port other than the committed one.
moved() {
	local p
	p=$(registry_port "$1")
	echo "declared $(declared_port "$1"), registry $p"
	[ "$p" != "$(declared_port "$1")" ] && on_port "$1" "$p"
}
BLOCKER=
hold_port() {
	python3 -c "
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(s): s.send_response(200); s.end_headers(); s.wfile.write(b'WRONG APP')
    def log_message(*a): pass
http.server.ThreadingHTTPServer(('0.0.0.0', $1), H).serve_forever()" &
	BLOCKER=$!
	wait_for 10 curl -s "http://127.0.0.1:$1/"
}
free_port() { [ -n "$BLOCKER" ] && kill "$BLOCKER" 2>/dev/null && wait "$BLOCKER" 2>/dev/null; BLOCKER=; }
trap 'free_port; _summary' EXIT

# detects <kind> <manifest> <content> <port>: a manifest alone is recognised and
# offered the declared port.
detects() {
	local dir=$PROJECTS/vmdetect-$1
	mkdir -p "$dir"
	printf '%s' "$3" >"$dir/$2"
	check_out "18.2 $1 is detected from $2 and offered its declared port" "\"kind\":\"proxy\".*\"proxy_port\":$4" curl -s "$api/project/questions?dir=$dir"
	rm -rf "${PROJECTS:?}/vmdetect-$1"
}

# serve <dir> <kind>: refusal, then a link with the block init saves.
serve() {
	local dir=$1 q
	printf 'REDIS_URL=redis://localhost:6379/0\n' >"$dir/.env"
	echo "framework: vm$2" >"$dir/.lerd.yaml"
	# With no proxy block the definition's dev server is the proxy.
	check_out "18.2 $2 is served from its definition by a plain link" 'host proxy' bash -c "cd $dir && lerd link --yes"
	# lerd records the resolved path; ostree homes are a /var/home symlink.
	check_out "$2 runs the declared command" "host_command: " awk -v d="$(realpath "$dir")" '$1 == "path:" { hit = ($2 == d) } hit' "$SITES"
	check_not "$2 is not given PHP" 'php_version: "?[0-9]' awk -v d="$(realpath "$dir")" '$1 == "path:" { hit = ($2 == d) } hit && $1 == "php_version:"' "$SITES"
	(cd "$dir" && lerd unlink) </dev/null >/dev/null 2>&1
	q=$(curl -s "$api/project/questions?dir=$dir")
	echo "$q"
	check_out "$2 is offered its declared dev command" '"kind":"proxy"' echo "$q"
	python3 - "$dir" "$q" "$2" <<'PY' || _fail "$2: no questions to answer"
import json, sys
d, q = sys.argv[1], json.loads(sys.argv[2])
open(d + "/.lerd.yaml", "w").write("framework: vm%s\nservices: [redis]\nproxy:\n  command: %s\n  port: %d\n" % (sys.argv[3], json.dumps(q["proxy_command"]), q["proxy_port"]))
PY
	(cd "$dir" && lerd link --yes) </dev/null
	(cd "$dir" && lerd env) </dev/null
}

# features <id> <dir> <kind> <marker>: what a framework gives any site.
features() {
	local dir=$2 kind=$3
	check "$1 $kind answers with its own page" answers "$dir" "$4"
	check_out "$kind keeps its framework on the registry" "framework: vm$kind" awk -v n="$(site_name "$dir")" '$2 == "name:" { hit = ($3 == n) } hit' "$SITES"
	check "$kind has redis wired over loopback" grep -Eq '^REDIS_URL=redis://127\.0\.0\.1:[0-9]+' "$dir/.env"
	check "$kind has its URL" grep -q "^APP_URL=http://$(site_host "$dir")" "$dir/.env"
	rm -f "/tmp/lerd-vm-tick-$kind"
	(cd "$dir" && lerd worker start tick) </dev/null
	check "$kind host worker really runs" wait_for 60 test -s "/tmp/lerd-vm-tick-$kind"
	(cd "$dir" && lerd worker stop tick) </dev/null >/dev/null 2>&1
	check_out "$kind refuses a worker with no container" 'host: true' bash -c "cd $dir && lerd worker start boxed"
	check "$kind wrote no unit for it" test ! -e "$UNITS/lerd-boxed-$(site_name "$dir").service"
	check "$kind lerd run check" bash -c "cd $dir && lerd run check"
	check_out "$kind doctor has no failures" '0 failing|all checks pass' bash -c "cd $dir && lerd site:doctor"
}

# reloads <id> <dir> <kind> <file> <from> <to>
reloads() {
	body "$2" >/dev/null
	sed -i "s/$5/$6/" "$4"
	check "$1 $3 serves a save without a restart" wait_for 45 answers "$2" "$6"
}

# A framework whose create or dev command needs a binary the host lacks is not
# offered, and naming it stops before a folder is made.
define notool package.json notool 'vm-no-such-server run' 43190 true true 'create: sh -c true'
check_out "18.1 lerd new names the tool a framework needs" 'needs vm-no-such-server' bash -c "cd $PROJECTS && lerd new vmnotoolapp --framework=vmnotool; true"
check "18.1 and makes no folder" test ! -e "$PROJECTS/vmnotoolapp"
define notool package.json notool 'vm-no-such-server run' 43190 true true $'create: sh -c true\n  runtime: {name: vmlane-rt, label: VMLaneRT, binary: [vm-no-such-server]}'
check_out "18.1 a missing runtime lerd can install is named with its install command" 'runtime:install vmlane-rt' bash -c "cd $PROJECTS && lerd new vmnotoolapp --framework=vmnotool; true"
check_out "18.1 and runtime:list reports it missing" 'vmlane-rt@latest +not installed' lerd runtime:list
rm -f "$DEFS/vmnotool.yaml"

# A rerun on a used guest: the last run's sites still hold the declared ports,
# and 18.2 would be offered the next free one. Each block rebuilds its site.
for d in vmnestapp vmdjango vmaxum vmrails; do
	(cd "$PROJECTS/$d" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
done

# --- Node: the real NestJS scaffold, through lerd new.
tick='setInterval(function(){require("fs").writeFileSync("/tmp/lerd-vm-tick-nest","1")},500)'
define nest package.json @nestjs/core 'npm run start:dev' 43100 "node -e '$tick'" 'npm run build' \
	'create: npx --yes @nestjs/cli new --skip-git --package-manager npm'
detects nest package.json '{"dependencies":{"@nestjs/core-vmlane":"1"}}' 43100
nest=$PROJECTS/vmnestapp
(cd "$nest" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
rm -rf "${PROJECTS:?}/vmnestapp"
check_out "18.1 lerd new scaffolds through a host create command" 'created vmnestapp' bash -c "cd $PROJECTS && lerd new vmnestapp --framework=vmnest"
check "the project is where lerd said" test -f "$nest/nest-cli.json"
check "npm ci" bash -c "cd $nest && npm ci"
serve "$nest" nest
features 18.5 "$nest" nest 'Hello World'
reloads 18.9 "$nest" nest "$nest/src/app.service.ts" 'Hello World!' 'Hello SAVED'

# A PHP project that uses the same package stays a PHP project.
mixed=$PROJECTS/vmmixed
mkdir -p "$mixed"
echo '{"require":{"php":"*"}}' >"$mixed/composer.json"
echo '{"dependencies":{"@nestjs/core-vmlane":"^11"}}' >"$mixed/package.json"
check_out "18.3 a composer project with the package stays PHP" '"kind":"php"' curl -s "$api/project/questions?dir=$mixed"
rm -rf "${PROJECTS:?}/vmmixed"

# A parked folder never starts a project's host command by itself.
park=$PROJECTS/vmpark
mkdir -p "$park/vmparked"
echo '{"dependencies":{"@nestjs/core-vmlane":"^11"}}' >"$park/vmparked/package.json"
lerd park "$park" </dev/null
sleep 5
check_not "18.4 a parked dev-server project is not registered" 'vmparked' cat "$SITES"
lerd unpark "$park" </dev/null
rm -rf "${PROJECTS:?}/vmpark"

# --- Python: Django in a venv.
define django requirements.txt django "sh -c 'exec .venv/bin/python manage.py runserver \"\$HOST:\$PORT\"'" 43200 \
	".venv/bin/python -c \"import time; open('/tmp/lerd-vm-tick-django','w').write('1'); time.sleep(600)\"" '.venv/bin/python manage.py check'
detects django requirements.txt 'Django_vmlane>=1' 43200
dj=$PROJECTS/vmdjango
if python3 -c 'import ensurepip, venv' 2>/dev/null; then
	(cd "$dj" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmdjango"
	mkdir -p "$dj"
	check "install Django" bash -c "cd $dj && python3 -m venv .venv && .venv/bin/pip -q install django && echo 'Django>=5' >requirements.txt && .venv/bin/django-admin startproject mysite ."
	sed -i "s/ALLOWED_HOSTS = \[\]/ALLOWED_HOSTS = ['*']/" "$dj/mysite/settings.py"
	printf 'from django.http import HttpResponse\ndef home(r): return HttpResponse("django first")\n' >"$dj/mysite/views.py"
	sed -i 's|^urlpatterns = \[|from mysite.views import home\nurlpatterns = [path("", home),|' "$dj/mysite/urls.py"
	serve "$dj" django
	features 18.6 "$dj" django 'django first'
	reloads 18.9 "$dj" django "$dj/mysite/views.py" 'django first' 'django SAVED'
else
	skip "18.6 django" "the guest has no python3 venv"
fi

# --- Rust and Ruby need a C compiler, which an immutable guest has not.
define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' \
	'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}'
define rails Gemfile rails "sh -c 'exec bin/rails server --binding \"\$HOST\"'" 43400 \
	"bin/rails runner \"File.write('/tmp/lerd-vm-tick-rails', '1'); sleep 600\"" 'bin/rails runner "exit 0"'
detects axum Cargo.toml $'[dependencies]\naxum-vmlane = "1"\n' 43300
detects rails Gemfile "gem 'rails-vmlane'" 43400
rs=$PROJECTS/vmaxum
if have cargo && have cc; then
	(cd "$rs" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmaxum"
	mkdir -p "$rs/src/bin"
	cat >"$rs/Cargo.toml" <<'TOML'
[package]
name = "vmaxum"
version = "0.1.0"
edition = "2021"
default-run = "vmaxum"
[dependencies]
axum = "0.8"
tokio = { version = "1", features = ["rt-multi-thread", "macros", "net"] }
TOML
	cat >"$rs/src/main.rs" <<'RS'
use axum::{routing::get, Router};
#[tokio::main]
async fn main() {
    let var = |k: &str, d: &str| std::env::var(k).unwrap_or(d.into());
    let addr = format!("{}:{}", var("HOST", "0.0.0.0"), var("PORT", "3000"));
    let app = Router::new().route("/", get(|| async { "axum first" }))
        .route("/boom", get(|| async { if true { panic!("boom") }; "never" }));
    axum::serve(tokio::net::TcpListener::bind(addr).await.unwrap(), app).await.unwrap();
}
RS
	echo 'fn main() { std::fs::write("/tmp/lerd-vm-tick-axum", "1").unwrap(); std::thread::sleep(std::time::Duration::from_secs(600)); }' >"$rs/src/bin/tick.rs"
	check "cargo build" bash -c "cd $rs && cargo build"
	serve "$rs" axum
	features 18.7 "$rs" axum 'axum first'
	# Build tools the definition suggests are warnings with what to do, never
	# failures, and the doctor writes nothing into the project.
	tooldef=$'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}\n  tools: [{name: vm-missing, binary: [vm-no-such-tool], why: is a lane fixture, install: nothing to install}, {name: vm-installable, binary: [vm-no-such-tool-2], why: is a lane fixture, install: sh -c true}, {name: vm-unused, binary: [sh], why: is a lane fixture, snippet: {files: [.cargo/config.toml], contains: vmlane-marker, content: "# vmlane-marker"}}]'
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' "$tooldef"
	doc=$(cd "$rs" && lerd site:doctor </dev/null 2>&1)
	check_out "18.14 a missing build tool is a warning with its install hint" 'vm-no-such-tool is not installed.*nothing to install' echo "$doc"
	check_out "18.14 an unused one prints what to add" 'Add to .cargo/config.toml' echo "$doc"
	check_out "18.14 one whose installer is on the host offers to install it" 'fix: build_tool_install_vm_installable' echo "$doc"
	check "18.14 one with a prose hint offers nothing to run" bash -c "! grep -q 'build_tool_install_vm_missing' <<<\"\$1\"" _ "$doc"
	check_out "18.14 and neither fails the doctor" '0 failing|all checks pass' echo "$doc"
	check "18.14 the doctor wrote nothing into the project" test ! -e "$rs/.cargo/config.toml"
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' \
		'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}'
	# The build page stands in for nginx's 502 while the compiled server is down.
	page() { curl -s -o /dev/null -w '%{http_code}' "http://$(site_host "$rs")/" | grep -qx 503 && curl -s "http://$(site_host "$rs")/" | grep -q -- "$1"; }
	tail_has() { curl -s "$api/sites/$(site_host "$rs")/build" | grep -q -- "$1"; }
	check_out "18.11 a route that crashes keeps its own 502" '^502$' curl -s -o /dev/null -w '%{http_code}' "http://$(site_host "$rs")/boom"
	check_not "18.11 a route that crashes is not called a rebuild" 'Rebuilding|Compiling' curl -s "http://$(site_host "$rs")/boom"
	systemctl --user stop "$(unit "$rs")"
	check "18.11 a compiled server stopped by hand says so" page '<h1>Dev server stopped</h1>'
	sed -i 's/"axum first"/axum_broken/' "$rs/src/main.rs"
	systemctl --user start "$(unit "$rs")"
	check "18.11 a failed build says so" wait_for 120 page '<h1>Build failed</h1>'
	check "18.11 the dashboard shows the compiler's error" tail_has 'cannot find value'
	check_out "18.32 the MCP logs tool reads the compiler's error" 'cannot find value' mcp_call logs "{\"action\":\"fetch\",\"source\":\"build\",\"path\":\"$rs\"}"
	check_not "18.11 the page keeps the compiler's output to itself" 'cannot find value' curl -s "http://$(site_host "$rs")/"
	check_not "18.11 the failed build is not rebuilt on every restart" 'building with.*building with' \
		bash -c "sleep 12; journalctl --user -u $(unit "$rs") --since '-15s' --no-pager | tr '\n' ' '"
	sed -i 's/axum_broken/"axum first"/' "$rs/src/main.rs"
	check "18.11 saving the fix brings the site back with no lerd command" wait_for 120 answers "$rs" 'axum first'
	systemctl --user stop "$(unit "$rs")"
	(cd "$rs" && cargo clean -q)
	rm -rf "${XDG_DATA_HOME:-$HOME/.local/share}/lerd/devserver-build"
	systemctl --user start "$(unit "$rs")"
	check "18.11 a server building for the first time says Compiling" wait_for 60 page 'first build can take a few minutes'
	check "18.11 the dashboard tails the first build" tail_has 'Compiling'
	check "18.11 the first build ends on the app" answers "$rs" 'axum first'
	# The page and the build follow the definition as it is now, so a store
	# update reaches a site linked before it with no re-link.
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check'
	systemctl --user stop "$(unit "$rs")"
	check_out "18.11 a definition that drops its build step keeps nginx's 502" '502 Bad Gateway' curl -s "http://$(site_host "$rs")/"
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' \
		'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}'
	check "18.11 one that gains it serves the page with no re-link" page '<h1>Dev server stopped</h1>'
	systemctl --user start "$(unit "$rs")"
	check "18.11 and starts on it" wait_for 60 answers "$rs" 'axum first'
	# A server that takes its listening socket from lerd (listenfd) keeps it
	# through its watcher's restarts; one without the package binds its own.
	cp "$rs/src/main.rs" "$rs/src/main.rs.plain"
	inherited() { journalctl --user -u "$(unit "$rs")" --since "$1" --no-pager | grep -q 'inherited its socket'; }
	sockdef=$'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}\n  socket: {mode: inherit, check: {package: {file: Cargo.toml, name: listenfd}}}'
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' "$sockdef"
	since=$(date '+%F %T')
	systemctl --user restart "$(unit "$rs")"
	check "18.12 a project without listenfd binds its own socket" wait_for 120 answers "$rs" 'axum first'
	check_not "18.12 and is not handed one" 'inherited its socket' journalctl --user -u "$(unit "$rs")" --since "$since" --no-pager
	check "add listenfd" bash -c "cd $rs && cargo add -q listenfd@1"
	cat >"$rs/src/main.rs" <<'RS'
use axum::{routing::get, Router};
#[tokio::main]
async fn main() {
    let var = |k: &str, d: &str| std::env::var(k).unwrap_or(d.into());
    let app = Router::new().route("/", get(|| async { "axum first" }));
    let listener = match listenfd::ListenFd::from_env().take_tcp_listener(0).unwrap() {
        Some(l) => { l.set_nonblocking(true).unwrap(); eprintln!("vmaxum inherited its socket"); tokio::net::TcpListener::from_std(l).unwrap() }
        None => tokio::net::TcpListener::bind(format!("{}:{}", var("HOST", "0.0.0.0"), var("PORT", "3000"))).await.unwrap(),
    };
    axum::serve(listener, app).await.unwrap();
}
RS
	since=$(date '+%F %T')
	systemctl --user restart "$(unit "$rs")"
	check "18.12 a project with listenfd is handed lerd's socket" wait_for 180 inherited "$since"
	check "18.12 and answers on it" wait_for 60 answers "$rs" 'axum first'
	if have cargo-watch; then
		sed -i "s/command: .*/command: cargo watch -x 'run --bin vmaxum'/" "$rs/.lerd.yaml"
		(cd "$rs" && lerd link --yes) </dev/null >/dev/null
		check "18.12 cargo watch serves" wait_for 180 answers "$rs" 'axum first'
		codes=$(mktemp)
		for _ in $(seq 300); do curl -s -m 320 -o /dev/null -w '%{http_code}\n' "http://$(site_host "$rs")/" >>"$codes" & sleep 0.05; done &
		sleep 3
		sed -i 's/"axum first"/"axum socket"/' "$rs/src/main.rs"
		wait
		check_not "18.12 a rebuild under cargo watch refuses no request" '^[^2]' cat "$codes"
		check "18.12 and serves the change" wait_for 120 answers "$rs" 'axum socket'
		sed -i 's/"axum socket"/axum_broken/' "$rs/src/main.rs"
		sleep 5
		check_out "18.12 a broken build on the held socket says so after the timeout" '^503 .*Not answering' \
			bash -c "curl -s -m 200 -w '%{http_code} ' -o /tmp/lerd-vm-held.html http://$(site_host "$rs")/; grep -o 'Not answering' /tmp/lerd-vm-held.html | head -1"
		sed -i 's/axum_broken/"axum socket"/' "$rs/src/main.rs"
		check "18.12 and serves again once fixed" wait_for 120 answers "$rs" 'axum socket'
		# A port moved at start is in the watcher's environment, so its own
		# restarts of the server stay on it.
		port=$(registry_port "$rs")
		systemctl --user stop "$(unit "$rs")"
		hold_port "$port"
		(cd "$rs" && lerd restart) </dev/null >/dev/null 2>&1
		check "18.13 a watcher-run server whose port was taken starts on another" wait_for 120 moved "$rs"
		sed -i 's/"axum socket"/"axum moved"/' "$rs/src/main.rs"
		check "18.13 and its watcher's restart stays there" wait_for 120 answers "$rs" 'axum moved'
		free_port
		sed -i 's/"axum moved"/"axum socket"/' "$rs/src/main.rs"
		rm -f "$codes"
		sed -i 's/command: .*/command: cargo run --bin vmaxum/' "$rs/.lerd.yaml"
	else
		skip "18.12 cargo watch keeps every request" "the guest has no cargo-watch"
		skip "18.13 watcher keeps a moved port" "the guest has no cargo-watch"
	fi
	# mv keeps the copy's older mtime, which cargo would take for up to date.
	mv "$rs/src/main.rs.plain" "$rs/src/main.rs" && touch "$rs/src/main.rs"
	define axum Cargo.toml axum 'cargo run --bin vmaxum' 43300 'cargo run --bin tick' 'cargo check' \
		'build: {command: cargo build --bin vmaxum, watch: [src, Cargo.toml]}'
	(cd "$rs" && lerd link --yes) </dev/null >/dev/null
	check "18.12 back on its own socket" wait_for 120 answers "$rs" 'axum first'
	# A sleeping compiled site wakes on what it built, and rebuilds only when a
	# watched file changed meanwhile, behind the build page rather than waking.
	(cd "$rs" && lerd restart) </dev/null >/dev/null 2>&1
	check "back on its declared port" wait_for 120 answers "$rs" 'axum first'
	lerd idle on </dev/null >/dev/null 2>&1
	lerd idle timeout 1m </dev/null >/dev/null
	asleep() { ! systemctl --user is-active -q "$(unit "$rs")"; }
	check "the compiled site falls asleep" wait_for 240 asleep
	sleep 5
	since=$(date '+%F %T')
	check "18.13 an unchanged compiled site wakes on what it built" answers "$rs" 'axum first'
	check_not "18.13 without building" 'building with' journalctl --user -u "$(unit "$rs")" --since "$since" --no-pager
	# A slow build script makes the rebuild long enough to see the page.
	printf 'fn main() { println!("cargo:rerun-if-changed=src"); std::thread::sleep(std::time::Duration::from_secs(15)); }\n' >"$rs/build.rs"
	(cd "$rs" && cargo build -q --bin vmaxum)
	check "it falls asleep again" wait_for 240 asleep
	sleep 5
	sed -i 's/"axum first"/"axum woke"/' "$rs/src/main.rs"
	check_out "18.13 one changed while asleep wakes onto the build page" '^503 Rebuilding' \
		bash -c "curl -s -m 120 -o /tmp/lerd-vm-wake.html -w '%{http_code} ' http://$(site_host "$rs")/; grep -o 'Rebuilding' /tmp/lerd-vm-wake.html | head -1"
	check "18.13 and then serves the change" wait_for 120 answers "$rs" 'axum woke'
	rm -f "$rs/build.rs"
	sed -i 's/"axum woke"/"axum first"/' "$rs/src/main.rs"
	# cargo run does not watch, so the restored source needs a restart.
	systemctl --user restart "$(unit "$rs")"
	lerd idle timeout "${idle_was:-30m}" </dev/null >/dev/null
	[ "$idle_on" = 1 ] || lerd idle off </dev/null >/dev/null 2>&1
	check "awake again after it" wait_for 120 answers "$rs" 'axum first'
	# cargo run does not watch; the catalog's rust plugin does.
	lerd plugin list </dev/null 2>/dev/null | grep -q '^rust ' || check "install the rust plugin" lerd plugin install rust
	sed -i 's/command: .*/command: lerd rust:dev/' "$rs/.lerd.yaml"
	(cd "$rs" && lerd link --yes) </dev/null
	reloads 18.10 "$rs" axum "$rs/src/main.rs" 'axum first' 'axum SAVED'
	sed -i 's/"axum SAVED"/"axum BROKEN/' "$rs/src/main.rs"
	sleep 10
	check "18.10 a failed build leaves the last one serving" answers "$rs" 'axum SAVED'
else
	skip "18.7 axum" "the guest has no cargo and C compiler"
	skip "18.10 rust plugin" "the guest has no cargo and C compiler"
	skip "18.11 build page" "the guest has no cargo and C compiler"
	skip "18.12 socket" "the guest has no cargo and C compiler"
	skip "18.13 compiled sleep" "the guest has no cargo and C compiler"
	skip "18.14 build tools" "the guest has no cargo and C compiler"
fi
rb=$PROJECTS/vmrails
if have rails && have bundle && have cc; then
	(cd "$rb" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmrails"
	check "rails new" bash -c "cd $PROJECTS && rails new vmrails --skip-git --minimal --skip-bundle && cd vmrails && bundle config set --local path vendor/bundle && bundle install && bin/rails generate controller home index"
	sed -i 's|^end|  root "home#index"\nend|' "$rb/config/routes.rb"
	serve "$rb" rails
	features 18.8 "$rb" rails 'Home#index'
	reloads 18.9 "$rb" rails "$rb/app/views/home/index.html.erb" 'Home#index' 'Home SAVED'
else
	skip "18.8 rails" "the guest has no rails, bundler and C compiler"
fi

# --- The port, on the Nest site: its server stays alive when it cannot bind.
port=$(declared_port "$nest")
body "$nest" >/dev/null
hash=$(sha256sum "$nest/.lerd.yaml")
(cd "$nest" && lerd pause) </dev/null
wait_for 15 bash -c "! ss -ltnH | grep -q ':$port '"
hold_port "$port"
check_out "18.15 unpause says the port is taken and where the site went" "port $port is taken" bash -c "cd $nest && lerd unpause"
check "18.15 the site is its own app, not the one on its port" answers "$nest" 'Hello SAVED'
check "registry, nginx and the server moved together" moved "$nest"
was=$(registry_port "$nest")
(cd "$nest" && lerd restart) </dev/null
check "18.16 a restart keeps the moved port" on_port "$nest" "$was"
check "18.16 and the site answers" answers "$nest" 'Hello SAVED'
(cd "$nest" && lerd link --yes) </dev/null
check "a re-link keeps it too" on_port "$nest" "$was"
check_out "doctor agrees the port is fine" '✓ Dev Server Port' bash -c "cd $nest && lerd site:doctor"
check "18.17 .lerd.yaml is untouched" bash -c "[ '$hash' = \"\$(sha256sum $nest/.lerd.yaml)\" ]"
free_port
(cd "$nest" && lerd restart) </dev/null
check "18.18 the declared port comes back once free" on_port "$nest" "$port"
check "18.18 and the site answers" answers "$nest" 'Hello SAVED'
# A stop right after a start used to leave a node past the SIGTERM for systemd's 90s.
u=$(unit "$nest")
check "18.19 a dev server stopped right after it starts stops within 20s" bash -c "systemctl --user start $u; sleep 1; s=\$(date +%s); systemctl --user stop $u; [ \$((\$(date +%s) - s)) -le 20 ]"
systemctl --user start "$u"
check "and it serves again" wait_for 60 answers "$nest" 'Hello SAVED'

# Phase 6 leaves idle-suspend off, so turn it on for the sleep and put it back after.
lerd idle on </dev/null >/dev/null 2>&1
lerd idle timeout 1m </dev/null
# An install reads the sleep record, so it has to be there once the unit is down.
check "18.33 the site is on record as asleep by the time its dev server stops" bash -c '
	for _ in $(seq 2400); do systemctl --user is-active -q "$1" || break; sleep 0.1; done
	! systemctl --user is-active -q "$1" &&
		awk -v s="$2" "\$1==\"-\" && \$2==\"name:\" {k=(\$3==s)} k && /idle_suspended_workers/ {f=1} END {exit !f}" "$3"' _ "$(unit "$nest")" "$(site_name "$nest")" "$SITES"
check "18.33 lerd install succeeds while the site sleeps" lerd install
check_out "18.33 and keeps the sleeping site on its waking vhost" '_lerd/wake' cat "$CONFD/$(site_host "$nest").conf"
hold_port "$port"
check "18.20 a sleeping site wakes on another port" answers "$nest" 'Hello SAVED'
check "18.20 with nginx following" wait_for 30 moved "$nest"
free_port
(cd "$nest" && lerd restart) </dev/null
lerd idle timeout "${idle_was:-30m}" </dev/null
[ "$idle_on" = 1 ] || lerd idle off </dev/null >/dev/null 2>&1

(cd "$nest" && lerd stop) </dev/null >/dev/null 2>&1
hold_port "$port"
lerd start </dev/null
check "18.21 lerd start moves it as well" answers "$nest" 'Hello SAVED'
check "18.21 with nginx following" moved "$nest"
free_port
(cd "$nest" && lerd restart) </dev/null

sed -i "s/port: $port/port: 43155/" "$nest/.lerd.yaml"
(cd "$nest" && lerd link --yes) </dev/null
check "18.22 an edited port reaches nginx and the server" on_port "$nest" 43155
check "18.22 and the site answers" answers "$nest" 'Hello SAVED'

# A command that names its port is never moved, and doctor says why it is down.
fixed=$PROJECTS/vmfixed
mkdir -p "$fixed"
echo '{"name":"vmfixed","dependencies":{"@nestjs/core-vmlane":"*"}}' >"$fixed/package.json"
echo "require('http').createServer((q,r)=>r.end('fixed ok')).listen(+process.argv[2],'0.0.0.0')" >"$fixed/server.js"
printf 'proxy:\n  command: node server.js 43500\n  port: 43500\n' >"$fixed/.lerd.yaml"
hold_port 43500
(cd "$fixed" && lerd link --yes) </dev/null
sleep 4
check "18.23 a command naming its port is not moved" bash -c "[ '$(registry_port "$fixed")' = 43500 ]"
check_out "18.23 doctor names the taken port" 'another process has port 43500' bash -c "cd $fixed && lerd site:doctor"
free_port
check "the server recovers once the port is free" wait_for 60 answers "$fixed" 'fixed ok'
(cd "$fixed" && lerd unlink) </dev/null >/dev/null 2>&1
rm -rf "${PROJECTS:?}/vmfixed"

# A worktree of a dev-server site runs its own server on its own port.
(cd "$nest" && printf 'node_modules\ndist\n' >.gitignore && rm -f .env.before_lerd && git init -q && git add . && git -c user.email=t@t -c user.name=t commit -qm nest) </dev/null
check "lerd worktree add" bash -c "cd $nest && lerd worktree add -b vmbranch"
wt=$(git -C "$nest" worktree list --porcelain | awk '/^worktree/ { p = $2 } END { print p }')
check "the worktree is a checkout of its own" bash -c "[ -n '$wt' ] && [ '$wt' != '$nest' ]"
[ -d "$wt/node_modules" ] || (cd "$wt" && npm ci) </dev/null >/dev/null 2>&1
[ "$wt" != "$nest" ] && sed -i 's/Hello SAVED/Hello BRANCH/' "$wt/src/app.service.ts"
# The site's wildcard answers 200 for any branch name, so only the branch's own text counts.
check "18.24 the worktree serves its own code" wait_for 120 bash -c "curl -s --max-time 20 http://vmbranch.$(site_host "$nest")/ | grep -q 'Hello BRANCH'"
expect_200 18.24 "http://vmbranch.$(site_host "$nest")/"
check "and the site still serves its own" answers "$nest" 'Hello SAVED'
# A vite worker's dev-server setup rewrites the worktree's vhost; a stub package
# and config are enough to reach it, the worker itself need not come up.
mkdir -p "$wt/node_modules/vite"
echo 'export default {}' >"$wt/vite.config.js"
(cd "$wt" && lerd worker start vite) </dev/null >/dev/null 2>&1
wtconf="$CONFD/vmbranch.$(site_host "$nest").conf"
check "18.25 a vite worker started in the worktree keeps its vhost a proxy" bash -c "grep -q proxy_pass '$wtconf' && ! grep -q fastcgi_pass '$wtconf'"
check "18.25 and the worktree still serves its own code" wait_for 60 bash -c "curl -s --max-time 20 http://vmbranch.$(site_host "$nest")/ | grep -q 'Hello BRANCH'"
(cd "$wt" && lerd worker stop vite) </dev/null >/dev/null 2>&1
# Only creating a worktree starts its dev server: a commit and a watcher restart leave a stopped one down.
wtunit=$(systemctl --user list-units --plain --no-legend "$(unit "$nest")-*" | awk '{ print $1; exit }')
systemctl --user stop "$wtunit"
(cd "$wt" && git -c user.email=t@t -c user.name=t commit -q --allow-empty -m branch) </dev/null
systemctl --user restart lerd-watcher
sleep 20
check "18.35 a stopped worktree dev server stays down through a commit and a watcher restart" bash -c "[ -n '$wtunit' ] && ! systemctl --user is-active -q '$wtunit'"
# The app worker in a worktree is that worktree's dev server.
check "18.36 lerd worker start app starts the worktree's dev server" bash -c "cd $wt && lerd worker start app"
check "18.36 and the worktree serves its own code again" wait_for 120 bash -c "curl -s --max-time 20 http://vmbranch.$(site_host "$nest")/ | grep -q 'Hello BRANCH'"
check "18.36 lerd worker stop app stops it" bash -c "cd $wt && lerd worker stop app && ! systemctl --user is-active -q '$wtunit'"
# A worktree added while the watcher is down gets its dev server from the boot pass.
late="${nest}-vmlate"
systemctl --user stop lerd-watcher
git -C "$nest" worktree add -q -b vmlate "$late" </dev/null >/dev/null 2>&1
[ -d "$late" ] && sed -i 's/Hello SAVED/Hello LATE/' "$late/src/app.service.ts"
[ -d "$late/node_modules" ] || (cd "$late" && npm ci) </dev/null >/dev/null 2>&1
systemctl --user start lerd-watcher
check "18.37 a worktree added while the watcher is down gets its dev server" wait_for 240 bash -c "curl -s --max-time 20 http://vmlate.$(site_host "$nest")/ | grep -q 'Hello LATE'"
# One removed and added again at the same path meanwhile is a new worktree, not the stopped one.
systemctl --user stop lerd-watcher
git -C "$nest" worktree remove --force "$late" </dev/null
git -C "$nest" worktree add -q "$late" vmlate </dev/null >/dev/null 2>&1
[ -d "$late" ] && sed -i 's/Hello SAVED/Hello AGAIN/' "$late/src/app.service.ts"
[ -d "$late/node_modules" ] || (cd "$late" && npm ci) </dev/null >/dev/null 2>&1
systemctl --user start lerd-watcher
check "18.38 a worktree removed and added again while the watcher is down gets its dev server" wait_for 240 bash -c "curl -s --max-time 20 http://vmlate.$(site_host "$nest")/ | grep -q 'Hello AGAIN'"
# An unlink takes the dev servers down with the site, which is not the user stopping them.
(cd "$nest" && lerd unlink && lerd link --yes) </dev/null
systemctl --user restart lerd-watcher
check "18.39 a site unlinked and linked again gets its worktree's dev server back" wait_for 120 bash -c "curl -s --max-time 20 http://vmlate.$(site_host "$nest")/ | grep -q 'Hello AGAIN'"
(cd "$nest" && lerd worktree remove --force vmlate) </dev/null
(cd "$nest" && lerd worktree remove vmbranch) </dev/null

# A project linked without the runtime its framework names, a small mise tool
# standing in for Go, says so on link, on its page and in doctor, and comes up
# by itself once the dashboard's endpoint installs it. go.mod, so its unit gets
# the toolchain dirs a Go project's would.
# Only an install the lane made is undone, marked by a file, and in full, since
# mise unuse leaves the shim behind.
rt_mark=$HOME/.cache/lerd-vmlane-shellcheck
rt_reset() {
	[ -e "$rt_mark" ] || return 0
	{ "$HOME/.local/bin/mise" unuse -g shellcheck && "$HOME/.local/bin/mise" uninstall --all shellcheck && "$HOME/.local/bin/mise" reshim; } </dev/null >/dev/null 2>&1
	rm -f "$rt_mark"
}
rt_reset
if command -v shellcheck >/dev/null 2>&1 || [ -e "$HOME/.local/share/mise/shims/shellcheck" ]; then
	skip "18.27 runtime on link" "shellcheck is already installed outside lerd's lane"
	skip "18.28 System > Runtimes" "shellcheck is already installed outside lerd's lane"
	skip "18.29 a second release line" "shellcheck is already installed outside lerd's lane"
else
	rtcmd='sh -c '"'"'shellcheck --version >/dev/null && exec python3 -m http.server "$PORT" --bind "$HOST"'"'"''
	define rt go.mod rtlane "$rtcmd" 43700 true true $'runtime: {name: shellcheck, label: ShellCheck, binary: [shellcheck]}\n  tools: [{name: vmlane-snip, binary: [sh], why: is a lane fixture, snippet: {files: [~/.config/lerd-vmlane/snip.toml], contains: vmlane-marker, content: "[vmlane]\\nmarker = \\"vmlane-marker\\"\\n"}}]'
	rtapp=$PROJECTS/vmrtapp
	(cd "$rtapp" 2>/dev/null && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "${PROJECTS:?}/vmrtapp" "$HOME/.config/lerd-vmlane"
	mkdir -p "$rtapp" && printf 'module vmrtapp\n\ngo 1.22\n\nrequire rtlane-vmlane v1.0.0\n' >"$rtapp/go.mod" && echo 'runtime served' >"$rtapp/index.html"
	check_out "18.27 a link without its runtime says what to install" 'ShellCheck is not installed.*runtime:install shellcheck@latest' bash -c "cd $rtapp && lerd link --yes"
	check "18.27 the site's page names the missing runtime" wait_for 30 bash -c "curl -s http://$(site_host "$rtapp")/ | grep -q 'ShellCheck is not installed'"
	check_out "18.27 doctor fails it with the install" 'fix: runtime_install_shellcheck@latest' bash -c "cd $rtapp && lerd site:doctor"
	check_out "18.28 System > Runtimes lists it as missing" '"tool":"shellcheck@latest"[^}]*"installed":false' curl -s "$api/runtimes"
	check_out "18.28 and names the site that runs on it" '"tool":"shellcheck@latest"[^}]*"sites":\[[^]]*"'"$(site_host "$rtapp")"'"' curl -s "$api/runtimes"
	mkdir -p "$(dirname "$rt_mark")" && touch "$rt_mark"
	check_out "18.27 the dashboard installs it through mise" '"exit":0' bash -c "curl -s -N -X POST -H 'X-Lerd-CSRF: 1' '$api/runtimes/install?name=shellcheck@latest' | tail -3"
	check "18.27 and the site comes up by itself" wait_for 120 answers "$rtapp" 'runtime served'
	check_out "18.28 and System > Runtimes shows the version mise installed" '"tool":"shellcheck@latest"[^}]*"installed":true[^}]*"version":"[0-9]' curl -s "$api/runtimes"
	check_out "18.27 doctor offers to turn an unused tool on for every project" 'fix: build_tool_snippet_vmlane_snip' bash -c "cd $rtapp && lerd site:doctor"
	check_out "18.27 the fix writes the user-wide file" 'vmlane-marker' bash -c "curl -s -N -X POST -H 'X-Lerd-CSRF: 1' '$api/sites/$(site_host "$rtapp")/doctor/fix/build_tool_snippet_vmlane_snip/run' >/dev/null; cat ~/.config/lerd-vmlane/snip.toml"
	check "18.27 and never the project's" test ! -e "$rtapp/.config"
	# Versions as Node's work: a second line beside the default, a site's own pin
	# in its .tool-versions, and the default picked from the page.
	check_out "18.29 a second line installs beside the default" '"exit":0' bash -c "curl -s -N -X POST -H 'X-Lerd-CSRF: 1' '$api/runtimes/install?name=shellcheck@latest&version=0.9' | tail -3"
	rt_other=$(curl -s "$api/runtimes" | grep -o '"tool":"shellcheck@latest"[^}]*' | grep -o '"other_versions":\["[^"]*' | sed 's/.*\["//')
	check_out "18.29 and gets a row of its own" '^0\.9\.' echo "$rt_other"
	check_out "18.29 a site pins it in its .tool-versions" 'shellcheck 0\.9\.' bash -c "curl -s -X POST -H 'X-Lerd-CSRF: 1' '$api/runtimes/site-version?name=shellcheck@latest&domain=$(site_host "$rtapp")&version=$rt_other' >/dev/null; cat $rtapp/.tool-versions"
	check_out "18.29 and the page files the site under it" '"sites_by_version":\{[^}]*"'"$rt_other"'":\["'"$(site_host "$rtapp")"'"' curl -s "$api/runtimes"
	check "18.29 back to the default drops the pin" bash -c "curl -s -X POST -H 'X-Lerd-CSRF: 1' '$api/runtimes/site-version?name=shellcheck@latest&domain=$(site_host "$rtapp")&version=' >/dev/null; test ! -e $rtapp/.tool-versions"
	check_out "18.29 lerd runtime:use --site pins it by the site's name" "shellcheck $rt_other" bash -c "lerd runtime:use shellcheck@latest $rt_other --site vmrtapp >/dev/null && cat $rtapp/.tool-versions"
	lerd runtime:use shellcheck@latest default --site vmrtapp </dev/null >/dev/null 2>&1
	check_out "18.29 the page makes it the default" '"ok":true' curl -s -X POST -H 'X-Lerd-CSRF: 1' "$api/runtimes/default?name=shellcheck@latest&version=$rt_other"
	check_out "18.29 and mise's global config says so" '"tool":"shellcheck@latest"[^}]*"version":"0\.9\.' curl -s "$api/runtimes"
	# No framework at all: only its .lerd.yaml command calls the runtime's program.
	rtcmdapp=$PROJECTS/vmrtcmd
	rm -rf "$rtcmdapp" && mkdir -p "$rtcmdapp"
	printf 'proxy:\n  command: sh -c '"'"'shellcheck --version >/dev/null; exec python3 -m http.server "$PORT"'"'"'\n  port: 43710\n' >"$rtcmdapp/.lerd.yaml"
	(cd "$rtcmdapp" && lerd link --yes) </dev/null >/dev/null 2>&1
	check_out "18.28 a site whose .lerd.yaml command calls it counts too" '"tool":"shellcheck@latest"[^}]*"sites":\[[^]]*"'"$(site_host "$rtcmdapp")"'"' curl -s "$api/runtimes"
	(cd "$rtcmdapp" && lerd unlink) </dev/null >/dev/null 2>&1
	rm -rf "$rtcmdapp"
	check_out "18.28 remove refuses while a site runs on it" 'cannot remove ShellCheck, linked sites run on it' lerd runtime:remove shellcheck@latest
	(cd "$rtapp" && lerd unlink) </dev/null >/dev/null 2>&1
	check_out "18.28 the dashboard removes it once no site runs on it" '"exit":0' bash -c "curl -s -N -X POST -H 'X-Lerd-CSRF: 1' '$api/runtimes/remove?name=shellcheck@latest' | tail -3"
	check_out "18.28 and System > Runtimes lists it as missing again" '"tool":"shellcheck@latest"[^}]*"installed":false' curl -s "$api/runtimes"
	check_out "18.34 the MCP runtime tool lists it as not installed" 'shellcheck@latest +not installed' mcp_call runtime '{"action":"lang_list"}'
	check "18.34 its lang_install installs it through mise" mcp_ok runtime '{"action":"lang_install","name":"shellcheck@latest","confirm":true}'
	check_out "18.34 and lang_list then shows it installed" 'shellcheck@latest +installed' mcp_call runtime '{"action":"lang_list"}'
	rt_reset
	rm -rf "${PROJECTS:?}/vmrtapp" "$HOME/.config/lerd-vmlane" "$DEFS/vmrt.yaml"
fi


# A host-served site reaches its database on the port lerd publishes, so the
# schedule has to find it from a loopback URL, not only a lerd-<engine> host.
dbapp=$PROJECTS/vmdbapp
rm -rf "$dbapp" && mkdir -p "$dbapp"
myport=$(python3 -c 'import yaml,os; s=(yaml.safe_load(open(os.path.expanduser("~/.config/lerd/config.yaml"))) or {}).get("services",{}).get("mysql") or {}; print(s.get("published_port") or s.get("port") or 3306)')
printf 'services: [mysql]\nproxy:\n  command: python3 -m http.server 43720\n  port: 43720\n' >"$dbapp/.lerd.yaml"
printf 'DATABASE_URL=mysql://root:lerd@127.0.0.1:%s/vmdbapp\n' "$myport" >"$dbapp/.env"
(cd "$dbapp" && lerd link --yes) </dev/null >/dev/null 2>&1
check_out "18.31 a loopback database URL puts the site on the snapshot schedule" 'vmdbapp +mysql' bash -c "cd $dbapp && lerd db:snapshot:auto on >/dev/null 2>&1 && lerd db:snapshot:auto site on >/dev/null 2>&1 && lerd db:snapshot:auto status"
(cd "$dbapp" && lerd db:snapshot:auto site default && lerd db:snapshot:auto off && lerd unlink) </dev/null >/dev/null 2>&1
rm -rf "$dbapp"

expect_200 18.26 "http://$(site_host "$nest")/"
