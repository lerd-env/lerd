#!/usr/bin/env bash
# Lerd installer — https://lerd.sh
# Usage:
#   Install:   curl -fsSL https://lerd.sh/install.sh | bash
#      or:     wget -qO- https://lerd.sh/install.sh | bash
#   Update:    lerd-installer --update
#   Uninstall: lerd-installer --uninstall

set -euo pipefail

# ── Constants ────────────────────────────────────────────────────────────────
# REPO is the GitHub owner/name release assets are fetched from; override with
# LERD_REPO so a future org move needs no installer change.
REPO="${LERD_REPO:-lerd-env/lerd}"
# Where the installer of an older release is fetched from.
RAW_BASE="${LERD_RAW_BASE:-https://raw.githubusercontent.com/${REPO}}"
BINARY="lerd"
INSTALL_DIR="${LERD_INSTALL_DIR:-$HOME/.local/bin}"
# Set by --beta: install and update from the newest release including
# prereleases, rather than from the stable line alone.
BETA=0

# ── Colors ───────────────────────────────────────────────────────────────────
if [ -t 1 ]; then
  RED='\033[0;31m'; YELLOW='\033[1;33m'; GREEN='\033[0;32m'
  CYAN='\033[0;36m'; BOLD='\033[1m'; RESET='\033[0m'
else
  RED=''; YELLOW=''; GREEN=''; CYAN=''; BOLD=''; RESET=''
fi

# ── Helpers ──────────────────────────────────────────────────────────────────
info()    { echo -e "  ${CYAN}-->${RESET} $*"; }
success() { echo -e "  ${GREEN}✓${RESET}  $*"; }
warn()    { echo -e "  ${YELLOW}!${RESET}  $*"; }
error()   { echo -e "  ${RED}✗${RESET}  $*" >&2; }
die()     { error "$*"; exit 1; }
header()  { echo -e "\n${BOLD}$*${RESET}"; }
# /dev/tty exists and is readable by its permission bits even when the process
# has no controlling terminal, so only opening it answers the question. Getting
# this wrong skips whatever the caller guarded, silently.
have_tty() { ( : >/dev/tty ) 2>/dev/null; }
# _ans is seeded because `set -u` is on and a read that never ran leaves it
# unset, which aborts the script instead of declining the question.
ask()     { local _ans=""; echo -en "  ${BOLD}?${RESET}  $* [y/N] "; read -r _ans 2>/dev/null </dev/tty || true; [[ "$_ans" =~ ^[Yy]$ ]]; }
star_note() {
  echo ""
  echo -e "  ${CYAN}★${RESET}  If lerd is useful to you, a GitHub star helps others find it:"
  echo -e "     https://github.com/${REPO}"
}

# ── Platform detection ───────────────────────────────────────────────────────
detect_os() {
  case "$(uname -s)" in
    Linux)  echo "linux" ;;
    Darwin) echo "darwin" ;;
    *) die "Unsupported OS: $(uname -s). Lerd supports Linux and macOS." ;;
  esac
}

detect_arch() {
  # macOS reports arm64; Linux reports aarch64: both map to the arm64 release.
  case "$(uname -m)" in
    x86_64)        echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) die "Unsupported architecture: $(uname -m)" ;;
  esac
}

# install_finished goes by the record `lerd install` leaves at its end, as a binary
# alone can be an install that stopped early.
install_finished() { [ -s "${XDG_DATA_HOME:-$HOME/.local/share}/lerd/installed-version" ]; }

# Host ports for nginx from --http-port and --https-port, passed on to
# `lerd install`. Empty when the option was not given.
HTTP_PORT=""
HTTPS_PORT=""

