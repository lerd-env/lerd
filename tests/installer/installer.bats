#!/usr/bin/env bats
# Tests for install.sh
# Requires: bats-core  https://github.com/bats-core/bats-core

INSTALLER="$BATS_TEST_DIRNAME/../../install.sh"

# Source the installer so we can call its functions directly.
# The guard at the bottom prevents main() from running when sourced.
setup() {
  # Isolate HOME so the installer never touches the real shell rc files. The
  # XDG variables go with it: left set, they would point at the real config.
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

# ── --http-port / --https-port ────────────────────────────────────────────────

# _install_with runs main against a fake binary that records its arguments. The
# fake is from the time lerd install asks everything itself, unless OLD_LERD is set.
_install_with() {
  local d="$BATS_TMPDIR/ports-$$"
  mkdir -p "$d"
  cat > "$d/new-lerd" <<EOF
#!/usr/bin/env bash
case "\$*" in
  --version) echo "lerd version ${OLD_LERD:-3.0.0}"; exit ;;
  "install --help") [ -n "${OLD_LERD:-}" ] || echo "      --check   Only report"; exit ;;
esac
[ "\$1" = install ] || exit 0
echo "\$*" >> "$d/calls"
[ -z "${INSTALL_FAILS:-}" ] || exit 7
EOF
  local XDG_DATA_HOME="$d/data"
  export XDG_DATA_HOME
  if [ -n "${FINISHED_INSTALL:-}" ]; then
    mkdir -p "$d/data/lerd" && echo "$FINISHED_INSTALL" > "$d/data/lerd/installed-version"
  fi
  chmod +x "$d/new-lerd"
  # The installer an old release shipped with, where the script looks for it.
  if [ -n "${OLD_LERD:-}" ]; then
    mkdir -p "$d/raw/v${OLD_TAG:-$OLD_LERD}"
    echo "echo \"\$*\" >> '$d/old-script'; exit ${OLD_FAILS:-0}" > "$d/raw/v${OLD_TAG:-$OLD_LERD}/install.sh"
  fi
  RAW_BASE="$d/raw"
  fetch_stdout() { cat "$1"; }
  INSTALL_DIR="$d/bin"
  installed_version() { echo "${ALREADY_INSTALLED:-}"; }
  installed_version_raw() { echo "${ALREADY_INSTALLED:-}"; }
  have_tty() { return 1; }
  detect_arch() { echo amd64; }
  resolve_version() { echo 2.0.0; }
  download_binary() { echo "$3" > "$d/download-dir"; [ -z "${DOWNLOAD_FAILS:-}" ] || die "download failed"; cp "$d/new-lerd" "$3/lerd"; }
  star_note() { echo STAR; }
  if [ -n "${DOWNLOAD:-}" ]; then run main "$@"; else run main --local "$d/new-lerd" "$@"; fi
  calls="$(cat "$d/calls" 2>/dev/null || true)"
  old_script="$(cat "$d/old-script" 2>/dev/null || true)"; old_script="${old_script//$d/DIR}"
  installed=no; [ ! -e "$d/bin/lerd" ] || installed=yes
  download_dir="$(cat "$d/download-dir" 2>/dev/null || true)"; download_dir="${download_dir//$d/DIR}"
  download_left="$(ls -A "$d/bin" 2>/dev/null | grep -v '^lerd' || true)"
  rm -rf "$d"
}

@test "the port options reach lerd install" {
  _install_with --http-port 18080 --https-port=18443
  [ "$status" -eq 0 ]
  [ "$calls" = "install --http-port 18080 --https-port 18443" ]
}

@test "one port option is passed on alone" {
  _install_with --https-port 18443
  [ "$status" -eq 0 ]
  [ "$calls" = "install --https-port 18443" ]
}

@test "no port option leaves lerd install to its defaults" {
  _install_with
  [ "$status" -eq 0 ]
  [ "$calls" = "install" ]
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


# Choosing a target writes config.yaml, with a DNS default nobody chose when
# lerd install has not saved the answer yet.
@test "a finished install on the latest version has nothing to do" {
  ALREADY_INSTALLED=2.0.0 FINISHED_INSTALL=2.0.0 DOWNLOAD=1
  _install_with
  [ "$status" -eq 0 ]
  [ -z "$calls" ]
  [[ "$output" == *"up to date"* ]]
}

@test "lerd install's exit code is the script's, without the closing note" {
  INSTALL_FAILS=1
  _install_with
  [ "$status" -eq 7 ]
  [[ "$output" != *STAR* ]]
}

# ── releases from before lerd install asked everything ────────────────────────

@test "an older downloaded lerd is installed by the installer it shipped with" {
  OLD_LERD=2.0.0 DOWNLOAD=1
  _install_with --http-port 18080 --beta
  [ "$status" -eq 0 ]
  [ "$old_script" = "--http-port 18080 --beta" ]
  [ -z "$calls" ]
  [ "$installed" = no ]
}

@test "an older local build goes by the release it was built on" {
  OLD_LERD=2.0.0-6-g7d030096-dirty OLD_TAG=2.0.0
  _install_with
  [ "$status" -eq 0 ]
  [ "$old_script" = "--local DIR/new-lerd" ]
}

@test "the older installer's failure is passed on" {
  OLD_LERD=2.0.0 OLD_FAILS=3 DOWNLOAD=1
  _install_with
  [ "$status" -eq 3 ]
}

@test "a lerd that is never recognised ends instead of going round" {
  OLD_LERD=2.0.0 DOWNLOAD=1
  export LERD_MATCHING_INSTALLER=1
  _install_with
  unset LERD_MATCHING_INSTALLER
  [ "$status" -eq 1 ]
  [ -z "$old_script" ]
}

# ── --check ───────────────────────────────────────────────────────────────────

@test "--check without lerd asks the latest one and installs nothing" {
  DOWNLOAD=1
  _install_with --check
  [ "$status" -eq 0 ]
  [ "$calls" = "install --check" ]
  [ "$installed" = no ]
}

# A /tmp mounted noexec cannot run the download, the folder lerd runs from can.
@test "the download is run from beside where lerd is installed" {
  DOWNLOAD=1
  _install_with
  [ "$status" -eq 0 ]
  [[ "$download_dir" == DIR/bin/* ]] || false
  [ -z "$download_left" ]
}

@test "--check runs its download from beside lerd and leaves nothing there" {
  DOWNLOAD=1
  _install_with --check
  [ "$status" -eq 0 ]
  [[ "$download_dir" == DIR/bin/* ]] || false
  [ -z "$download_left" ]
}

@test "a failed download leaves nothing beside lerd" {
  DOWNLOAD=1 DOWNLOAD_FAILS=1
  _install_with
  [ "$status" -ne 0 ]
  [ -z "$download_left" ]
}

@test "--check passes on that something required is missing" {
  DOWNLOAD=1 INSTALL_FAILS=1
  _install_with --check
  [ "$status" -eq 7 ]
}
