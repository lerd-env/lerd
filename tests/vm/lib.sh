# Sourced by every phase script on the guest. Each check prints one line,
# PASS <name> or FAIL <name> (<why>); everything else a check prints is detail
# that vm.sh keeps in the log and out of the terminal. A check's name starts
# with the id of the plan checkbox it proves ("2.6 https answers 200"), which
# is how `vm.sh coverage` knows what is covered; `checkboxes.py list <phase>`
# prints the ids.
# shellcheck shell=bash

export PATH="$HOME/.local/bin:$PATH"
# A non-interactive ssh session can arrive with no locale (fresh Omarchy does),
# and then grep counts lerd's ✓ as three characters and patterns miss.
[ -n "${LANG:-}${LC_ALL:-}" ] || export LANG=C.UTF-8
PASSES=0
FAILS=0
SKIPS=0
TODOS=0
PHASE=${PHASE:-$(basename "$0" .sh)}

_pass() { PASSES=$((PASSES + 1)); echo "PASS $1"; }
_fail() { FAILS=$((FAILS + 1)); echo "FAIL $1${2:+ ($2)}"; }

# check <name> <cmd...>: passes when the command exits 0.
check() {
	local name=$1 rc
	shift
	echo "--- $name: $*"
	"$@" </dev/null
	rc=$?
	if [ "$rc" = 0 ]; then _pass "$name"; else _fail "$name" "exit $rc"; fi
}

# check_out <name> <regex> <cmd...>: passes when the output matches the regex,
# whatever the exit status (a refusal is often the expected outcome).
check_out() {
	local name=$1 re=$2 out
	shift 2
	echo "--- $name: $*"
	out=$("$@" </dev/null 2>&1)
	echo "$out"
	# Matched line by line, then on the output joined into one line, so a
	# pattern spanning two lines of output still matches.
	if grep -Eiq -- "$re" <<<"$out" || grep -Eiq -- "$re" <<<"$(tr '\n' ' ' <<<"$out")"; then _pass "$name"; else _fail "$name" "no match for /$re/"; fi
}

# check_not <name> <regex> <cmd...>: passes when the output does not match.
check_not() {
	local name=$1 re=$2 out
	shift 2
	echo "--- $name: $*"
	out=$("$@" </dev/null 2>&1)
	echo "$out"
	if grep -Eiq -- "$re" <<<"$out"; then _fail "$name" "matched /$re/"; else _pass "$name"; fi
}

code() { curl -k -s -o /dev/null -w '%{http_code}' --max-time 30 "$1"; }

# expect_code [id] <url> <code...>: passes when the status is one of the codes;
# a leading checkbox id ("2.6") names the result after it.
expect_code() {
	local id="" url got
	if [[ $1 =~ ^[0-9]+\.[0-9]+( \[partial\])?$ ]]; then
		id="$1 "
		shift
	fi
	url=$1
	shift
	got=$(code "$url")
	echo "--- $url -> $got"
	# 000 means no HTTP answer at all; say why, so a refused port, a timeout and a TLS failure read differently.
	[ "$got" = 000 ] && curl -k -sS -o /dev/null --max-time 30 -w 'retry: %{http_code} after %{time_total}s\n' "$url" 2>&1 | sed 's/^/    /'
	for want in "$@"; do
		if [ "$got" = "$want" ]; then
			_pass "$id$url $got"
			return
		fi
	done
	_fail "$id$url" "got $got, want $*"
}

# expect_200 [id] <url>
expect_200() { expect_code "$@" 200; }

# skip <name> <reason>: only for a reason the release test plan names.
skip() { SKIPS=$((SKIPS + 1)); echo "SKIP $1 ($2)"; }

# todo <name> <why>: a checkbox with no script yet. Coverage counts it as not
# covered, so a gap is listed, never passed off as a skip.
todo() { TODOS=$((TODOS + 1)); echo "TODO $1 ($2)"; }

have() { command -v "$1" >/dev/null 2>&1; }