# check_port_options refuses a bad pair before anything is downloaded. One alone
# is compared with the default the other keeps.
check_port_options() {
  local p
  for p in "$HTTP_PORT" "$HTTPS_PORT"; do
    [ -n "$p" ] || continue
    if ! [[ "$p" =~ ^[1-9][0-9]{0,4}$ ]] || [ "$p" -gt 65535 ]; then
      die "Invalid port '$p', expected a number between 1 and 65535"
    fi
  done
  [ "${HTTP_PORT:-80}" != "${HTTPS_PORT:-443}" ] || die "HTTP and HTTPS need two different ports"
  [ "$HTTP_PORT" != 443 ] || die "port 443 is for HTTPS, give another port for HTTP"
  [ "$HTTPS_PORT" != 80 ] || die "port 80 is for HTTP, give another port for HTTPS"
}

# port_option_value prints the value after --http-port or --https-port.
port_option_value() {
  [ -n "${2:-}" ] || die "$1 requires a port number, e.g: $1 $([ "$1" = --http-port ] && echo 18080 || echo 18443)"
  echo "$2"
}

# ── Download tool ────────────────────────────────────────────────────────────
# Prefer curl; fall back to wget. Errors out if neither is available.
_download_tool() {
  if command -v curl &>/dev/null; then
    echo "curl"
  elif command -v wget &>/dev/null; then
    echo "wget"
  else
    die "Neither curl nor wget found. Install one and retry."
  fi
}

# Retry transient failures with a short pause, bound connects, and abort a
# stalled transfer (curl: under 1 byte/s for 30s) so it fails into the retry
# path instead of hanging forever.
CURL_RETRY=(--retry 3 --retry-delay 2 --connect-timeout 15 --speed-limit 1 --speed-time 30)
WGET_RETRY=(--tries=3 --timeout=15)

# fetch <url> <dest>  — download URL to dest file
fetch() {
  local url="$1" dest="$2"
  case "$(_download_tool)" in
    curl) curl -fsSL "${CURL_RETRY[@]}" --progress-bar "$url" -o "$dest" ;;
    wget) wget -q --show-progress "${WGET_RETRY[@]}" "$url" -O "$dest" ;;
  esac
}

# fetch_stdout <url>  — download URL to stdout (for piping into grep/sed)
fetch_stdout() {
  local url="$1"
  case "$(_download_tool)" in
    curl) curl -fsSL "${CURL_RETRY[@]}" "$url" ;;
    wget) wget -qO- "${WGET_RETRY[@]}" "$url" ;;
  esac
}

# fetch_marker <url>  — one short try for a download-count marker, never the
# archive's retries: the install is already in place and must not wait on it.
fetch_marker() {
  case "$(_download_tool)" in
    curl) curl -fsSL --max-time 5 -o /dev/null "$1" 2>/dev/null ;;
    wget) wget -q --tries=1 --timeout=5 -O /dev/null "$1" 2>/dev/null ;;
  esac
}

# ── GitHub release helpers ───────────────────────────────────────────────────
latest_version() {
  # Use the HTML releases/latest redirect — no API key, not rate-limited.
  # GitHub redirects to the canonical release URL whose path contains the tag.
  local url="https://github.com/${REPO}/releases/latest"
  local location
  case "$(_download_tool)" in
    curl) location="$(curl -fsSLI "${CURL_RETRY[@]}" --stderr /dev/null \
            -H "User-Agent: lerd-installer" \
            "$url" | grep -i '^location:' | tail -1)" ;;
    wget) location="$(wget -qS --spider "${WGET_RETRY[@]}" \
            --header "User-Agent: lerd-installer" \
            "$url" 2>&1 | grep -i 'Location:'  | tail -1)" ;;
  esac

  # location header value looks like: .../releases/tag/v0.1.33
  echo "$location" | sed -E 's|.*/releases/tag/v?([^[:space:]]+).*|\1|' | tr -d '\r'
}

# The newest release including prereleases. GitHub's releases/latest redirect
# skips a prerelease by design, so the beta line is read off the atom feed,
# which is newest-first and needs no API token either.
latest_prerelease_version() {
  local tag
  tag="$(fetch_stdout "https://github.com/${REPO}/releases.atom" 2>/dev/null \
    | grep -oE 'releases/tag/v[^"<[:space:]]+' | head -1 || true)"
  echo "${tag#releases/tag/v}" | tr -d '\r'
}

