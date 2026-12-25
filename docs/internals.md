# Internals

- [The rules it is written by](#the-rules-it-is-written-by)
- [The layers](#the-layers)
- [What is running on a node](#what-is-running-on-a-node)
- [How a rollout is decided](#how-a-rollout-is-decided)
- [The records](#the-records)
- [How an image is made](#how-an-image-is-made)
- [How an image is deleted](#how-an-image-is-deleted)
- [What it asks of xCAT](#what-it-asks-of-xcat)
- [The tests](#the-tests)
- [What it was tried with](#what-it-was-tried-with)

## The rules it is written by

1. **Not known is not "no".** What could not be read is shown as unknown. Nothing is deleted, switched off or restarted
   on a guess.
2. **A fact is kept in one place.** What xCAT has in its tables is asked from there. The records have only what xCAT
   does not write down.
3. **What is different at a site is a setting.** No name of a product, a folder or a node is in the code.
4. **It is written down before it is done.** Whatever ends in the middle can be gone on with, or taken back.

## The layers

```text
cmd/xcat-tower      the program
internal/front      cli (commands), tui (the screen), report (text and JSON), words (every text), mark (the signs)
internal/engine     look, build, deploy, ready, prune, diagnose, survey (watch), doctor, hook, work, site, demo
internal/machine    xcat, slurm, inside, inuse, disk, logs, store, config, run
internal/core       state, rollout, spare, boot, watch, image, settings, task, queue, cluster, nodes, reason, fact, visible
```

A layer uses only those below it, and a test holds that. `core` decides, and reads nothing: no file, no clock, no
command. So it can be asked about 2,000 nodes and three days in a second.

| Package | What it is |
|:---|:---|
| `core/state` | what to say about a node, from what is known about it |
| `core/rollout` | what happens next to nodes that get an image, are restarted or switched off |
| `core/spare` | which images nobody needs |
| `core/boot` | how far a node came when it started, by the lines of the logs |
| `core/fact` | a value, or why it is not known |
| `machine/xcat` | the only one that calls xCAT's commands and reads its files |
| `machine/slurm` | the only one that calls Slurm's |
| `machine/inside` | runs programs in an image, in namespaces of their own |
| `machine/inuse` | who uses a folder of this machine |
| `machine/store` | the records |
| `engine/look` | puts together what xCAT, the boot files, the images and the nodes say |
| `engine/work` | tasks: a process of their own, that others can follow |

## What is running on a node

The name of an osimage says little: `packimage` makes another image under the same name. So nodes are compared by the
`IMAGEUUID`, which xCAT writes into `/opt/xcat/xcatinfo` at each `packimage`:

- the node says which one it was started from, and the kernel's number of that boot (`boot_id`);
- the image folder says which one is packed now;
- the boot file says which osimage the next start loads, and the kernel beside it whether it is that of the image.

A node is restarted when its `boot_id` is another one, and it runs the image when the `IMAGEUUID` is the one that was
to go out. No clock and no status has a say in that.

## How a rollout is decided

One function decides, `rollout.Next`. It is given the plan, what is written down so far, what is being done, what was
seen and when, and the time. It returns what to do and what to look at again. `engine/deploy` writes that down, does
it, looks again and asks again.

```text
waiting > draining > assigning > leaving > booting > checking > returning > ready
              |          |                    |           |
              |          undoing              |           failed (out of the scheduler)
              |          |                    failed
              returning > skipped
```

- What a node was assigned is changed in `assigning` only. A node that goes back from there goes through `undoing`,
  which gives it what it had and reads that again.
- Before a node goes down it is read anew: no job, still out of the scheduler, assigned what was written down, and in
  the same boot. Right before the command it is read once more.
- Each command that changes something holds a lock that it passes on to its children. A process that takes over waits
  until a `nodeset` that was left behind has ended, and reads the nodes after that.
- `nodeset` writes the kernel over the one that is there. Where that is the same already, it is called with
  `--noupdateinitrd`, and else only while no node loads it.
- `rinstall` is not used: it runs `nodeset` again each time. What it does below that is done here, `rsetboot` and
  `rpower`, or `rnetboot` for the machines that have it.

## The records

They are in `/etc/xcat/xcat-tower` (`xcatconfdir`), for root alone:

| | |
|:---|:---|
| `tasks/t47/plan.json` | what was asked for, by whom, with which command |
| `tasks/t47/events.jsonl` | what was done, one event to a line |
| `tasks/t47/nodes.json`, `files.json` | what each node was assigned and ran before, and the files of the image |
| `tasks/t47/settings.json` | the settings as they were |
| `tasks/t47/output.log` | what the programs said |
| `images/NAME.json` | what is known about an image that was made here |
| `deletions/NAME.json` | how far a deletion came |
| `audit.jsonl` | who did what, and when |

An event is on the disk (`fsync`) before what it says is done. If it cannot be written, nothing is done. Which nodes a
task has is told from its events and written nowhere else, so the two cannot disagree. Records are kept for 400 days, and
longer when something still goes by them: the image that a node ran before, or the proof that an image was made here. Of
an image that has been gone for that long it stays on record that it was made, by whom and from what, and its packages do
not.

## How an image is made

- `mkdef --template` makes an osimage from the recipe with a folder of its own, before anything is written there.
- `genimage` and `packimage` do the work. Both can end with 0 when they have failed, so the files are looked at after
  each. What is in the packed file is listed and compared with the folder: `packimage` of xCAT 2.16 packs a part of an
  image and ends with 0 when `/tmp` is full.
- A copy shares what stays the same with the image that it is made from, where the filesystem can do that (XFS, Btrfs).
- `commit` runs what you give it in namespaces for mounts, processes, the host name and IPC. The root folder of the
  image is its root, and it has a `/dev` with the harmless devices only. Nothing of the management node is mounted there
  but the repositories, to read.
- The initrd is made by `genimage --onlyinitrd` when the kernel has changed.

## How an image is deleted

Only xCAT's `rmimage` deletes files. xcat-tower itself removes the empty folder after it, and its own note.

1. It reads what every node is assigned, starts next and runs, and what tasks need. One that is not known stops it.
2. It looks at the image itself: a definition with a folder that is a real one and no other osimage's, no mount in it,
   no process that works there, also from a container or over NFS.
3. It writes down what somebody was shown: the folder, the `IMAGEUUID`, the files.
4. It reads the first two again, and compares the third with what is there now.
5. It runs `rmimage`, and looks whether the files are gone. Its exit status says nothing.
6. It removes the definition with `rmdef`, then the empty folder.

`rmimage` is called only when its code has one of two SHA-256 sums: xCAT has had two versions of it from 2.14 to 2.20,
and both were read. With a third one nothing is deleted until somebody has read that.

## What it asks of xCAT

The number of commands does not grow with the number of nodes: one `lsdef` for the nodes, one for the osimages, one for
the site table, and `xdsh` with up to 64 nodes at the same time. A list of 2,000 nodes takes xCAT less than a second.

The screen shows what was known last, with its age, and never waits for a command. Nodes that are off are not asked.

## The tests

```sh
make check        # everything that deletes nothing, with the race detector
make throwaway    # everything, on a copy in a container that is gone after
```

- xCAT, Slurm and the nodes are commands that answer as the real ones were recorded to, on every version that was
  tried.
- The rollout is played with a cluster in memory: nodes that hang, BMCs that lie, somebody who changes things by hand,
  and an end of the process at any step. After each step the rules are checked: no node is restarted with a job on it,
  nothing is done that is not written down, no node that somebody keeps out is given back, and so on.
- What deletes, copies over files or ends programs is in files with the build tag `throwaway`. They refuse to run
  outside of the container.
- What reads the output of other programs is given random input as well.

## What it was tried with

On real management nodes, with nodes that boot over the network and BMCs that answer IPMI, all of them virtual machines:

| xCAT | Management node | Images | Slurm | What was done with it |
|:---|:---|:---|:---|:---|
| 2.20.1 | Rocky Linux 9 | Rocky Linux 9.9 | 22.05 | everything, and with 2,000 nodes in the tables |
| 2.20.1 | Rocky Linux 9, with two service nodes | Rocky Linux 9.9 | 22.05 | rollouts and `prune`, also while a service node was down |
| 2.20.1 | Ubuntu 24.04 | Ubuntu 24.04 | none | `build`, `commit` with a package, `diff`, rollouts, `rollback`, `power reboot`, and what `prune` would delete. The commands for Slurm were tried by themselves with 23.11 |
| 2.16.5 | Rocky Linux 8.10 | Rocky Linux 8.10 | 20.11 | everything |
| 2.16.5 | the same, with sshd on another port, host keys that change, Slurm and the power tool elsewhere, and nodes without a BMC | the same | 20.11 | rollouts, by nothing but [settings](settings.md) |
