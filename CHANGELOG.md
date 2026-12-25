# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one
that only fixes raises the patch number. Each release's section here is its release notes.

## [Unreleased]

## [0.1.1] - 2026-12-25

A maintenance release of xcat-tower, the tool that builds diskless xCAT images and rolls them out while jobs run. It
fixes problems found in a review of the whole program, and rewrites its texts, screen and docs to be easier to read.

### Fixed

- **An empty noderange meant every node.** `power reboot "$nodes" --yes` in a script where `nodes` was not set would have
  rebooted the whole cluster, and `deploy` and `assign` did the same. Empty arguments are now refused. If you use
  xcat-tower in scripts, please update.
- `recover` returned nodes to Slurm while xCAT's postscripts were still running on them. It now waits for them for up to
  15 minutes after the boot, and so does `ready`.
- Nodes that were first deployed with `--include-unseen` counted as never seen afterwards. `power on` then did not
  check which image they came up with, and `deploy` refused them.
- `rollback` of a `retry` could leave nodes on the new image and report that they had the old one already.
- `watch` did not report nodes that began to hang while they were booting.
- After the clock of the management node was set back, a task stood still until the clock had caught up.
- `diagnose` failed for a node if the disk had filled up just when an earlier task with it was starting.
- If a task could not be resumed, the error message contained all of its previous output.
- `--canary-nodes` accepts any noderange, including one with exclusions.
- With `--json`, mistakes on the command line are JSON as well.
- `history` fails if nothing was built from the osimage that it was given. It also accepts the name of a build.
- Negative numbers and durations are refused.
- `recover` suggested an option that it does not have for nodes that are not in Slurm, and ended with 1 because of them.
- The plan showed a different reason for Slurm than the one that is set if you give a note.
- A file that `[diagnose] rules` names and that does not exist is reported with its line in the settings.
- In a narrow terminal, the first page cut off the dates of images.

### Changed

- States have clearer names: "came up different" is now "wrong image", "assignment broken" is "boot mismatch", and
  "cut off" is "interrupted". The JSON output, its codes and the exit statuses keep their meaning.
- The plan of a command is shorter, and its columns are aligned.
- On the screen, an empty field shows the default that applies, and fields that make no difference are hidden. To
  cancel running jobs, you type on how many nodes they run. An image can be deleted from there even if some nodes do
  not answer, by naming them. Builds are listed below the osimage that they came from.
- `--demo` shows the plans of `build`, `commit`, `prune`, `retry` and `rollback` as well, and the results of `diff` and
  `diagnose`.
- The help and the docs are rewritten.

## [0.1.0] - 2026-12-25

The first release: a tool for the management node of an xCAT cluster with diskless nodes that keeps every build of an
image, rolls one out a few nodes at a time while jobs run, and can roll it back.

### Added

- **Node states.** `status`, `nodes`, `node`, `images` and `show` compare the image that each node runs with the one that
  it is assigned and the one that it would boot next, by `IMAGEUUID` and not by names or times.
- **Images that are kept.** `build` creates a separate osimage from a recipe, and `commit` a modified copy with
  packages, files, a script or a shell. `diff` compares two images, `history` lists them, and `import` adds what is
  known about older ones.
- **Rollouts.** `deploy` drains nodes in Slurm, reboots them into an image once their jobs have finished, checks what they
  run and the steps of your site, and returns them. Canary nodes go first, and the rollout stops by itself if too many
  nodes fail. `rollback` returns nodes to what they ran before, `retry` repeats a task for the nodes that failed, and
  `assign` leaves the reboot to you.
- **Tasks** that keep running without the terminal: `tasks`, `attach`, `pause`, `resume`, `abort` and `locks`. After a
  crash of the management node, `resume` continues from where the nodes are.
- **Power.** `power on`, `off` and `reboot` wait for jobs, and `recover` returns nodes to Slurm after an unexpected
  reboot.
- **`prune`** deletes images only if it is certain that no node is assigned them, boots them, runs them or would be
  rolled back to them.
- **`diagnose`** shows how far a node got when it booted, from the logs, its console and the node itself.
- **`watch`** reports problems when they begin and when they are over, to a hook or to Prometheus. systemd units are
  included.
- **Settings** for steps that get nodes ready, hooks, protected nodes, another power tool, a proxy, Slurm on another
  machine, and nodes without a BMC. Standard xCAT needs none.
- **Service nodes.** Images are copied to them before their nodes are touched, and one that is down holds up only its own
  nodes.
- **A screen** for all of it, which shows the command line for everything it does. `--demo` opens it on a made-up
  cluster, and so does the image `ghcr.io/kanggu12/xcat-tower-demo`.
- **JSON** output for every command.
- Files for Linux on x86_64, aarch64 and ppc64le, an installer, and checksums with build provenance.

[Unreleased]: https://github.com/kanggu12/xcat-tower/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/kanggu12/xcat-tower/releases/tag/v0.1.1
[0.1.0]: https://github.com/kanggu12/xcat-tower/releases/tag/v0.1.0