# The release this run installs: the newest one under --beta, the newest stable
# one otherwise.
resolve_version() {
  if [ "$BETA" = "1" ]; then
    latest_prerelease_version
  else
    latest_version
  fi
}

# download_binary <version> <arch> <destdir>
# Downloads and extracts the release archive into <destdir>.
# The extracted binary will be at <destdir>/lerd.
# All output goes to stderr — nothing is printed to stdout.
download_binary() {
  local version="$1" arch="$2" destdir="$3"
  local os; os="$(detect_os)"
  local filename="lerd_${version}_${os}_${arch}.tar.gz"
  local url="https://github.com/${REPO}/releases/download/v${version}/${filename}"

  info "Downloading lerd v${version} (${arch}) via $(_download_tool) ..."
  if ! fetch "$url" "${destdir}/${filename}"; then
    die "Download failed (HTTP 404).\nNo release v${version} found at:\n  ${url}\n\nIf you built lerd locally, use:\n  bash install.sh --local ./build/lerd"
  fi

  if ! tar -xzf "${destdir}/${filename}" -C "$destdir" 2>&1; then
    die "Failed to extract archive: ${filename}"
  fi

  # WSL downloads the same archive as native Linux; this marker's download count
  # tells the two apart. A release without it must not stop the install.
  if is_wsl; then
    fetch_marker "https://github.com/${REPO}/releases/download/v${version}/install-wsl-${arch}.txt" || true
  fi
}

# The version of the installed binary, prerelease and all, without the
# git-describe tail a local build carries. 1.34.0-beta.3 is a release and has to
# compare equal to the tag it came from.
installed_version() {
  local raw; raw="$(installed_version_raw)"
  [ -n "$raw" ] || { echo ""; return; }
  version_tag "$raw"
}

# Full version token including any git-describe suffix (e.g.
# 1.25.0-6-g7d030096-dirty). installed_version() collapses that to the bare
# 1.25.0, which is what version_is_dev needs the suffix from.
installed_version_raw() {
  if command -v lerd &>/dev/null; then
    lerd --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9.-]*' | head -1 || echo ""
  else
    echo ""
  fi
}

# The release tag a version token was built from: everything up to the
# git-describe tail. 1.34.0-beta.3-11-g632148be-dirty came from 1.34.0-beta.3.
version_tag() {
  echo "$1" | sed -E 's/(-[0-9]+-g[0-9a-f]+)?(-dirty)?$//'
}

# True when the token carries a git-describe tail, which means an
# ahead-of-release local build the installer must not silently overwrite with
# the release it was built on top of. A prerelease tag is not one of these.
version_is_dev() {
  [ "$1" != "$(version_tag "$1")" ]
}

# True for a tag carrying a semver prerelease, so a beta rather than a stable.
version_is_prerelease() {
  [[ "$(version_tag "$1")" =~ ^[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z] ]]
}

# Guards an overwrite of a local development build. Prints a warning and asks
# before replacing it; keeps the build and exits 0 when declined or when no tty
# is available to confirm. $1 is the release version about to be installed.
guard_dev_build() {
  local target="$1" current_raw; current_raw="$(installed_version_raw)"
  version_is_dev "$current_raw" || return 0
  warn "A local development build (v${current_raw}) is installed."
  if have_tty && ask "Replace it with release v${target}?"; then
    return 0
  fi
  info "Keeping your local build. Reinstall a dev build with: install.sh --local <path>"
  exit 0
}

# Guards a move off the beta line. Someone running the plain installer on a
# prerelease is reinstalling, not asking to be taken back to stable, so the
# downgrade is confirmed first. $1 is the stable version about to be installed.
guard_prerelease() {
  local target="$1"
  [ "$BETA" = "1" ] && return 0
  local current; current="$(installed_version)"
  version_is_prerelease "$current" || return 0
  warn "A prerelease (v${current}) is installed."
  if have_tty && ask "Replace it with the stable release v${target}?"; then
    return 0
  fi
  info "Keeping your prerelease. Stay on the beta line with: install.sh --update --beta"
  exit 0
}

