#!/usr/bin/env bash
# Phase 1, fresh install. Run it on a guest restored to its clean baseline
# (vm.sh reset); the fresh-install checkboxes fail on a guest that already has
# lerd, since they cannot be judged there. The published release goes in
# first through the public script (LERD_CHANNEL=beta follows the beta line),
# then the build pushed to ~/rc (vm.sh push) through the --local path.
source "$(dirname "$0")/../lib.sh"

# public_install: the one-line install a user copies from lerd.sh.
# The plan's one-liner uses wget; a distro without it (Arch) uses curl.
public_install() {
	local fetch="wget -qO-" args=()
	have wget || fetch="curl -fsSL"
	[ "${LERD_CHANNEL:-}" = beta ] && args=(--beta)
	set -o pipefail
	# Phase 13 reinstalls from this copy, so it is kept only once it has installed lerd.
	rm -f "$HOME/lerd-install.sh"
	$fetch https://lerd.sh/install.sh | tee "$HOME/lerd-install.sh.part" | bash -s -- "${args[@]}" &&
		mv "$HOME/lerd-install.sh.part" "$HOME/lerd-install.sh"
}
local_install() { bash "$HOME/rc/install.sh" --local "$HOME/rc/lerd"; }

fresh=0
have lerd || fresh=1
not_fresh() { _fail "$1" "lerd was already installed; vm.sh reset the guest for phase 1"; }

if [ "$fresh" = 1 ]; then
	check_not "1.1 ports 80, 443 and 5300 are free" ':(80|443|5300) ' ss -ltn
else
	not_fresh "1.1 ports 80, 443 and 5300 are free"
fi

# The fresh install is the build under test: the candidate pushed to ~/rc when
# there is one, otherwise the published release through the lerd.sh one-liner.
if [ -x "$HOME/rc/lerd" ]; then
	out=$(local_install </dev/null 2>&1)
	rc=$?
	want=$("$HOME/rc/lerd" --version | awk '{print $3}')
else
	out=$(public_install </dev/null 2>&1)
	rc=$?
	want=""
fi
echo "--- install (rc=$rc)"
echo "$out"
if [ -x "$HOME/rc/lerd" ]; then
	skip "1.2 the lerd.sh one-liner completes without a traceback" "the one-liner installs published releases; this run tests an unpublished build, rerun after publishing"
	if [ "$rc" = 0 ] && ! grep -Eq 'Traceback|panic:' <<<"$out"; then _pass "1.9 [partial] --local install completes"; else _fail "1.9 [partial] --local install completes" "rc=$rc"; fi
else
	if [ "$rc" = 0 ] && [ -x "$HOME/.local/bin/lerd" ] && ! grep -Eq 'Traceback|panic:' <<<"$out"; then _pass "1.2 the lerd.sh one-liner completes without a traceback"; else _fail "1.2 the lerd.sh one-liner completes without a traceback" "rc=$rc, lerd $([ -x "$HOME/.local/bin/lerd" ] && echo installed || echo missing)"; fi
	skip "1.9 --local install completes" "no build pushed to ~/rc"
fi
# sudo caches the password, so the user is asked once as long as the first
# privileged step is the up-front system setup that says what it is for.
first_lock=$(grep -m1 '🔒' <<<"$out")
if [ "$fresh" = 0 ]; then
	not_fresh "1.3 sudo is asked once, up front, naming what it needs"
elif grep -q 'system setup' <<<"$first_lock"; then
	_pass "1.3 sudo is asked once, up front, naming what it needs"
else
	_fail "1.3 sudo is asked once, up front, naming what it needs" "first privileged step: ${first_lock:-none}"
fi
if [ "$fresh" = 0 ]; then
	not_fresh "1.4 the one-off bootstrap --system step is visible"
elif grep -q 'Applying system setup' <<<"$out"; then
	_pass "1.4 the one-off bootstrap --system step is visible"
else
	_fail "1.4 the one-off bootstrap --system step is visible" "no system setup step in the output"
fi
if [ "$fresh" = 0 ]; then
	not_fresh "1.14 [partial] an install that pulls names the images and their size first"
elif grep -Eq 'will download [0-9]+ images? \(~' <<<"$out"; then
	_pass "1.14 [partial] an install that pulls names the images and their size first"
else
	_fail "1.14 [partial] an install that pulls names the images and their size first" "no download disclosure"
fi

check_out "1.5 a new shell has lerd on PATH and --version prints the candidate" "^lerd version ${want:-[0-9]}" bash -lc 'lerd --version'
check_not "1.6 lerd status shows DNS, nginx and the watcher healthy, no update notice" '✗|update available|new version' lerd status
check_not "1.7 lerd doctor is clean" '✗' lerd doctor
if [ "$(tld)" = test ]; then
	check_not "1.8 lerd dns:check walks the chain and every layer is green" '✗' lerd dns:check
else
	check_out "1.8 lerd dns:check reports DNS managed externally" 'managed externally' lerd dns:check
fi

