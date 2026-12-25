# Settings

A cluster with standard xCAT needs none. They are for what your site does in another way.

- [The files](#the-files)
- [An example](#an-example)
- [Rollout](#rollout)
- [Scheduler](#scheduler)
- [Remote](#remote)
- [Build](#build)
- [Prune](#prune)
- [Protect](#protect)
- [Profiles](#profiles)
- [Steps](#steps)
- [Nodes that somebody else restarts](#nodes-that-somebody-else-restarts)
- [The rest](#the-rest)

## The files

`/etc/xcat-tower/config.toml`, and `/etc/xcat-tower/conf.d/*.toml` beside it. Every file is read by itself, and all of
them together are the settings: tables that are in several files are put together, and lists such as `[[hook]]` get
longer. The same value in two files is a mistake, and both places are named.

```sh
xcat-tower config check           # every mistake, with its file and line
xcat-tower config show            # every setting that holds, and where it is written
xcat-tower config show cn001      # those that hold for a node
```

- The commands in them run as root. So a file is not read when somebody other than root can change it, or the folder
  that it is in.
- Nothing works with half of the settings. After a mistake every command ends with it, and changes nothing.
- A task goes by the settings that it began with, also when you change them meanwhile.
- Lengths of time are written `90s`, `20m` or `24h`.
- Commands that run on the management node are lists, `["program", "argument"]`, and no shell reads them. Those that
  run on a node are a line for its shell.
- Do not write passwords into them. Every task keeps a copy.

## An example

Compute nodes that mount a parallel filesystem and have a health check of their own, and a message when something needs
a look:

```toml
[rollout]
fanout = 40
after_canary = "stop"          # the others follow with: xcat-tower resume TASK

[profile.compute]
nodes = "compute"              # a noderange, as in every command of xCAT
leave = ["unmount"]            # before a node goes down
steps = ["mount", "healthy"]   # after it has started, before it gets jobs

[step.mount]
check = "mountpoint -q /scratch"
run = "systemctl restart scratch.mount"
timeout = "5m"
fanout = 20

[step.healthy]
check = "/usr/sbin/nhc"

[step.unmount]
check = "! mountpoint -q /scratch"
run = "umount /scratch"
timeout = "2m"

[[hook]]
on = "watch.changed"
run = ["/usr/local/sbin/tell-us"]
```

## Rollout

`[rollout]` is how fast nodes are changed, and when that stops.

| Setting | As it comes | What it is |
|:---|:---|:---|
| `canary` | `1` | how many nodes go first. With several profiles it is one of each at least |
| `after_canary` | `"go"` | `"stop"` waits for `resume` when the first ones are ready |
| `fanout` | `25` | how many nodes are on their way at the same time |
| `server_fanout` | `0` | how many of those start from one service node. `0` is as many as `fanout` |
| `stop_after_failures` | `0` | how many failures end it. `0` is five, or a tenth of the nodes, whichever is less |
| `boot_timeout` | `"30m"` | how long a node may take until it answers after a restart |
| `post_timeout` | `"15m"` | how long it may take from there until xCAT's postscripts are done. When a node says that they have begun, and not that they have ended, it has failed |
| `ignore_postscripts` | `false` | `true` has a node go on although postscripts have failed or do not end. Its steps decide then |

## Scheduler

`[scheduler]` is where the jobs are.

| Setting | As it comes | What it is |
|:---|:---|:---|
| `kind` | `""` | looks for Slurm. `"slurm"` has to find it, and `"none"` does not look |
| `hosts` | `[]` | the machines on which its commands are run, through ssh, tried in turn. None is the management node |
| `ssh_options` | `""` | the options of ssh for those |
| `node_name` | `"{node}"` | what a node is called there: `"{node}-ib"` |
| `drain_wait` | `"24h"` | how long the jobs on a node are waited for |
| `drain_fanout` | `0` | how many nodes are kept from getting new jobs at the same time. `0` is twice the `fanout` |
| `resume` | `true` | `false` leaves nodes out when they are ready, for somebody to give them back |

## Remote

`[remote]` is how the nodes are reached.

| Setting | As it comes | What it is |
|:---|:---|:---|
| `ssh_options` | `""` | options for ssh, as `xdsh -o` takes them: `"-p 2222"`. They cannot have quotes. The configuration of root's ssh holds as well |
| `timeout` | `"15s"` | how long a node may take to answer a question |
| `fanout` | `64` | how many nodes one `xdsh` asks at the same time |

## Build

`[build]` is what surrounds the making of an image.

| Setting | As it comes | What it is |
|:---|:---|:---|
| `name` | `"{date}-{n}"` | what a build has after the name of its recipe. `{n}` is the first number that is free |
| `env` | none | variables for `genimage` and for what runs in a `commit`, such as a proxy |
| `before` | `[]` | a command that is run before packages are fetched, such as one that opens a tunnel |
| `after` | `[]` | the command that closes it again |

A management node that gets its packages through a tunnel and a proxy has:

```toml
[build]
before = ["/usr/local/sbin/tunnel", "up"]
after = ["/usr/local/sbin/tunnel", "down"]

[build.env]
http_proxy = "http://127.0.0.1:3128"
https_proxy = "http://127.0.0.1:3128"
```

When two builds need the tunnel at the same time, it is opened once, and closed after the last of them. If a build was
killed and left it open, the next one closes and opens it.

## Prune

| Setting | As it comes | What it is |
|:---|:---|:---|
| `keep` | `2` | how many of the last images of each recipe stay, though no node needs them |

## Protect

Each `[[protect]]` is about nodes that are not to be changed. No option lifts it.

| Setting | What it is |
|:---|:---|
| `nodes` | a noderange |
| `block` | `["image"]`, or `["image", "power"]` to keep them from being restarted as well |
| `reason` | what people are shown |

The management node and service nodes are protected from both, and nodes that boot from their disk from an image,
without a word in the settings.

## Profiles

A `[profile.NAME]` is a kind of node. A node can be in one of them, or in none.

| Setting | What it is |
|:---|:---|
| `nodes` | a noderange |
| `steps` | the names of [steps](#steps) that have to pass before a node works, in their order |
| `leave` | those before it is restarted or switched off |
| `leave_must_pass` | `true` fails a node whose `leave` did not pass. Otherwise that is written down, and it is restarted all the same: a node with a filesystem that hangs needs it most |
| `boot` | `"by-hand"`: [somebody switches it on](rollout.md#nodes-that-somebody-has-to-switch-on) |
| `when_bmc_silent` | a line that restarts a node from within when its BMC does not answer: `"systemctl reboot"` |

`[profile.NAME.power]` has the commands of another tool in place of `rpower` and `rsetboot`:

| Setting | What it has to do |
|:---|:---|
| `status` | write `NODE: on` or `NODE: off`, one to a line, as `rpower stat` does. Anything else is not known |
| `on`, `off`, `reboot` | that |
| `netboot` | have the next start come from the network. Where it fails, the node is not restarted. Without it, nodes with `mgt=ipmi` or `openbmc` get `rsetboot` before `on` and `reboot`, too |

```toml
[profile.old-rack]
nodes = "rack7"

[profile.old-rack.power]
status = ["/opt/site/bin/power", "status", "{nodes}"]
on = ["/opt/site/bin/power", "on", "{nodes}"]
off = ["/opt/site/bin/power", "off", "{nodes}"]
reboot = ["/opt/site/bin/power", "cycle", "{nodes}"]
netboot = ["/opt/site/bin/power", "pxe", "{nodes}"]
```

`{nodes}` is where the names go, with commas between them. Those that you leave out are done with xCAT's.

## Steps

A step is something that has to be so before a node can work. Deployments, `power on`, `power reboot`, `recover` and
`ready` go through the same ones.

It is always the same: `check` is asked, and if the answer is no, the command is run and `check` is asked again. A
node that passes already is left alone. A command that ends with 0 is no proof.

| Setting | As it comes | What it is |
|:---|:---|:---|
| `check` | | a line for the shell of the node. 0 is yes |
| `run` | | a line for the shell of the node, when it is not so |
| `script` | | or a file on the management node that the node runs |
| `here` | | or a command on the management node, for something the node cannot do. `{nodes}` and `{ssh_options}` are filled in |
| `timeout` | `"5m"` | how long it may take |
| `retry` | `2` | how often it is tried again |
| `fanout` | that of the rollout | how many nodes do it at the same time |

With none of `run`, `script` and `here`, the check is asked until it passes or the time is up.

Write a check that cannot pass by mistake. `systemctl is-active a b` is 0 when one of the two runs, and a line that
compares two numbers passes when both are 0. This one needs every one of them:

```toml
[step.daemons]
check = "systemctl is-active -q munge && systemctl is-active -q slurmd"
run = "systemctl restart munge slurmd"
```

A node that does not answer has neither passed nor failed, and is asked again.

## Nodes that somebody else restarts

A node that is restarted by hand, by Slurm or by a power cut goes through no steps, unless it does that itself. The
same steps can be a postbootscript of xCAT:

```sh
xcat-tower profile export compute > /install/postscripts/ready-compute
chmod 755 /install/postscripts/ready-compute
chdef -t osimage -o rocky9.6-x86_64-netboot-compute -p postbootscripts=ready-compute
```

Images that you build from that osimage have it from then on. When a deployment restarts such a node, both keep out of
each other's way. After a power cut every node starts at once, so each waits for a moment that is its own, within 30
seconds (`--spread`). A step with `here` cannot be exported, since a node cannot do it.

After a change to the steps, export them again.

## The rest

| Setting | As it comes | What it is |
|:---|:---|:---|
| `[state] dir` | | where the records are, for [several management nodes](install.md#several-management-nodes). It is `xcat-tower` in xCAT's configuration folder otherwise |
| `[state] keep_days` | `400` | how long the records of tasks are kept. Those that a rollback or `prune` needs stay |
| `[screen] ascii` | `false` | signs that every terminal can draw |
| `[screen] theme` | | `"dark"` or `"light"`, for a terminal that does not say which it is. The others are asked |
| `[xcat] nodes_per_call` | `25` | how many nodes one `nodeset` is given |
| `[diagnose] console_dir` | | where the consoles of the nodes are written, one file for each. The folders of conserver, goconserver and confluent are looked in otherwise |
| `[diagnose] rules` | | a file with [what lines on a console mean](watch.md#what-a-console-says) |
| `[watch] after` | `"2m"` | how long something has to be so before a hook is told |
| `[watch] prometheus` | | [the file for node_exporter](watch.md#prometheus) |
| `[[hook]]` | | [commands that run at certain times](watch.md#hooks) |
