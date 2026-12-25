# Commands

- [Looking](#looking)
- [Images](#images)
- [Nodes](#nodes)
- [Tasks](#tasks)
- [Settings and records](#settings-and-records)
- [Options that many commands have](#options-that-many-commands-have)
- [The signs](#the-signs)
- [Exit statuses](#exit-statuses)
- [In scripts](#in-scripts)

`xcat-tower` by itself opens [the screen](screen.md). `xcat-tower COMMAND --help` has the options of a command.

`NODES` is a noderange, as every command of xCAT takes it: `cn001`, `cn001-cn010`, `compute`, `compute,-rack3`,
`rack1,rack2`. `OSIMAGE` is the whole name of an osimage, and `TASK` a number such as `t47`.

## Looking

None of these changes anything.

| Command | What it shows |
|:---|:---|
| `status [NODES]` | what needs a look, which images the nodes are assigned, and how many of them run them |
| `nodes [NODES]` | a line for each node: its state, what it is assigned and runs, its jobs, since when it is up |
| `node NODES` | everything about a node, with its power |
| `images` | every osimage: how many nodes are assigned it and run it, when it was packed, its size |
| `show OSIMAGE` | everything about one, with its nodes |
| `diagnose NODES` | [how far a node came, and what went wrong there](watch.md#finding-the-cause) |
| `watch` | [what is new and what is over](watch.md#watch), every minute |
| `doctor` | whether [everything is there](install.md#the-first-look) that xcat-tower needs |

`watch` has `--every 5m` for another time between two looks, and `--once` to look once.

```text
$ xcat-tower status
mn01  xCAT 2.20.1  222 nodes

To look at
  ▲ c017       no answer  ssh: Connection timed out
  ▲ c030-c033  came up different  it runs rocky9.6-x86_64-netboot-compute.20261120-2
  ▲ c041       assignment broken  its boot file starts rocky9.6-x86_64-netboot-compute.20261120-2
  ○ gpu08      reboot pending  waiting for 2 days

Assigned images                             NODES  MATCH
rocky9.6-x86_64-install-service                 2      0  2 disk
rocky9.6-x86_64-netboot-compute.20261120-2     10     10
rocky9.6-x86_64-netboot-compute.20261218-1    190    183  1 no answer, 4 came up different, 1 assignment broken, 1 off
rocky9.6-x86_64-netboot-gpu.20261201-1         16     16
rocky9.6-x86_64-netboot-gpu.20261222-1          4      0  4 reboot pending

Slurm: jobs on 174 of 220 nodes, 2 take none
```

## Images

[Images](images.md) has what these do.

| Command | What it does |
|:---|:---|
| `build OSIMAGE` | makes a new image from an osimage. `--check IMAGE` asks the hooks about one again |
| `commit OSIMAGE` | makes a new image from another one, with changes |
| `diff [OSIMAGE] OSIMAGE` | compares two images, or one with the one before it |
| `history [OSIMAGE]` | the images that were made, by the osimage that they came from |
| `import FILE` | takes over what is known about images that were made by other means. `-` is the standard input |
| `prune [OSIMAGE...]` | deletes images that nobody needs |

| Option of `commit` | What it does |
|:---|:---|
| `--install PACKAGES` | installs packages, with commas between them |
| `--copy FROM:TO` | puts a file or a folder into the image. It can be given several times |
| `--script FILE` | runs a file in the image |
| `-e`, `--exec LINE` | runs a line in the image |
| `--initrd` | makes the initrd anew, also when the kernel stays as it is |
| `--continue IMAGE` | goes on with an image that is not finished |

They are done in this order: copy, install, then the script or the line. Without any of them a shell opens.

| Option of `prune` | What it does |
|:---|:---|
| `--all` | shows each image that stays, and why |
| `--without NODES` | these may stay silent, though it is not known what they run |
| `--no-way-back` | nodes need not be able to go back to what they ran before |
| `--ignore-stale-boot-files` | boot files of nodes that xCAT does not have any more keep nothing |

## Nodes

[Rollouts](rollout.md) has what these do.

| Command | What it does |
|:---|:---|
| `deploy OSIMAGE NODES` | gives nodes an image and restarts them into it, a few at a time |
| `assign OSIMAGE NODES` | gives nodes an image for their next boot, and leaves them at work |
| `rollback TASK [NODES]` | gives nodes back what they ran before a task |
| `retry TASK [NODES]` | does a task again for the nodes that have not come through it |
| `power reboot NODES` | restarts nodes once their jobs have ended |
| `power off NODES` | switches them off once their jobs have ended |
| `power on NODES` | switches them on and makes them ready to work |
| `recover [NODES]` | makes nodes ready that have restarted by themselves, and gives them back to Slurm |
| `ready NODES` | takes nodes through the steps of their profiles, and tells Slurm nothing |

| Option | Of | What it does |
|:---|:---|:---|
| `--canary N` | `deploy`, `rollback`, `retry` | how many nodes go first |
| `--canary-nodes NODES` | the same | which ones |
| `--after-canary go`, `stop` | the same | whether the others follow by themselves |
| `--fanout N` | these and `power` | how many nodes are on their way at the same time |
| `--now N` | these and `power off`, `power reboot`, `resume` | ends the jobs on this many nodes. It has to be how many have some |
| `--expect N` | `power off` | switches off without asking, if there are this many |
| `--again` | `deploy` | also restarts nodes that run the image already |
| `--include-unseen` | `deploy`, `assign` | also takes nodes that do not answer and that nobody has ever seen run an image |
| `--include-unscheduled` | `deploy`, `power` | also takes nodes that Slurm does not have |

## Tasks

| Command | What it does |
|:---|:---|
| `tasks` | what is being done, and what was done last. `--all` has every one |
| `attach TASK` | follows a task, or shows how one went. `--output` has everything that its programs wrote |
| `pause TASK` | takes no more nodes, and stops when those on their way are done |
| `resume TASK` | goes on. `--skip-canary` has the others follow, though the first ones are not ready |
| `abort TASK` | stops it. Nodes that are not restarted yet get back what they had |
| `locks` | the nodes that tasks have for themselves |

`Ctrl-C` ends the looking, and the task goes on.

## Settings and records

| Command | What it does |
|:---|:---|
| `config check [FOLDER]` | names every mistake in the [settings](settings.md) with its line, also in a folder that is not in use yet |
| `config show [NODE]` | every setting that holds, and where it is written |
| `profile export NAME` | writes [a script](settings.md#nodes-that-somebody-else-restarts) with which nodes make themselves ready. `--spread 1m` is over how long they begin |
| `audit` | who did what, and when |
| `completion SHELL` | the completion for bash, zsh, fish or PowerShell |

## Options that many commands have

| Option | What it does |
|:---|:---|
| `--dry-run` | shows what would be done, and does nothing |
| `-y`, `--yes` | does not ask. Commands that never ask take it as well |
| `--detach` | comes back as soon as the task has begun, with its number |
| `-m`, `--note TEXT` | a line about it that is kept, and that Slurm shows as the reason |
| `--lock-wait 10m` | waits for other tasks that have some of the nodes |
| `--json` | [one JSON object to a line](formats.md), the last one with the result |
| `--ascii` | signs that every terminal can draw. It is so by itself in a locale without UTF-8 |
| `--demo` | a cluster that does not exist |
| `-h`, `--help` | |
| `-v`, `--version` | |

## The signs

Color never stands alone: each state has a sign as well.

| Sign | `--ascii` | State | What it means |
|:---|:---|:---|:---|
| `■` | `#` | match | it runs what it is assigned |
| `◐` | `+` | booting | it is starting |
| `○` | `o` | reboot pending | it gets the assigned image when it restarts |
| `○` | `o` | settings pending | it was started with other kernel arguments |
| `▲` | `!` | came up different | it has restarted since, and runs another image |
| `▲` | `!` | assignment broken | a restart would not give it the assigned image |
| `▲` | `!` | no answer | it does not answer, and is not known to be off |
| `?` | `?` | unknown | something about it could not be read |
| `□` | `-` | off | it is switched off |

A node that runs from its disk has none, whatever it is assigned, and neither has one that is assigned nothing. Tasks have the same signs: `◐`
runs, `■` is done, `▲` has failed or was cut off, `○` is paused or waits for nodes to be switched on, and `□` was
stopped.

## Exit statuses

| | |
|:---|:---|
| 0 | done. For `--dry-run`, nothing is in the way |
| 1 | part of it failed. For a command that shows something, there is something to look at |
| 2 | the command line is wrong |
| 3 | it is not safe, or cannot be done here. The reason has a code |
| 4 | something that has to be known could not be read |
| 5 | another task has what it needs |
| 6 | it has begun, and goes on: it is paused, waits for nodes to be switched on, or `Ctrl-C` ended the looking |

## In scripts

- Without a terminal nothing is asked. A command that would ask needs `--yes`, and ends with 2 without it.
- A command stays until its task has ended, and its exit status is that of the task. With `--detach` it comes back at
  once.
- Doing something that is done already changes nothing and ends with 0. With `--json`, the result has
  `"changed": false`.

A build at night that goes to a few nodes, and waits there for somebody:

```sh
set -e
recipe=rocky9.6-x86_64-netboot-compute
xcat-tower build "$recipe" --note nightly
image=$(xcat-tower history "$recipe" --json | jq -r 'select(.type == "build" and .state == "ready") | .name' | head -1)
xcat-tower deploy "$image" compute --canary 2 --after-canary stop --yes || [ $? = 6 ]    # 6: it is paused there
```
