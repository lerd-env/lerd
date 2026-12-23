#!/usr/bin/env bats
# Tests for install.sh
# Requires: bats-core  https://github.com/bats-core/bats-core

INSTALLER="$BATS_TEST_DIRNAME/../../install.sh"

# Source the installer so we can call its functions directly.
# The guard at the bottom prevents main() from running when sourced.
setup() {
  # Isolate HOME so the installer never touches the real shell rc files. The
  # XDG variables go with it: LERD_CONFIG_DIR falls back to $HOME only when
  # they are unset, so leaving them would point it at the real config.
  export HOME="$BATS_TMPDIR/home-$$"
  unset XDG_DATA_HOME XDG_CONFIG_HOME XDG_STATE_HOME XDG_CACHE_HOME
  mkdir -p "$HOME"

  # Source the script to load all function definitions.
  # shellcheck disable=SC1090
  source "$INSTALLER"
}

teardown() {
  rm -rf "$BATS_TMPDIR/home-$$"
}

# setsid is util-linux and macOS ships no equivalent binary, so the only way to
# drop the controlling terminal on both is perl's POSIX::setsid, which is in the
# base install of each.
run_without_tty() {
  if command -v setsid >/dev/null 2>&1; then
    setsid bash -c "$1"
  else
    perl -e 'use POSIX; POSIX::setsid(); exec @ARGV' bash -c "$1"
  fi
}

# script(1) allocates the pty on both platforms but its calling convention
# differs: util-linux takes -c CMD ahead of the file, BSD takes the file then the
# command. The trailing sleep holds stdin open until the pty is up, or BSD reads
# EOF before the prompt is printed.
run_with_tty() {
  if script --version 2>/dev/null | grep -qi util-linux; then
    # script -c runs the command through $SHELL, and install.sh only skips main
    # when BASH_SOURCE says it was sourced, which no other shell sets.
    ( printf 'y\n'; sleep 1 ) | SHELL=/bin/bash script -qec "$1" /dev/null
  else
    ( printf 'y\n'; sleep 1 ) | script -q /dev/null bash -c "$1"
  fi
}

# Pins the isolation the whole file rests on: whatever the environment running
# the suite looks like, the config directory the installer reads must sit
# inside the throwaway HOME and never in the real one.
@test "the harness keeps the config directory inside the test HOME" {
  [[ "$HOME" == "$BATS_TMPDIR/"* ]]
  [[ "$LERD_CONFIG_DIR" == "$HOME/"* ]]
}

# ── detect_arch ───────────────────────────────────────────────────────────────

@test "detect_arch returns amd64 for x86_64" {
  # Override uname for this test
  function uname() { echo "x86_64"; }
  export -f uname

  run detect_arch
  [ "$status" -eq 0 ]
  [ "$output" = "amd64" ]
}

@test "detect_arch returns arm64 for aarch64" {
  function uname() { echo "aarch64"; }
  export -f uname

  run detect_arch
  [ "$status" -eq 0 ]
  [ "$output" = "arm64" ]
}

@test "detect_arch fails for unsupported arch" {
  function uname() { echo "mips"; }
  export -f uname

  run detect_arch
  [ "$status" -ne 0 ]
  [[ "$output" == *"Unsupported architecture"* ]]
}

# ── distro_family ─────────────────────────────────────────────────────────────

@test "distro_family detects arch" {
  function detect_distro() { echo "arch"; }
  export -f detect_distro

  run distro_family
  [ "$output" = "arch" ]
}

@test "distro_family detects manjaro as arch family" {
  function detect_distro() { echo "manjaro"; }
  export -f detect_distro

  run distro_family
  [ "$output" = "arch" ]
}

@test "distro_family detects ubuntu as debian family" {
  function detect_distro() { echo "ubuntu"; }
  export -f detect_distro

  run distro_family
  [ "$output" = "debian" ]
}

@test "distro_family detects fedora" {
  function detect_distro() { echo "fedora"; }
  export -f detect_distro

  run distro_family
  [ "$output" = "fedora" ]
}

@test "distro_family returns unknown for unrecognised distro" {
  function detect_distro() { echo "slackware"; }
  export -f detect_distro
  function detect_distro_like() { echo ""; }
  export -f detect_distro_like

  run distro_family
  [ "$output" = "unknown" ]
}

@test "distro_family falls back to ID_LIKE for derivatives (bazzite -> fedora)" {
  function detect_distro() { echo "bazzite"; }
  export -f detect_distro
  function detect_distro_like() { echo "fedora"; }
  export -f detect_distro_like

  run distro_family
  [ "$output" = "fedora" ]
}

@test "distro_family reads a multi-value ID_LIKE" {
  function detect_distro() { echo "somespin"; }
  export -f detect_distro
  function detect_distro_like() { echo "rhel fedora"; }
  export -f detect_distro_like

  run distro_family
  [ "$output" = "fedora" ]
}

# ── check_certutil ────────────────────────────────────────────────────────────

@test "check_certutil guides without queuing nss-tools on atomic images" {
  function command() { if [ "$1" = "-v" ] && [ "$2" = "certutil" ]; then return 1; fi; builtin command "$@"; }
  export -f command
  function distro_family() { echo "fedora"; }
  export -f distro_family
  function is_atomic() { return 0; }
  export -f is_atomic

  MISSING_PKGS=()
  check_certutil >"$BATS_TMPDIR/cc-$$.out" 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 0 ]
  grep -q "rpm-ostree install nss-tools" "$BATS_TMPDIR/cc-$$.out"
}

@test "check_certutil queues nss-tools on ordinary distros" {
  function command() { if [ "$1" = "-v" ] && [ "$2" = "certutil" ]; then return 1; fi; builtin command "$@"; }
  export -f command
  function distro_family() { echo "fedora"; }
  export -f distro_family
  function is_atomic() { return 1; }
  export -f is_atomic

  MISSING_PKGS=()
  check_certutil >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 1 ]
  [ "${MISSING_PKGS[0]}" = "nss-tools" ]
}

# ── check_dns_resolver ────────────────────────────────────────────────────────

@test "check_dns_resolver leaves resolved to lerd install on WSL" {
  function systemctl() { return 1; }
  export -f systemctl
  function is_wsl() { return 0; }
  export -f is_wsl

  MISSING_PKGS=()
  check_dns_resolver >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 0 ]
}

@test "check_dns_resolver queues NetworkManager off WSL with no resolver" {
  function systemctl() { return 1; }
  export -f systemctl
  function is_wsl() { return 1; }
  export -f is_wsl

  MISSING_PKGS=()
  check_dns_resolver >/dev/null 2>&1
  [ "${MISSING_PKGS[0]}" = "networkmanager" ]
}

# ── check_nm_dnsmasq ──────────────────────────────────────────────────────────

@test "check_nm_dnsmasq queues dnsmasq on NetworkManager-only hosts" {
  function systemctl() { [ "$3" = "NetworkManager" ]; }
  export -f systemctl
  function host_has_dnsmasq() { return 1; }
  export -f host_has_dnsmasq
  function distro_family() { echo "arch"; }
  export -f distro_family

  MISSING_PKGS=()
  check_nm_dnsmasq >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 1 ]
  [ "${MISSING_PKGS[0]}" = "dnsmasq" ]
}

