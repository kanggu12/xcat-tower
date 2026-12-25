#!/bin/sh
# Write the README's badges into docs/assets/badges/. GitHub shows an image from another site
# through a proxy that gives up after about four seconds, and shields.io often takes longer,
# so a badge linked from there can show as a broken image. A file in the repository is served
# without that proxy. It also puts the newest release in the install commands and file names
# of the docs. Run it once a release's section is in CHANGELOG.md:
#
#   make badges
#   sh scripts/badges.sh --check    only say whether that was done
set -eu
cd "$(dirname "$0")/.."
dir=docs/assets/badges
pages="README.md docs/install.md"

# The newest release is the first "## [x.y.z]" heading: "## [Unreleased]" has no digit after its
# bracket.
version=$(awk '/^## \[[0-9]/ { gsub(/[][]/, "", $2); print $2; exit }' CHANGELOG.md)
[ -n "$version" ] || { echo "CHANGELOG.md names no release" >&2; exit 1; }

if [ "${1:-}" = --check ]; then
  if ! grep -q "release: v$version" $dir/release.svg || ! grep -q "alt=\"Release v$version\"" README.md; then
    echo "the release badge does not say v$version: run make badges" >&2
    exit 1
  fi
  # Each page has the install command of this release, and names no other one.
  # shellcheck disable=SC2086 # The pages are words of their own.
  for page in $pages; do
    grep -qF "releases/download/v$version/xcat-tower-$version-linux-installer.sh" "$page" ||
      { echo "$page has no install command for v$version: run make badges" >&2; exit 1; }
    stale=$(grep -noE 'releases/download/v[0-9]+\.[0-9]+\.[0-9]+/|xcat-tower-[0-9]+\.[0-9]+\.[0-9]+-' "$page" | grep -vF -e "/v$version/" -e "xcat-tower-$version-" || true)
    [ -z "$stale" ] || { printf '%s names another release than v%s: run make badges\n%s\n' "$page" "$version" "$stale" >&2; exit 1; }
  done
  exit 0
fi

mkdir -p "$dir"
# badge NAME SPEC writes shields.io's static badge SPEC (label-message-color, spaces as %20) to
# NAME.svg, whole or not at all.
badge() {
  tmp="$dir/$1.svg.tmp"
  curl -fsS --retry 3 --max-time 30 -o "$tmp" "https://img.shields.io/badge/$2.svg"
  # An error page in place of a badge must not replace the one there is.
  grep -q '<svg' "$tmp" || { echo "shields.io sent no SVG for $1" >&2; rm -f "$tmp"; exit 1; }
  mv "$tmp" "$dir/$1.svg"
}
# The release in the blue of the logo, the rest in grey.
badge release "release-v$version-3B5FBC"
badge license "license-MIT-555"
badge demo "demo-ghcr.io-555"
badge xcat "xCAT-2.16%20and%20newer-555"

# The README's words for the badge say the same, for a reader without images, and the install
# commands name the newest release: each release's installer installs that release.
# shellcheck disable=SC2086 # The pages are words of their own.
sed -i -E \
  -e "s/alt=\"Release v[0-9][0-9.]*\"/alt=\"Release v$version\"/" \
  -e "s|xcat-tower/releases/download/v[0-9]+\.[0-9]+\.[0-9]+/|xcat-tower/releases/download/v$version/|g" \
  -e "s|xcat-tower-[0-9]+\.[0-9]+\.[0-9]+-|xcat-tower-$version-|g" \
  $pages
echo "wrote $dir for v$version"
