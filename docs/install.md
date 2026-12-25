# Install and set up

- [Requirements](#requirements)
- [Install](#install)
- [First steps](#first-steps)
- [The first image and the first rollout](#the-first-image-and-the-first-rollout)
- [Several management nodes](#several-management-nodes)
- [Update](#update)
- [Remove](#remove)

## Requirements

xcat-tower is a single binary for the management node of an [xCAT](https://xcat.org) cluster. It has no server, no
database, and no agent on the nodes.

| | |
|:---|:---|
| Management node | Linux on x86_64, ppc64le or aarch64, with xCAT 2.16 or newer in `/opt/xcat` (or wherever `XCATROOT` points) |
| User | root for everything that changes something, and for the records. `status`, `nodes`, `images` and `doctor` need only what xCAT allows a user |
| Nodes | reachable with `xdsh`, as xCAT sets it up |
| Images | osimages with the provmethod `netboot`. Nodes that boot from disk are shown, but never get an image |
| Scheduler | Slurm, detected automatically, or none |

It reads and changes everything through the commands of xCAT, of Slurm and of your site.
[Internals](internals.md#what-it-was-tried-with) lists what was tested, and on which systems.

## Install

As root, for all users of the management node:

```sh
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.1/xcat-tower-0.1.1-linux-installer.sh | sh
```

The installer downloads the archive for the machine's processor, checks its SHA-256 against the list in the release, and
installs a single file: `/usr/local/bin/xcat-tower`. If another user runs it, the file goes to `~/.local/bin`.

| Variable | What it does |
|:---|:---|
| `XCAT_TOWER_BIN_DIR` | the folder for the binary |
| `XCAT_TOWER_VERSION` | another release, such as `v0.1.1` |
| `XCAT_TOWER_BASE_URL` | another place to download from, for a mirror. `URL/v0.1.1/` has to contain the files of that release, as on GitHub |

The variables have to reach the shell that runs the installer, so put them after the pipe:

```sh
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.1/xcat-tower-0.1.1-linux-installer.sh | XCAT_TOWER_BIN_DIR=/opt/bin sh
```

**Without internet access**, download two files on another machine and copy them to the management node:

```sh
v=0.1.1
curl -fLO https://github.com/kanggu12/xcat-tower/releases/download/v$v/xcat-tower-$v-linux-x64.tar.gz
curl -fLO https://github.com/kanggu12/xcat-tower/releases/download/v$v/xcat-tower-$v-checksums.txt

# On the management node, in the folder with both files:
v=0.1.1
sha256sum -c --ignore-missing xcat-tower-$v-checksums.txt
tar -xzf xcat-tower-$v-linux-x64.tar.gz
install -m 755 xcat-tower-$v-linux-x64/xcat-tower /usr/local/bin/
```

There are archives for `linux-x64`, `linux-arm64` and `linux-ppc64le`. Each also contains the license, the notices of its
libraries, and the units for [`watch`](watch.md#on-a-timer). With `gh` you can verify that a file was built by the
release workflow of this repository:
`gh attestation verify xcat-tower-0.1.1-linux-x64.tar.gz --repo kanggu12/xcat-tower`.

**With sudo** on Rocky Linux, AlmaLinux and RHEL, `/usr/local/bin` is not in the path. Use the full path,
`sudo /usr/local/bin/xcat-tower`, or a root shell.

**From source**, with Go: `go install github.com/kanggu12/xcat-tower/cmd/xcat-tower@latest`.

**Shell completion** for bash (zsh, fish and PowerShell work the same way):

```sh
xcat-tower completion bash > /etc/bash_completion.d/xcat-tower
```

## First steps

No setup is needed, and these commands change nothing on the cluster:

```sh
xcat-tower doctor    # is everything there that it needs, and does it answer?
xcat-tower status    # are there problems, and what are the nodes assigned?
xcat-tower           # open the screen
```

`doctor` checks the following, and names what is wrong:

| Check | What it expects |
|:---|:---|
| Settings | the files are valid, or there are none |
| Commands | xCAT's commands are there |
| xCAT | its daemon answers |
| Site table | `master` and `domain` are set |
| Space | at least 20G are free where the images are |
| Records | their folder can be used: it belongs to root, and nobody else can open it. Only shown to root |
| Profiles | no node is in two [profiles](settings.md#profiles) |
| Service nodes | they answer. Only shown if there are any |
| Nodes | all nodes that are not off answer to `xdsh` |
| Images | every assigned osimage is packed |
| Boot files | the next boot of every node starts its assigned image |
| Scheduler | Slurm answers, or there is none |

The exit status is 0 if everything is fine, 1 if something is wrong, and 4 if something could not be determined.

To look around without a cluster, `xcat-tower --demo` opens the screen on a made-up one. Commands take `--demo` as well:
those that only show something (`status`, `nodes`, `images`, `doctor`, `diagnose`, `diff`, `tasks`, `history`), and with
`--dry-run` also those that change something (`build`, `commit`, `prune`, `deploy`, `assign`, `power`, `retry`,
`rollback`).

## The first image and the first rollout

Start with any osimage that `genimage` can build, such as one that `copycds` has defined.

```sh
# 1. Build an image from it. Neither the osimage nor the running nodes change.
xcat-tower build rocky9.6-x86_64-netboot-compute --note "first build"
#    The result is a new osimage: rocky9.6-x86_64-netboot-compute.20261225-1

# 2. See what deploying it to one node would do.
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261225-1 cn001 --dry-run

# 3. Deploy it, and follow the task.
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261225-1 cn001

# 4. Return the node to what it ran before.
xcat-tower rollback t2
```

[Images](images.md) and [Rollouts](rollout.md) cover the rest. If nodes need more than a boot before they can work, such
as a mounted filesystem, describe it with [steps](settings.md#steps): a node returns to Slurm only once they have passed.

## Several management nodes

If a second management node can take over from the first, the records have to be on a volume that both share. By default
they are in xCAT's own configuration folder, usually `/etc/xcat/xcat-tower`, which such a pair already shares. If yours
does not, set another folder on both:

```toml
# /etc/xcat-tower/config.toml
[state]
dir = "/shared/xcat-tower"
```

An empty folder is closed to other users when it is first used.

The filesystem needs locks that work across machines (`flock`). xcat-tower tests this when it starts, and stops if the
locks do not work. After a takeover, a running task is shown as interrupted, and `xcat-tower resume` continues it from
where the nodes are. Nothing continues by itself.

Each machine has its own settings and its own binary.

`[state] dir` also helps `watch` if `xcatconfdir` is not `/etc/xcat`. The records can then be found while xCAT is down,
which is exactly when somebody has to be told.

## Update

Run the installer of the newer release. Running tasks finish with the program that they started with. Newer releases can
read the records of older ones. An older release that finds records it does not know leaves them alone and says so.

## Remove

```sh
rm /usr/local/bin/xcat-tower
rm -r /etc/xcat-tower                # the settings, if there are any
rm -r /etc/xcat/xcat-tower           # the records: what was done, by whom, and which images were made
```

If you have set up `watch` on a timer, or shell completion, remove these as well:

```sh
systemctl disable --now xcat-tower-watch.timer    # first, or the timer starts a missing program
rm /etc/systemd/system/xcat-tower-watch.*
rm /etc/bash_completion.d/xcat-tower
```

Also remove the file that `[watch] prometheus` names.

Every image is an ordinary osimage, and every node has an ordinary assignment. `nodeset`, `lsdef` and `rmimage` keep
working with them, and no node needs xcat-tower to boot. The only exceptions are scripts that you have written with
[`profile export`](settings.md#nodes-that-somebody-else-restarts): they stay in the osimages that include them, and work
on their own.
