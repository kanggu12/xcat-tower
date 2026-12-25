<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img alt="xcat-tower" src="docs/assets/logo-light.svg" width="380">
  </picture>
</p>

<p align="center">
  <b>Every build of your xCAT diskless images, one above the other.</b><br>
  Roll one out a few nodes at a time, and take it back.
</p>

<p align="center">
  <a href="https://github.com/kanggu12/xcat-tower/actions/workflows/ci.yml"><img alt="CI status" src="https://github.com/kanggu12/xcat-tower/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/kanggu12/xcat-tower/releases"><img alt="Release v0.1.0" src="docs/assets/badges/release.svg"></a>
  <a href="LICENSE"><img alt="License: MIT" src="docs/assets/badges/license.svg"></a>
  <a href="https://github.com/kanggu12/xcat-tower/pkgs/container/xcat-tower-demo"><img alt="Demo image" src="docs/assets/badges/demo.svg"></a>
  <img alt="Works with xCAT 2.16 and newer" src="docs/assets/badges/xcat.svg">
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> |
  <a href="#what-it-does">What it does</a> |
  <a href="#how-it-works">How it works</a> |
  <a href="#what-it-runs-on">What it runs on</a> |
  <a href="#documentation">Documentation</a> |
  <a href="#contributing">Contributing</a>
</p>

<p align="center">
  <img alt="A cluster of 222 nodes on the first page of the xcat-tower screen. A band over the whole width has a color for each state: 206 nodes match, 2 start from a disk, 2 are booting, 5 wait for a restart, 1 is off and 6 are to be looked at. Below it on the left is what needs a look: a node that does not answer, four that came up with another image, one whose boot file starts another image, and one that has waited two days for its restart. Then come a deployment with 11 of 25 nodes ready and one failed, and the assigned images, each with a bar for its nodes. On the right is the selected image: when it was packed, its size, its IMAGEUUID, its folder, and a sign for each of its 191 nodes." src="docs/assets/home.png">
</p>