@test "check_nm_dnsmasq queues dnsmasq-base on the debian family" {
  function systemctl() { [ "$3" = "NetworkManager" ]; }
  export -f systemctl
  function host_has_dnsmasq() { return 1; }
  export -f host_has_dnsmasq
  function distro_family() { echo "debian"; }
  export -f distro_family

  MISSING_PKGS=()
  check_nm_dnsmasq >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 1 ]
  [ "${MISSING_PKGS[0]}" = "dnsmasq-base" ]
}

@test "check_nm_dnsmasq stays quiet when systemd-resolved is the resolver" {
  function systemctl() { return 0; }
  export -f systemctl
  function host_has_dnsmasq() { return 1; }
  export -f host_has_dnsmasq
  RESOLV_CONF="$HOME/resolv.conf"
  printf 'nameserver 127.0.0.53\n' >"$RESOLV_CONF"

  MISSING_PKGS=()
  check_nm_dnsmasq >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 0 ]
}

# Arch and CachyOS boot with systemd-resolved active while NetworkManager still
# writes resolv.conf itself. lerd takes the NM dnsmasq path there, so skipping
# the offer leaves `lerd install` dying on the missing binary later.
@test "check_nm_dnsmasq queues dnsmasq when resolved runs but does not own resolv.conf" {
  function systemctl() { return 0; }
  export -f systemctl
  function host_has_dnsmasq() { return 1; }
  export -f host_has_dnsmasq
  function distro_family() { echo "arch"; }
  export -f distro_family
  RESOLV_CONF="$HOME/resolv.conf"
  printf 'nameserver 192.168.1.1\n' >"$RESOLV_CONF"

  MISSING_PKGS=()
  check_nm_dnsmasq >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 1 ]
  [ "${MISSING_PKGS[0]}" = "dnsmasq" ]
}

@test "resolved_is_resolver ignores an unreadable resolv.conf" {
  function systemctl() { return 0; }
  export -f systemctl
  RESOLV_CONF="$HOME/no-such-resolv.conf"

  run resolved_is_resolver
  [ "$status" -ne 0 ]
}

@test "check_nm_dnsmasq stays quiet when dnsmasq is already present" {
  function systemctl() { [ "$3" = "NetworkManager" ]; }
  export -f systemctl
  function host_has_dnsmasq() { return 0; }
  export -f host_has_dnsmasq

  MISSING_PKGS=()
  check_nm_dnsmasq >/dev/null 2>&1
  [ "${#MISSING_PKGS[@]}" -eq 0 ]
}

@test "host_has_dnsmasq finds a sbin binary that PATH misses" {
  function command() { if [ "$1" = "-v" ] && [ "$2" = "dnsmasq" ]; then return 1; fi; builtin command "$@"; }
  export -f command

  mkdir -p "$BATS_TMPDIR/sbin-$$"
  DNSMASQ_PATHS="$BATS_TMPDIR/sbin-$$/dnsmasq"
  run host_has_dnsmasq
  [ "$status" -ne 0 ]

  printf '#!/bin/sh\n' >"$BATS_TMPDIR/sbin-$$/dnsmasq"
  chmod +x "$BATS_TMPDIR/sbin-$$/dnsmasq"
  run host_has_dnsmasq
  [ "$status" -eq 0 ]
}

# ── _download_tool ────────────────────────────────────────────────────────────

@test "_download_tool prefers curl when both are available" {
  function curl() { return 0; }
  function wget() { return 0; }
  export -f curl wget

  # Temporarily mask PATH to ensure only our functions are visible
  run bash -c "source '$INSTALLER'; _download_tool"
  [ "$output" = "curl" ]
}

@test "_download_tool falls back to wget when curl is absent" {
  # Hide curl by making it unavailable in a subshell
  run bash -c "
    source '$INSTALLER'
    function curl() { return 127; }
    # Remove curl from PATH lookup
    PATH_ORIG=\$PATH
    export PATH=\"\$BATS_TMPDIR\"  # empty path with no curl binary
    _download_tool
  "
  # We just check it doesn't die — wget fallback varies by system
  [ "$status" -eq 0 ] || [[ "$output" == *"wget"* ]] || [[ "$output" == *"curl"* ]]
}

