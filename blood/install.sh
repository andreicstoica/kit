#!/bin/bash
# Installs kit, the Blood version of Kit. A Go `kit` in the same folder stays as `kit-go`. Safe to
# run again.
#
#   curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/blood-port/blood/install.sh | bash
#
# KIT_VERSION picks a release, such as 0.2.0-beta.1. KIT_INSTALL_DIR picks the folder.
set -euo pipefail

repo=andreicstoica/kit
program=bkit-macos-arm64
dir=${KIT_INSTALL_DIR:-$HOME/.local/bin}

fail() { printf 'error: %s\n' "$1" >&2; exit 1; }

# The body is a function, so that a download of this script that breaks off runs nothing.
main() {
  [ "$(uname -s)" = Darwin ] || fail "kit runs on macOS only"
  # A shell under Rosetta calls the machine Intel.
  [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ] || fail "kit needs an Apple silicon Mac; the Go version still runs here"
  local macos
  macos=$(sw_vers -productVersion)
  [ "${macos%%.*}" -ge 15 ] || fail "kit needs macOS 15 or newer, and this is $macos; the Go version still runs here"

  local version=${KIT_VERSION:-}
  [ -n "$version" ] || version=$(newest) || fail "could not ask GitHub for the newest release"
  [ -n "$version" ] || fail "kit has no releases yet"

  mkdir -p "$dir"
  # Global, because the trap outlives this function. Beside the target, so that the move is atomic.
  stage=$(mktemp -d "$dir/.bkit-install.XXXXXX")
  trap 'rm -f "$stage/$program" "$stage/$program.sha256"; rmdir "$stage"' EXIT
  local from=https://github.com/$repo/releases/download/bkit-v$version
  printf 'downloading kit %s\n' "$version"
  fetch -o "$stage/$program.sha256" "$from/$program.sha256" || fail "there is no download for kit $version"
  fetch -o "$stage/$program" "$from/$program" || fail "the download of kit $version broke off"
  (cd "$stage" && shasum -a 256 -c "$program.sha256" >/dev/null 2>&1) || fail "the download is damaged: its checksum does not match"
  chmod 755 "$stage/$program"
  local got
  got=$("$stage/$program" --version) || fail "the downloaded kit does not start"
  [ "$got" = "$version" ] || fail "the download calls itself $got, not $version"

  [ ! -d "$dir/kit" ] || fail "$dir/kit is a folder"
  # This version answers with a bare number, and the Go one with `kit version v0.16.2`.
  if [ -e "$dir/kit" ]; then
    case $("$dir/kit" --version 2>/dev/null || true) in
      [0-9]*) ;;
      *) cp -p "$dir/kit" "$dir/kit-go"; printf 'kept the kit that was there as %s\n' "$dir/kit-go" ;;
    esac
  fi
  mv -f "$stage/$program" "$dir/kit"
  printf 'installed kit %s at %s\n' "$version" "$dir/kit"

  local found
  found=$(command -v kit || true)
  if [ -z "$found" ]; then
    printf '\n%s is not on your PATH yet. Add this line to ~/.zshrc and open a new terminal:\n  export PATH="%s:$PATH"\n' "$dir" "$dir"
  elif [ "$found" != "$dir/kit" ]; then
    printf '\nAnother kit comes first on your PATH: %s\n' "$found"
  fi
  printf '\nnext: kit setup\n'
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
