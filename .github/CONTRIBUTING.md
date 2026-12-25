# Contributing to xcat-tower

- [Build and test](#build-and-test)
- [Make a change](#make-a-change)
- [Release](#release)
- [Style](#style)
- [Report a problem](#report-a-problem)

## Build and test

You need Go (the version in `go.mod`; `go` fetches it if yours is older), shellcheck, a C compiler for the race
detector, and Docker for `make throwaway` and `make demo`, on Linux. You do not need xCAT: the tests
include commands that answer the way xCAT's do.

```sh
git clone https://github.com/kanggu12/xcat-tower && cd xcat-tower
make build     # dist/xcat-tower; try it with dist/xcat-tower --demo
make check     # gofmt, go mod tidy, go vet, staticcheck, shellcheck, go test -race
make demo      # build the demo image from this work tree and open it in this terminal
```

Some tests cover code that deletes images, overwrites files or ends programs. If that code has a fault, it could do so to
any file or program that it can reach. `make check` therefore skips these tests, and they refuse to run outside of a
container:

```sh
make throwaway                                                        # every test
scripts/throwaway.sh go test -tags throwaway ./internal/engine/prune  # those of one package
```

For the same reason, do not run a modified `xcat-tower prune` on a management node that somebody needs.

[Internals](../docs/internals.md) describes the layers and what each package does.

## Make a change

- **Answers of xCAT** in the tests were recorded from a real one, with made-up names and addresses. If you add support
  for another version or another answer, record it from a real xCAT as well.
- **A new state, reason or exit status** is part of the JSON output and does not change after a release.
  `internal/core/reason` has the codes, and `internal/front/words` what people read.
- **A new command, flag or setting** has to be described in the docs. A test checks that.
- **Whatever the screen does** is a command line that somebody could have typed. A key that does something new needs a
  command first.

`internal/docs_test.go` checks the links between the pages and the pictures on them.

## Release

A release is a `## [X.Y.Z] - date` section in `CHANGELOG.md` that opens with a sentence on what the release is, its
link at the bottom, `make badges` (the badges, and the release in the install commands of the docs), `make notices` when
the dependencies changed, a commit, and an annotated `vX.Y.Z` tag on it once CI is green. The section is the release's
notes: `.github/workflows/release.yml` refuses a tag without one, and `internal/changelog_test.go` checks the file's
shape. `make snapshot` builds the release's files in `dist/` as the release workflow does, and `make installer` installs
them in containers. Versions follow [semantic versioning](https://semver.org/).

The workflow runs all of CI. Then goreleaser builds the files of the release: `xcat-tower-X.Y.Z-linux-x64.tar.gz`,
`-linux-arm64.tar.gz` and `-linux-ppc64le.tar.gz`, `xcat-tower-X.Y.Z-linux-installer.sh`, which installs that release,
and `xcat-tower-X.Y.Z-checksums.txt`. Each file the checksums list gets build provenance. The demo image then goes to
`ghcr.io/kanggu12/xcat-tower-demo`, for x64 and arm64, as `X.Y.Z` and, unless the release is a pre-release, as `latest`.
Last, `.github/workflows/installers.yml` installs the published release and pulls the image as people do.

## Style

- Comment nearly every step, saying why it is there.
- Names of tests are sentences about the behavior.
- Commits: a short subject in the imperative ("Refuse an empty folder before anything goes"), then what was wrong, what
  changed and how it was checked.

By contributing you agree that your contribution is licensed under the [MIT License](../LICENSE), and to follow the
[code of conduct](CODE_OF_CONDUCT.md).

## Report a problem

- **Something that went wrong:** open an [issue](https://github.com/kanggu12/xcat-tower/issues/new/choose) with the
  command, its output, and what `xcat-tower doctor` says.
- **A security problem:** report it privately, as [SECURITY.md](SECURITY.md) says.
