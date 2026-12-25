# Internals

- [Principles](#principles)
- [The processes](#the-processes)
- [The layers](#the-layers)
- [What a node runs](#what-a-node-runs)
- [How a rollout is decided](#how-a-rollout-is-decided)
- [The records](#the-records)
- [How an image is built](#how-an-image-is-built)
- [How an image is deleted](#how-an-image-is-deleted)
- [What it asks of xCAT and Slurm](#what-it-asks-of-xcat-and-slurm)
- [The tests](#the-tests)
- [What it was tried with](#what-it-was-tried-with)

## Principles

1. **Unknown is not "no".** What could not be read is shown as unknown. Nothing is deleted, powered off or rebooted based
   on a guess.
2. **Every fact has one source.** What xCAT has in its tables is always read from there. The records contain only what
   xCAT does not store.
3. **Differences between sites are settings.** The code contains no name of a product, a folder or a node.
4. **Record first, then act.** Whatever is interrupted can be continued or rolled back.

## The processes

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/pieces-dark.svg">
    <img alt="How xcat-tower fits together. On the left is how you use it: the screen, a command, a script, or a timer. In the middle is the management node. There xcat-tower goes through four steps over and over: it looks at what each node runs, decides what is next or whether to stop, records that on disk, and then acts on a few nodes. It does so through the commands of xCAT and Slurm. genimage, packimage and nodeset give a node its network boot, rsetboot and rpower restart it through its BMC, xdsh asks it over ssh which image it runs, and scontrol and squeue drain it and tell which jobs its slurmd runs. The records are plain files in one folder. Nothing is installed on the nodes. Service nodes, if there are any, get the image before their nodes." src="assets/pieces-light.svg">
  </picture>
</p>

There is no daemon. Every process is an `xcat-tower` that somebody or a timer has started:

| Process | What it does | When it ends |
|:---|:---|:---|
| the screen, and commands that only show something | reads, and locks nothing | when you quit, or when it has shown it |
| a command that changes something | makes the plan, asks, locks the nodes, writes the plan down, starts the task, and follows it | with the task. `Ctrl-C` only ends the following |
| a task | goes through look, decide, record and act until every node is done | when it is done, paused or stopped |
| `watch` | compares the cluster with its last look, runs the hooks and writes the metrics | right away with `--once` |

A task has a session of its own and no terminal, so it does not notice when you log out. The processes share nothing but
the [records](#the-records). A task appends what it does to its events, and whoever follows it reads them there. `pause`
and `abort` leave a request in the task's folder, and it reads that at its next look. Locks (`flock`) make sure that a
task has one process and a node one task, also across two management nodes with a shared folder. A lock ends with its
process, so nothing has to be cleaned up after a crash.

## The layers

```text
cmd/xcat-tower      the program
internal/front      cli (commands), tui (the screen), report (text and JSON), words (every text), mark (the signs)
internal/engine     look, build, deploy, ready, prune, diagnose, survey (watch), doctor, hook, work, site, demo
internal/machine    xcat, slurm, inside, inuse, disk, logs, store, config, run
internal/core       state, rollout, spare, boot, watch, image, settings, task, queue, cluster, nodes, reason, fact, visible
```

A layer only uses the layers below it, and a test enforces that. `core` makes the decisions and reads nothing: no file,
no clock, no command. That makes it possible to test it with 2,000 nodes over three days in a second.

| Package | What it does |
|:---|:---|
| `core/state` | the state of a node, from what is known about it |
| `core/rollout` | what happens next to nodes that get an image, are rebooted or powered off |
| `core/spare` | which images no node needs |
| `core/boot` | how far a node got when it booted, from the lines in the logs |
| `core/fact` | a value, or why it is not known |
| `machine/xcat` | the only package that runs xCAT's commands and reads its files |
| `machine/slurm` | the only package that runs Slurm's commands |
| `machine/inside` | runs programs in an image, in namespaces of their own |
| `machine/inuse` | which programs use a folder on this machine |
| `machine/store` | the records |
| `engine/look` | combines what xCAT, the boot files, the images and the nodes report |
| `engine/work` | tasks, which run in their own process and can be followed from others |

## What a node runs

The name of an osimage says little, because `packimage` creates another image under the same name. Nodes are therefore
compared by the `IMAGEUUID`, which xCAT writes into `/opt/xcat/xcatinfo` with every `packimage`:

- The node reports which one it booted from, and the kernel's ID of that boot (`boot_id`).
- The folder of the image shows which one is packed now.
- The boot file shows which osimage the next boot loads, and the kernel next to it whether it belongs to that image.

A node has rebooted if its `boot_id` has changed, and it runs the image if the `IMAGEUUID` is the one that was rolled
out. Clocks and status values play no part in this.

## How a rollout is decided

A single function makes the decisions: `rollout.Next`. It receives the plan, everything recorded so far, what is in
progress, what was seen and when, and the time. It returns what to do and what to look at next. `engine/deploy` records
that, does it, looks again and asks again.

```text
waiting > draining > assigning > leaving > booting > checking > returning > ready
              |          |                    |           |
              |          undoing              |           failed (out of the scheduler)
              |          |                    failed
              returning > skipped
```

- The assignment of a node changes only in `assigning`. A node that turns back from there goes through `undoing`, which
  restores its previous assignment and verifies that.
- Before a node goes down, everything is read again: it has no job, is still drained, is assigned what was recorded, and
  is still in the same boot. Right before the command this is read once more.
- Every command that changes something holds a lock that its child processes inherit. A process that takes over waits
  until any `nodeset` that was left behind has ended, and only then reads the nodes.
- `nodeset` overwrites the kernel in the boot folder. If the kernel there is already the same, `nodeset` runs with
  `--noupdateinitrd`. Otherwise it runs only while no node is loading that kernel.
- `rinstall` is not used, because it runs `nodeset` again every time. xcat-tower runs what `rinstall` would run after
  that: `rsetboot` and `rpower`, or `rnetboot` for machines that have it.
- If the clock of the management node has been set back, a process that takes over a task treats all earlier events as
  past, so no node waits for a time that is still to come.

## The records

They are in `/etc/xcat/xcat-tower` (`xcatconfdir`), and only root can read them:

| | |
|:---|:---|
| `tasks/t47/plan.json` | what was requested, by whom, and with which command |
| `tasks/t47/events.jsonl` | what was done, one event per line |
| `tasks/t47/nodes.json`, `files.json` | what each node was assigned and ran before, and the files of the image |
| `tasks/t47/settings.json` | the settings at that time |
| `tasks/t47/output.log` | the output of the programs |
| `images/NAME.json` | what is known about an image that was made here |
| `deletions/NAME.json` | how far a deletion got |
| `audit.jsonl` | who did what, and when |

An event is on disk (`fsync`) before the action that it describes takes place. If it cannot be written, nothing is done.
Which nodes a task has locked is derived from its events and stored nowhere else, so the two can never disagree.

Records are kept for 400 days, and longer if something still depends on them: the image that a node ran before, or the
proof that an image was made here. For an image that has been gone that long, the records keep that it was made, by whom
and from what, but not its packages.

## How an image is built

- `mkdef --template` creates an osimage from the recipe, with its own folder, before anything is written there.
- `genimage` and `packimage` do the work. Both can end with 0 after a failure, so the files are checked after each of
  them. The contents of the packed file are compared with the folder, because `packimage` of xCAT 2.16 packs only part
  of an image and ends with 0 if `/tmp` is full.
- A modified copy shares unchanged data with the image that it is made from if the filesystem supports that (XFS, Btrfs).
- `commit` runs your commands in their own namespaces for mounts, processes, the host name and IPC. The root folder of
  the image is their root, and `/dev` contains only harmless devices. Nothing of the management node is mounted there
  except the repositories, read-only.
- If the kernel has changed, `genimage --onlyinitrd` builds a new initrd.

## How an image is deleted

Only xCAT's `rmimage` deletes files. xcat-tower itself removes only the empty folder afterwards, and its own note.

1. Read what every node is assigned, boots next and runs, and what tasks need. If any of it is unknown, stop.
2. Check the image itself: its definition names a real folder that no other osimage uses, nothing is mounted there, and
   no process works in it, including processes in containers and access over NFS.
3. Record what was shown to the user: the folder, the `IMAGEUUID` and the files.
4. Repeat the first two steps, and compare the record with what is there now.
5. Run `rmimage`, and check whether the files are gone. Its exit status says nothing about that.
6. Remove the definition with `rmdef`, then the empty folder.

`rmimage` runs only if its code has one of two known SHA-256 sums. xCAT has had two versions of it from 2.14 to 2.20, and
both have been reviewed. With any other version nothing is deleted until it has been reviewed as well.

## What it asks of xCAT and Slurm

| | Commands | What for |
|:---|:---|:---|
| xCAT's tables | `lsdef`, `nodels`, `tabdump`, `lsxcatd` | the nodes, osimages, groups and site table, read again every time |
| Images | `mkdef`, `genimage`, `packimage`, `rmimage`, `rmdef` | building and deleting |
| Assignment | `nodeset` | the tables, the boot file and the kernel of a node |
| Power | `rsetboot`, `rpower`, `rnetboot` | rebooting through the BMC |
| Nodes | `xdsh` | which image a node runs, and the steps of its profile |
| Service nodes | `rsync` over ssh | copying an image there before its nodes reboot |
| Slurm | `scontrol`, `squeue` | jobs, drain and resume. Over ssh if Slurm is on another machine |

It also reads the boot files and the logs of a boot, and changes nothing in them.
[Settings](settings.md) can put a command of your site in the place of `rpower`, and add steps and hooks.

The number of commands does not grow with the number of nodes: one `lsdef` for the nodes, one for the osimages, one for
the site table, and `xdsh` with up to 64 nodes at once. Listing 2,000 nodes takes less than a second of xCAT's time.

The screen always shows the last known state with its age, and never waits for a command. Nodes that are off are not
contacted.

## The tests

```sh
make check        # every test that deletes nothing, with the race detector
make throwaway    # every test, on a copy in a container that is removed afterwards
```

- In the tests, xCAT, Slurm and the nodes are commands that answer the way the real ones were recorded, for every version
  that was tried.
- Rollouts are simulated with a cluster in memory: nodes that hang, BMCs that lie, administrators who change things by
  hand, clocks that are set back, and a process that is killed at any step. After every step the rules are verified. For
  example, no node is rebooted with a job on it, nothing is done that was not recorded, and no node that an administrator
  has drained is resumed.
- Tests of code that deletes files, overwrites files or ends programs have the build tag `throwaway`, and refuse to run
  outside of the container.
- Code that reads the output of other programs is also tested with random input.

## What it was tried with

On real management nodes, with nodes that boot over the network and BMCs that answer IPMI. All of them were virtual
machines:

| xCAT | Management node | Images | Slurm | What was tested |
|:---|:---|:---|:---|:---|
| 2.20.1 | Rocky Linux 9 | Rocky Linux 9.9 | 22.05 | everything, and with 2,000 nodes in the tables |
| 2.20.1 | Rocky Linux 9, with two service nodes | Rocky Linux 9.9 | 22.05 | rollouts and `prune`, including with a service node that was down |
| 2.20.1 | Ubuntu 24.04 | Ubuntu 24.04 | none | `build`, `commit` with a package, `diff`, rollouts, `rollback`, `power reboot`, and `prune --dry-run`. The Slurm commands were tested separately with 23.11 |
| 2.16.5 | Rocky Linux 8.10 | Rocky Linux 8.10 | 20.11 | everything |
| 2.16.5 | the same, with sshd on another port, host keys that change, Slurm and the power tool elsewhere, and nodes without a BMC | the same | 20.11 | rollouts, using only [settings](settings.md) |
