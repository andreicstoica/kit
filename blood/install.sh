#!/bin/bash
# Installs bkit, the Blood version of Kit, beside any `kit` that is there. Safe to run again.
#
#   curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/blood-port/blood/install.sh | bash
#
# BKIT_VERSION picks a release, such as 0.2.0-beta.1. BKIT_DIR picks the folder.
set -euo pipefail

repo=andreicstoica/kit
program=bkit-macos-arm64
dir=${BKIT_DIR:-$HOME/.local/bin}

fail() { printf 'error: %s\n' "$1" >&2; exit 1; }

# The body is a function, so that a download of this script that breaks off runs nothing.
main() {
  [ "$(uname -s)" = Darwin ] || fail "bkit runs on macOS only"
  # A shell under Rosetta calls the machine Intel.
  [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ] || fail "bkit needs an Apple silicon Mac; Kit itself still runs here"
  local macos
  macos=$(sw_vers -productVersion)
  [ "${macos%%.*}" -ge 15 ] || fail "bkit needs macOS 15 or newer, and this is $macos; Kit itself still runs here"

  local version=${BKIT_VERSION:-}
  [ -n "$version" ] || version=$(newest) || fail "could not ask GitHub for the newest release"
  [ -n "$version" ] || fail "bkit has no releases yet"

  mkdir -p "$dir"
  # Global, because the trap outlives this function. Beside the target, so that the move is atomic.
  stage=$(mktemp -d "$dir/.bkit-install.XXXXXX")
  trap 'rm -f "$stage/$program" "$stage/$program.sha256"; rmdir "$stage"' EXIT
  local from=https://github.com/$repo/releases/download/bkit-v$version
  printf 'downloading bkit %s\n' "$version"
  fetch -o "$stage/$program.sha256" "$from/$program.sha256" || fail "there is no download for bkit $version"
  fetch -o "$stage/$program" "$from/$program" || fail "the download of bkit $version broke off"
  (cd "$stage" && shasum -a 256 -c "$program.sha256" >/dev/null 2>&1) || fail "the download is damaged: its checksum does not match"
  chmod 755 "$stage/$program"
  local got
  got=$("$stage/$program" --version) || fail "the downloaded bkit does not start"
  [ "$got" = "$version" ] || fail "the download calls itself $got, not $version"

  [ ! -d "$dir/bkit" ] || fail "$dir/bkit is a folder"
  mv -f "$stage/$program" "$dir/bkit"
  printf 'installed bkit %s at %s\n' "$version" "$dir/bkit"

  local found
  found=$(command -v bkit || true)
  if [ -z "$found" ]; then
    printf '\n%s is not on your PATH yet. Add this line to ~/.zshrc and open a new terminal:\n  export PATH="%s:$PATH"\n' "$dir" "$dir"
  elif [ "$found" != "$dir/bkit" ]; then
    printf '\nAnother bkit comes first on your PATH: %s\n' "$found"
  fi
  printf '\nnext: bkit setup\n'
}

fetch() { curl -fsSL --proto '=https' --proto-redir '=https' --retry 2 --connect-timeout 15 "$@"; }

# The highest release, or the highest beta while there is no release.
newest() {
  local listed
  listed=$(fetch "https://api.github.com/repos/$repo/releases?per_page=100") || return 1
  # grep fails when it finds nothing, which only means that there is no release.
  printf '%s\n' "$listed" | { grep -oE '"tag_name": *"bkit-v[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?"' || true; } |
    sed -E 's/.*bkit-v([0-9.]+)(-beta\.([0-9]+))?"/\1 \3/' |
    awk '{ split($1, v, "."); print ($2 == "" ? 1 : 0), v[1], v[2], v[3], $2 + 0, $1 ($2 == "" ? "" : "-beta." $2) }' |
    sort -k1,1n -k2,2n -k3,3n -k4,4n -k5,5n | tail -1 | cut -d' ' -f6
}

main