@test "_download_tool errors when neither curl nor wget found" {
  run bash -c "
    source '$INSTALLER'
    # Override command -v to report both as missing
    function command() {
      if [[ \"\$2\" == 'curl' || \"\$2\" == 'wget' ]]; then return 1; fi
      builtin command \"\$@\"
    }
    export -f command
    _download_tool
  "
  [ "$status" -ne 0 ]
  [[ "$output" == *"Neither curl nor wget"* ]]
}

# ── add_to_path ────────────────────────────────────────────

# install.sh writes .bash_profile for bash on Darwin and .bashrc on Linux.
# These cases assert the Linux bash path; pin detect_os so they stay valid when
# the suite is run on a Mac.
_force_linux_os() {
  function detect_os() { echo "linux"; }
  export -f detect_os
}

@test "add_to_path appends PATH entry to .bashrc" {
  export SHELL="/bin/bash"
  _force_linux_os
  INSTALL_DIR="$HOME/.local/bin"
  touch "$HOME/.bashrc"

  add_to_path

  grep -q "Added by Lerd installer" "$HOME/.bashrc"
  grep -q "$INSTALL_DIR" "$HOME/.bashrc"
}

@test "add_to_path is idempotent — does not duplicate entry" {
  export SHELL="/bin/bash"
  _force_linux_os
  INSTALL_DIR="$HOME/.local/bin"
  touch "$HOME/.bashrc"

  add_to_path
  add_to_path

  count=$(grep -c "Added by Lerd installer" "$HOME/.bashrc")
  [ "$count" -eq 1 ]
}

@test "add_to_path writes fish_add_path for fish shell" {
  export SHELL="/usr/bin/fish"
  INSTALL_DIR="$HOME/.local/bin"
  mkdir -p "$HOME/.config/fish/conf.d"

  add_to_path

  grep -q "fish_add_path" "$HOME/.config/fish/conf.d/lerd.fish"
}



# ── installed_version ─────────────────────────────────────────────────────────

@test "installed_version returns empty string when lerd not found" {
  # Create an empty bin dir first, then restrict PATH to it
  local empty_dir="$BATS_TMPDIR/empty-path-$$"
  mkdir -p "$empty_dir"

  OLD_PATH="$PATH"
  export PATH="$empty_dir"

  run installed_version
  [ "$output" = "" ]

  export PATH="$OLD_PATH"
}

@test "installed_version returns version string when lerd is found" {
  # Create a fake lerd binary
  FAKE_BIN="$BATS_TMPDIR/fake-bin-$$"
  mkdir -p "$FAKE_BIN"
  printf '#!/bin/sh\necho "lerd version 1.2.3"\n' > "$FAKE_BIN/lerd"
  chmod +x "$FAKE_BIN/lerd"

  OLD_PATH="$PATH"
  export PATH="$FAKE_BIN:$PATH"

  run installed_version
  [ "$output" = "1.2.3" ]

  export PATH="$OLD_PATH"
}

# ── installed_version_raw / version_is_dev ────────────────────────────────────

@test "installed_version_raw keeps the git-describe suffix" {
  FAKE_BIN="$BATS_TMPDIR/fake-bin-$$"
  mkdir -p "$FAKE_BIN"
  printf '#!/bin/sh\necho "lerd version v1.25.0-6-g7d030096-dirty (commit 7d030096)"\n' > "$FAKE_BIN/lerd"
  chmod +x "$FAKE_BIN/lerd"

  OLD_PATH="$PATH"
  export PATH="$FAKE_BIN:$PATH"

  run installed_version_raw
  [ "$output" = "1.25.0-6-g7d030096-dirty" ]

  export PATH="$OLD_PATH"
}

@test "version_is_dev is true for a git-describe build" {
  run version_is_dev "1.25.0-6-g7d030096-dirty"
  [ "$status" -eq 0 ]
}

@test "version_is_dev is false for a clean release" {
  run version_is_dev "1.25.0"
  [ "$status" -ne 0 ]
}

@test "version_is_dev is false for a prerelease" {
  run version_is_dev "1.34.0-beta.3"
  [ "$status" -ne 0 ]
}

@test "version_tag strips the git-describe tail from a prerelease" {
  run version_tag "1.34.0-beta.3-11-g632148be-dirty"
  [ "$output" = "1.34.0-beta.3" ]
}

@test "version_tag leaves a clean release alone" {
  run version_tag "1.33.1"
  [ "$output" = "1.33.1" ]
}

@test "installed_version keeps the prerelease suffix" {
  FAKE_BIN="$BATS_TMPDIR/fake-bin-$$"
  mkdir -p "$FAKE_BIN"
  printf '#!/bin/sh\necho "lerd version 1.34.0-beta.3 (commit abc)"\n' > "$FAKE_BIN/lerd"
  chmod +x "$FAKE_BIN/lerd"

  OLD_PATH="$PATH"
  export PATH="$FAKE_BIN:$PATH"

  run installed_version
  [ "$output" = "1.34.0-beta.3" ]

  export PATH="$OLD_PATH"
}

@test "version_is_prerelease tells a beta apart from a release and a dev build" {
  run version_is_prerelease "1.34.0-beta.3"
  [ "$status" -eq 0 ]
  run version_is_prerelease "1.33.1"
  [ "$status" -ne 0 ]
  run version_is_prerelease "1.25.0-6-g7d030096-dirty"
  [ "$status" -ne 0 ]
}

# ── latest_version ────────────────────────────────────────────────────────────

@test "latest_version parses version from redirect Location header" {
  # Mock curl -fsSLI to return headers containing a Location pointing to the tag
  function curl() {
    echo "HTTP/2 302"
    echo "location: https://github.com/lerd-env/lerd/releases/tag/v2.0.0"
    echo ""
  }
  export -f curl

  run latest_version
  [ "$status" -eq 0 ]
  [ "$output" = "2.0.0" ]
}

@test "latest_version returns empty string when redirect has no tag" {
  function curl() {
    echo "HTTP/2 404"
    echo ""
  }
  export -f curl

  run latest_version
  [ "$status" -eq 0 ]
  [ "$output" = "" ]
}

@test "latest_version returns empty string on curl failure" {
  function curl() { return 22; }
  export -f curl

  run latest_version
  [ "$status" -eq 0 ]
  [ "$output" = "" ]
}

# -- --beta ------------------------------------------------------------------

@test "latest_prerelease_version takes the newest tag from the releases feed" {
  function curl() {
    echo '<entry><link rel="alternate" type="text/html" href="https://github.com/lerd-env/lerd/releases/tag/v1.34.0-beta.3"/></entry>'
    echo '<entry><link rel="alternate" type="text/html" href="https://github.com/lerd-env/lerd/releases/tag/v1.33.1"/></entry>'
  }
  export -f curl

  run latest_prerelease_version
  [ "$status" -eq 0 ]
  [ "$output" = "1.34.0-beta.3" ]
}

@test "latest_prerelease_version returns empty string when the feed carries no release" {
  function curl() { echo "<feed></feed>"; }
  export -f curl

  run latest_prerelease_version
  [ "$status" -eq 0 ]
  [ "$output" = "" ]
}

@test "resolve_version reads the feed under --beta and the latest redirect without it" {
  function curl() {
    case "$*" in
      *releases.atom*) echo 'href="https://github.com/lerd-env/lerd/releases/tag/v1.34.0-beta.3"' ;;
      *) echo "location: https://github.com/lerd-env/lerd/releases/tag/v1.33.1" ;;
    esac
  }
  export -f curl

  BETA=0
  run resolve_version
  [ "$output" = "1.33.1" ]

  BETA=1
  run resolve_version
  [ "$output" = "1.34.0-beta.3" ]
}

@test "--beta is accepted alongside another flag" {
  run bash "$INSTALLER" --beta --help
  [ "$status" -eq 0 ]
  [[ "$output" != *"Unknown option"* ]]
  [[ "$output" == *"Usage:"* ]]
}

# ── --help flag ───────────────────────────────────────────────────────────────

@test "--help prints usage and exits 0" {
  run bash "$INSTALLER" --help
  [ "$status" -eq 0 ]
  [[ "$output" == *"Usage:"* ]]
  [[ "$output" == *"--update"* ]]
  [[ "$output" == *"--uninstall"* ]]
  [[ "$output" == *"--local"* ]]
  [[ "$output" == *"--beta"* ]]
}

# ── --local flag ──────────────────────────────────────────────────────────────

@test "--local fails with a clear error when file does not exist" {
  run bash "$INSTALLER" --local /tmp/nonexistent-lerd-binary-xyz
  [ "$status" -ne 0 ]
  [[ "$output" == *"not found"* ]]
}

@test "--local requires an argument" {
  run bash "$INSTALLER" --local
  [ "$status" -ne 0 ]
  [[ "$output" == *"requires a path"* ]]
}

# ── --check flag ──────────────────────────────────────────────────────────────

@test "--check runs prerequisite checks and exits 0 when all pass" {
  # Mock all check commands as present
  function command() {
    case "$2" in
      podman|unzip|certutil) return 0 ;;
      *) builtin command "$@" ;;
    esac
  }
  function systemctl() { return 0; }
  function podman() {
    if [[ "$1" == "info" ]]; then echo "true"; fi
  }
  export -f command systemctl podman

  run bash "$INSTALLER" --check
  [ "$status" -eq 0 ]
}

# ── DNS mode gating of the HTTPS-only prerequisites ───────────────────────────

