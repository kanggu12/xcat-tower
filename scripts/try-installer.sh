#!/bin/sh
# Install what `make snapshot` has built, as people do, in containers with the systems that
# management nodes have. Each gets the files of the release as GitHub would serve them.
#
#   scripts/try-installer.sh [IMAGE...]
set -eu
cd "$(dirname "$0")/.."
[ $# -gt 0 ] || set -- rockylinux/rockylinux:8 rockylinux/rockylinux:9 rockylinux/rockylinux:10 ubuntu:22.04 ubuntu:24.04
v=$(sed -n 's/^release="\(.*\)"$/\1/p' build/installers/linux-installer.sh)
[ -n "$v" ]
# The checksums list the installer under the name that it is published as.
grep -q " xcat-tower-${v#v}-linux-installer.sh\$" "dist/xcat-tower-${v#v}-checksums.txt"
rel=$(mktemp -d)
trap 'rm -rf "$rel"' EXIT
mkdir "$rel/$v" && cp dist/*.tar.gz dist/*-checksums.txt "$rel/$v/" && cp build/installers/linux-installer.sh "$rel/" && chmod -R a+rX "$rel"
for image in "$@"; do
  echo "== $image"
  docker run --rm -i -v "$rel:/rel:ro" --tmpfs /small:size=24m,exec -e V="$v" -e XCAT_TOWER_BASE_URL=file:///rel "$image" sh -eu <<'IN'
command -v curl >/dev/null || { apt-get update -q >/dev/null; apt-get install -yq curl >/dev/null 2>&1; }
command -v tar >/dev/null || dnf -yq install tar >/dev/null 2>&1
# Root installs it for everybody.
sh /rel/linux-installer.sh
[ "$(command -v xcat-tower)" = /usr/local/bin/xcat-tower ]
xcat-tower --version | grep -qF "xcat-tower $V "
xcat-tower --demo status | head -3
# Anybody else for themselves, and is told what is missing.
useradd -m kim 2>/dev/null || adduser -D kim
su kim -c 'cd && sh /rel/linux-installer.sh' | grep -q "add /home/kim/.local/bin to your PATH"
su kim -c '~/.local/bin/xcat-tower --version' | grep -qF "xcat-tower $V "
# On a full disk it fails, and the one that is there goes on working.
cp /usr/local/bin/xcat-tower /small/
head -c 24m /dev/zero > /small/fill 2>/dev/null || true
if XCAT_TOWER_BIN_DIR=/small sh /rel/linux-installer.sh 2>/dev/null; then echo "it installed on a full disk" >&2; exit 1; fi
/small/xcat-tower --version | grep -qF "xcat-tower $V "
[ "$(ls -A /small | tr '\n' ' ')" = "fill xcat-tower " ]
# When the connection breaks on the way, sh has a part of the script. It does nothing of it.
all=$(wc -c < /rel/linux-installer.sh)
for left in 2 8 40 900 $((all / 2)); do
  if head -c $((all - left)) /rel/linux-installer.sh | XCAT_TOWER_BIN_DIR=/tmp/part sh >/dev/null 2>&1; then echo "it ended well $left bytes before its end" >&2; exit 1; fi
done
[ ! -e /tmp/part ]
# A file that is not what the release lists is not installed.
mkdir -p "/tmp/bad/$V" && cp /rel/"$V"/* "/tmp/bad/$V/" && for f in /tmp/bad/"$V"/*.tar.gz; do echo x >> "$f"; done
if XCAT_TOWER_BASE_URL=file:///tmp/bad XCAT_TOWER_BIN_DIR=/tmp/there sh /rel/linux-installer.sh 2>/tmp/said; then echo "it installed another file" >&2; exit 1; fi
grep -q "checksum mismatch" /tmp/said
[ ! -e /tmp/there ]
IN
done