# ── Older releases ───────────────────────────────────────────────────────────
# lerd install asks everything and installs its packages since --check exists.
# Before that, the installer did, so an older lerd is left to the one it shipped
# with. ORIGINAL_ARGS is what this run was started with.
ORIGINAL_ARGS=()

sets_itself_up() {
  local help; help="$("$1" install --help 2>/dev/null </dev/null || true)"
  [[ "$help" == *"--check"* ]]
}

use_matching_installer() {
  local bin="$1" download="${2:-}" version script rc=0
  [ -x "$bin" ] || die "$bin is not executable, run: chmod +x $bin"
  sets_itself_up "$bin" && return 0
  version="$("$bin" --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9.-]*' | head -1 || true)"
  version="$(version_tag "$version")"
  [ -n "$version" ] && [ -z "${LERD_MATCHING_INSTALLER:-}" ] || die "This lerd cannot be installed by this script."
  info "Lerd v${version} comes with its own installer, using that one"
  script="$(mktemp)"
  fetch_stdout "${RAW_BASE}/v${version}/install.sh" > "$script" || die "Could not download the installer of Lerd v${version}"
  LERD_MATCHING_INSTALLER=1 bash "$script" ${ORIGINAL_ARGS[@]+"${ORIGINAL_ARGS[@]}"} || rc=$?
  rm -f "$script"
  [ -z "$download" ] || rm -rf "$download"
  exit "$rc"
}

# download_dir sets DOWNLOAD_DIR to a folder beside the installed lerd, which can
# run programs where /tmp may be noexec. It goes on exit, a failed one included.
download_dir() {
  mkdir -p "$INSTALL_DIR"
  DOWNLOAD_DIR="$(mktemp -d "${INSTALL_DIR}/.lerd-download.XXXXXX")"
  trap 'rm -rf "$DOWNLOAD_DIR"' EXIT
}

# ── Check ────────────────────────────────────────────────────────────────────

# cmd_check has the installed lerd say what is missing, or the latest one, which
# it downloads for the occasion.
cmd_check() {
  local bin="${INSTALL_DIR}/${BINARY}" tmpdir version rc=0
  if ! [ -x "$bin" ] || ! sets_itself_up "$bin"; then
    version="$(resolve_version)"
    [ -n "$version" ] || die "Could not fetch latest version."
    download_dir; tmpdir="$DOWNLOAD_DIR"
    download_binary "$version" "$(detect_arch)" "$tmpdir"
    bin="${tmpdir}/lerd"
    use_matching_installer "$bin" "$tmpdir"
  fi
  "$bin" install --check || rc=$?
  [ -z "${tmpdir:-}" ] || rm -rf "$tmpdir"
  return "$rc"
}