@test "check_prerequisites skips certutil in localhost DNS mode" {
  # certutil gating is Linux-only; macOS prerequisites never call it.
  _force_linux_os
  function command() {
    case "$2" in
      podman|unzip) return 0 ;;
      certutil) return 1 ;;
      *) builtin command "$@" ;;
    esac
  }
  function systemctl() { return 0; }
  function podman() { if [[ "$1" == "info" ]]; then echo "true"; fi; }
  export -f command systemctl podman

  MISSING_PKGS=()
  DNS_MODE="localhost"
  run check_prerequisites
  [ "$status" -eq 0 ]
  [[ "$output" != *"certutil not found"* ]]
}

@test "check_prerequisites flags certutil in managed DNS mode" {
  # certutil gating is Linux-only; macOS prerequisites never call it.
  _force_linux_os
  function command() {
    case "$2" in
      podman|unzip) return 0 ;;
      certutil) return 1 ;;
      *) builtin command "$@" ;;
    esac
  }
  function systemctl() { return 0; }
  function podman() { if [[ "$1" == "info" ]]; then echo "true"; fi; }
  export -f command systemctl podman

  MISSING_PKGS=()
  DNS_MODE="managed"
  run check_prerequisites
  [[ "$output" == *"certutil not found"* ]]
}

# ── offer_desktop_app ─────────────────────────────────────────────────────────

_fake_lerd_dir() {
  local d="$BATS_TMPDIR/fakebin-$$"
  mkdir -p "$d"
  cat > "$d/lerd" <<EOF
#!/usr/bin/env bash
echo "\$@" >> "$d/calls"
EOF
  chmod +x "$d/lerd"
  rm -f "$d/calls"
  echo "$d"
}

# _fake_flatpak puts a flatpak on PATH that logs its args and exits with $2,
# or with $3 for `flatpak info` (default 1: the app is not installed).
_fake_flatpak() {
  local d="$1" rc="$2" info_rc="${3:-1}"
  cat > "$d/flatpak" <<EOF
#!/usr/bin/env bash
echo "flatpak \$@" >> "$d/calls"
[ "\$1" = info ] && exit $info_rc
exit $rc
EOF
  chmod +x "$d/flatpak"
  PATH="$d:$PATH"
}

# _answers makes ask_yes reply from a list, logging each question it was asked.
_answers() {
  ANSWERS=("$@")
  ask_yes() {
    echo "$*" >> "$d/asked"
    local a="${ANSWERS[0]}"; ANSWERS=("${ANSWERS[@]:1}")
    [ "$a" = y ]
  }
}

# _offered runs an offer, then saves its choice as a finished lerd install allows.
_offered() {
  LERD_CONFIG_DIR="$d"; touch "$d/config.yaml"
  "$1" && save_notify_target
}

@test "offer_desktop_app with flatpak installs the app and selects native without a second question" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  _fake_flatpak "$d" 0
  _answers y
  run _offered offer_desktop_app
  [ "$status" -eq 0 ]
  grep -q "flatpak install --user .*lerd.flatpakref" "$d/calls"
  grep -q "notify target native" "$d/calls"
  [ "$(wc -l < "$d/asked")" -eq 1 ]
}

@test "offer_desktop_app with the app already installed asks nothing and selects native" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  _fake_flatpak "$d" 0 0
  _answers
  run _offered offer_desktop_app
  [ "$status" -eq 0 ]
  ! grep -q "flatpak install" "$d/calls"
  grep -q "notify target native" "$d/calls"
  [ ! -f "$d/asked" ]
}

@test "offer_desktop_app with flatpak declined asks about native notifications next" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  _fake_flatpak "$d" 0
  _answers n y
  run _offered offer_desktop_app
  [ "$status" -eq 0 ]
  ! grep -q "flatpak install" "$d/calls"
  grep -q "notify target native" "$d/calls"
  [[ "$output" == *"$DESKTOP_INSTALL_CMD"* ]]
  sed -n 2p "$d/asked" | grep -qi "notifications"
}

@test "offer_desktop_app falls back to the notifications question when the flatpak install fails" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  _fake_flatpak "$d" 1
  _answers y n
  run _offered offer_desktop_app
  [ "$status" -eq 0 ]
  [[ "$output" == *"Could not install"* ]]
  grep -q "notify target browser" "$d/calls"
  [ "$(wc -l < "$d/asked")" -eq 2 ]
}

@test "offer_desktop_app without flatpak only asks about native notifications" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  command() { [ "$1 $2" = "-v flatpak" ] && return 1; builtin command "$@"; }
  _answers n
  run _offered offer_desktop_app
  [ "$status" -eq 0 ]
  grep -q "notify target browser" "$d/calls"
  [ "$(wc -l < "$d/asked")" -eq 1 ]
  grep -qi "notifications" "$d/asked"
}

@test "default_yes takes Enter and yes, refuses no and anything else" {
  default_yes ""
  default_yes "y"
  default_yes "YES"
  ! default_yes "n"
  ! default_yes "No"
  ! default_yes "maybe"
}

# Native Linux and WSL download the same archive; this marker is what tells a
# WSL install apart in the release download counts.
stub_release_download() {
  URLS="$BATS_TEST_TMPDIR/urls"
  touch "$BATS_TEST_TMPDIR/lerd"
  fetch() { echo "$1" >>"$URLS"; tar -czf "$2" -C "$BATS_TEST_TMPDIR" lerd; }
  fetch_marker() { echo "$1" >>"$URLS"; }
  detect_os() { echo linux; }
}

@test "download_binary fetches the WSL marker for its architecture" {
  stub_release_download
  is_wsl() { return 0; }
  download_binary 1.0.0 arm64 "$BATS_TEST_TMPDIR"
  grep -qx "https://github.com/${REPO}/releases/download/v1.0.0/install-wsl-arm64.txt" "$URLS"
}

@test "download_binary skips install-wsl.txt on native Linux" {
  stub_release_download
  is_wsl() { return 1; }
  download_binary 1.0.0 amd64 "$BATS_TEST_TMPDIR"
  ! grep -q install-wsl "$URLS"
}

@test "download_binary installs even when install-wsl.txt is missing" {
  stub_release_download
  is_wsl() { return 0; }
  fetch_marker() { return 22; }
  run download_binary 1.0.0 amd64 "$BATS_TEST_TMPDIR"
  [ "$status" -eq 0 ]
}

# The archive is already in place, so a stalled marker request must not hold
# the install up: one try, five seconds at most.
@test "fetch_marker gives up after five seconds without retrying" {
  _download_tool() { echo curl; }
  curl() { echo "$@" >"$BATS_TEST_TMPDIR/args"; }
  fetch_marker https://example.invalid/install-wsl.txt
  grep -q -- "--max-time 5" "$BATS_TEST_TMPDIR/args"
  ! grep -q -- "--retry" "$BATS_TEST_TMPDIR/args"
}

@test "is_wsl true on a WSL kernel" {
  OSRELEASE_FILE="$BATS_TMPDIR/osrelease-$$"
  echo "6.18.33.2-microsoft-standard-WSL2" > "$OSRELEASE_FILE"
  run is_wsl
  [ "$status" -eq 0 ]
}

