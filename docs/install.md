# Install and set up

- [What it needs](#what-it-needs)
- [Install](#install)
- [The first look](#the-first-look)
- [The first image and the first rollout](#the-first-image-and-the-first-rollout)
- [Several management nodes](#several-management-nodes)
- [Update](#update)
- [Remove](#remove)

## What it needs

xcat-tower is one binary for the management node of an [xCAT](https://xcat.org) cluster. It has no server, no database
and no agent on the nodes.

| | |
|:---|:---|
| Management node | Linux on x86_64, ppc64le or aarch64, with xCAT 2.16 or newer in `/opt/xcat` (or where `XCATROOT` says) |
| User | root for whatever is changed, and for the records of what was done. `status`, `nodes`, `images` and `doctor` need only what xCAT gives a user |
| Nodes | reached by `xdsh`, as xCAT sets it up |
| Images | osimages with the provmethod `netboot`. Nodes that boot from their disk are shown, and are never given an image |
| Scheduler | Slurm, found by itself, or none |

Everything it reads and changes goes through the commands of xCAT, of Slurm and of your site. What was tried, and on
which systems, is in [Internals](internals.md#what-it-was-tried-with).

## Install

As root, for everybody on the management node:

```sh
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.0/xcat-tower-0.1.0-linux-installer.sh | sh
```

The installer takes the file for the processor of the machine, compares its SHA-256 with the one that the release
lists, and puts one file in place: `/usr/local/bin/xcat-tower`. Run by another user, it goes to `~/.local/bin`.

| Setting of the installer | What it does |
|:---|:---|
| `XCAT_TOWER_BIN_DIR` | the folder for the binary |
| `XCAT_TOWER_VERSION` | another release, such as `v0.1.0` |
| `XCAT_TOWER_BASE_URL` | where the files are fetched from, for a mirror: `URL/v0.1.0/` has those of that release, as at GitHub |

They are for the shell that runs it, so they come after the pipe:

```sh
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.0/xcat-tower-0.1.0-linux-installer.sh | XCAT_TOWER_BIN_DIR=/opt/bin sh
```

**Without a way to the internet**, fetch two files somewhere else and copy them to the management node:

```sh
v=0.1.0
curl -fLO https://github.com/kanggu12/xcat-tower/releases/download/v$v/xcat-tower-$v-linux-x64.tar.gz
curl -fLO https://github.com/kanggu12/xcat-tower/releases/download/v$v/xcat-tower-$v-checksums.txt

# On the management node, in the folder with both files:
v=0.1.0
sha256sum -c --ignore-missing xcat-tower-$v-checksums.txt
tar -xzf xcat-tower-$v-linux-x64.tar.gz
install -m 755 xcat-tower-$v-linux-x64/xcat-tower /usr/local/bin/
```

The archives are `linux-x64`, `linux-arm64` and `linux-ppc64le`. Each also has the license, the notices of its
libraries, and the units for [`watch`](watch.md#on-a-timer). With `gh`, you can see that a file was built by the release
workflow of this repository: `gh attestation verify xcat-tower-0.1.0-linux-x64.tar.gz --repo kanggu12/xcat-tower`.

**With sudo** on Rocky Linux, AlmaLinux and RHEL, `/usr/local/bin` is not among the folders that `sudo` looks in. Use
the whole path, `sudo /usr/local/bin/xcat-tower`, or a shell of root's.

**From source**, with Go: `go install github.com/kanggu12/xcat-tower/cmd/xcat-tower@latest`.

**Completion** of commands, for bash (zsh, fish and PowerShell in the same way):

```sh
xcat-tower completion bash > /etc/bash_completion.d/xcat-tower
```

## The first look

Nothing has to be set up. This changes nothing on the cluster:

```sh
xcat-tower doctor    # is everything there that it needs, and does it answer
xcat-tower status    # what needs a look, and what the nodes are assigned
xcat-tower           # the screen
```

`doctor` goes through these, and names what is wrong with each:

| Check | What has to be so |
|:---|:---|
| Settings | the files can be used, or there are none |
| Commands | xCAT's commands are there |
| xCAT | its daemon answers |
| Site table | `master` and `domain` are set |
| Space | 20G are free where the images are |
| Records | their folder can be used: it is root's and nobody else can open it. Only root has this line |
| Profiles | no node is in two [profiles](settings.md#profiles) |
| Service nodes | they answer. Without any, there is no such line |
| Nodes | those that are not off answer to `xdsh` |
| Images | every assigned osimage is packed |
| Boot files | the next boot of a node gives it what it is assigned |
| Scheduler | Slurm answers, or there is none |

Its exit status is 0 when all of it is fine, 1 when something is wrong, and 4 when something could not be found out.

To look around without a cluster, `xcat-tower --demo` opens the screen on one that does not exist. The commands that show
something take `--demo`, too (`status`, `nodes`, `images`, `doctor`, `tasks` and `history`), and so do `deploy`, `assign`
and `power` with `--dry-run`.

## The first image and the first rollout

Any osimage that `genimage` can make is one to begin with, such as the one that `copycds` defines.

```sh
# 1. Make an image from it. The osimage stays as it is, and so does what nodes run.
xcat-tower build rocky9.6-x86_64-netboot-compute --note "the first one"
#    It is an osimage of its own: rocky9.6-x86_64-netboot-compute.20261224-1

# 2. See what giving it to one node would do.
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261224-1 cn001 --dry-run

# 3. Do it, and follow it.
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261224-1 cn001

# 4. Give the node back what it ran before.
xcat-tower rollback t2
```

[Images](images.md) and [Rollouts](rollout.md) have the rest. When nodes need more than a boot before they can work,
such as a filesystem that has to be mounted, tell it with [steps](settings.md#steps): a node goes back to Slurm only
when they have passed.

## Several management nodes

With a management node that takes over from another one, the records have to be on the volume that both share.
xcat-tower keeps them below xCAT's own configuration folder, `/etc/xcat/xcat-tower` as a rule, which such a pair shares
already. If yours does not, set another folder on both:

```toml
# /etc/xcat-tower/config.toml
[state]
dir = "/shared/xcat-tower"
```

A folder that is still empty is closed to other users when it is used first.

The filesystem has to have locks that work across machines (`flock`). xcat-tower tries that when it starts, and stops
where they do not keep others out. After a takeover a task that was going on is shown as cut off, and
`xcat-tower resume` goes on with it from where the nodes are. Nothing goes on by itself.

The settings and the binary are on each machine by itself.

`[state] dir` helps `watch` as well where `xcatconfdir` is not `/etc/xcat`: the records can then be found while xCAT is
down, and that is when somebody has to be told.

## Update

Run the installer of the newer release. A task that goes on keeps the program that it began with. Records of an older
release are read by a newer one. If an older one finds records of a newer one that it does not know, it leaves them
alone and says so.

## Remove

```sh
rm /usr/local/bin/xcat-tower
rm -r /etc/xcat-tower                # the settings, if there are any
rm -r /etc/xcat/xcat-tower           # the records: what was done, by whom, and which images were made
```

If you have set up `watch` on a timer, or the completion, these go as well:

```sh
systemctl disable --now xcat-tower-watch.timer    # first, or it starts a program that is gone
rm /etc/systemd/system/xcat-tower-watch.*
rm /etc/bash_completion.d/xcat-tower
```

So does the file that `[watch] prometheus` names.

Every image that was made is an ordinary osimage, and every node is assigned one in the ordinary way. `nodeset`,
`lsdef` and `rmimage` go on working with them, and no node needs xcat-tower to start. The exceptions are yours: scripts
from [`profile export`](settings.md#nodes-that-somebody-else-restarts) stay in the osimages that have them, and work by
themselves.
