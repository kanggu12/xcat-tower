# Watching and hooks

- [Watch](#watch)
- [On a timer](#on-a-timer)
- [Prometheus](#prometheus)
- [Hooks](#hooks)
- [What a hook receives](#what-a-hook-receives)
- [Finding the cause](#finding-the-cause)
- [Console messages](#console-messages)

## Watch

`xcat-tower watch` checks the cluster every minute and reports problems when they begin and when they are over. A problem
that stays the same is reported once.

| It reports | Details |
|:---|:---|
| a node that does not answer | if it is on, or should be |
| a node that runs the wrong image | it has rebooted since it was assigned an image, but runs another one. Nodes that run from disk are not reported, since some clusters do that on purpose |
| a node that has been booting for more than an hour | |
| a boot mismatch | a reboot would not start what xCAT's tables name |
| a node whose reboot has been pending for more than a day | |
| a node that is unavailable in Slurm | because of Slurm itself, or because a task has left it out. Nodes that an administrator has drained are not reported |
| a task that has stopped | it is paused, was interrupted, or waits for somebody |
| the folder of the images is almost full | |
| xCAT or Slurm does not answer | |

Watching is limited to images and readiness. Temperatures, load and traffic are a matter for other tools.

## On a timer

Nothing has to run permanently. `xcat-tower watch --once` looks once, runs the hooks, and exits. systemd units for this are
in the archive of each release and in [`systemd/`](../systemd):

```sh
install -m 644 systemd/xcat-tower-watch.* /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now xcat-tower-watch.timer
```

The exit status is 0 if there are no problems, 1 if there are some, and 4 if that could not be determined. The unit
accepts 1 as well, since a problem on the cluster is not a failure of the unit.

What has been reported is recorded, so a `watch` in a terminal and the timer do not report the same thing twice. A hook
that fails runs again at the next look.

`[watch] after = "2m"` sets how long a problem has to last before a hook is told, so a single missed answer wakes nobody.

## Prometheus

Name a file for the textfile collector of node_exporter, and every look updates it:

```toml
[watch]
prometheus = "/var/lib/node_exporter/textfile_collector/xcat_tower.prom"
```

| Metric | What it is |
|:---|:---|
| `xcat_tower_up` | 1 if xCAT answered. If not, only this metric, the time and the tasks are written |
| `xcat_tower_read_timestamp_seconds` | when the last look took place. An old time means that nothing is watching any more |
| `xcat_tower_nodes{state}` | nodes by state: `match`, `reboot-pending`, `different`, `no-answer` and so on |
| `xcat_tower_assigned_nodes{osimage,state}` | nodes by assigned image |
| `xcat_tower_needs_look{what,name,state,code}` | 1 for each problem that `watch` shows. A node that has just started booting is not one |
| `xcat_tower_scheduler_nodes_out` | nodes that are unavailable in Slurm |
| `xcat_tower_tasks_waiting` | tasks that wait for somebody |
| `xcat_tower_images_free_bytes{folder}` | free space in the folder of the images |

Two alerts to start with:

```yaml
- alert: XCATTowerSilent
  expr: time() - xcat_tower_read_timestamp_seconds > 600 or xcat_tower_up == 0
- alert: XCATNodesNeedALook
  expr: count(xcat_tower_needs_look) > 0
  for: 10m
```

## Hooks

A hook is a command of yours that runs on the management node at a certain point.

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

| `on` | When it runs | If it does not end with 0 |
|:---|:---|:---|
| `build.done` | after an image was built, before it can be used | the image cannot be deployed |
| `task.before` | before a task touches anything | the task does not start |
| `canary.done` | when the canary nodes are ready | the rollout stops there |
| `node.failed` | for each node that has failed | this is recorded |
| `task.done` | when a task has ended | this is recorded |
| `task.stopped` | when a task has stopped and somebody has to continue it | this is recorded |
| `watch.changed` | when `watch` has something to report | it runs again at the next look |

| Setting | Default | What it does |
|:---|:---|:---|
| `run` | | the command, as a list. `{image}`, `{nodes}` and `{task}` are filled in |
| `timeout` | `"5m"` | how long it may take. After that it is ended and counts as failed |
| `must_pass` | `true` for the first three | with `false`, a failure does not stop anything. The other hooks never do |
| `tasks` | all except `rollback` | the commands that the hook applies to, such as `["deploy", "power on"]`. A rollback runs no hook unless you name it |

Several hooks for the same point run one after the other, in the order in which they are written.

A hook cannot change the order in which a node is worked on, and cannot skip a check. What has to be done on the nodes
is a [step](settings.md#steps), and what has to be in an image belongs in its recipe or in a `commit`.

## What a hook receives

One JSON object on standard input:

```json
{"type":"hook","format":1,"id":"t47:212:canary.done:0","on":"canary.done","host":"mn01","task":"t47","kind":"deploy","by":"kim","image":"rocky9.6-x86_64-netboot-compute.20261218-1","nodes":["cn001"]}
```

- `id` stays the same if the hook runs again for the same event, for example after the management node went down.
- `result` and `code` say how a task has ended and why, and `about` names what that refers to.
- `watch.changed` has `new` and `gone`, each a list of `{"what","names","state","code","about","since"}`.
- `about` can contain a line that a node or a program has written, such as why ssh failed or which check did not pass. The
  output of a [step](settings.md#steps)'s check ends up here too, so it should not contain secrets.

To post a message to a chat with `jq` and `curl`:

```sh
#!/bin/sh
# /usr/local/sbin/tell-us
jq -r '
  def line: "\(.names | join(",")) \(.state // .what) \(.about // "")";
  if .on == "watch.changed" then ((.new // [])[] | "problem: " + line), ((.gone // [])[] | "resolved: " + line)
  else "\(.task) \(.kind) \(.result // "has stopped") \(.code // "")" end' |
  jq -Rs '{text: .}' | curl -fsS --max-time 20 --json @- "$(cat /etc/site/chat-address)"
```

## Finding the cause

`xcat-tower diagnose cn017` shows how far a node got when it last booted, and what went wrong there. It reads the logs of
DHCP, TFTP and the web server, what the node reported to xCAT, its console, and the node itself if it answers. If a
service node boots it, the logs are read there.

| How far it got | What comes next |
|:---|:---|
| nothing in the logs | the node asks for an address. Is it on, and does it boot from the network? |
| `DHCP request` | the DHCP server offers an address |
| `address` | the node loads its boot loader |
| `boot loader`, `boot file` | it loads the kernel, then the initrd |
| `kernel`, `initrd` | the kernel starts the initrd |
| `initrd running` | it downloads the image |
| `root image` | the image is unpacked |
| `initrd done` | the system starts and runs xCAT's postscripts |
| `postscripts` | the node reports to xCAT that it is done |

A node that answers is also asked for failed services, and the checks of its profile are run. Nothing is changed.

In a rollout, this happens for every node that fails, and `attach` shows the result.

## Console messages

xcat-tower recognizes the lines with which PXE, GRUB, the kernel, dracut and systemd report that they cannot continue.
You can add those of your machines' firmware:

```toml
# /etc/xcat-tower/config.toml
[diagnose]
rules = "/etc/xcat-tower/console-rules.toml"
```

```toml
# /etc/xcat-tower/console-rules.toml
[[rule]]
match = "POST Error: (.*)"          # a regular expression
says = "the firmware stops: $1"     # what it means. Leave it out to show the line itself
```

This needs consoles that are logged to files, as goconserver, conserver and confluent do. For another folder, set
`[diagnose] console_dir`.
