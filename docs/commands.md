# Commands

- [Status](#status)
- [Images](#images)
- [Nodes](#nodes)
- [Tasks](#tasks)
- [Settings and records](#settings-and-records)
- [Common options](#common-options)
- [The signs](#the-signs)
- [Exit statuses](#exit-statuses)
- [In scripts](#in-scripts)

`xcat-tower` without a command opens [the screen](screen.md). `xcat-tower COMMAND --help` lists the options of a
command.

`NODES` is an xCAT noderange: `cn001`, `cn001-cn010`, `compute`, `compute,-rack3`, `rack1,rack2`. `OSIMAGE` is the full
name of an osimage, and `TASK` is a task number such as `t47`.

## Status

None of these commands changes anything.

| Command | What it shows |
|:---|:---|
| `status [NODES]` | problems, which images the nodes are assigned, and how many of them run those |
| `nodes [NODES]` | a line for each node: its state, what it is assigned, what it runs, its jobs and its uptime |
| `node NODES` | everything about a node, including its power |
| `images` | all osimages: how many nodes are assigned each and run it, when it was packed, its size |
| `show OSIMAGE` | everything about an osimage, including its nodes |
| `diagnose NODES` | [how far a node got when it booted, and what went wrong there](watch.md#finding-the-cause) |
| `watch` | [problems when they begin and when they are over](watch.md#watch), checked every minute |
| `doctor` | whether [everything that xcat-tower needs](install.md#first-steps) is there |

`--every 5m` sets the interval of `watch`. With `--once` it looks once and exits.

```text
$ xcat-tower status
mn01  xCAT 2.20.1  222 nodes

Needs attention
  ▲ c017       no answer       ssh: Connection timed out
  ▲ c030-c033  wrong image     it runs rocky9.6-x86_64-netboot-compute.20261120-2
  ▲ c041       boot mismatch   its boot file points to rocky9.6-x86_64-netboot-compute.20261120-2
  ○ gpu08      reboot pending  pending for 2 days

Assigned images                             NODES  MATCH
rocky9.6-x86_64-install-service                 2      0  2 disk
rocky9.6-x86_64-netboot-compute.20261120-2     10     10
rocky9.6-x86_64-netboot-compute.20261218-1    190    183  1 no answer, 4 wrong image, 1 boot mismatch, 1 off
rocky9.6-x86_64-netboot-gpu.20261201-1         16     16
rocky9.6-x86_64-netboot-gpu.20261222-1          4      0  4 reboot pending

Slurm: jobs on 174 of 220 nodes, 2 unavailable
```

## Images

See [Images](images.md) for how these work.

| Command | What it does |
|:---|:---|
| `build OSIMAGE` | builds a new image from an osimage. `--check IMAGE` runs the hooks on an existing build again |
| `commit OSIMAGE` | makes a modified copy of an image |
| `diff [OSIMAGE] OSIMAGE` | compares two images, or an image with the previous one |
| `history [OSIMAGE]` | lists the images that were built, by the osimage they came from. The name of a build shows only that one |
| `import FILE` | imports what is known about images that were built by other means. `-` is standard input |
| `prune [OSIMAGE...]` | deletes images that no node needs |

| Option of `commit` | What it does |
|:---|:---|
| `--install PACKAGES` | installs packages, separated by commas |
| `--copy FROM:TO` | puts a file or folder into the image. It can be given several times |
| `--script FILE` | runs a script in the image |
| `-e`, `--exec COMMAND` | runs a shell command in the image |
| `--initrd` | rebuilds the initrd even if the kernel does not change |
| `--continue IMAGE` | continues an image that is not finished |

The order is always the same: copy, install, then the script or the command. Without any of them, a shell opens.

| Option of `prune` | What it does |
|:---|:---|
| `--all` | also lists the images that are kept, and why |
| `--without NODES` | goes ahead although these nodes do not answer and it is not known what they run |
| `--no-way-back` | also deletes images that a rollback would need |
| `--ignore-stale-boot-files` | ignores boot files of nodes that are no longer in xCAT |

## Nodes

See [Rollouts](rollout.md) for how these work.

| Command | What it does |
|:---|:---|
| `deploy OSIMAGE NODES` | gives nodes an image and reboots them into it, a few at a time |
| `assign OSIMAGE NODES` | gives nodes an image for their next boot, without rebooting them |
| `rollback TASK [NODES]` | returns nodes to what they ran before a task |
| `retry TASK [NODES]` | repeats a task for the nodes that did not get through it |
| `power reboot NODES` | reboots nodes once their jobs have finished |
| `power off NODES` | powers nodes off once their jobs have finished |
| `power on NODES` | powers nodes on and gets them ready for jobs |
| `recover [NODES]` | gets nodes ready after an unexpected reboot, and returns them to Slurm |
| `ready NODES` | runs the steps of their profiles on nodes, without changing anything in Slurm |

| Option | Commands | What it does |
|:---|:---|:---|
| `--canary N` | `deploy`, `rollback`, `retry` | lets N canary nodes go first |
| `--canary-nodes NODES` | `deploy`, `rollback`, `retry` | lets these nodes go first |
| `--after-canary go`, `stop` | `deploy`, `rollback`, `retry` | continues by itself once the canary nodes are ready, or stops there |
| `--fanout N` | the same, and `power` | works on up to N nodes at once |
| `--now N` | the same, except `power on`, and `resume` | cancels running jobs instead of waiting for them. N has to be the number of nodes that have jobs |
| `--expect N` | `power off` | powers off without asking, if there are exactly N nodes |
| `--again` | `deploy` | also reboots nodes that already run the image |
| `--include-unseen` | `deploy`, `assign` | includes nodes that do not answer and have never been seen running an image |
| `--include-unscheduled` | `deploy`, `power` | includes nodes that Slurm does not have |

## Tasks

| Command | What it does |
|:---|:---|
| `tasks` | lists running and past tasks. `--all` lists all of them, not only the last 20 |
| `attach TASK` | follows a task, or shows how one went. `--output` includes everything that its programs wrote |
| `pause TASK` | starts no new nodes, and pauses once the nodes in progress are done |
| `resume TASK` | continues. `--skip-canary` continues with the rest although the canary nodes are not ready |
| `abort TASK` | ends the task. Nodes that have not been rebooted yet get their previous assignment back |
| `locks` | lists the nodes that tasks have locked |

`Ctrl-C` only stops following a task. The task itself keeps running.

## Settings and records

| Command | What it does |
|:---|:---|
| `config check [FOLDER]` | names every mistake in the [settings](settings.md) with its line. It can also check a folder that is not in use yet |
| `config show [NODE]` | shows every setting in effect, and where it is set |
| `profile export NAME` | writes [a script](settings.md#nodes-that-somebody-else-restarts) with which nodes run the steps of a profile themselves. `--spread 1m` spreads their start over that time |
| `audit` | shows who did what, and when |
| `completion SHELL` | writes the completion for bash, zsh, fish or PowerShell |

## Common options

| Option | What it does |
|:---|:---|
| `--dry-run` | shows what would be done, and does nothing |
| `-y`, `--yes` | does not ask. Commands that change something accept it even if they never ask |
| `--detach` | returns as soon as the task has started, and prints its number |
| `-m`, `--note TEXT` | a note that is kept with the task or image. For nodes, Slurm shows it as the reason |
| `--lock-wait 10m` | waits for other tasks that have locked some of the nodes |
| `--json` | prints [one JSON object per line](formats.md), the result last |
| `--ascii` | uses ASCII characters only. This is the default in a locale without UTF-8 |
| `--demo` | works on a made-up cluster |
| `-h`, `--help` | |
| `-v`, `--version` | |

## The signs

States never rely on color alone. Each has a sign as well.

| Sign | `--ascii` | State | What it means |
|:---|:---|:---|:---|
| `■` | `#` | match | it runs its assigned image |
| `◐` | `+` | booting | it is starting up |
| `○` | `o` | reboot pending | it gets its assigned image at the next reboot |
| `○` | `o` | settings pending | it booted with other kernel arguments than are set now |
| `▲` | `!` | wrong image | it has rebooted since, but runs another image |
| `▲` | `!` | boot mismatch | a reboot would not start its assigned image |
| `▲` | `!` | no answer | it does not answer, and is not known to be off |
| `?` | `?` | unknown | something about it could not be read |
| `□` | `-` | off | it is powered off |

Nodes that run from disk and nodes without an assigned image have a dot, or no sign. Tasks use the same signs: `◐` is running, `■`
is done, `▲` has failed or was interrupted, `○` is paused or waits for nodes to be switched on, and `□` was stopped.

## Exit statuses

| | |
|:---|:---|
| 0 | done. For `--dry-run`: nothing is in the way |
| 1 | part of it failed. For a command that shows something: there are problems |
| 2 | the command line is wrong |
| 3 | refused, because it is not safe or not possible here. The reason has a code |
| 4 | something that has to be known could not be read |
| 5 | another task holds what it needs |
| 6 | started and not finished: it is paused, waits for nodes to be switched on, or `Ctrl-C` stopped following it |

## In scripts

- Without a terminal, nothing is ever asked. A command that would ask needs `--yes`, and otherwise ends with 2.
- A command returns when its task has ended, with the exit status of that task. With `--detach` it returns at once.
- Repeating something that is already done changes nothing and ends with 0. With `--json`, the result then has
  `"changed": false`.
- With `--json`, mistakes on the command line are JSON as well.

A nightly build that goes to two nodes and stops there until somebody resumes it:

```sh
set -e
recipe=rocky9.6-x86_64-netboot-compute
xcat-tower build "$recipe" --note nightly
image=$(xcat-tower history "$recipe" --json | jq -r 'select(.type == "build" and .state == "ready") | .name' | head -1)
xcat-tower deploy "$image" compute --canary 2 --after-canary stop --yes || [ $? = 6 ]    # 6: it is paused there
```