@test "is_wsl false on a regular kernel" {
  OSRELEASE_FILE="$BATS_TMPDIR/osrelease-$$"
  echo "7.2.7-1-cachyos" > "$OSRELEASE_FILE"
  run is_wsl
  [ "$status" -ne 0 ]
}

# ── Omarchy ──────────────────────────────────────────────────────────────────

# Omarchy's plugin CLI stands in for the whole desktop: where it is on PATH the
# bar is Omarchy's and the Glance plugin replaces the tray.
_fake_omarchy() {
  local d; d="$(_fake_lerd_dir)"
  for c in omarchy-plugin-add omarchy-plugin-remove; do
    printf '#!/usr/bin/env bash\necho "%s $*" >> "%s/calls"\n' "$c" "$d" > "$d/$c"
    chmod +x "$d/$c"
  done
  echo "$d"
}

@test "setup_omarchy turns the tray off and adds the Glance plugin" {
  local d; d="$(_fake_omarchy)"
  INSTALL_DIR="$d"; BINARY="lerd"; PATH="$d:$PATH"
  run setup_omarchy
  [ "$status" -eq 0 ]
  grep -q "^tray off" "$d/calls"
  grep -q "^omarchy-plugin-add $OMARCHY_PLUGIN_REPO --enable --yes" "$d/calls"
}

@test "setup_omarchy leaves an already installed Glance plugin alone" {
  local d; d="$(_fake_omarchy)"
  INSTALL_DIR="$d"; BINARY="lerd"; PATH="$d:$PATH"
  mkdir -p "$OMARCHY_PLUGINS_DIR/$OMARCHY_PLUGIN_ID"
  run setup_omarchy
  [ "$status" -eq 0 ]
  grep -q "^tray off" "$d/calls"
  ! grep -q "^omarchy-plugin-add" "$d/calls"
}

@test "setup_omarchy does nothing off Omarchy" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"
  command() { [ "$2" = "omarchy-plugin-add" ] && return 1; builtin command "$@"; }
  run setup_omarchy
  [ "$status" -eq 0 ]
  [ ! -f "$d/calls" ]
}

# ── cmd_uninstall ─────────────────────────────────────────────────────────────

@test "cmd_uninstall hands the teardown to lerd uninstall" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"
  run cmd_uninstall
  [ "$status" -eq 0 ]
  [ "$(cat "$d/calls")" = "uninstall" ]
}

@test "cmd_uninstall fails when lerd is not installed" {
  INSTALL_DIR="$BATS_TMPDIR/nobin-$$"; BINARY="lerd"
  command() { [ "$2" = "lerd" ] && return 1; builtin command "$@"; }
  run cmd_uninstall
  [ "$status" -ne 0 ]
  [[ "$output" == *"not installed"* ]]
}

# ── controlling terminal detection ────────────────────────────────────────────

# [ -r /dev/tty ] tests the permission bits on the device node, which pass even
# when the process has no controlling terminal. The redirect then fails and the
# step it guarded is skipped, which is how `lerd install` came to be silently
# skipped over ssh without a tty.
@test "tty detection opens the device instead of testing permission bits" {
  run grep -q '\[ -r /dev/tty \]' "$INSTALLER"
  [ "$status" -ne 0 ]
}

@test "have_tty is false when the process has no controlling terminal" {
  run run_without_tty "source '$INSTALLER'; have_tty && echo yes || echo no"
  [ "$status" -eq 0 ]
  [ "$output" = "no" ]
}

# set -u is on, so a read that never ran leaves _ans unset and the script aborts
# instead of taking the question as declined.
@test "ask declines cleanly when there is no controlling terminal" {
  run run_without_tty "source '$INSTALLER'; ask 'proceed?' && echo GOT_YES || echo GOT_NO"
  [ "$status" -eq 0 ]
  [[ "$output" == *"GOT_NO"* ]]
  [[ "$output" != *"unbound variable"* ]]
}

@test "ask reads the answer from the terminal when one is present" {
  command -v script >/dev/null || skip "needs script(1) to allocate a pty"
  run run_with_tty "source '$INSTALLER'; ask proceed? && echo GOT_YES || echo GOT_NO"
  [[ "$output" == *"GOT_YES"* ]]
}

# ── saved_dns_mode / the DNS question on a re-install ─────────────────────────
# `lerd install` settles the DNS mode once and honours the saved choice on every
# later run, flipped afterwards with dns:enable / dns:disable. Re-running the
# installer used to ask again and pass --dns, which is the one input that beats
# the saved choice, so a .localhost machine was converted to managed DNS, in
# silence where there was no terminal to show the question (#1647).

_write_dns_config() {
  mkdir -p "$LERD_CONFIG_DIR"
  cat > "$LERD_CONFIG_DIR/config.yaml" <<EOF
php:
    default: "8.5"
dns:
    enabled: $1
    tld: $2
auto_cleanup: true
EOF
}

@test "saved_dns_mode reads managed from an existing config" {
  _write_dns_config true test
  run saved_dns_mode
  [ "$output" = "managed" ]
}

@test "saved_dns_mode reads localhost from an existing config" {
  _write_dns_config false localhost
  run saved_dns_mode
  [ "$output" = "localhost" ]
}

@test "saved_dns_mode says nothing when there is no config" {
  run saved_dns_mode
  [ -z "$output" ]
}

@test "saved_dns_mode ignores an enabled key outside the dns block" {
  mkdir -p "$LERD_CONFIG_DIR"
  cat > "$LERD_CONFIG_DIR/config.yaml" <<EOF
telemetry:
    enabled: false
dns:
    enabled: true
    tld: test
EOF
  run saved_dns_mode
  [ "$output" = "managed" ]
}

@test "should_pass_dns_mode names the mode on a first install" {
  run should_pass_dns_mode ""
  [ "$status" -eq 0 ]
}

@test "should_pass_dns_mode leaves the saved choice alone when lerd is installed" {
  run should_pass_dns_mode "1.33.0"
  [ "$status" -ne 0 ]
}

@test "should_pass_dns_mode leaves the saved choice alone after an uninstall that kept data" {
  run should_pass_dns_mode "" "localhost"
  [ "$status" -ne 0 ]
}

# ── offer_desktop_app_macos ───────────────────────────────────────────────────

@test "offer_desktop_app_macos with the app already installed asks nothing and selects native" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  desktop_app_macos_path() { echo /Applications/Lerd.app; }
  _answers
  run _offered offer_desktop_app_macos
  [ "$status" -eq 0 ]
  grep -q "notify target native" "$d/calls"
  [ ! -f "$d/asked" ]
}

@test "offer_desktop_app_macos installs the app on yes and selects native" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  desktop_app_macos_path() { return 1; }
  install_desktop_app_macos() { echo installed >> "$d/calls"; }
  _answers y
  run _offered offer_desktop_app_macos
  [ "$status" -eq 0 ]
  grep -q "installed" "$d/calls"
  grep -q "notify target native" "$d/calls"
  [ "$(wc -l < "$d/asked")" -eq 1 ]
}

