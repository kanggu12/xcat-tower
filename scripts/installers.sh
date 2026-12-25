#!/bin/sh
# Write the install script a release carries: scripts/install.sh with the
# release it installs written in, so it installs the release it came with and
# says so in its usage line. goreleaser runs it before a build
# (.github/goreleaser.yaml), with the release and the folder to write to, and
# puts the name and the version before the file's name:
#
#   scripts/installers.sh v0.1.0 build/installers
set -eu

version=$1
out=$2
# Run from anywhere: the script is read from the repository this one is in.
root=$(cd "$(dirname "$0")/.." && pwd)

# A release is vX.Y.Z, maybe with a suffix (a snapshot's); anything else
# would end up inside the script's quotes.
case "$version" in
  v[0-9]*) ;;
  *) echo "installers: not a release: $version" >&2; exit 1 ;;
esac
case "$version" in
  *[!A-Za-z0-9.+-]*) echo "installers: not a release: $version" >&2; exit 1 ;;
esac
# The release's address has the v; the files' names have the version without it.
plain=${version#v}

mkdir -p "$out"
# The line the script reads its release from, empty in the repository, where
# the script installs the latest release; and the usage line at the top, vX.Y.Z
# in the address and X.Y.Z in the file's name, so a copy shows the command that
# fetches it. A checkout with CRLF line ends loses them on every line: sh
# reads a carriage return as part of a word.
sed -e 's/\r$//' -e "s/^release=\"\"\$/release=\"$version\"/" -e "s/vX\.Y\.Z/$version/g" -e "s/X\.Y\.Z/$plain/g" \
  "$root/scripts/install.sh" >"$out/linux-installer.sh"

# Each line must have been there to be written: a script that still installs
# "the latest" would go out under a name that says otherwise, and one whose
# usage line still says X.Y.Z would give a command that fetches nothing.
grep -qx "release=\"$version\"" "$out/linux-installer.sh" || { echo "installers: install.sh has no release line" >&2; exit 1; }
grep -qF "releases/download/$version/xcat-tower-$plain-linux-installer.sh | sh" "$out/linux-installer.sh" ||
  { echo "installers: install.sh has no usage line" >&2; exit 1; }
! grep -q 'X\.Y\.Z' "$out/linux-installer.sh" || { echo "installers: X.Y.Z left in the script" >&2; exit 1; }
! grep -q "$(printf '\r')" "$out/linux-installer.sh" || { echo "installers: a carriage return left in the script" >&2; exit 1; }
echo "wrote $out/linux-installer.sh for $version"
