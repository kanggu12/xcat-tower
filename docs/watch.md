# Watching and hooks

- [Watch](#watch)
- [On a timer](#on-a-timer)
- [Prometheus](#prometheus)
- [Hooks](#hooks)
- [What a hook is given](#what-a-hook-is-given)
- [Finding the cause](#finding-the-cause)
- [What a console says](#what-a-console-says)

## Watch

`xcat-tower watch` looks at the cluster every minute and tells what is new and what is over. Whatever stays as it is, it
tells once.

| It finds | When |
|:---|:---|
| a node that does not answer | it is on, or should be |
| a node that came up different | it has restarted since it was assigned an image, and runs another image. One that runs from its disk is not found: there are clusters where that is meant to be |
| a node that is starting for more than an hour | |
| an assignment that is broken | a restart would not give the node what the tables of xCAT name |
| a node that has waited for its restart for more than a day | |
| a node that Slurm gives no jobs | for a reason of its own, or because a task has left it out. Nodes that somebody keeps out are meant to be |
| a task that has stopped | paused, cut off, or waiting for somebody |
| the folder of the images is almost full | |
| xCAT or Slurm does not answer | |

It is about images and readiness. Temperatures, load and traffic are the work of other tools.

## On a timer

Nothing has to run all the time. `xcat-tower watch --once` looks once, tells the hooks, and ends. The units for it are
in the archive of each release and in [`systemd/`](../systemd):

```sh
install -m 644 systemd/xcat-tower-watch.* /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now xcat-tower-watch.timer
```

Its exit status is 0 when nothing needs a look, 1 when something does, and 4 when it could not find out. The unit takes
1 as well: it is no failure of the unit.

What was told already is kept in the records, so a `watch` in a terminal and the timer do not tell the same twice. A
hook that fails is run again at the next look.

`[watch] after = "2m"` is how long something has to be so before a hook is told. A node that misses one question is
nothing to get up for.

## Prometheus

With a file for the textfile collector of node_exporter, every look writes it:

```toml
[watch]
prometheus = "/var/lib/node_exporter/textfile_collector/xcat_tower.prom"
```

| Metric | What it is |
|:---|:---|
| `xcat_tower_up` | 1 when xCAT answered. Without an answer, only this one, the time and the tasks are there |
| `xcat_tower_read_timestamp_seconds` | when it was looked. An old one means that nobody looks any more |
| `xcat_tower_nodes{state}` | nodes by state: `match`, `reboot-pending`, `different`, `no-answer` and so on |
| `xcat_tower_assigned_nodes{osimage,state}` | nodes by what they are assigned |
| `xcat_tower_needs_look{what,name,state,code}` | 1 for each thing that `watch` shows. A node that has just begun to start is none |
| `xcat_tower_scheduler_nodes_out` | nodes that Slurm gives no jobs |
| `xcat_tower_tasks_waiting` | tasks that somebody has to go on with |
| `xcat_tower_images_free_bytes{folder}` | room where the images are |

Two alerts to begin with:

```yaml
- alert: XCATTowerSilent
  expr: time() - xcat_tower_read_timestamp_seconds > 600 or xcat_tower_up == 0
- alert: XCATNodesNeedALook
  expr: count(xcat_tower_needs_look) > 0
  for: 10m
```

## Hooks

A hook is a command of yours that runs on the management node at a certain time.

```toml
[[hook]]
on = "canary.done"
run = ["/usr/local/sbin/benchmark", "{nodes}"]
timeout = "20m"

[[hook]]
on = "task.stopped"
run = ["/usr/local/sbin/tell-us"]
tasks = ["deploy", "rollback"]
```

| `on` | It runs | When it does not end with 0 |
|:---|:---|:---|
| `build.done` | after an image was made, before it can be used | the image cannot be given to nodes |
| `task.before` | before a task touches anything | the task does not begin |
| `canary.done` | when the first nodes are ready | the others do not follow, and the task stops |
| `node.failed` | for each node that has failed | it is written down |
| `task.done` | when a task has ended | the same |
| `task.stopped` | when a task has stopped and somebody has to go on with it | the same |
| `watch.changed` | when `watch` has something to tell | it is told again at the next look |

| Setting | As it comes | What it is |
|:---|:---|:---|
| `run` | | the command, as a list. `{image}`, `{nodes}` and `{task}` are filled in |
| `timeout` | `"5m"` | how long it may take. It is ended then, and has not passed |
| `must_pass` | `true` for the first three | `false` lets it go on. The others cannot hold anything up |
| `tasks` | every one but `rollback` | the commands it is for: `["deploy", "power on"]`. Going back has no hook unless you name it |

Several for the same time run one after the other, in the order in which they are written.

The order of what is done to a node cannot be changed by a hook, and no check can be left out. What has to be done on
the nodes is a [step](settings.md#steps), and what has to be in an image belongs into its recipe or a `commit`.

## What a hook is given

One JSON object on its standard input:

```json
{"type":"hook","format":1,"id":"t47:212:canary.done:0","on":"canary.done","host":"mn01","task":"t47","kind":"deploy","by":"kim","image":"rocky9.6-x86_64-netboot-compute.20261218-1","nodes":["cn001"]}
```

- `id` is the same when it is run again for the same thing, as after the management node went down in the middle.
- `result` and `code` say how a task has ended and why, and `about` what that is about.
- `watch.changed` has `new` and `gone`, each a list of `{"what","names","state","code","about","since"}`.
- `about` can have a line that a node or a program has said, such as why ssh did not get through or which check did not
  pass. What the check of a [step](settings.md#steps) writes comes that way as well, so nothing that is a secret should be in there.

A message to a chat, with `jq` and `curl`:

```sh
#!/bin/sh
# /usr/local/sbin/tell-us
jq -r '
  def line: "\(.names | join(",")) \(.state // .what) \(.about // "")";
  if .on == "watch.changed" then ((.new // [])[] | "needs a look: " + line), ((.gone // [])[] | "is over: " + line)
  else "\(.task) \(.kind) \(.result // "has stopped") \(.code // "")" end' |
  jq -Rs '{text: .}' | curl -fsS --max-time 20 --json @- "$(cat /etc/site/chat-address)"
```

## Finding the cause

`xcat-tower diagnose cn017` says how far a node came when it started last, and what went wrong there. It reads the logs
of DHCP, TFTP and the web server, what the node told xCAT, its console, and the node itself if it answers. Where a
service node starts it, the logs are read there.

| It came to | What the next step waits for |
|:---|:---|
| nothing | the node asks for an address. Is it on, and does it start from the network? |
| an address was asked for | the DHCP server offers one |
| an address was given | it loads the boot file |
| the boot file | it loads the kernel, then the initrd |
| the initrd | the kernel starts, and asks for the image |
| the image | it is unpacked, and the system starts |
| the system | xCAT's postscripts run |
| the postscripts | xCAT is told that it is done |

A node that answers is asked for services that have failed, and goes through the checks of its profile. Nothing is
changed.

In a rollout the same is done for each node that fails, and `attach` shows what was found.

## What a console says

xcat-tower knows the lines by which PXE, GRUB, the kernel, dracut and systemd say that they cannot go on. What the
firmware of your machines says is yours to add:

```toml
# /etc/xcat-tower/config.toml
[diagnose]
rules = "/etc/xcat-tower/console-rules.toml"
```

```toml
# /etc/xcat-tower/console-rules.toml
[[rule]]
match = "POST Error: (.*)"          # a regular expression
says = "the firmware stops: $1"     # what it means, or nothing for the line itself
```

It needs consoles that are written to files, as goconserver, conserver and confluent do. For another folder there is
`[diagnose] console_dir`.
