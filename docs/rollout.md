# Rollouts

- [What a deployment does](#what-a-deployment-does)
- [Before it starts](#before-it-starts)
- [Canary nodes, then the rest](#canary-nodes-then-the-rest)
- [Jobs](#jobs)
- [When something fails](#when-something-fails)
- [Roll back](#roll-back)
- [Tasks](#tasks)
- [Power](#power)
- [Nodes without a BMC](#nodes-without-a-bmc)
- [Service nodes](#service-nodes)
- [Protected nodes](#protected-nodes)

## What a deployment does

```sh
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261218-1 compute
```

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/rollout-dark.svg">
    <img alt="A rollout, node by node. One node goes through five stages, and each is verified: it is drained until no job is left, is assigned the image, which is checked in xCAT's tables, its boot file and its kernel, boots, is checked for the image's IMAGEUUID and the steps of your site, and returns to Slurm. Below that are fourteen nodes over time. A canary goes first while all others stay on the previous image and take jobs. Once it is ready, a few more start, and then the rest, each as soon as another one is done. Nodes with long jobs take longer and hold up nobody. One node fails and stays out of Slurm. Too many of these would stop the rollout." src="assets/rollout-light.svg">
  </picture>
</p>

Every node goes through these states on its own. As soon as one is done, the next one takes its place:

| State | What happens | What is verified |
|:---|:---|:---|
| `waiting` | nothing yet | |
| `draining` | the node is drained in Slurm and finishes its jobs | no job is left, and it is still drained |
| `assigning` | `nodeset` | xCAT's tables, the boot file, and the kernel that the node will load |
| `leaving` | the [steps](settings.md#steps) that your site has for a node before it goes down | |
| `booting` | the BMC is told to boot it from the network | the node reports a new boot |
| `checking` | the node is asked what it runs, then the steps of its profile are run | the `IMAGEUUID` of the image, that xCAT's postscripts ended well, every step |
| `returning` | the node is resumed in Slurm | Slurm accepts it, and `slurmd` runs on it |
| `ready` | | |

A node that comes back with the old image, from its disk or without its filesystems does not count as a success. It
stays out of Slurm and is shown as failed, with the step and its last output. The same applies if one of xCAT's
postscripts failed, unless you set [`ignore_postscripts`](settings.md#rollout).

Nodes that already run the image are skipped, so you can deploy the current image to a whole group to fix only the
nodes that have drifted. `--again` reboots them as well.

If nodes should get an image at their next reboot, whoever triggers it, and keep working until then, use
`xcat-tower assign IMAGE NODES`.

## Before it starts

Every command that changes nodes shows its plan first. In a terminal it then asks whether to continue. `--dry-run` only
shows the plan:

```text
deploy  rocky9.6-x86_64-netboot-gpu.20261222-1
  Nodes      20   gpu01-gpu20
  Running    20   rocky9.6-x86_64-netboot-gpu.20261201-1
  With jobs  16   will wait up to 24 h for them
  Download   31G  1.5G each
  Canary     1    then up to 25 at once. Stops after 2 failures

Commands, run in batches
  scontrol update NodeName=gpu[01-20] State=DRAIN Reason="xcat-tower tN: deploy"
  nodeset gpu01-gpu20 osimage=rocky9.6-x86_64-netboot-gpu.20261222-1
  rsetboot gpu01-gpu20 net
  rpower gpu01-gpu20 boot
  scontrol update NodeName=gpu[01-20] State=RESUME
```

Nodes that are skipped are listed with the reason. In a script, `--yes` continues without asking.

## Canary nodes, then the rest

One node of each profile goes first, as a canary. Once it is ready, five more follow, then ten, and so on up to
`--fanout` nodes at once (25 by default). Each node that finishes makes room for the next, so a single slow node holds
up nobody.

| | |
|:---|:---|
| `--canary 3` | three canary nodes |
| `--canary-nodes cn001,cn040` | these nodes are the canary |
| `--after-canary stop` | stops once the canary nodes are ready. Use them for a few days, then continue with `xcat-tower resume t47` |
| `--fanout 50` | how many nodes are worked on at once |

If too many nodes fail (five, or a tenth of them if that is less), no new nodes are started, and the ones in progress
are finished. Nodes that did not answer before the deployment started come last and do not count as failures.

A `canary.done` [hook](watch.md#hooks) can run a benchmark on the canary nodes and stop the rest.

## Jobs

- Nodes are drained in Slurm, so they get no new jobs. Running jobs may take up to a day
  ([`drain_wait`](settings.md#scheduler)). If they take longer, the node is returned to Slurm unchanged.
- Nodes that Slurm has set down, or that an earlier task left out, are included, since a reboot may be just what they
  need. If one of them is returned without a reboot, for example after `pause` or `abort`, it gets its previous state and
  reason back.
- Right before a reboot, Slurm is asked once more. If the node has a job again, or somebody has resumed it, it is not
  rebooted.
- `--now 16` cancels running jobs instead of waiting for them. The number has to match the number of nodes that have
  jobs, so that a cluster that has filled up since you looked does not lose them by surprise. If it does not match,
  nothing happens.
- **Nodes that an administrator has drained stay drained.** They get the image and keep their reason.
- Without Slurm, nodes are rebooted in the same way, without waiting for anything. If nodes run `slurmd` but Slurm
  cannot be reached, nothing starts, since there may well be jobs.
- Nodes that Slurm does not have are skipped unless you add `--include-unscheduled`.
- An empty noderange is refused, so a script with an unset variable never reaches every node.

## When something fails

| What happens | What xcat-tower does |
|:---|:---|
| `nodeset` fails for a node | the node gets its previous assignment back and keeps working |
| the BMC does not answer | this is found before the node is touched. The node is only assigned the image, or rebooted from within if [that is set](settings.md#profiles) |
| a node does not come back | it has failed after 30 minutes, and stays out of Slurm |
| a node comes back with another image | it has failed. Both images are shown |
| a step does not pass | the node has failed. The last output of the step is shown |
| the canary nodes fail | no other node is touched, and the task stops |
| too many nodes fail | no new nodes are started, the ones in progress are finished, and the task stops |
| xCAT or Slurm does not answer | nothing is guessed. After half an hour the task stops |
| the management node goes down | everything done so far is on disk. `resume` checks every node again and continues |

`xcat-tower diagnose NODES` shows how far a node got. See [Finding the cause](watch.md#finding-the-cause).

`xcat-tower retry t47` starts a new task for the nodes that did not get through.

## Roll back

```sh
xcat-tower rollback t47
```

Each node returns to what it ran before that task, in the same way as in a deployment, but without canary nodes unless
you ask for them with `--canary`. A task that is still running is aborted first. Nodes that have been assigned something
else since then are skipped.

What a node ran before is recorded when a task starts, and [`prune`](images.md#delete-images-that-no-node-needs) keeps
that image.

## Tasks

Everything that takes a while is a task with a number. It keeps running when you close the terminal or lose the
connection, and `Ctrl-C` only stops following it.

| | |
|:---|:---|
| `xcat-tower tasks` | running and past tasks |
| `xcat-tower attach t47` | follow a task, or see how it went. `--output` includes everything that its programs wrote |
| `xcat-tower pause t47` | start no new nodes, and pause once the nodes in progress are done. No node is left drained for nothing |
| `xcat-tower resume t47` | continue after a pause, after failures, or after an interruption |
| `xcat-tower abort t47` | give nodes that have not been rebooted their previous assignment back. The others are finished |
| `xcat-tower retry t47` | a new task for the nodes that failed |
| `xcat-tower rollback t47` | a new task that returns all nodes to what they ran before |
| `xcat-tower locks` | the nodes that tasks have locked |

Two tasks never work on the same node. The second one ends with exit status 5 and tells you which task has the node, or
waits for it with `--lock-wait 10m`. When it is its turn, it checks the nodes again and shows what has changed in the
plan: the first task may have given them the same image, and `--now` has to match the jobs that are running by then.

If the canary nodes have failed, `resume` tries another canary first. `resume --skip-canary` continues with all the
others.

## Power

```sh
xcat-tower power reboot cn001-cn010     # into what they are assigned
xcat-tower power off rack3              # once their jobs have finished
xcat-tower power on rack3
xcat-tower recover                      # after an unexpected reboot
```

- **reboot** goes through the same states as a deployment, except for `assigning`.
- **off** shuts nodes down from within, and uses their BMC if that does not work. They stay drained in Slurm. In a
  terminal you type how many nodes there are. In a script, `--expect 40` gives that number.
- **on** gets the nodes ready and returns them to Slurm, even if somebody else has switched them on in the meantime.
- **recover** is for nodes that a power cut or a crash has rebooted, and that Slurm has therefore set down. It runs their
  steps and returns them to Slurm. Nodes that an administrator has drained stay drained. So do nodes that came up with
  something other than their image: use `retry` or `power reboot` for those.
- `xcat-tower ready NODES` runs the steps on nodes without changing anything in Slurm.

On a node that has just booted, `recover` and `ready` first wait for xCAT's postscripts, for up to
[`post_timeout`](settings.md#rollout) after the boot. Unlike a deployment, they do not hold back a node whose postscripts
have failed or have not ended by then. There, the steps of its profile decide.

## Nodes without a BMC

Some nodes have no BMC that xCAT can use. With [`boot = "by-hand"`](settings.md#profiles) in their profile, a deployment
only assigns them the image. They keep working and are shown as `held`, and the task waits without a running process.
Whenever somebody switches such a node off and on, perhaps days later, it boots the new image.
`xcat-tower resume t47` then checks the nodes and returns them to Slurm.

## Service nodes

If nodes boot from service nodes, the image has to be there first:

- An image that a service node does not have, or has in another version, is copied to it before any of its nodes is
  drained.
- Boot files and kernels are checked where the node will load them.
- A service node that is down holds up only the nodes behind it.
- [`rollout.server_fanout`](settings.md#rollout) limits how many nodes boot from one service node at once.

`prune` deletes the files of an image on the service nodes as well.

## Protected nodes

The management node, service nodes and nodes that boot from disk never get an image, whatever noderange they are in.
You can protect more nodes, with a reason that is shown to whoever tries:

```toml
[[protect]]
nodes = "login,storage"
block = ["image", "power"]
reason = "ask the storage team"
```

No option overrides this.
