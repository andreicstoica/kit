#!/usr/bin/env bash
# Installs kit and runs `kit setup`. Safe to run again.
#
#   curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/main/install.sh | bash
#
# Apple silicon Macs with macOS 15 or newer get the finished program. Other Macs get the last
# version written in Go, which is built here.
set -euo pipefail

info() { printf '\033[1;36m▸ %s\033[0m\n' "$1"; }
fail() { printf '\033[1;31m✗ %s\033[0m\n' "$1" >&2; exit 1; }

# The body is a function, so that a download of this script that breaks off runs nothing.
main() {
  [ "$(uname -s)" = Darwin ] || fail "kit runs on macOS only"
  local macos
  macos=$(sw_vers -productVersion)
  # A shell under Rosetta calls the machine Intel, so ask for the hardware.
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ] && [ "${macos%%.*}" -ge 15 ]; then
    install_program
  else
    info "this Mac cannot run the newest kit, so it gets the last version written in Go"
    install_go
  fi
}

install_program() {
  local dir=${KIT_INSTALL_DIR:-} found
  if [ -z "$dir" ]; then
    dir=$HOME/.local/bin
    # Where kit already is, so that no older one stays ahead of it on PATH.
    found=$(command -v kit || true)
    case $found in /*) [ -w "$(dirname "$found")" ] && dir=$(dirname "$found") ;; esac
  fi
  # Global, because the trap outlives this function.
  script=$(mktemp)
  trap 'rm -f "$script"' EXIT
  curl -fsSL --proto '=https' --proto-redir '=https' --retry 2 -o "$script" \
    https://raw.githubusercontent.com/andreicstoica/kit/main/blood/install.sh || fail "could not download the installer"
  KIT_INSTALL_DIR=$dir bash "$script" </dev/null
  run_setup "$dir/kit"
}

install_go() {
  # Fresh Homebrew installs are often not on PATH yet.
  local brew
  if ! command -v brew >/dev/null 2>&1; then
    for brew in /opt/homebrew/bin/brew /usr/local/bin/brew; do
      if [ -x "$brew" ]; then eval "$("$brew" shellenv)"; break; fi
    done
  fi
  command -v brew >/dev/null 2>&1 || fail "Homebrew is missing; install it from https://brew.sh and run this again"
  if ! command -v go >/dev/null 2>&1; then
    info "installing Go with Homebrew"
    brew install go </dev/null
  fi
  info "building kit"
  go install github.com/andreicstoica/kit@latest </dev/null
  local dir
  dir=$(go env GOBIN)
  dir=${dir:-$(go env GOPATH)/bin}
  ln -sf kit "$dir/kit-herdr"

  # The same mark as `kit setup` leaves, so that the line is added once.
  local profile fence='# kit-setup: kit on PATH'
  case "$(basename "${SHELL:-/bin/zsh}")" in
    bash) profile=$HOME/.bash_profile ;;
    *) profile=${ZDOTDIR:-$HOME}/.zshrc ;;
  esac
  if ! { [ -f "$profile" ] && grep -qF "$fence" "$profile"; }; then
    info "adding $dir to PATH in $profile"
    printf '\n%s\nexport PATH="%s:$PATH"\n' "$fence" "$dir" >> "$profile"
  fi
  export PATH="$dir:$PATH"
  run_setup "$dir/kit"
}

run_setup() {
  info "running kit setup"
  # Setup asks questions, but standard input is this script when it comes from curl.
  if { : </dev/tty; } 2>/dev/null; then "$1" setup </dev/tty; else "$1" setup </dev/null; fi ||
    info "setup is not finished; run \`kit setup\` again"
  info "open a new terminal, then run \`kit doctor\`"
}

main