mode_before=$(tld)
out=$( { if [ -x "$HOME/rc/lerd" ]; then local_install; else public_install; fi; } </dev/null 2>&1)
echo "$out"
if ! grep -q 'Let lerd manage DNS' <<<"$out" && [ "$(tld)" = "$mode_before" ]; then
	_pass "1.10 re-running the installer asks no DNS question and keeps the mode"
else
	_fail "1.10 re-running the installer asks no DNS question and keeps the mode" "asked or mode now $(tld)"
fi

if [ "$fresh" = 1 ]; then
	check_not "1.11 [partial] a fresh install drives Node through mise, no missing fnm" 'fnm' bash -c 'lerd node:manager; lerd status'
else
	not_fresh "1.11 [partial] a fresh install drives Node through mise, no missing fnm"
fi

if [ -d /usr/share/omarchy ] || have omarchy-theme-set; then
	check_out "1.12 [partial] on Omarchy the tray is off and Lerd Glance is on the bar" 'sh\.lerd\.glance' bash -c 'systemctl --user is-enabled lerd-tray; grep -rl "sh.lerd.glance" ~/.config 2>/dev/null'
else
	skip "1.12 Omarchy tray off and Lerd Glance on the bar" "not an Omarchy guest"
fi

lerd stop </dev/null >/dev/null 2>&1
check_out "1.13 start --dry-run reports what it would pull and starts nothing" '(Nothing to download|would download).*nginx=(inactive|failed)' bash -c 'lerd start --dry-run 2>&1 | tr "\n" " "; echo nginx=$(systemctl --user is-active lerd-nginx)'
check "1.15 [partial] --no-pull and LERD_OFFLINE=1 still start a working stack" bash -c 'lerd start --no-pull && LERD_OFFLINE=1 lerd start'

if [ "${RUN_TIER3:-}" = 1 ]; then
	missing=""
	for v in 8.3 8.2 8.1 8.0; do lerd php:list 2>/dev/null | grep -q "$v" || { missing=$v; break; }; done
	gw=$(ip route show default | head -1)
	sudo ip route del default
	out=$(lerd fetch "$missing" </dev/null 2>&1)
	# shellcheck disable=SC2086
	sudo ip route add $gw
	echo "$out"
	if grep -Eq "php|$missing" <<<"$out" && ! lerd php:list 2>/dev/null | grep -q "$missing"; then
		_pass "1.16 a pull with the network down names the image and installs nothing"
	else
		_fail "1.16 a pull with the network down names the image and installs nothing" "see log"
	fi
	sudo sysctl -qw net.ipv6.conf.all.disable_ipv6=1
	lerd install --no-ipv6 </dev/null
	if [ -d "$DEMO_DIR" ]; then expect_200 1.17 "https://$(site_host "$DEMO_DIR")"; else check "1.17 with IPv6 off, lerd install --no-ipv6 brings the stack up" lerd status; fi
	sudo sysctl -qw net.ipv6.conf.all.disable_ipv6=0
	lerd install </dev/null >/dev/null 2>&1
else
	skip "1.16 a pull with the network down" "tier 3, set RUN_TIER3=1"
	skip "1.17 IPv6-off install" "tier 3, set RUN_TIER3=1"
fi

# The dashboard's Start is POST /api/lerd/start, streamed back one unit a line.
lerd stop </dev/null >/dev/null 2>&1
check_out "1.18 the dashboard's start streams back unit by unit" '"phase":"unit".*"phase":"done"' bash -c "curl -s -N -X POST -H 'X-Lerd-CSRF: 1' http://127.0.0.1:7073/api/lerd/start | tr '\n' ' '"
lerd start </dev/null >/dev/null 2>&1

if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
	check_out "1.19 [partial] the Linux application entry cold-starts lerd" 'dashboard --splash' bash -c 'grep -h ^Exec= ~/.local/share/applications/*lerd*.desktop'
else
	skip "1.19 the Linux application entry cold-starts lerd" "no desktop session on this guest (only omarchy has one)"
fi
skip "1.20 the macOS app splash" "macOS only"
# Install's desktop app question needs a person at a terminal, as the MCP one does.
check_not "1.21 lerd install with no terminal asks nothing about the desktop app" 'Install the Lerd desktop app' lerd install

# Rootless Podman publishes high ports without the lowered limit, so it must stay put.
cfg=~/.config/lerd/config.yaml
drop_in=/etc/sysctl.d/99-lerd-ports.conf
lerd stop </dev/null >/dev/null 2>&1
cp "$cfg" "$cfg.ports"
sed -i 's/^\( *http_port:\).*/\1 18080/; s/^\( *https_port:\).*/\1 18443/' "$cfg"
sudo rm -f "$drop_in"
sudo sysctl -qw net.ipv4.ip_unprivileged_port_start=1024
lerd install </dev/null >/dev/null 2>&1
check_out "1.22 with nginx on high ports, lerd install leaves the port limit alone" '^1024 absent .*18443' bash -c "echo \$(cat /proc/sys/net/ipv4/ip_unprivileged_port_start) \$(test -e $drop_in && echo present || echo absent) \$(podman port lerd-nginx)"
lerd stop </dev/null >/dev/null 2>&1
mv "$cfg.ports" "$cfg"
# Back on 80 and 443, this install lowers the limit and writes the drop-in again.
check_out "lerd install puts nginx back on 443 for the phases after this" '(127\.0\.0\.1|0\.0\.0\.0):443' bash -c 'lerd install && podman port lerd-nginx'

