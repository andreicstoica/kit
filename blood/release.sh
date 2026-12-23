#!/bin/bash
# Builds kit from the pushed commit and publishes it as a GitHub release.
#
#   blood/release.sh 0.2.0-beta.1            build and check, publish nothing
#   blood/release.sh 0.2.0-beta.1 --publish
#
# A release never becomes the repository's "latest", which stays the Go Kit.
set -euo pipefail

fail() { printf 'error: %s\n' "$1" >&2; exit 1; }
version=${1:-}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?$ ]] || fail "usage: blood/release.sh X.Y.Z[-beta.N] [--publish]"
[ $# -le 2 ] && [ "${2:---publish}" = --publish ] || fail "the only option is --publish"

cd "$(dirname "$0")/.."
tag=bkit-v$version
program=bkit-macos-arm64
[ -z "$(git status --porcelain -- blood)" ] || fail "blood/ has uncommitted changes"
commit=$(git rev-parse HEAD)
branch=$(git branch --show-current)
[ "$(git ls-remote origin "refs/heads/$branch" | cut -f1)" = "$commit" ] || fail "push $branch first, so that the release can name its commit"
[ -z "$(git ls-remote origin "refs/tags/$tag")" ] || fail "$tag is already released"

work=$(mktemp -d "${TMPDIR:-/tmp}/bkit-release.XXXXXX")
printf 'building %s from %s in %s\n' "$tag" "${commit:0:7}" "$work"
# A clone holds the commit and nothing else.
git clone --quiet --no-local . "$work/kit"
git -C "$work/kit" -c advice.detachedHead=false checkout --quiet "$commit"
(cd "$work/kit/blood" && blood pkg fetch && blood check && blood lint && blood test && blood build bkit.main -o "$work/$program")
codesign --force --sign - "$work/$program"

[ "$("$work/$program" --version)" = "$version" ] || fail "the build calls itself $("$work/$program" --version); set the version in cli/main.blood and cli/package.blood"
[ "$(lipo -archs "$work/$program")" = arm64 ] || fail "the build is not for Apple silicon alone"
[ "$(otool -L "$work/$program" | tail -n +2 | grep -vc /usr/lib/libSystem)" = 0 ] || fail "the build needs a library besides libSystem"
vtool -show-build "$work/$program" | grep -q 'minos 15' || fail "the build does not run on macOS 15"
[ "$(strings "$work/$program" | grep -cF "$HOME")" = 0 ] || fail "the build holds a path of this machine"
(cd "$work" && shasum -a 256 "$program" > "$program.sha256" && cat "$program.sha256")

if [ $# -lt 2 ]; then
  printf 'checked, not published: %s\n' "$work/$program"
  exit 0
fi
kind=()
case $version in *-beta.*) kind=(--prerelease) ;; esac
gh release create "$tag" "$work/$program" "$work/$program.sha256" --repo andreicstoica/kit --target "$commit" --title "kit $version" --latest=false ${kind[@]+"${kind[@]}"} \
  --notes "Kit rewritten in Blood, for Apple silicon and macOS 15 or newer. It installs as \`kit\`, and keeps a Go \`kit\` in the same folder as \`kit-go\`.

\`\`\`sh
curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/$commit/blood/install.sh | KIT_VERSION=$version bash
\`\`\`"

# For a few minutes GitHub can answer a new download with 404.
for file in "$program" "$program.sha256"; do
  for _ in $(seq 30); do
    curl -fsSL -o "$work/$file.back" "https://github.com/andreicstoica/kit/releases/download/$tag/$file" 2>/dev/null && break
    sleep 5
  done
  cmp "$work/$file" "$work/$file.back" || fail "$file is published but cannot be downloaded as it was built"
done
printf 'published %s, and its download is what was built\n' "$tag"