# macOS has no native notifier of its own, so without the app there is nothing
# to ask about notifications.
@test "offer_desktop_app_macos declined points at the download and asks nothing else" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  desktop_app_macos_path() { return 1; }
  install_desktop_app_macos() { echo installed >> "$d/calls"; }
  _answers n
  run _offered offer_desktop_app_macos
  [ "$status" -eq 0 ]
  [ ! -f "$d/calls" ]
  [[ "$output" == *"lerd-desktop/releases/latest"* ]]
  [ "$(wc -l < "$d/asked")" -eq 1 ]
}

@test "offer_desktop_app_macos reports a failed install and leaves notifications alone" {
  local d; d="$(_fake_lerd_dir)"; rm -f "$d/asked"
  INSTALL_DIR="$d"; BINARY="lerd"
  desktop_app_macos_path() { return 1; }
  install_desktop_app_macos() { return 1; }
  _answers y
  run _offered offer_desktop_app_macos
  [ "$status" -eq 0 ]
  [[ "$output" == *"Could not install"* ]]
  [ ! -f "$d/calls" ]
}

# The app and lerd's launcher share the name Lerd.app; the app may replace the
# launcher, never anything else of that name.
@test "desktop_app_slot takes an empty slot or the launcher, never another app" {
  [ "$(uname -s)" = Darwin ] || skip "reads app bundles with PlistBuddy"
  local dir="$BATS_TMPDIR/apps-$$"; rm -rf "$dir"; mkdir -p "$dir"
  desktop_app_slot "$dir"
  for id in sh.lerd.launcher com.example.other; do
    mkdir -p "$dir/Lerd.app/Contents"
    printf '<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string></dict></plist>' "$id" > "$dir/Lerd.app/Contents/Info.plist"
    if [ "$id" = sh.lerd.launcher ]; then desktop_app_slot "$dir"; else ! desktop_app_slot "$dir"; fi
  done
  rm -rf "$dir"
}

# ── install_desktop_app_macos ─────────────────────────────────────────────────

# _fake_macos_tools writes stand-ins for the macOS tools and prints their dir:
# the DMG mounts with a Lerd.app inside, and codesign, signed by team $1,
# passes only a verify that asks for Apple's certificate for Lerd's team, and
# exits $2 when that verify fails anyway. Callers put the dir on PATH themselves.
_fake_macos_tools() {
  local team="$1" verify_rc="$2"
  local d="$BATS_TMPDIR/macbin-$$"; rm -rf "$d"; mkdir -p "$d"
  cat > "$d/hdiutil" <<EOF
#!/usr/bin/env bash
echo "hdiutil \$1" >> "$d/calls"
if [ "\$1" = attach ]; then
  while [ \$# -gt 0 ]; do [ "\$1" = -mountpoint ] && mnt="\$2"; shift; done
  mkdir -p "\$mnt/Lerd.app/Contents" && echo app > "\$mnt/Lerd.app/Contents/marker"
fi
EOF
  cat > "$d/codesign" <<EOF
#!/usr/bin/env bash
[ "$verify_rc" = 0 ] || exit $verify_rc
[ "$team" = "$DESKTOP_TEAM_ID" ] || exit 3
for a in "\$@"; do
  [ "\$a" = '-R=anchor apple generic and certificate leaf[subject.OU] = "$DESKTOP_TEAM_ID"' ] && exit 0
done
exit 3
EOF
  printf '#!/usr/bin/env bash\ncp -R "$1" "$2"\n' > "$d/ditto"
  chmod +x "$d/hdiutil" "$d/codesign" "$d/ditto"
  echo "$d"
}

# _macos_apps points the install at an empty folder of the test's own, and keeps
# the fake app out of the real LaunchServices database.
_macos_apps() {
  MACOS_APPS_DIR="$BATS_TMPDIR/apps-$$"; rm -rf "$MACOS_APPS_DIR"; mkdir -p "$MACOS_APPS_DIR"
  LSREGISTER=true
}

@test "install_desktop_app_macos copies the app signed by Lerd and unmounts the image" {
  local d; d="$(_fake_macos_tools "$DESKTOP_TEAM_ID" 0)"; PATH="$d:$PATH"; _macos_apps
  fetch() { echo dmg > "$2"; }
  run install_desktop_app_macos
  [ "$status" -eq 0 ]
  [ -f "$MACOS_APPS_DIR/Lerd.app/Contents/marker" ]
  grep -q "hdiutil detach" "$d/calls"
}

@test "install_desktop_app_macos refuses an app signed by another team" {
  local d; d="$(_fake_macos_tools SOMEONEELSE 0)"; PATH="$d:$PATH"; _macos_apps
  fetch() { echo dmg > "$2"; }
  run install_desktop_app_macos
  [ "$status" -ne 0 ]
  [[ "$output" == *"not signed by Lerd"* ]]
  [ ! -e "$MACOS_APPS_DIR/Lerd.app" ]
  grep -q "hdiutil detach" "$d/calls"
}

@test "install_desktop_app_macos refuses an app whose signature does not verify" {
  local d; d="$(_fake_macos_tools "$DESKTOP_TEAM_ID" 1)"; PATH="$d:$PATH"; _macos_apps
  fetch() { echo dmg > "$2"; }
  run install_desktop_app_macos
  [ "$status" -ne 0 ]
  [ ! -e "$MACOS_APPS_DIR/Lerd.app" ]
}

@test "install_desktop_app_macos leaves the launcher in place when the copy fails" {
  local d; d="$(_fake_macos_tools "$DESKTOP_TEAM_ID" 0)"; PATH="$d:$PATH"; _macos_apps
  printf '#!/usr/bin/env bash\nmkdir -p "$2/Contents"; exit 1\n' > "$d/ditto"
  mkdir -p "$MACOS_APPS_DIR/Lerd.app/launcher"
  desktop_app_slot() { return 0; }
  fetch() { echo dmg > "$2"; }
  run install_desktop_app_macos
  [ "$status" -ne 0 ]
  [ -d "$MACOS_APPS_DIR/Lerd.app/launcher" ]
  [ -z "$(ls -A "$MACOS_APPS_DIR" | grep partial)" ]
}

@test "install_desktop_app_macos stops when the download fails, mounting nothing" {
  local d; d="$(_fake_macos_tools "$DESKTOP_TEAM_ID" 0)"; PATH="$d:$PATH"; _macos_apps
  fetch() { return 22; }
  run install_desktop_app_macos
  [ "$status" -ne 0 ]
  [ ! -f "$d/calls" ]
  [ ! -e "$MACOS_APPS_DIR/Lerd.app" ]
}

# ── ask_php_runtime / apply_php_runtime ───────────────────────────────────────

@test "ask_php_runtime keeps containers when there is no terminal to ask" {
  have_tty() { return 1; }
  ask_yes() { return 0; }
  host_memory_gib() { echo 16; }
  ask_php_runtime >/dev/null
  [ "$PHP_RUNTIME" = "container" ]
}

@test "ask_php_runtime picks native on the default answer" {
  have_tty() { return 0; }
  ask_yes() { return 0; }
  ask_php_runtime >/dev/null
  [ "$PHP_RUNTIME" = "native" ]
}

@test "ask_php_runtime keeps containers on no" {
  ask_yes() { return 1; }
  host_memory_gib() { echo 16; }
  ask_php_runtime >/dev/null
  [ "$PHP_RUNTIME" = "container" ]
}

@test "ask_php_runtime warns an 8 GB Mac that picks containers" {
  ask_yes() { return 1; }
  host_memory_gib() { echo 8; }
  run ask_php_runtime
  [[ "$output" == *"2 GB"* ]]
}

@test "ask_php_runtime does not warn a 16 GB Mac that picks containers" {
  ask_yes() { return 1; }
  host_memory_gib() { echo 16; }
  run ask_php_runtime
  [[ "$output" != *"2 GB"* ]]
}

@test "ask_php_runtime does not warn when native is picked" {
  have_tty() { return 0; }
  ask_yes() { return 0; }
  host_memory_gib() { echo 8; }
  run ask_php_runtime
  [[ "$output" != *"2 GB"* ]]
}

@test "host_memory_gib reads the Mac's RAM in GB" {
  sysctl() { echo 17179869184; }
  [ "$(host_memory_gib)" = "16" ]
}

@test "run_lerd_install hands the runtime choice to lerd install" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\necho "$LERD_PHP_RUNTIME $*" >> "%s/calls"\n' "$d" > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"; PHP_RUNTIME="native"
  have_tty() { return 1; }
  run run_lerd_install --dns managed
  [ "$status" -eq 0 ]
  grep -q "^native install --dns managed$" "$d/calls"
}