xcat-tower is for the management node of an [xCAT](https://xcat.org) cluster with diskless nodes. `genimage` and
`packimage` write over the image that every node boots from. xcat-tower makes a new one beside it each time, gives it
to a few nodes, checks that they work with it, and has the others follow while the cluster goes on working. When it was
a mistake, one command gives the nodes back what they ran before.

## Quick start

As root on the management node, Linux on x86_64, ppc64le or aarch64:

```sh
# 1. Install v0.1.0 into /usr/local/bin. It is one file, and needs no setup.
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.0/xcat-tower-0.1.0-linux-installer.sh | sh

# 2. Is everything there, and what needs a look?
xcat-tower doctor
xcat-tower

# 3. Make an image from an osimage of yours, see what a rollout would do, and do it.
xcat-tower build rocky9.6-x86_64-netboot-compute
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261224-1 compute --dry-run
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261224-1 compute

# 4. Take it back.
xcat-tower rollback t2
```

Without a cluster, the screen opens on one that does not exist:

```sh
docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo
```

## What it does

- **Shows what each node really runs.** It compares the `IMAGEUUID` that a node was started from with the one that it is
  assigned, and what its boot file and kernel would start next. A node that came up with an old image is not "booted".
- **Keeps every build.** Each is an osimage of its own, with its date, its packages and who made it. `diff` says what is
  not the same in two of them, `commit` makes one from another in a minute or two.
- **Rolls out while jobs run.** Nodes are taken out of Slurm, their jobs come to their end, and they go back when they
  run the image and pass the checks of your site. One goes first. It stops by itself when too many fail.
- **Takes it back.** `rollback` gives each node what it ran before, and the image for that is kept.
- **Goes on after anything.** Each step is on the disk before it is done. When the connection breaks, the task goes on.
  When the management node goes down, `resume` looks at every node and continues.
- **Finds the cause.** `diagnose` reads DHCP, TFTP, the web server and the console, and says how far a node came and
  what went wrong there.
- **Deletes only what nobody needs.** No node is assigned an image, starts it, runs it or would go back to it: only when
  all of that is known does `prune` delete one.
- **Fits your site.** Checks before a node works, commands at certain times, another power tool, a proxy, a scheduler on
  another machine and nodes without a BMC are [settings](docs/settings.md). Standard xCAT needs none.
- **For scripts and monitoring.** JSON for every command, exit statuses that do not change, and
  [`watch`](docs/watch.md) for messages and Prometheus.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/pieces-dark.svg">
    <img alt="How the pieces of xcat-tower fit. On the left you, with the screen, a command, or a script or timer. In the middle the management node: xcat-tower looks at what each node really runs, decides what is next and when to stop, writes it down before it is done, and does it a few nodes at a time. It works with xCAT (genimage, nodeset, rpower), with Slurm (scontrol, squeue) and with its records, which are files in one folder. On the right the nodes: some run the new build and work, some are starting it, some finish their jobs first, and the others work on with the build from before. One goes first, it stops when too many fail, and rollback gives each node what it ran before. It can go again: the images are ordinary osimages of xCAT, and the cluster runs on without it." src="docs/assets/pieces-light.svg">
  </picture>
</p>

`--dry-run` says what would be done, with the commands:

```text
$ xcat-tower deploy rocky9.6-x86_64-netboot-gpu.20261222-1 gpu --dry-run
deploy  rocky9.6-x86_64-netboot-gpu.20261222-1
  Nodes      20   gpu01-gpu20
  Running    20   rocky9.6-x86_64-netboot-gpu.20261201-1
  With jobs  16   those are waited for, up to 24 h
  To load    31G  1.5G each
  First      1    then up to 25 at a time. Stops at 2 failures

It would run, for some nodes at a time
  scontrol update NodeName=gpu[01-20] State=DRAIN Reason="xcat-tower tN: deploy"
  nodeset gpu01-gpu20 osimage=rocky9.6-x86_64-netboot-gpu.20261222-1
  rsetboot gpu01-gpu20 net
  rpower gpu01-gpu20 boot
  scontrol update NodeName=gpu[01-20] State=RESUME
```

There is no server and no database. Everything goes through the commands of xCAT and Slurm, and it shows them before it
runs them. `nodeset` and `lsdef` go on working beside it.

<p align="center">
  <img alt="A deployment on its way, 6 min 43 s after it began. A band shows how far it is: 11 of 25 nodes are ready and 1 has failed. Below it each state has a line with a sign for each node: 6 are to come, 3 are being drained, 1 is being assigned, 2 are starting and 1 is being made ready. The one that has failed is selected, and on the right is why: /scratch is not mounted on it. At the bottom are the nodes that have come to another state in the last seconds." src="docs/assets/progress.png">
</p>

[Internals](docs/internals.md) has how it decides, what it writes down, and how it is tested.

## What it runs on

| | |
|:---|:---|
| Management node | Linux on x86_64, ppc64le or aarch64, with xCAT 2.16 or newer |
| Images | diskless osimages (`netboot`). Nodes that boot from a disk are shown, and never changed |
| Scheduler | Slurm, or none |
| Service nodes | yes |

[What it was tried with](docs/internals.md#what-it-was-tried-with) has the versions.

## Documentation

| Guide | What it covers |
|:---|:---|
| [Install and set up](docs/install.md) | what it needs, installing without the internet, the first look, several management nodes, removing it |
| [Images](docs/images.md) | building, changing, comparing and deleting them |
| [Rollouts](docs/rollout.md) | what a deployment does, jobs, failures, taking it back, power, service nodes |
| [Watching and hooks](docs/watch.md) | what needs a look, a timer, Prometheus, commands of your own, finding the cause |
| [Settings](docs/settings.md) | every setting, with the profiles and steps that make nodes ready |
| [The screen](docs/screen.md) | what is on it, and its keys |
| [Commands](docs/commands.md) | every command and option, the signs, exit statuses, scripts |
| [Output for programs](docs/formats.md) | the JSON of each command |
| [Internals](docs/internals.md) | how it decides and what it writes down, the tests, what it was tried with |

## Contributing

[CONTRIBUTING.md](.github/CONTRIBUTING.md) has how to build and test, and what a change needs. Report a problem in
[Issues](https://github.com/kanggu12/xcat-tower/issues/new/choose), see what changed in [CHANGELOG.md](CHANGELOG.md),
and report security problems as [SECURITY.md](.github/SECURITY.md) says.

## License

MIT ([LICENSE](LICENSE)). The libraries that xcat-tower is built from and the font of its logo are listed with their
licenses in [THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md).

xcat-tower is not part of the xCAT project. Its logo is a drawing of its own.