# ── Install ──────────────────────────────────────────────────────────────────
cmd_install() {
  local local_binary="${1:-}"
  header "Installing Lerd"

  local was_installed; was_installed="$(installed_version)"

  # Moving an installed nginx also rewrites every site, which the command does.
  if [ -n "$was_installed" ] && install_finished && [ -n "${HTTP_PORT}${HTTPS_PORT}" ]; then
    die "Lerd is already installed. Change its ports with: lerd nginx:ports ${HTTP_PORT:-80} ${HTTPS_PORT:-443}"
  fi

  if [ -n "$local_binary" ]; then
    [ -f "$local_binary" ] || die "File not found: $local_binary"
  fi

  mkdir -p "$INSTALL_DIR"

  if [ -n "$local_binary" ]; then
    # ── Local binary path supplied (e.g. ./build/lerd) ──
    use_matching_installer "$local_binary"
    install -m 755 "$local_binary" "${INSTALL_DIR}/${BINARY}"
    # lerd.exe is the Windows side of a WSL install; wsl:setup copies it out.
    local local_exe; local_exe="$(dirname "$local_binary")/lerd.exe"
    if is_wsl && [ -f "$local_exe" ]; then install -m 755 "$local_exe" "${INSTALL_DIR}/lerd.exe"; fi
    local version; version="$("${INSTALL_DIR}/${BINARY}" --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || echo "dev")"
    success "Installed lerd ${version} (local) → ${INSTALL_DIR}/${BINARY}"
  else
    # ── Download from GitHub releases ──
    local arch; arch="$(detect_arch)"
    local version; version="$(resolve_version)"
    if [ -z "$version" ]; then
      die "No releases found at https://github.com/${REPO}/releases\n\nIf you built lerd locally, install with:\n  bash install.sh --local ./build/lerd"
    fi

    local current; current="$(installed_version)"
    if [ -n "$current" ] && [ "$current" = "$version" ] && install_finished; then
      success "Lerd v${version} is already installed and up to date"
      exit 0
    fi
    guard_dev_build "$version"
    guard_prerelease "$version"

    download_dir; local tmpdir="$DOWNLOAD_DIR"
    download_binary "$version" "$arch" "$tmpdir"
    use_matching_installer "${tmpdir}/lerd" "$tmpdir"
    install -m 755 "${tmpdir}/lerd" "${INSTALL_DIR}/${BINARY}"
    [ -f "${tmpdir}/lerd-tray" ] && install -m 755 "${tmpdir}/lerd-tray" "${INSTALL_DIR}/lerd-tray"
    if is_wsl && [ -f "${tmpdir}/lerd.exe" ]; then install -m 755 "${tmpdir}/lerd.exe" "${INSTALL_DIR}/lerd.exe"; fi
    rm -rf "$tmpdir"
    success "Installed lerd v${version} → ${INSTALL_DIR}/${BINARY}"
  fi

  # The rest is Lerd's: its questions, the packages it needs, PATH, the desktop app.
  local install_args=()
  [ -z "$HTTP_PORT" ] || install_args+=(--http-port "$HTTP_PORT")
  [ -z "$HTTPS_PORT" ] || install_args+=(--https-port "$HTTPS_PORT")
  # When this script is piped through `curl|bash`, our own stdin is the pipe, so
  # Lerd gets the terminal itself. The +expansion keeps an empty array from
  # tripping set -u on the bash 3.2 macOS still ships.
  if have_tty; then
    "${INSTALL_DIR}/${BINARY}" install ${install_args[@]+"${install_args[@]}"} </dev/tty || exit $?
  else
    "${INSTALL_DIR}/${BINARY}" install ${install_args[@]+"${install_args[@]}"} || exit $?
  fi
  star_note
}

# Overridable so the tests can point the WSL check at a fixture.
OSRELEASE_FILE="${OSRELEASE_FILE:-/proc/sys/kernel/osrelease}"

# is_wsl reports a WSL distro: its kernel release names Microsoft.
is_wsl() {
  grep -qi microsoft "$OSRELEASE_FILE" 2>/dev/null
}

# ── Update ───────────────────────────────────────────────────────────────────
cmd_update() {
  header "Updating Lerd"

  local arch; arch="$(detect_arch)"
  local latest; latest="$(resolve_version)"
  [ -n "$latest" ] || die "Could not fetch latest version."

  local current; current="$(installed_version)"

  if [ "$current" = "$latest" ]; then
    success "Already on latest: v${latest}"
    exit 0
  fi
  guard_dev_build "$latest"
  guard_prerelease "$latest"

  info "Updating v${current:-unknown} → v${latest}"
  local tmpdir; tmpdir="$(mktemp -d)"
  download_binary "$latest" "$arch" "$tmpdir"
  install -m 755 "${tmpdir}/lerd" "${INSTALL_DIR}/${BINARY}"
  [ -f "${tmpdir}/lerd-tray" ] && install -m 755 "${tmpdir}/lerd-tray" "${INSTALL_DIR}/lerd-tray"
  if is_wsl && [ -f "${tmpdir}/lerd.exe" ]; then install -m 755 "${tmpdir}/lerd.exe" "${INSTALL_DIR}/lerd.exe"; fi
  rm -rf "$tmpdir"
  success "Updated to lerd v${latest}"
  star_note
}

