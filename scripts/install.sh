#!/bin/sh
# Install xcat-tower on Linux from a GitHub release. Each release carries this script
# with the release written in here and below, and installs that release for the
# machine it runs on:
#
#   curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/vX.Y.Z/xcat-tower-X.Y.Z-linux-installer.sh | sh
#
# Settings, all optional:
#   XCAT_TOWER_VERSION   release to install (default: the release this script came with; this
#                        copy in the repository installs the latest)
#   XCAT_TOWER_BIN_DIR   where the binary goes (default: /usr/local/bin for root, ~/.local/bin
#                        for anybody else)
#   XCAT_TOWER_BASE_URL  where releases are downloaded from (mirrors, tests)
set -eu

# The release this script installs. scripts/installers.sh writes it into the
# copy each release carries; empty here, so a run from the repository installs
# the latest.
release=""

# All of it is between two braces, which sh reads to the end before it does anything. When the
# connection breaks on the way, half a script is a mistake in the syntax and nothing else.
{
  repo=kanggu12/xcat-tower
  base=${XCAT_TOWER_BASE_URL:-https://github.com/$repo/releases/download}
  # From GitHub, HTTPS only, redirects too, and TLS 1.2 or newer: a downgrade
  # on the way cannot hand over another binary with its own checksums. A mirror
  # named in XCAT_TOWER_BASE_URL is taken as given.
  secure="--proto =https --proto-redir =https --tlsv1.2"
  [ -n "${XCAT_TOWER_BASE_URL:-}" ] && from="" || from=$secure
  # Root of a management node installs it for everybody. Without HOME (a bare container, a
  # service) there is no ~/.local/bin to fall back on.
  if [ -n "${XCAT_TOWER_BIN_DIR:-}" ]; then
    bin_dir=$XCAT_TOWER_BIN_DIR
  elif [ "$(id -u)" = 0 ]; then
    bin_dir=/usr/local/bin
  elif [ -n "${HOME:-}" ]; then
    bin_dir=$HOME/.local/bin
  else
    printf 'xcat-tower install: set XCAT_TOWER_BIN_DIR or HOME\n' >&2
    exit 1
  fi

  say() { printf '%s\n' "$*"; }
  fail() {
    printf 'xcat-tower install: %s\n' "$*" >&2
    exit 1
  }

  # Releases are built for Linux. The words are those of the release's file
  # names: x64 for what uname -m calls x86_64, arm64 for aarch64, ppc64le as it is.
  case "$(uname -s)" in
    Linux) ;;
    *) fail "no release for $(uname -s) yet; with Go: go install github.com/kanggu12/xcat-tower/cmd/xcat-tower@latest" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=x64 ;;
    aarch64 | arm64) arch=arm64 ;;
    ppc64le) arch=ppc64le ;;
    *) fail "no release for $(uname -m); with Go: go install github.com/kanggu12/xcat-tower/cmd/xcat-tower@latest" ;;
  esac
  command -v curl >/dev/null 2>&1 || fail "curl is needed"
  command -v tar >/dev/null 2>&1 || fail "tar is needed"

  # The release asked for, else the one this script came with, else the latest:
  # where github.com/<repo>/releases/latest redirects.
  version=${XCAT_TOWER_VERSION:-$release}
  if [ -z "$version" ]; then
    # shellcheck disable=SC2086 # the options are words of their own
    url=$(curl $secure -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
      fail "could not find the latest release; on a network that cannot reach GitHub, set XCAT_TOWER_BASE_URL and XCAT_TOWER_VERSION"
    # A release redirects to its tag. With none published yet, GitHub lands on
    # the list of releases instead, whose last word is not a version.
    case "$url" in
      */releases/tag/?*) version=${url##*/} ;;
      *) fail "no release published yet; set XCAT_TOWER_VERSION or build from source" ;;
    esac
  fi
  case "$version" in
    v*) ;;
    *) version=v$version ;;
  esac

  # Every file of a release starts with the name and the version, without its v,
  # and the archive holds a folder of the same name: xcat-tower-0.1.0-linux-x64.
  name="xcat-tower-${version#v}-linux-$arch"
  archive="$name.tar.gz"
  sums="xcat-tower-${version#v}-checksums.txt"
  tmp=$(mktemp -d)
  # The new binary is written under this name first, beside the one it replaces.
  new="$bin_dir/.xcat-tower.$$"
  # The download goes away however the script ends, and a binary that is not whole.
  # A signal also stops the install there, with the status a shell gives for it.
  trap 'rm -rf "$tmp"; rm -f "$new"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  say "downloading $archive"
  # shellcheck disable=SC2086 # the options are words of their own
  curl $from -fsSL "$base/$version/$archive" -o "$tmp/$archive" || fail "could not download $archive"
  # shellcheck disable=SC2086
  curl $from -fsSL "$base/$version/$sums" -o "$tmp/$sums" || fail "could not download $sums"

  # Refuse a download whose checksum does not match the release's list.
  want=$(grep " $archive\$" "$tmp/$sums" | cut -d' ' -f1)
  [ -n "$want" ] || fail "$archive is not in $sums"
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum "$tmp/$archive" | cut -d' ' -f1)
  else
    got=$(shasum -a 256 "$tmp/$archive" | cut -d' ' -f1)
  fi
  [ "$got" = "$want" ] || fail "checksum mismatch for $archive"

  # Only the binary, out of the archive's folder.
  tar -xzf "$tmp/$archive" -C "$tmp" "$name/xcat-tower"
  mkdir -p "$bin_dir"
  # mv would put it into a folder of that name, and say nothing.
  [ ! -d "$bin_dir/xcat-tower" ] || fail "$bin_dir/xcat-tower is a folder; set XCAT_TOWER_BIN_DIR to install somewhere else"
  # On a full disk this fails, and the xcat-tower that is there stays.
  install -m 0755 "$tmp/$name/xcat-tower" "$new" || fail "could not write to $bin_dir"
  mv -f "$new" "$bin_dir/xcat-tower" || fail "could not write $bin_dir/xcat-tower"
  say "installed $bin_dir/xcat-tower"

  # Tell people when the binary is not on their PATH yet.
  case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) say "add $bin_dir to your PATH to run xcat-tower by name" ;;
  esac
}