# wait_for <seconds> <cmd...>: retries the command once a second, bounded.
wait_for() {
	local n=$1
	shift
	for _ in $(seq "$n"); do
		"$@" >/dev/null 2>&1 && return 0
		sleep 1
	done
	return 1
}

# reloads_since <time> [unit]: daemon-reloads the user manager logged since
# then, only those a process of that unit asked for when one is given. A site's
# workers or services going down or up together should cost one.
# journal_now: a journalctl --since stamp to the millisecond; a whole-second one
# reaches back over an event the step just before logged in the same second.
journal_now() { date '+%F %T.%N' | cut -c1-23; }

reloads_since() { journalctl --user --since "$1" --no-pager -o cat 2>/dev/null | grep '^Reload requested' | grep -c "${2:-}"; }

# tld: the suffix sites are served under right now, test or localhost.
tld() {
	awk '/^dns:/{d=1;next} d&&/^[^ ]/{d=0} d&&/enabled:/{e=$2} d&&/tld:/{t=$2} END{if(e=="false")print "localhost"; else print (t?t:"test")}' \
		"${XDG_CONFIG_HOME:-$HOME/.config}/lerd/config.yaml" 2>/dev/null || echo test
}
host() { printf '%s.%s' "$1" "$(tld)"; }

# site_host <dir>: the domain lerd gave the project in dir (demo-2.test when a
# demo already existed), so no check assumes the folder name is the domain.
site_host() {
	local h
	h=$( (cd "$1" 2>/dev/null && lerd which 2>/dev/null) | awk '$1 == "Site" { sub(/,$/, "", $2); print $2; exit }')
	# lerd which does not answer inside a worktree; lerd sites lists it by path.
	# It prints the resolved path, so compare against that (Bazzite's /home is a link).
	[ -n "$h" ] || h=$(lerd sites 2>/dev/null | awk -v d="$(realpath -m "$1")" '$NF == d { print ($1 == "↳" ? $3 : $2); exit }')
	printf '%s' "$h"
}

# site_name <dir>: the registered site name, which commands like lerd secure
# take; the domain minus its TLD.
site_name() { local h; h=$(site_host "$1"); printf '%s' "${h%.*}"; }

# db_container [dir]: the container holding the project's database, from its
# DB_HOST; a move (db:move, service migrate) can put it off lerd-mysql.
db_container() {
	local h
	h=$(grep -m1 '^DB_HOST=' "${1:-$DEMO_DIR}/.env" 2>/dev/null | cut -d= -f2)
	case $h in lerd-*) printf '%s' "$h" ;; *) printf 'lerd-mysql' ;; esac
}

# Shared state: phase 2 creates demo, phase 9 creates shop.
PROJECTS=$HOME/Projects
DEMO_DIR=$PROJECTS/demo
SHOP_DIR=$PROJECTS/shop

# need_lerd, need_demo, need_shop: the state the earlier phases leave, built
# quietly when missing, so `vm.sh run <guest> 5` works on a freshly reset guest
# without paying for phases 1 to 4. A setup that fails ends the phase.
need_lerd() {
	have lerd && return
	echo "--- setup: installing the build in ~/rc"
	bash "$HOME/rc/install.sh" --local "$HOME/rc/lerd" </dev/null >/dev/null 2>&1 || {
		_fail "setup: install from ~/rc (vm.sh push first)"
		exit 1
	}
}
# demo as phase 2 leaves it: scaffolded, set up, and on https.
need_demo() {
	need_lerd
	[ -d "$DEMO_DIR" ] && return
	echo "--- setup: creating demo"
	mkdir -p "$PROJECTS"
	# A git repo with a commit, as phase 2 leaves it; worktrees and clones need one.
	(cd "$PROJECTS" && lerd new demo && cd "$DEMO_DIR" && lerd setup --all --skip-open && lerd secure "$(site_name "$DEMO_DIR")" &&
		{ git rev-parse --git-dir >/dev/null 2>&1 || git init -q; } && git add -A && git -c user.email=t@t -c user.name=t commit -qm demo) </dev/null >/dev/null 2>&1 || {
		_fail "setup: create demo"
		exit 1
	}
}
need_shop() {
	need_lerd
	[ -d "$SHOP_DIR" ] && return
	echo "--- setup: creating shop"
	(mkdir -p "$PROJECTS" && cd "$PROJECTS" && lerd new shop --framework=symfony && cd shop && lerd setup --all --skip-open) </dev/null >/dev/null 2>&1 || {
		_fail "setup: create shop"
		exit 1
	}
}

