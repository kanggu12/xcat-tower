#!/bin/sh
# Run a command on a copy of this repository, in a container that is gone after. For
# everything that deletes files: a fault then reaches the copy and nothing else.
#
#   scripts/throwaway.sh                         every test, with those that delete
#   scripts/throwaway.sh go test ./internal/...  any other command
#
# Files that git ignores stay behind, but for the folders named in ALSO. IMAGE is another image
# to run it in, which has Go: the image of Go itself is Debian, and the command is root there.
#
# The container gets no folder of this machine, not even to read, and no more rights than
# Docker gives by itself.
# What Go fetched stays in the volumes xcat-tower-go-mod and xcat-tower-go-cache.
set -eu
cd "$(dirname "$0")/.."
[ $# -gt 0 ] || set -- go test -race -count=1 -tags throwaway ./...
version=$(sed -n 's/^toolchain go//p' go.mod)
[ -n "${IMAGE-}" ] || IMAGE=$(docker build -q --build-arg "VERSION=$version" - < scripts/throwaway.Dockerfile)
files=$(mktemp)
trap 'rm -f "$files"' EXIT
# The files as they are now, also those not yet added. What was deleted and not yet committed
# is left out.
{
  git ls-files -co --exclude-standard
  for d in ${ALSO-}; do find "$d" -type f; done
} | while IFS= read -r f; do if [ -e "$f" ] || [ -L "$f" ]; then printf '%s\n' "$f"; fi; done > "$files"
tar -c -T "$files" | docker run --rm -i \
  --security-opt no-new-privileges --memory 8g --pids-limit 4096 \
  -v xcat-tower-go-mod:/go/pkg/mod -v xcat-tower-go-cache:/root/.cache -e XCAT_TOWER_THROWAWAY=1 \
  "$IMAGE" \
  sh -c 'mkdir /src && cd /src && tar -x && git init -q . && exec "$@"' sh "$@"
