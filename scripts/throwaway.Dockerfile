# What the tests need besides Go: rsync, which copies images to service nodes.
ARG VERSION
FROM golang:${VERSION}-bookworm
RUN apt-get update -q && apt-get install -qy --no-install-recommends rsync && rm -rf /var/lib/apt/lists
