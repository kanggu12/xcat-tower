# Rollouts

- [What a deployment does](#what-a-deployment-does)
- [Before it begins](#before-it-begins)
- [The first nodes, and the others](#the-first-nodes-and-the-others)
- [Jobs](#jobs)
- [When something fails](#when-something-fails)
- [Take it back](#take-it-back)
- [Tasks](#tasks)
- [Power](#power)
- [Nodes that somebody has to switch on](#nodes-that-somebody-has-to-switch-on)
- [Service nodes](#service-nodes)
- [Nodes that nobody may change](#nodes-that-nobody-may-change)

## What a deployment does

```sh
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261218-1 compute
```

Each node goes through these by itself, and the next one takes its place as soon as it is done:

| State | What is done | What it is checked against |
|:---|:---|:---|
| `waiting` | nothing yet | |
| `draining` | it is taken out of Slurm, and its jobs come to their end | no job is left, and it is still out |
| `assigning` | `nodeset` | the tables of xCAT, the boot file, and the kernel that the node will load |
| `leaving` | the [steps](settings.md#steps) that your site has for a node before it goes down | |
| `booting` | the BMC is told to start it from the network | the node says that it is in another boot |
| `checking` | it is asked what it runs, then the steps of its profile | the `IMAGEUUID` of the image, that xCAT's postscripts have ended well, each step |
| `returning` | it is given back to Slurm | Slurm takes it, and `slurmd` runs on it |
| `ready` | | |

A node that comes back with the old image, from its disk, or without its filesystem is no success: it stays out of Slurm
and is shown as failed, with the step and the last words of it. The same holds for one on which a postscript of xCAT's
has failed, unless you set [`ignore_postscripts`](settings.md#rollout).

Nodes that run the image already are left alone, so giving a whole group its image again changes only those that have
strayed. `--again` restarts them, too.

To have nodes take an image when they restart next, whoever does that, and leave them at work until then:
`xcat-tower assign IMAGE NODES`.

## Before it begins

Whatever changes nodes shows first what it will do. In a terminal it asks then, and `--dry-run` stops there:

```text
deploy  rocky9.6-x86_64-netboot-gpu.20261222-1
  Nodes      20   gpu01-gpu20
  Running    20   rocky9.6-x86_64-netboot-gpu.20261201-1
  With jobs  16   those are waited for, up to 24 h
  To load    31G  1.5G each
  First      1    then up to 4 at a time. Stops at 2 failures

It would run, for some nodes at a time
  scontrol update NodeName=gpu[01-20] State=DRAIN Reason="xcat-tower tN: deploy"
  nodeset gpu01-gpu20 osimage=rocky9.6-x86_64-netboot-gpu.20261222-1
  rsetboot gpu01-gpu20 net
  rpower gpu01-gpu20 boot
  scontrol update NodeName=gpu[01-20] State=RESUME
```

Nodes that it leaves out are listed with the reason. In a script, `--yes` goes ahead without asking.

## The first nodes, and the others

One node of each profile goes first. When it is ready, five others follow, then ten, and so on up to `--fanout` at the
same time (25). A node that is done makes room for the next, so one slow node holds up nobody.

| | |
|:---|:---|
| `--canary 3` | three go first |
| `--canary-nodes cn001,cn040` | these go first |
| `--after-canary stop` | it stops when the first ones are ready. Work with them for a few days, then `xcat-tower resume t47` has the others follow |
| `--fanout 50` | how many are on their way at the same time |

It takes no more nodes when too many have failed: five, or a tenth of them, whichever is less. The ones on their way are
seen to the end. Nodes that did not answer before it began come last, and do not count.

`canary.done` [hooks](watch.md#hooks) can run a benchmark on the first nodes and stop the rest.

## Jobs

- A node is taken out of Slurm and gets no new jobs. Those on it are waited for, a day at the most
  ([`drain_wait`](settings.md#scheduler)). When they last longer, the node goes back to Slurm as it was.
- A node that Slurm had down, or that an earlier task has left out, is taken as well: a restart is what it may need. If
  it goes back without one, after `pause` or `abort` for example, it is out again for the reason that it had.
- Right before a node is restarted, Slurm is asked once more. If there is a job on it, or somebody has given it back,
  it is not restarted.
- `--now 16` ends the jobs in place of waiting for them. It has to be the number of nodes that have some, so that a
  cluster that has filled up since you looked is no surprise. If it is not that number, nothing is done.
- **A node that somebody has taken out of Slurm stays out.** It gets the image, its reason stays as it is, and it is not
  given back.
- Without Slurm, nodes are restarted in the same way, and nothing is waited for. If nodes run `slurmd` and Slurm cannot
  be asked, it does not begin: that is no cluster without jobs.
- Nodes that Slurm does not have are left out unless you say `--include-unscheduled`.

## When something fails

| What happens | What it does |
|:---|:---|
| `nodeset` fails for a node | the node is given what it was assigned before, and works on |
| the BMC does not answer | the node is found out before it is touched. It is only assigned the image, or restarted from within where [that is set](settings.md#profiles) |
| a node does not come back | failed after 30 minutes, and out of Slurm |
| it comes back with another image | failed, with both |
| a step does not pass | failed, with what the step said last |
| the first nodes fail | no other node is touched, and the task stops |
| too many fail | it takes no more nodes, sees to those on their way, and stops |
| xCAT or Slurm does not answer | nothing is guessed. After half an hour the task stops |
| the management node goes down | what was done is on the disk. `resume` looks at every node anew and goes on |

`xcat-tower diagnose NODES` finds out how far a node came: [Finding the cause](watch.md#finding-the-cause).

`xcat-tower retry t47` does it again, as a new task, for the nodes that have not come through.

## Take it back

```sh
xcat-tower rollback t47
```

Each node gets back what it ran before that task, in the same way as in a deployment, but no node goes first unless you
say `--canary`. A task that still goes on is aborted first. Nodes that somebody has given something else since are left alone.

What a node ran before is written down when the task begins, and [`prune`](images.md#delete-those-that-nobody-needs)
keeps that image.

## Tasks

Whatever takes a while is a task with a number. It goes on when you close the terminal or lose the connection, and
`Ctrl-C` ends only the looking.

| | |
|:---|:---|
| `xcat-tower tasks` | what is being done, and what was done last |
| `xcat-tower attach t47` | follow it, or see how it went. `--output` has everything that its programs said |
| `xcat-tower pause t47` | it takes no more nodes, and stops when those on their way are done. No node is left empty |
| `xcat-tower resume t47` | it goes on, after a pause, after failures, or when it was cut off |
| `xcat-tower abort t47` | nodes that are not restarted yet get back what they had. Those that are go to the end |
| `xcat-tower retry t47` | a new task for what has failed |
| `xcat-tower rollback t47` | a new task that takes it back |
| `xcat-tower locks` | the nodes that tasks have for themselves |

Two tasks never have the same node. The second one ends with exit status 5 and says who has it, or waits with
`--lock-wait 10m`. When it is its turn, it looks at the nodes once more: the first task can have given them the same image,
and `--now` has to be right for the jobs that there are by then. What has changed in the plan is shown.

If the first nodes have failed, `resume` tries another one first. `resume --skip-canary` has all the others follow.

## Power

```sh
xcat-tower power reboot cn001-cn010     # into what they are assigned
xcat-tower power off rack3              # when their jobs have ended
xcat-tower power on rack3
xcat-tower recover                      # nodes that have restarted by themselves
```

- **reboot** goes through the same states as a deployment, without `assigning`.
- **off** switches nodes off from within, and with their BMC if that does not do it. They stay out of Slurm. In a
  terminal you type how many there are, and `--expect 40` is that number in a script.
- **on** makes them ready again and gives them back to Slurm, also when somebody else has switched them on meanwhile.
- **recover** is for nodes that a power cut or a crash has restarted. Slurm has them down with a reason of its own. It
  takes them through the steps and gives them back. Nodes that somebody keeps out stay out, and so do those that a task
  has left out and that run something else than their image: `retry` or `power reboot` is for them.
- `xcat-tower ready NODES` takes nodes through their steps and tells Slurm nothing.

## Nodes that somebody has to switch on

Some nodes have no BMC that xCAT knows. With [`boot = "by-hand"`](settings.md#profiles) in their profile a deployment
only assigns them the image. They stay at work, are shown as `held`, and the task ends its process and waits. Whoever
switches them on, days later perhaps, starts the new image. `xcat-tower resume t47` then checks them and gives them back
to Slurm.

## Service nodes

Where service nodes start the nodes, the image has to be there first:

- an image that a service node does not have, or has in another form, is copied to it before any of its nodes is taken
  out of Slurm;
- boot files and kernels are read where the node will load them;
- a service node that is down holds up only the nodes behind it;
- [`rollout.server_fanout`](settings.md#rollout) is how many nodes start from one of them at the same time.

`prune` deletes the files of an image on the service nodes, too.

## Nodes that nobody may change

The management node, service nodes and nodes that boot from their disk are never given an image, whatever noderange
they are in. Your site can add its own, with the reason that people are shown:

```toml
[[protect]]
nodes = "login,storage"
block = ["image", "power"]
reason = "ask the storage team"
```

There is no option that lifts it.