check_out "the same port given twice is refused" 'two different ports' lerd install --http-port 18080 --https-port 18080
check_out "1.23 and the ports stay as they were" 'HTTPS: 443' lerd nginx:ports
check_out "an installed lerd is sent to nginx:ports" 'lerd nginx:ports 18080 18443' lerd install --http-port 18080 --https-port 18443
check_out "1.23 and the ports stay as they were" 'HTTPS: 443' lerd nginx:ports
# Without the record a finished install leaves, the next one is a first install.
record=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/installed-version
first_install() {
	lerd stop </dev/null >/dev/null 2>&1
	rm -f "$record"
}
# install_offered <y or empty for Enter>: that install at a terminal. A guest with
# database clients of its own is asked about lerd's shim for each one.
install_offered() {
	local shim='shim .*\[y/N\]='
	pty_answers "$shim" "$shim" "$shim" "$shim" "$shim" "$shim" "$shim" "$shim" "Or serve sites on ports 18080 and 18443.*\\[y/N\\]=$1" 'manage Node.*\[Y/n\]=n' 'desktop app.*\[Y/n\]=n' 'mcp:enable-global.*\[Y/n\]=n' -- lerd install
}
first_install
python3 -m http.server 80 --bind 127.0.0.1 >/dev/null 2>&1 &
holder=$!
check "1.24 setup: another program serves port 80" wait_for 10 curl -s -o /dev/null http://127.0.0.1/
check_out "1.24 Enter at the high ports offer keeps 80 and 443" 'Or serve sites on ports 18080.*port 80 is already in use.*HTTPS: 443' bash -c "$(declare -f pty_answers install_offered); install_offered ''; lerd nginx:ports"
first_install
check_out "1.24 yes at the offer publishes nginx on the high ports" 'Or serve sites on ports 18080.*installation complete.*:18443' bash -c "$(declare -f pty_answers install_offered); install_offered y; podman port lerd-nginx"
check_out "1.24 and the dashboard answers there" '^200$' code http://lerd.localhost:18080/
kill "$holder"
wait "$holder" 2>/dev/null
lerd nginx:ports default </dev/null >/dev/null 2>&1
first_install
check_out "1.24 a first install takes the ports as options, asking nothing" 'installation complete.*:18443' bash -c 'lerd install --http-port 18080 --https-port 18443 && podman port lerd-nginx'
check "lerd nginx:ports default puts 80 and 443 back" lerd nginx:ports default

# At a terminal the install runs in its own full-screen view.
if need_pyte; then
	check_out "1.30 at a terminal lerd install shows its progress and ends on a choice" 'Lerd is ready.*Close' env TUI_WAIT=300 TUI_CMD=install bash -c "$(declare -f tui_screen); tui_screen 100 30 'until:[0-9]%:\r' 'wait:Lerd is ready' sleep:1"
	check_out "1.30 d shows the details" '── details.*installation complete' env TUI_WAIT=300 TUI_CMD=install bash -c "$(declare -f tui_screen); tui_screen 100 40 'until:[0-9]%:\r' 'wait:Lerd is ready' keys:d sleep:1"
	check "1.30 and what it printed is kept" grep -q 'lerd installation complete' "${XDG_DATA_HOME:-$HOME/.local/share}/lerd/install.log"
	# Without the record a finished install leaves, the next one is a first install again.
	record=${XDG_DATA_HOME:-$HOME/.local/share}/lerd/installed-version
	mv "$record" "$record.aside"
	# One Enter, as a person presses it: more typed while the questions load answer them all.
	check_out "1.25 a first install greets and asks everything up front" 'Which database.*MariaDB.*None for now' env TUI_CMD=install bash -c "$(declare -f tui_screen); tui_screen 100 30 'wait:press enter to begin' 'keys:\r' 'wait:Which database' sleep:1"
	check_out "1.34 a store out of reach still asks, from the services saved before" 'Which database.*MariaDB.*None for now' env LERD_SERVICES_BASE_URL=http://10.255.255.1 TUI_CMD=install bash -c "$(declare -f tui_screen); tui_screen 100 30 'wait:press enter to begin' 'keys:\r' 'wait:Which database' sleep:1"
	check "1.25 and quitting there changes nothing" test ! -e "$record"
	mv "$record.aside" "$record"
else
	skip "1.25 the install screen" "python3-pyte is not available"
fi

check_out "1.32 lerd install --check finds everything here" 'everything Lerd needs is here|nss-tools' lerd install --check
# A PATH with nothing on it stands in for a machine without Podman.
check_out "1.32 without Podman it says how to get it, and fails" 'podman is missing.*podman.*rc 1' bash -c 'd=$(mktemp -d); PATH=$d "$HOME/.local/bin/lerd" install --check 2>&1 | /usr/bin/tr "\n" " "; echo "rc ${PIPESTATUS[0]}"'
check_out "1.35 lerd starts at login after a default install" 'autostart enabled' lerd autostart status
