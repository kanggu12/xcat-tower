# The demo image: the screen of xcat-tower on a cluster that does not exist, in any terminal
# with Docker, before anything is installed. A deployment goes on while you look at it, and
# deploy, assign and power can be planned. Nothing is changed anywhere:
#
#   docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo
#   docker run --rm ghcr.io/kanggu12/xcat-tower-demo --demo status
#
# Built from the repository root by .github/workflows/release.yml for every
# release, for linux/amd64 and linux/arm64; `make demo` builds and opens it
# from a working tree. The program is built as the release archives' is.
ARG GO_VERSION=1.26
# What `xcat-tower --version` reports inside the image; the release workflow passes the
# tag. A local build leaves them empty and the program says what Go knows.
ARG VERSION=
ARG COMMIT=
ARG DATE=

# The build runs on the builder's own platform and cross-compiles for the
# image's, so no emulation is needed for arm64.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
# The modules first, so a change to the code reuses their layer.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETARCH
ARG VERSION
ARG COMMIT
ARG DATE
# Static, as in the release archives: the image needs no C library.
RUN v=github.com/kanggu12/xcat-tower/internal/version; \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X $v.Version=$VERSION -X $v.Commit=$COMMIT -X $v.Date=$DATE" \
      -o /out/xcat-tower ./cmd/xcat-tower

# Nothing but the program and the licenses that cover it.
FROM scratch
COPY --from=build /out/xcat-tower /usr/local/bin/xcat-tower
COPY LICENSE /usr/share/licenses/xcat-tower/LICENSE
COPY docs/THIRD_PARTY_NOTICES.md /usr/share/licenses/xcat-tower/THIRD_PARTY_NOTICES.md
# A terminal with colors, and UTF-8 for the signs of the screen.
ENV TERM=xterm-256color COLORTERM=truecolor LANG=C.UTF-8
# Any user will do: the demo reads nothing of the system.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/xcat-tower"]
# Bare, the image opens the demo; given arguments, it runs those instead.
CMD ["--demo"]