# need_demo_mysql: demo on MySQL, created and migrated, as phase 5 leaves it.
# A fresh Laravel defaults to SQLite, and phases 6, 7, 8 and 11 need a server.
need_demo_mysql() {
	need_demo
	grep -q '^DB_CONNECTION=mysql' "$DEMO_DIR/.env" && return
	echo "--- setup: moving demo to mysql"
	(cd "$DEMO_DIR" && lerd service start mysql && wait_for 60 podman exec lerd-mysql mysql -h127.0.0.1 -uroot -plerd -e 'SELECT 1' &&
		sed -i 's/^DB_CONNECTION=.*/DB_CONNECTION=mysql/' .env && lerd env &&
		lerd db:create "$(grep '^DB_DATABASE=' .env | cut -d= -f2)" && lerd artisan migrate --force) </dev/null >/dev/null 2>&1 || {
		_fail "setup: move demo to mysql"
		exit 1
	}
	# A running worker keeps the database it booted with, so restart what runs.
	systemctl --user try-restart "lerd-*-$(site_name "$DEMO_DIR").service" 2>/dev/null
}

# write_ccapp <dir>: a non-PHP project served from its own Containerfile.
write_ccapp() {
	mkdir -p "$1/site"
	echo 'vm custom container' >"$1/site/index.html"
	printf 'FROM docker.io/library/busybox:latest\nCOPY site /srv\nCMD ["httpd", "-f", "-p", "8000", "-h", "/srv"]\n' >"$1/Containerfile.lerd"
	printf 'container:\n  port: 8000\n' >"$1/.lerd.yaml"
}
# need_ccapp: the custom container site phase 8 creates, linked.
need_ccapp() {
	need_lerd
	[ -d "$PROJECTS/ccapp" ] && return
	echo "--- setup: creating ccapp"
	write_ccapp "$PROJECTS/ccapp"
	(cd "$PROJECTS/ccapp" && lerd link) </dev/null >/dev/null 2>&1 || {
		_fail "setup: link ccapp"
		exit 1
	}
}

# pty_output <seconds> <cmd...>: what a command prints to a terminal, for
# wizards that only ask on one; stops early once PTY_UNTIL (a regex) shows up.
# The terminal gets a real size, or the prompt library draws nothing.
pty_output() {
	PTY_UNTIL=${PTY_UNTIL:-} PTY_ENTER_AT=${PTY_ENTER_AT:-} python3 - "$@" <<'PY'
import fcntl, os, pty, re, select, struct, sys, termios, time
secs = float(sys.argv[1]); pid, fd = pty.fork()
if pid == 0:
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
    os.environ["TERM"] = "xterm-256color"
    os.execvp(sys.argv[2], sys.argv[2:])
until = os.environ.get("PTY_UNTIL")
# PTY_ENTER_AT: answer one question with its default (a single Enter) once
# this regex shows up, to reach the question after it.
enter_at, entered = os.environ.get("PTY_ENTER_AT"), False
out, end = b"", time.time() + secs
while time.time() < end:
    text = out.decode(errors="replace")
    if until and re.search(until, text, re.I):
        break
    if enter_at and not entered and re.search(enter_at, text, re.I):
        os.write(fd, b"\r")
        entered = True
    r, _, _ = select.select([fd], [], [], 0.5)
    if r:
        try: out += os.read(fd, 65536)
        except OSError: break
os.kill(pid, 9)
sys.stdout.write(out.decode(errors="replace"))
PY
}