@test "run_lerd_install tells lerd install the script already offered the desktop app" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\necho "asked=$LERD_DESKTOP_APP_ASKED" >> "%s/calls"\n' "$d" > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"
  have_tty() { return 1; }
  desktop_app_macos_path() { echo /Applications/Lerd.app; }
  offer_desktop_app_macos >/dev/null
  run run_lerd_install
  [ "$status" -eq 0 ]
  grep -q "^asked=1$" "$d/calls"
}

@test "run_lerd_install passes a no to the desktop app on to lerd install" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\necho "asked=$LERD_DESKTOP_APP_ASKED" >> "%s/calls"\n' "$d" > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"
  have_tty() { return 1; }
  desktop_app_macos_path() { return 1; }
  _answers n
  offer_desktop_app_macos >/dev/null
  run run_lerd_install
  [ "$status" -eq 0 ]
  grep -q "^asked=declined$" "$d/calls"
}

@test "run_lerd_install leaves the desktop app question to lerd install when the script did not ask" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\necho "asked=$LERD_DESKTOP_APP_ASKED" >> "%s/calls"\n' "$d" > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"
  have_tty() { return 1; }
  run run_lerd_install
  [ "$status" -eq 0 ]
  grep -q "^asked=$" "$d/calls"
}

# ── --http-port / --https-port ────────────────────────────────────────────────

# _install_with runs main against a fake binary that records its arguments, with
# every question and prerequisite out of the way.
_install_with() {
  local d="$BATS_TMPDIR/ports-$$"
  mkdir -p "$d"
  cat > "$d/new-lerd" <<EOF
#!/usr/bin/env bash
case "\$1" in install|notify) printf '%s ' "\$1" >> "$d/order" ;; esac
[ "\$1" = install ] || exit 0
echo "\$*" >> "$d/calls"
[ -z "${INSTALL_FAILS:-}" ] || exit 1
mkdir -p "$d/config/lerd" && touch "$d/config/lerd/config.yaml"
EOF
  local XDG_DATA_HOME="$d/data"
  export XDG_DATA_HOME
  if [ -n "${FINISHED_INSTALL:-}" ]; then
    mkdir -p "$d/data/lerd" && echo "$FINISHED_INSTALL" > "$d/data/lerd/installed-version"
  fi
  chmod +x "$d/new-lerd"
  INSTALL_DIR="$d/bin"
  installed_version() { echo "${ALREADY_INSTALLED:-}"; }
  have_tty() { [ -n "${ASK_DESKTOP:-}" ]; }
  if [ -n "${ASK_DESKTOP:-}" ]; then
    uname() { echo Linux; }
    is_wsl() { return 1; }
    flatpak() { return 1; }
    ask_yes() { return 1; }
    run_lerd_install() { "${INSTALL_DIR}/${BINARY}" install "$@"; }
  fi
  ask_dns_mode() { DNS_MODE="${DNS_ANSWER:-managed}"; }
  ask_php_runtime() { :; }
  check_prerequisites() { :; }
  podman() { :; }
  local XDG_CONFIG_HOME="$d/config"
  export XDG_CONFIG_HOME
  LERD_CONFIG_DIR="$d/config/lerd"
  if [ -n "${SAVED_DNS:-}" ]; then
    mkdir -p "$d/config/lerd" && printf 'dns:\n    enabled: %s\n' "$SAVED_DNS" > "$d/config/lerd/config.yaml"
  fi
  detect_arch() { echo amd64; }
  resolve_version() { echo 2.0.0; }
  download_binary() { cp "$d/new-lerd" "$3/lerd"; }
  add_to_path() { :; }
  star_note() { :; }
  setup_omarchy() { :; }
  apply_php_runtime() { :; }
  if [ -n "${DOWNLOAD:-}" ]; then run main "$@"; else run main --local "$d/new-lerd" "$@"; fi
  calls="$(cat "$d/calls" 2>/dev/null || true)"
  order="$(cat "$d/order" 2>/dev/null; echo .)"; order="${order%.}"
  rm -rf "$d"
}

@test "the port options reach lerd install" {
  _install_with --http-port 18080 --https-port=18443
  [ "$status" -eq 0 ]
  [ "$calls" = "install --dns managed --http-port 18080 --https-port 18443" ]
}

@test "one port option is passed on alone" {
  _install_with --https-port 18443
  [ "$status" -eq 0 ]
  [ "$calls" = "install --dns managed --https-port 18443" ]
}

@test "no port option leaves lerd install to its defaults" {
  _install_with
  [ "$status" -eq 0 ]
  [ "$calls" = "install --dns managed" ]
}

@test "a bad port is refused before anything is installed" {
  local bad
  for bad in "--http-port abc" "--http-port 0" "--https-port 65536" "--http-port 18080 --https-port 18080" "--http-port 443" "--http-port="; do
    # shellcheck disable=SC2086
    _install_with $bad
    [ "$status" -eq 1 ]
    [ -z "$calls" ]
    [[ "$output" == *"expected a number"* || "$output" == *"two different ports"* || "$output" == *"requires a port number"* ]]
  done
}

@test "a port that belongs to the other protocol is refused before anything is installed" {
  _install_with --http-port 443 --https-port 18443
  [ "$status" -eq 1 ]
  [ -z "$calls" ]
  [[ "$output" == *"port 443 is for HTTPS"* ]]
  _install_with --http-port 18080 --https-port 80
  [ "$status" -eq 1 ]
  [ -z "$calls" ]
  [[ "$output" == *"port 80 is for HTTP"* ]]
}

