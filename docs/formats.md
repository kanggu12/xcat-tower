# Output for programs

Every command takes `--json`. It prints one JSON object per line, and the last line is the result.

- [The result](#the-result)
- [Nodes](#nodes)
- [Images](#images)
- [Plans](#plans)
- [Tasks](#tasks)
- [The rest](#the-rest)
- [Reasons](#reasons)

These rules apply to all of them:

- `type` says what a line is. Skip lines of a type that you do not know, since new ones may be added.
- `format` is the version of the output. It is 1. New fields do not change it. Removing a field or changing its meaning
  does.
- `null` means that something is not known. It never means 0 or "no".
- Times are in RFC 3339, and sizes in bytes.
- If something fails, everything that was read up to that point is printed, and the result has the error.
- Mistakes on the command line are reported in the same form, as a result with an `error`.

For what hooks receive, see [Hooks](watch.md#what-a-hook-receives), and for metrics, [Prometheus](watch.md#prometheus).

## The result

```json
{"type":"result","format":1,"command":"deploy","exit":1,"task":"t47","changed":true,"counts":{"failed":1,"ready":24}}
```

| Field | What it is |
|:---|:---|
| `command`, `exit` | the command, and its [exit status](commands.md#exit-statuses) |
| `error` | `{"code","about"}`, a [reason](#reasons) |
| `task` | the number of the task that was started or followed |
| `changed` | whether anything was changed, for commands that can |
| `counts` | how many nodes of a task are in each state. For `watch`, the number of problems |
| `nodes`, `states` | how many nodes were checked, and how many are in each state |
| `xcat`, `at` | the version of xCAT, and when it was asked |
| `scheduler`, `scheduler_why` | `"slurm"`, or why it could not be asked |
| `boot_unread` | how many nodes have a boot file that was not read |

## Nodes

`status`, `nodes` and `node`:

```json
{"type":"node","name":"cn017","state":"no-answer","why":{"code":"ssh","about":"Connection timed out"},"late":false,"assigned":"rocky9.6-x86_64-netboot-compute.20261218-1","assigned_at":"2026-12-23T00:16:06Z","boot":{"image":"rocky9.6-x86_64-netboot-compute.20261218-1","why":null},"running":null,"on":true,"xcat_status":"booted","xcat_status_at":"2026-12-24T05:10:00Z","scheduler":{"state":"DOWN+NOT_RESPONDING","reason":"Not responding","jobs":0,"out":true},"scheduler_why":null,"service_nodes":[]}
```

| Field | What it is |
|:---|:---|
| `state` | `match`, `booting`, `reboot-pending`, `settings-pending`, `different`, `misplaced`, `no-answer`, `off`, `disk`, `unassigned`, `unknown`, `unread` |
| `late` | its reboot has been pending for more than a day |
| `assigned`, `assigned_at` | the osimage in xCAT's tables, and when the boot file or the image was last changed |
| `boot` | what it boots next, by its boot file: `image`, and in `why` what is wrong with it |
| `running` | what the node says: `image`, `id` (the `IMAGEUUID`), `boot_id`, `since`, `disk`. The first two are `null` for a node that runs from disk, or whose image is not known here |
| `on` | whether its BMC reports it as on, if it was asked |
| `scheduler` | its state and reason, its number of `jobs`, and in `out` whether it is unavailable |
| `service_nodes` | the service nodes that boot it. `[]` means the management node |

## Images

`images`, `show` and `status` have a line of type `image` for each osimage: `name`, `kind` (its provmethod), `nodes`
(how many are assigned it), `runs` (how many run it), `states`, `id`, `why`, `packed_at` and `size`. `show` adds `folder`.
What is not packed has neither `id` nor `size`.

`history` has a line of type `build` for each image that was made here:

| Field | What it is |
|:---|:---|
| `name`, `recipe`, `from` | the osimage, its recipe, and the image that it is a modified copy of |
| `state` | `ready`, `unfinished`, `unchecked`, `rejected`, `half-gone`, `deleted` |
| `kind`, `task`, `by`, `at`, `note` | how, by whom and when it was made |
| `whole_at`, `deleted_at` | when it was complete, and when it was deleted |
| `id`, `kernel`, `folder`, `size`, `unpacked` | the `IMAGEUUID`, and what the image consists of |
| `rejected` | why a hook has rejected it |

`diff` has one line of type `diff`, with `old`, `new`, and lists of the differences in `kernel`, `packages`, `attrs` and
`files`.

## Plans

With `--dry-run`, commands for nodes print a line of type `plan-node` for each node and one of type `plan` for the whole
task:

| Field of `plan-node` | What it is |
|:---|:---|
| `name`, `goes` | the node, and whether it takes part |
| `why` | why it is skipped |
| `to`, `assigned`, `running` | the osimage that it gets, has and runs |
| `jobs`, `jobs_end` | whether it has jobs, and whether they are canceled |
| `silent`, `by_hand`, `only_assigned`, `unscheduled`, `kept_out` | what is special about it |

`plan` has `kind`, `images`, `nodes`, `left` (how many are skipped), `jobs`, `canary`, `stop_after_canary`, `fanout`,
`stop_after_failures`, `copies` (to service nodes) and `commands` (what would run).

For `build` and `commit`, the plan has `image`, `recipe`, `folder`, `need`, `free`, `steps` and `commands`. For `prune`
there is a line of type `prune` for each image, with `image`, `goes`, `why` (why it is kept), `size`, `folder`, `files`,
and `half_gone` if an earlier deletion is being continued.

## Tasks

`tasks` prints a line of type `task` for each task: `id`, `kind`, `state` (`running`, `done`, `failed`, `stopped`,
`cut-off`, `paused`, `held`), `images`, `nodes`, `by`, `host`, `at`, `ended`, `why`, `note`, `of` (the task that it
retries or rolls back) and `steps`.

A command that follows a task prints a line of type `event` whenever something happens:

```json
{"type":"event","task":"t47","seq":31,"at":"2026-12-24T14:03:11.2+09:00","event":"goes","nodes":["cn002","cn003"],"to":"booting"}
{"type":"event","task":"t47","seq":58,"at":"2026-12-24T14:09:40.7+09:00","event":"goes","nodes":["cn002"],"to":"ready"}
```

| `event` | What it says |
|:---|:---|
| `started`, `ended` | a process has taken on the task, or the task has ended, and `result` is `done`, `failed` or `stopped` |
| `begins`, `done`, `failed`, `says` | about a `step` of a build or a deletion |
| `goes` | `nodes` move to the state `to`, with a `code` if there is a reason. It is written before anything in that state is done |
| `does`, `did` | `verb` is what was done to `nodes`, and `failed` lists those for which it did not work |
| `turns` | the whole task moves to another state |
| `asked` | somebody has asked the task to pause, resume or abort |
| `hooked` | a hook has run |

The states of nodes are those in [What a deployment does](rollout.md#what-a-deployment-does), and `held`, `failed`,
`skipped`, `undoing`, `mending` and `halting`.

`locks` has a line of type `lock` for each task with nodes: `task`, `kind`, `state`, `by`, `at` and `nodes`.

## The rest

| Command | `type` | Fields |
|:---|:---|:---|
| `doctor` | `check` | `name`, `ok` (`null`: it could not be determined), `about`, `why` |
| `watch` | `finding` | `change` (`new`, `gone`), `at`, `what`, `names`, `state`, `code`, `about`, `since` |
| `diagnose` | `diagnosis` | `name`, `state`, `causes`, `came_to`, `steps`, `logs_since`, `logs_why`, `console`, `last_task`, `lost_capabilities` |
| `config show` | `setting` | `path`, `value`, `from` |
| `config check` | `problem` | `file`, `line`, `path`, `code`, `about` |
| `audit` | `entry` | `at`, `by`, `host`, `command`, `task`, `images`, `nodes`, `result` |
| `import` | `import` | `image`, `new`, `why` |
| `profile export` | `script` | `profile`, `text` |

## Reasons

Every reason has a code, and `about` says what it refers to: a name, a number, or what another program wrote. Codes do not
change after a release. [`internal/core/reason`](../internal/core/reason/reason.go) lists all of them with their meaning.

| Code | Of a node |
|:---|:---|
| `ssh`, `silent`, `host-key` | it does not answer: ssh reports an error, there is no reply at all, or its host key has changed |
| `boots-other`, `boots-nothing`, `no-kernel`, `old-kernel` | what is wrong with its next boot |
| `runs` | the osimage that it runs instead |
| `long-start` | it has been booting for more than an hour |
| `kept-out`, `down-by-hand` | an administrator has drained it or set it down, with this reason |
| `not-restarted`, `not-back`, `not-ready` | it did not reboot, did not come back, or a step did not pass |
| `boot-failed`, `posts-late` | one of xCAT's postscripts has failed, or they do not end |
| `half-packed` | `packimage` has left files out that are in the image: how many, and one of them |
| `packed-late` | an image was packed after its build had stopped |
| `was-out` | it was unavailable in the scheduler before the task, for this reason |
| `already`, `has-it`, `protected`, `on-disk`, `outside`, `management-node`, `service-node` | why it is skipped |

| Code | Of a command or a task |
|:---|:---|
| `taken`, `busy`, `pruning` | another task holds what it needs (exit status 5) |
| `count` | the number after `--now` or `--expect` does not match |
| `canary-failed`, `too-many`, `xcat-silent`, `queue-silent` | why it stopped by itself |
| `refused-by-hook` | a hook has refused it |
| `not-root`, `no-room`, `unfinished`, `being-deleted` | why it does not start |
