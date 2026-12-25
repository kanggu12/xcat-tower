# Output for programs

Every command takes `--json`: one JSON object to a line, and the last line is the result.

- [The result](#the-result)
- [Nodes](#nodes)
- [Images](#images)
- [Plans](#plans)
- [Tasks](#tasks)
- [The rest](#the-rest)
- [Reasons](#reasons)

What holds for all of them:

- `type` says what a line is. Lines of a type that you do not know are to be skipped: there can be new ones.
- `format` is the version of all of it. It is 1. A field that is added does not change it, and one that is taken away or
  means something else does.
- `null` is what is not known. It is never 0 and never "no".
- Times are in RFC 3339, sizes in bytes.
- When something fails, what was read until then is there, and the result has the error.

What hooks are given is in [Hooks](watch.md#what-a-hook-is-given), and what Prometheus reads in
[Prometheus](watch.md#prometheus).

## The result

```json
{"type":"result","format":1,"command":"deploy","exit":1,"task":"t47","changed":true,"counts":{"failed":1,"ready":24}}
```

| Field | What it is |
|:---|:---|
| `command`, `exit` | the command, and its [exit status](commands.md#exit-statuses) |
| `error` | `{"code","about"}`, a [reason](#reasons) |
| `task` | the number of the task that was begun or looked at |
| `changed` | whether anything was changed, for commands that can |
| `counts` | how many nodes of a task are in each state. For `watch`, how many things need a look |
| `nodes`, `states` | how many nodes were looked at, and how many are in each state |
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
| `late` | it has waited for its restart for more than a day |
| `assigned`, `assigned_at` | the osimage in xCAT's tables, and when the boot file or the image was last changed |
| `boot` | what it starts next, by its boot file: `image`, and in `why` what is wrong with it |
| `running` | what the node says: `image`, `id` (the `IMAGEUUID`), `boot_id`, `since`, `disk`. The first two are `null` for one that runs from its disk, or an image that is not known here |
| `on` | what its BMC says, when it was asked |
| `scheduler` | its state and reason there, its `jobs`, and in `out` whether it gets none |
| `service_nodes` | those that start it. `[]` is the management node |

## Images

`images`, `show` and `status` have a line of type `image` for each osimage: `name`, `kind` (its provmethod), `nodes`
(how many are assigned it), `runs` (how many run it), `states`, `id`, `why`, `packed_at`, `size` and `folder`.
What is not packed has neither `id` nor `size`.

`history` has a line of type `build` for each image that was made here:

| Field | What it is |
|:---|:---|
| `name`, `recipe`, `from` | the osimage, the one that it was made from, and the image that it is a changed copy of |
| `state` | `ready`, `unfinished`, `unchecked`, `rejected`, `half-gone`, `deleted` |
| `kind`, `task`, `by`, `at`, `note` | how it came to be |
| `whole_at`, `deleted_at` | when it was done, and when it was deleted |
| `id`, `kernel`, `folder`, `size`, `unpacked` | the `IMAGEUUID` and what it is |
| `rejected` | what a hook said against it |

`diff` has one line of type `diff`: `old` and `new`, and lists of what is not the same in `kernel`, `packages`, `attrs`
and `files`.

## Plans

With `--dry-run`, a command that is about nodes has a line of type `plan-node` for each node and one of type `plan` for all
of them:

| Field of `plan-node` | What it is |
|:---|:---|
| `name`, `goes` | the node, and whether it takes part |
| `why` | why it does not |
| `to`, `assigned`, `running` | the osimage that it gets, has and runs |
| `jobs`, `jobs_end` | whether it has some, and whether they are ended |
| `silent`, `by_hand`, `only_assigned`, `unscheduled`, `kept_out` | what is special about it |

`plan` has `kind`, `images`, `nodes`, `left`, `jobs`, `canary`, `stop_after_canary`, `fanout`, `stop_after_failures`,
`copies` (to service nodes) and `commands`, what it would run.

For `build` and `commit` the plan is `image`, `recipe`, `folder`, `need`, `free`, `steps` and `commands`. For `prune`
there is a line of type `prune` for each image: `image`, `goes`, `why` it stays, `size`, `folder`, `files`, and
`half_gone` when it goes on with what was begun.

## Tasks

`tasks` has a line of type `task` for each: `id`, `kind`, `state` (`running`, `done`, `failed`, `stopped`, `cut-off`,
`paused`, `held`), `images`, `nodes`, `by`, `host`, `at`, `ended`, `why`, `note`, `of` (the task that it does again or
takes back) and `steps`.

A command that follows a task has a line of type `event` for each thing as it happens:

```json
{"type":"event","task":"t47","seq":31,"at":"2026-12-24T14:03:11.2+09:00","event":"goes","nodes":["cn002","cn003"],"to":"booting"}
{"type":"event","task":"t47","seq":58,"at":"2026-12-24T14:09:40.7+09:00","event":"goes","nodes":["cn002"],"to":"ready"}
```

| `event` | What it says |
|:---|:---|
| `started`, `ended` | a process has taken the task; nothing more will happen, and `result` is `done`, `failed` or `stopped` |
| `begins`, `done`, `failed`, `says` | about a `step` of a build or a deletion |
| `goes` | `nodes` go on to the state `to`, with a `code` when it is for a reason. It is written before anything of that state is done |
| `does`, `did` | `verb` is what was done to `nodes`, and `failed` has those for which it did not work |
| `turns` | the whole task goes on to another state |
| `asked` | somebody asked it for something |
| `hooked` | a hook has run |

The states of nodes are those in [What a deployment does](rollout.md#what-a-deployment-does), and `held`, `failed`,
`skipped`, `undoing`, `mending` and `halting`.

`locks` has a line of type `lock` for each task with nodes: `task`, `kind`, `state`, `by`, `at` and `nodes`.

## The rest

| Command | `type` | Fields |
|:---|:---|:---|
| `doctor` | `check` | `name`, `ok` (`null`: it could not be found out), `about`, `why` |
| `watch` | `finding` | `change` (`new`, `gone`), `at`, `what`, `names`, `state`, `code`, `about`, `since` |
| `diagnose` | `diagnosis` | `name`, `state`, `causes`, `came_to`, `steps`, `logs_since`, `logs_why`, `console`, `last_task`, `lost_capabilities` |
| `config show` | `setting` | `path`, `value`, `from` |
| `config check` | `problem` | `file`, `line`, `path`, `code`, `about` |
| `audit` | `entry` | `at`, `by`, `host`, `command`, `task`, `images`, `nodes`, `result` |
| `import` | `import` | `image`, `new`, `why` |
| `profile export` | `script` | `profile`, `text` |

## Reasons

Why something is as it is has a code, and `about` what it is about: a name, a number, or what another program said. The
codes do not change after a release. [`internal/core/reason`](../internal/core/reason/reason.go) has all of them with
what each means.

| Code | Of a node |
|:---|:---|
| `ssh`, `silent`, `host-key` | it does not answer: what ssh says, nothing at all, or it has another host key |
| `boots-other`, `boots-nothing`, `no-kernel`, `old-kernel` | what is wrong with its next boot |
| `runs` | the osimage that it runs instead |
| `long-start` | it has been starting for more than an hour |
| `kept-out`, `down-by-hand` | somebody has it out of the scheduler, with this reason |
| `not-restarted`, `not-back`, `not-ready` | it did not restart, did not come back, or a step did not pass |
| `boot-failed`, `posts-late` | a postscript of xCAT's has failed, or they do not end |
| `half-packed` | `packimage` has left files out that are in the image: how many, and one of them |
| `packed-late` | an image was packed after its build had stopped |
| `was-out` | it was out of the scheduler before a task took it, for this reason |
| `already`, `has-it`, `protected`, `on-disk`, `management-node`, `service-node` | why it is left as it is |

| Code | Of a command or a task |
|:---|:---|
| `taken`, `busy`, `pruning` | another task has what it needs (exit status 5) |
| `count` | the number after `--now` or `--expect` is not the right one |
| `canary-failed`, `too-many`, `xcat-silent`, `queue-silent` | why it has stopped by itself |
| `refused-by-hook` | a hook said no |
| `not-root`, `no-room`, `unfinished`, `being-deleted` | why it does not begin |