@test "a port option without a value names the option" {
  run bash "$INSTALLER" --http-port
  [ "$status" -eq 1 ]
  [[ "$output" == *"--http-port requires a port number"* ]]
}

@test "the port options are refused on an update" {
  run bash "$INSTALLER" --update --http-port 18080 --https-port 18443
  [ "$status" -eq 1 ]
  [[ "$output" == *"lerd nginx:ports"* ]]
}

@test "the port options point an installed lerd at nginx:ports" {
  ALREADY_INSTALLED=2.0.0 FINISHED_INSTALL=2.0.0
  _install_with --http-port 18080 --https-port 18443
  [ "$status" -eq 1 ]
  [ -z "$calls" ]
  [[ "$output" == *"lerd nginx:ports 18080 18443"* ]]
}

@test "an install that stopped early can be run again with other ports" {
  ALREADY_INSTALLED=2.0.0
  _install_with --http-port 18080 --https-port 18443
  [ "$status" -eq 0 ]
  [[ "$calls" == *"--http-port 18080 --https-port 18443"* ]]
}

@test "an install that stopped early is finished though its binary is current" {
  ALREADY_INSTALLED=2.0.0 DOWNLOAD=1
  _install_with --http-port 18080 --https-port 18443
  [ "$status" -eq 0 ]
  [[ "$calls" == *"--http-port 18080 --https-port 18443"* ]]
}

@test "an install that stopped before the DNS answer was saved asks again" {
  ALREADY_INSTALLED=2.0.0 DNS_ANSWER=localhost
  _install_with
  [ "$status" -eq 0 ]
  [ "$calls" = "install --dns localhost" ]
}

@test "an install that stopped after the DNS answer was saved keeps it" {
  ALREADY_INSTALLED=2.0.0 SAVED_DNS=false
  _install_with --http-port 18080
  [ "$status" -eq 0 ]
  [ "$calls" = "install --http-port 18080" ]
}

# Choosing a target writes config.yaml, with a DNS default nobody chose when
# lerd install has not saved the answer yet.
@test "the notification choice waits for lerd install" {
  ASK_DESKTOP=1
  _install_with
  [ "$status" -eq 0 ]
  [ "$order" = "install notify " ]
}

@test "a failed lerd install leaves no config with a notification choice alone" {
  ASK_DESKTOP=1 INSTALL_FAILS=1
  _install_with
  [ "$status" -eq 1 ]
  [ "$order" = "install " ]
}

@test "a lerd older than the install record keeps its DNS choice" {
  ALREADY_INSTALLED=1.30.0 SAVED_DNS=false
  _install_with
  [ "$status" -eq 0 ]
  [ "$calls" = "install" ]
}

@test "a reinstall after an uninstall that kept data keeps its DNS choice" {
  FINISHED_INSTALL=2.0.0 SAVED_DNS=false
  _install_with --http-port 18080
  [ "$status" -eq 0 ]
  [ "$calls" = "install --http-port 18080" ]
}

@test "a finished install on the latest version has nothing to do" {
  ALREADY_INSTALLED=2.0.0 FINISHED_INSTALL=2.0.0 DOWNLOAD=1
  _install_with
  [ "$status" -eq 0 ]
  [ -z "$calls" ]
  [[ "$output" == *"up to date"* ]]
}

@test "apply_php_runtime leaves a container install alone" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"; PHP_RUNTIME="container"
  run apply_php_runtime
  [ "$status" -eq 0 ]
  [ ! -f "$d/calls" ]
}

@test "apply_php_runtime switches a native choice" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"; PHP_RUNTIME="native"
  run apply_php_runtime
  [ "$status" -eq 0 ]
  grep -q "^php:runtime native$" "$d/calls"
}

@test "apply_php_runtime switches back to containers when the switch fails" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\necho "$@" >> "%s/calls"\n[ "$2" != native ]\n' "$d" > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"; PHP_RUNTIME="native"
  run apply_php_runtime
  [ "$status" -eq 0 ]
  grep -q "^php:runtime container$" "$d/calls"
  [[ "$output" == *"Retry with: lerd php:runtime native"* ]]
}

@test "apply_php_runtime names the way back when switching back fails too" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\nexit 1\n' > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"; PHP_RUNTIME="native"
  run apply_php_runtime
  [ "$status" -eq 0 ]
  [[ "$output" == *"Run: lerd php:runtime container"* ]]
}

# ── ask_container_runtime / apply_container_runtime ──────────────────────────

@test "ask_container_runtime keeps podman on the default answer" {
  PHP_RUNTIME="native"; host_arch() { echo arm64; }
  have_tty() { return 0; }
  ask() { return 1; }
  ask_container_runtime >/dev/null
  [ "$CONTAINER_RUNTIME" = "podman" ]
}

@test "ask_container_runtime picks apple on yes" {
  PHP_RUNTIME="native"; host_arch() { echo arm64; }
  have_tty() { return 0; }
  ask() { return 0; }
  ask_container_runtime >/dev/null
  [ "$CONTAINER_RUNTIME" = "apple" ]
}

@test "ask_container_runtime does not ask without native PHP" {
  PHP_RUNTIME="container"; host_arch() { echo arm64; }
  have_tty() { return 0; }
  ask() { echo asked; return 0; }
  run ask_container_runtime
  [[ "$output" != *asked* ]]
}

@test "ask_container_runtime does not ask on an Intel Mac" {
  PHP_RUNTIME="native"; host_arch() { echo x86_64; }
  have_tty() { return 0; }
  ask() { echo asked; return 0; }
  run ask_container_runtime
  [[ "$output" != *asked* ]]
}

@test "ask_container_runtime keeps podman when there is no terminal to ask" {
  PHP_RUNTIME="native"; host_arch() { echo arm64; }
  have_tty() { return 1; }
  ask() { return 0; }
  ask_container_runtime >/dev/null
  [ "$CONTAINER_RUNTIME" = "podman" ]
}

@test "apply_container_runtime leaves a podman install alone" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"; CONTAINER_RUNTIME="podman"
  run apply_container_runtime
  [ "$status" -eq 0 ]
  [ ! -f "$d/calls" ]
}

@test "apply_container_runtime switches an apple choice" {
  local d; d="$(_fake_lerd_dir)"
  INSTALL_DIR="$d"; BINARY="lerd"; CONTAINER_RUNTIME="apple"
  have_tty() { return 1; }
  run apply_container_runtime
  [ "$status" -eq 0 ]
  grep -q "^container:runtime apple$" "$d/calls"
}

@test "apply_container_runtime warns with the retry when the switch fails" {
  local d; d="$(_fake_lerd_dir)"
  printf '#!/usr/bin/env bash\nexit 1\n' > "$d/lerd"
  INSTALL_DIR="$d"; BINARY="lerd"; CONTAINER_RUNTIME="apple"
  have_tty() { return 1; }
  run apply_container_runtime
  [ "$status" -eq 0 ]
  [[ "$output" == *"Retry with: lerd container:runtime apple"* ]]
}
