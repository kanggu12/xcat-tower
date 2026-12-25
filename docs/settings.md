# Settings

A cluster with standard xCAT needs no settings. They are for what your site does differently.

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

Settings are read from `/etc/xcat-tower/config.toml` and `/etc/xcat-tower/conf.d/*.toml`, and combined: tables that
appear in several files are merged, and lists such as `[[hook]]` are appended. Setting the same value in two files is an
error that names both places.

```sh
xcat-tower config check           # every mistake, with its file and line
xcat-tower config show            # every setting in effect, and where it is set
xcat-tower config show cn001      # the settings that apply to a node
```

- Commands in the settings run as root. A file is therefore refused if anyone other than root can change it or its
  folder.
- xcat-tower never works with half of its settings. If there is a mistake, every command reports it and changes nothing.
- A task keeps the settings that it started with, even if you change them in the meantime.
- Durations are written as `90s`, `20m` or `24h`.
- Commands that run on the management node are lists, `["program", "argument"]`, and are not passed to a shell.
  Commands that run on a node are a line for its shell.
- Do not put passwords into the settings. Every task keeps a copy of them.

## An example

Compute nodes that mount a parallel filesystem and have their own health check, and a message whenever there is a
problem:

```toml
[rollout]
fanout = 40
after_canary = "stop"          # continue with: xcat-tower resume TASK

[profile.compute]
nodes = "compute"              # an xCAT noderange
leave = ["unmount"]            # before a node goes down
steps = ["mount", "healthy"]   # after it has booted, before it gets jobs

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

`[rollout]` sets the pace of a rollout, and when it stops.

| Setting | Default | What it does |
|:---|:---|:---|
| `canary` | `1` | how many canary nodes go first. With several profiles there is at least one of each |
| `after_canary` | `"go"` | `"stop"` waits for `resume` once the canary nodes are ready |
| `fanout` | `25` | how many nodes are worked on at once |
| `server_fanout` | `0` | how many of them boot from one service node at once. `0` means no other limit than `fanout` |
| `stop_after_failures` | `0` | how many failures stop the rollout. `0` means five, or a tenth of the nodes if that is less |
| `boot_timeout` | `"30m"` | how long a node may take to answer after a reboot |
| `post_timeout` | `"15m"` | how long it may take from there until xCAT's postscripts are done. A node that reports their start but not their end has failed |
| `ignore_postscripts` | `false` | with `true`, a node continues even if postscripts have failed or do not end, and its steps decide |

## Scheduler

`[scheduler]` tells xcat-tower where jobs run.

| Setting | Default | What it does |
|:---|:---|:---|
| `kind` | `""` | detects Slurm. `"slurm"` requires it, and `"none"` does not look for it |
| `hosts` | `[]` | the machines on which Slurm's commands run, through ssh, tried in order. Empty means the management node |
| `ssh_options` | `""` | the ssh options for those machines |
| `node_name` | `"{node}"` | the name of a node in Slurm, such as `"{node}-ib"` |
| `drain_wait` | `"24h"` | how long to wait for the jobs on a node |
| `drain_fanout` | `0` | how many nodes are drained at once. `0` means twice the `fanout` |
| `resume` | `true` | with `false`, nodes stay drained when they are ready, and an administrator resumes them |

## Remote

`[remote]` sets how nodes are reached.

| Setting | Default | What it does |
|:---|:---|:---|
| `ssh_options` | `""` | ssh options as for `xdsh -o`, such as `"-p 2222"`. They cannot contain quotes. Root's ssh configuration applies as well |
| `timeout` | `"15s"` | how long a node may take to answer |
| `fanout` | `64` | how many nodes one `xdsh` contacts at once |

## Build

`[build]` sets what happens around the build of an image.

| Setting | Default | What it does |
|:---|:---|:---|
| `name` | `"{date}-{n}"` | what is added to the name of the recipe. `{n}` is the first free number |
| `env` | none | variables for `genimage` and for commands in a `commit`, such as a proxy |
| `before` | `[]` | a command that runs before packages are downloaded, for example to open a tunnel |
| `after` | `[]` | the command that closes it again |

For a management node that gets its packages through a tunnel and a proxy:

```toml
[build]
before = ["/usr/local/sbin/tunnel", "up"]
after = ["/usr/local/sbin/tunnel", "down"]

