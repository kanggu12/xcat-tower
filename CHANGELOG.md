# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one
that only fixes raises the patch number. Each release's section here is its release notes.

## [Unreleased]

## [0.1.0] - 2026-12-25

The first release: a tool for the management node of an xCAT cluster with diskless nodes that keeps every build of an
image, rolls one out a few nodes at a time while jobs run, and takes it back.

### Added

- **What the nodes run.** `status`, `nodes`, `node`, `images` and `show` compare what each node was started from with
  what it is assigned and what it would start next, by the `IMAGEUUID` and not by names or times.
- **Images that stay.** `build` makes an osimage of its own from a recipe, `commit` a changed copy of one with packages,
  files, a script or a shell. `diff` compares two, `history` lists them, and `import` takes over what is known about
  older ones.
- **Rollouts.** `deploy` takes nodes out of Slurm when their jobs have ended, restarts them into an image, checks what
  they run and the steps of your site, and gives them back. The first nodes go first, and it stops by itself when too
  many fail. `rollback` takes it back, `retry` does the rest again, `assign` leaves the restart to somebody else.
- **Tasks** that go on without the terminal: `tasks`, `attach`, `pause`, `resume`, `abort` and `locks`. After a crash of
  the management node, `resume` goes on from where the nodes are.
- **Power.** `power on`, `off` and `reboot` wait for jobs, and `recover` gives back nodes that have restarted by
  themselves.
- **`prune`** deletes images only when it is known that no node is assigned, starts, runs or would go back to them.
- **`diagnose`** says how far a node came when it started, by the logs, its console and the node itself.
- **`watch`** tells what needs a look when it begins and when it is over, to a hook or to Prometheus. There are systemd
  units for it.
- **Settings** for steps that make nodes ready, commands at certain times, protected nodes, another power tool, a proxy,
  Slurm on another machine, and nodes that somebody has to switch on. Standard xCAT needs none.
- **Service nodes**: images are copied to them before their nodes are touched, and one that is down holds up only its
  own.
- **A screen** for all of it, that shows the command line of whatever it does. `--demo` opens it on a cluster that does
  not exist, and so does the image `ghcr.io/kanggu12/xcat-tower-demo`.
- **JSON** for every command.
- Files for Linux on x86_64, aarch64 and ppc64le, an installer, and checksums with build provenance.

[Unreleased]: https://github.com/kanggu12/xcat-tower/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/kanggu12/xcat-tower/releases/tag/v0.1.0