# ── Uninstall ────────────────────────────────────────────────────────────────

# lerd uninstall owns the whole teardown (DNS, units, the Omarchy plugin, PATH,
# data), so the installer hands over to it rather than keeping a second copy.
cmd_uninstall() {
  local bin="${INSTALL_DIR}/${BINARY}"
  [ -x "$bin" ] || bin="$(command -v lerd || true)"
  [ -n "$bin" ] || die "Lerd is not installed, nothing to uninstall."
  if have_tty; then
    exec "$bin" uninstall </dev/tty
  fi
  exec "$bin" uninstall
}

# ── Entry point ──────────────────────────────────────────────────────────────
main() {
  echo -e "${BOLD}"
  echo "  ██╗     ███████╗██████╗ ██████╗ "
  echo "  ██║     ██╔════╝██╔══██╗██╔══██╗"
  echo "  ██║     █████╗  ██████╔╝██║  ██║"
  echo "  ██║     ██╔══╝  ██╔══██╗██║  ██║"
  echo "  ███████╗███████╗██║  ██║██████╔╝"
  echo "  ╚══════╝╚══════╝╚═╝  ╚═╝╚═════╝ "
  echo -e "${RESET}"
  echo "  Lerd — Podman-powered local PHP dev environment for Linux and macOS"
  echo "  https://lerd.sh"
  echo ""

  # --beta and the ports are modifiers rather than commands, so they are taken
  # out of the argument list first and the rest goes through the same dispatch.
  ORIGINAL_ARGS=("$@")
  local args=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --beta) BETA=1 ;;
      --http-port)  HTTP_PORT="$(port_option_value "$1" "${2:-}")" || exit 1; shift ;;
      --https-port) HTTPS_PORT="$(port_option_value "$1" "${2:-}")" || exit 1; shift ;;
      --http-port=*)  HTTP_PORT="$(port_option_value --http-port "${1#*=}")" || exit 1 ;;
      --https-port=*) HTTPS_PORT="$(port_option_value --https-port "${1#*=}")" || exit 1 ;;
      *) args+=("$1") ;;
    esac
    shift
  done
  set -- "${args[@]:-}"
  check_port_options
  if [ -n "${HTTP_PORT}${HTTPS_PORT}" ]; then
    case "${1:-install}" in
      --install|install|""|--local) ;;
      *) die "--http-port and --https-port only go with an install. Change a running Lerd with: lerd nginx:ports" ;;
    esac
  fi

  case "${1:-install}" in
    --update|-u|update)     cmd_update ;;
    --uninstall|uninstall)  cmd_uninstall ;;
    --check|check)          cmd_check ;;
    --local)
      [ -n "${2:-}" ] || die "--local requires a path argument, e.g: --local ./build/lerd"
      cmd_install "$2"
      ;;
    --help|-h)
      echo "Usage: $0 [--update | --uninstall | --check | --local <path>] [--beta] [--http-port <port>] [--https-port <port>]"
      echo ""
      echo "  (no args)       Install Lerd from latest GitHub release"
      echo "  --local <path>  Install from a locally built binary"
      echo "  --update        Update to the latest release"
      echo "  --uninstall     Run lerd uninstall"
      echo "  --check         Check prerequisites only"
      echo "  --beta          Install or update from the newest prerelease"
      echo "  --http-port, --https-port"
      echo "                  Serve sites on these ports instead of 80 and 443"
      ;;
    --install|install|"") cmd_install ;;
    *) die "Unknown option: $1. Run with --help for usage." ;;
  esac
}

# Only run main when executed directly or piped to bash, not when sourced.
# BASH_SOURCE may be an unset array when piped to bash (curl|bash / wget|bash),
# which triggers set -u on some bash versions even with the :- operator.
# Suspend nounset briefly to read it safely.
set +u
_lerd_src="${BASH_SOURCE[0]:-}"
set -u
if [[ -z "$_lerd_src" || "$_lerd_src" == "$0" ]]; then
  main "$@"
fi
unset _lerd_src