[build.env]
http_proxy = "http://127.0.0.1:3128"
https_proxy = "http://127.0.0.1:3128"
```

If two builds need the tunnel at the same time, it is opened once and closed after the last of them. If a build was
killed and left it open, the next one closes it and opens it again.

## Prune

| Setting | Default | What it does |
|:---|:---|:---|
| `keep` | `2` | how many of the newest images of each recipe are kept even if no node needs them |

## Protect

Each `[[protect]]` names nodes that must not be changed. No option overrides it.

| Setting | What it does |
|:---|:---|
| `nodes` | a noderange |
| `block` | `["image"]`, or `["image", "power"]` to prevent reboots as well |
| `reason` | the reason that is shown |

Some nodes are protected without any setting: the management node and service nodes from both, and nodes that boot from
disk from getting an image.

## Profiles

A `[profile.NAME]` describes a kind of node. A node belongs to one profile or to none.

| Setting | What it does |
|:---|:---|
| `nodes` | a noderange |
| `steps` | the names of the [steps](#steps) that have to pass before a node gets jobs, in order |
| `leave` | the steps that run before a node is rebooted or powered off |
| `leave_must_pass` | with `true`, a node whose `leave` steps do not pass has failed. Otherwise this is only recorded, and the node is rebooted anyway: a node with a hanging filesystem needs it most |
| `boot` | `"by-hand"`: [somebody switches the node off and on](rollout.md#nodes-without-a-bmc) |
| `when_bmc_silent` | a line that reboots a node from within if its BMC does not answer, such as `"systemctl reboot"` |

`[profile.NAME.power]` replaces `rpower` and `rsetboot` with the commands of another tool:

| Setting | What the command has to do |
|:---|:---|
| `status` | print `NODE: on` or `NODE: off`, one per line, as `rpower stat` does. Anything else counts as unknown |
| `on`, `off`, `reboot` | power the nodes on or off, or reboot them |
| `netboot` | make the next boot come from the network. If it fails, the node is not rebooted. Without this setting, nodes with `mgt=ipmi` or `openbmc` get `rsetboot` before `on` and `reboot` as well |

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

`{nodes}` is replaced with the names of the nodes, separated by commas. Commands that you leave out are done with xCAT.

## Steps

A step is a condition that has to be met before a node can work. Deployments, `power on`, `power reboot`, `recover` and
`ready` all use the same steps.

Every step works the same way. `check` runs first. If it does not pass, the command runs, and then `check` runs again. A
node that already passes is left alone. That a command ends with 0 proves nothing: only the check counts.

| Setting | Default | What it does |
|:---|:---|:---|
| `check` | | a line for the node's shell. 0 means that it passes |
| `run` | | a line for the node's shell that fixes it |
| `script` | | alternatively, a file on the management node that is run on the node |
| `here` | | alternatively, a command on the management node, for what a node cannot do itself. `{nodes}` and `{ssh_options}` are filled in |
| `timeout` | `"5m"` | how long it may take |
| `retry` | `2` | how many more times it is tried |
| `fanout` | that of the rollout | how many nodes do it at once |

Without `run`, `script` or `here`, the check is repeated until it passes or the time is up.

Make sure that a check cannot pass by accident. `systemctl is-active a b` returns 0 if either of them runs, and a line
that compares two numbers passes if both are 0. This check needs both services:

```toml
[step.daemons]
check = "systemctl is-active -q munge && systemctl is-active -q slurmd"
run = "systemctl restart munge slurmd"
```

A node that does not answer has neither passed nor failed, and is checked again.

## Nodes that somebody else restarts

A node that is restarted by hand, by Slurm or by a power cut skips these steps unless it runs them itself. You can turn
the same steps into an xCAT postbootscript:

```sh
xcat-tower profile export compute > /install/postscripts/ready-compute
chmod 755 /install/postscripts/ready-compute
chdef -t osimage -o rocky9.6-x86_64-netboot-compute -p postbootscripts=ready-compute
```

Every image that you build from that osimage then includes it. When a deployment reboots such a node, the two keep out of
each other's way. After a power cut all nodes start at once, so each waits for its own moment within 30 seconds
(`--spread`). Steps with `here` cannot be exported, since a node cannot run them.

Export the script again after you change the steps.

## The rest

| Setting | Default | What it does |
|:---|:---|:---|
| `[state] dir` | | where the records are, for [several management nodes](install.md#several-management-nodes). The default is `xcat-tower` in xCAT's configuration folder |
| `[state] keep_days` | `400` | how long the records of tasks are kept. Those that a rollback or `prune` needs are kept longer |
| `[screen] ascii` | `false` | uses ASCII characters only |
| `[screen] theme` | | `"dark"` or `"light"`, for terminals that do not report their background color |
| `[xcat] nodes_per_call` | `25` | how many nodes one `nodeset` gets |
| `[diagnose] console_dir` | | the folder with the console logs of the nodes, one file each. By default the folders of conserver, goconserver and confluent are searched |
| `[diagnose] rules` | | a file that explains [what lines on a console mean](watch.md#console-messages) |
| `[watch] after` | `"2m"` | how long a problem has to last before a hook is told |
| `[watch] prometheus` | | [the file for node_exporter](watch.md#prometheus) |
| `[[hook]]` | | [commands that run at certain times](watch.md#hooks) |