# pty_answers <regex=answer>... -- <cmd...>: runs a command on a terminal and
# answers each prompt once, when its regex shows up in what came after the last
# answer; regex=*answer answers it every time. Any other prompt is left waiting,
# and the run fails after 10 minutes.
# PTY_SIZE=<rows>x<cols> gives the terminal a size, which lerd's full-screen
# pages need, and ends each answer with the Enter key they expect.
pty_answers() {
	python3 - "$@" <<'PY'
import os, pty, re, select, sys, time
args = sys.argv[1:]
cut = args.index("--")
answers = [a.rsplit("=", 1) for a in args[:cut]]
size = os.environ.get("PTY_SIZE", "")
enter = b"\r" if size else b"\n"
pid, fd = pty.fork()
if pid == 0:
    if size:
        import fcntl, struct, termios
        fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", *map(int, size.split("x")), 0, 0))
        os.environ["TERM"] = "xterm-256color"
    os.execvp(args[cut + 1], args[cut + 1:])
seen, end = "", time.time() + 600
while time.time() < end:
    r, _, _ = select.select([fd], [], [], 0.5)
    if not r: continue
    try: data = os.read(fd, 65536)
    except OSError: data = b""
    if not data:
        sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
    sys.stdout.write(data.decode(errors="replace")); sys.stdout.flush()
    seen += re.sub(r"\x1b\[[0-9;?]*[A-Za-z]", "", data.decode(errors="replace"))
    for a in answers:
        if re.search(a[0], seen, re.S):
            os.write(fd, a[1].lstrip("*").encode() + enter)
            if not a[1].startswith("*"): answers.remove(a)
            seen = ""
            break
os.kill(pid, 9)
sys.exit("pty_answers: no prompt matched: " + seen[-300:])
PY
}

# pty_defaults <secs> <cmd...>: runs a command on a terminal and accepts every
# question's default, pressing Enter whenever the output goes quiet.
pty_defaults() {
	python3 - "$@" <<'PY'
import fcntl, os, pty, select, struct, sys, termios, time
secs = float(sys.argv[1]); pid, fd = pty.fork()
if pid == 0:
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
    os.environ["TERM"] = "xterm-256color"
    os.execvp(sys.argv[2], sys.argv[2:])
end = time.time() + secs
while time.time() < end:
    r, _, _ = select.select([fd], [], [], 3)
    if not r:
        os.write(fd, b"\r")
        continue
    try: data = os.read(fd, 65536)
    except OSError: data = b""
    if not data:
        sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
    sys.stdout.write(data.decode(errors="replace")); sys.stdout.flush()
os.kill(pid, 9)
sys.exit("pty_defaults: still running after %ds" % secs)
PY
}

# reinstall: puts the build under test back with the installer phase 1 ran.
reinstall() {
	if [ -x "$HOME/rc/lerd" ]; then
		bash "$HOME/rc/install.sh" --local "$HOME/rc/lerd"
	elif [ "${LERD_CHANNEL:-}" = beta ]; then
		bash "$HOME/lerd-install.sh" --beta </dev/null
	else
		bash "$HOME/lerd-install.sh" </dev/null
	fi
}

# need_pyte: true once python3 can import pyte, installing the distro package
# when it is missing; tui_screen replays the TUI through it.
need_pyte() {
	python3 -c 'import pyte' 2>/dev/null && return 0
	if have apt-get; then sudo -n apt-get install -y -q python3-pyte >/dev/null 2>&1; fi
	if have dnf; then sudo -n dnf install -y -q python3-pyte >/dev/null 2>&1; fi
	if have pacman; then sudo -n pacman -S --noconfirm --needed python-pyte >/dev/null 2>&1; fi
	python3 -c 'import pyte' 2>/dev/null
}

# tui_screen <cols> <rows> <step...>: runs lerd tui in a pty of that size and
# prints the screen as a terminal would show it after the steps. The TUI only
# redraws what changed, so the raw stream is replayed through pyte rather than
# grepped. Steps: wait:<regex> (up to TUI_WAIT seconds, 30 by default, fails
# the run), keys:<text> with
# escapes (\x10 is ctrl+p, \t tab, \r enter, \x1b esc), sleep:<seconds>,
# until:<regex>:<keys> (sends the keys, up to 30 times, until the regex shows).
# TUI_CMD names another full-screen lerd command to run instead of tui.
tui_screen() {
	python3 - "$@" <<'PY'
import codecs, fcntl, os, pty, re, select, struct, sys, termios, time
import pyte
cols, rows, steps = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3:]
pid, fd = pty.fork()
if pid == 0:
    fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
    # An unknown TERM keeps the renderer to cursor moves and plain text, which
    # pyte replays exactly; xterm's scroll and repeat shortcuts it gets wrong.
    os.environ["TERM"] = "vt220"
    os.execvp("lerd", ["lerd"] + os.environ.get("TUI_CMD", "tui").split())
screen = pyte.Screen(cols, rows)
stream = pyte.ByteStream(screen)
def pump(secs):
    end = time.time() + secs
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.1)
        if r:
            try: stream.feed(os.read(fd, 65536))
            except OSError: return
def text(): return "\n".join(line.rstrip() for line in screen.display)
ok = True
pump(1)
for step in steps:
    kind, _, arg = step.partition(":")
    if kind == "keys":
        for ch in codecs.decode(arg, "unicode_escape"):
            os.write(fd, ch.encode())
            pump(0.15)
    elif kind == "sleep":
        pump(float(arg))
    elif kind == "until":
        regex, _, keys = arg.rpartition(":")
        for _ in range(30):
            if re.search(regex, text()):
                break
            for ch in codecs.decode(keys, "unicode_escape"):
                os.write(fd, ch.encode())
            pump(0.4)
        if not re.search(regex, text()):
            print("TUI-TIMEOUT pressing %r for /%s/" % (keys, regex))
            ok = False
            break
    elif kind == "wait":
        end = time.time() + int(os.environ.get("TUI_WAIT", "30"))
        while not re.search(arg, text()) and time.time() < end:
            pump(0.3)
        if not re.search(arg, text()):
            print("TUI-TIMEOUT waiting for /%s/" % arg)
            ok = False
            break
pump(0.5)
print(text())
os.write(fd, b"\x03")
pump(0.5)
try: os.kill(pid, 9)
except OSError: pass
sys.exit(0 if ok else 1)
PY
}

# reclaim: frees images no container uses, so the PHP versions and services a
# phase tried out do not fill a small guest's disk before the phases after it.
reclaim() {
	podman image prune -af >/dev/null 2>&1
	echo "--- disk after reclaim: $(df -h / | awk 'NR==2 {print $4 " free"}')"
}

# hub_limited: true when Docker Hub refuses manifest requests (429) from this
# network, which is where lerd reads an image's size from.
hub_limited() {
	local t
	t=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])' 2>/dev/null <<<"$(curl -s "https://auth.docker.io/token?service=registry.docker.io&scope=repository:library/alpine:pull")")
	[ "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $t" https://registry-1.docker.io/v2/library/alpine/manifests/latest)" = 429 ]
}

# mcp_call <tool> <json-arguments>: one tools/call to lerd's MCP server over
# stdio, from the current directory; prints the response.
mcp_call() {
	# stdin stays open until the reply: lerd mcp cancels a running call when it closes.
	timeout 900 python3 - "$1" "$2" <<'PY'
import json, subprocess, sys
p = subprocess.Popen(["lerd", "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
def send(o):
    p.stdin.write(json.dumps(o) + "\n"); p.stdin.flush()
send({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "lerd-vm", "version": "1"}}})
send({"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": sys.argv[1], "arguments": json.loads(sys.argv[2])}})
for line in p.stdout:
    if '"id":2' in line:
        print(line, end="")
        break
p.stdin.close(); p.wait()
PY
}

# mcp_ok <tool> <json-arguments>: mcp_call that fails unless the reply is a
# tool result without isError, so a crash or timeout does not pass.
mcp_ok() {
	local out
	out=$(mcp_call "$@")
	echo "$out"
	grep -q '"result"' <<<"$out" && ! grep -q '"isError":true' <<<"$out"
}

_summary() { echo "SUMMARY $PHASE: $PASSES pass, $FAILS fail, $SKIPS skip, $TODOS todo"; }
trap _summary EXIT
