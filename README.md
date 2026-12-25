<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img alt="xcat-tower" src="docs/assets/logo-light.svg" width="380">
  </picture>
</p>

<p align="center">
  <b>Every build of your xCAT diskless images, stacked and kept.</b><br>
  Roll one out a few nodes at a time, and roll it back with one command.
</p>

<p align="center">
  <a href="https://github.com/kanggu12/xcat-tower/actions/workflows/ci.yml"><img alt="CI status" src="https://github.com/kanggu12/xcat-tower/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/kanggu12/xcat-tower/releases"><img alt="Release v0.1.1" src="docs/assets/badges/release.svg"></a>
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
  <img alt="The first page of the xcat-tower screen for a cluster of 222 nodes. A band across the full width has a color for each state: 206 nodes match, 2 boot from disk, 2 are booting, 5 have a reboot pending, 1 is off, 4 run the wrong image, 1 has a boot mismatch and 1 does not answer. Below it on the left are the nodes that need attention: one that does not answer, four that run the wrong image, one whose boot file points to another image, and one whose reboot has been pending for two days. Then come a running deployment with 11 of 25 nodes ready and 1 failed, and the assigned images, each with a bar for its nodes. On the right are the details of the selected image: when it was packed, its size, its IMAGEUUID, its folder, and a sign for each of its 191 nodes." src="docs/assets/home.png">
</p>

In an [xCAT](https://xcat.org) cluster with diskless nodes, `genimage` and `packimage` overwrite the image that every node
boots from. xcat-tower builds a new one next to it each time, tries it on a canary node, and rolls it out to the rest
while jobs keep running. If it turns out to be a mistake, one command returns the nodes to what they ran before.

## Quick start

On the management node, as root:

```sh
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.1/xcat-tower-0.1.1-linux-installer.sh | sh
xcat-tower
```

This opens the screen above on your cluster. It needs no setup, and nothing changes until you start something.

No cluster at hand? Try it on a made-up one:

```sh
docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo
```

[Your first image and rollout](docs/install.md#the-first-image-and-the-first-rollout) goes on from there, step by step.

## What it does

```sh
xcat-tower build OSIMAGE          # a new image next to the old one
xcat-tower deploy IMAGE NODES     # shows the plan, asks, and rolls it out
xcat-tower rollback TASK          # back to what the nodes ran before
```

<p align="center">
  <img alt="The page of a running deployment, 6 min 45 s after it started. A band shows the progress: 11 of 25 nodes are ready and 1 has failed. Below it each state has a line with a sign for each of its nodes: ready, failed, getting ready, starting, draining and waiting. The failed line is selected, and on the right is the node and the reason: /scratch is not mounted. At the bottom left are the nodes whose state changed most recently." src="docs/assets/progress.png">
</p>

- **Shows what each node really runs**, by the `IMAGEUUID` that it booted from. A node that came up with an old image is
  not just "booted".
- **Keeps every build** as an osimage of its own. `diff` compares two of them, and `commit` makes a modified copy of one.
- **Rolls out while jobs run.** Nodes finish their jobs before they reboot, and the rollout stops by itself when too
  many of them fail.
- **Survives interruptions.** A task goes on when you log out, and `resume` continues it after a crash.
- **Finds the cause.** `diagnose` reads the logs of the boot and tells you how far a node got.
- **Deletes only what no node needs.** `prune` keeps every image that a node is assigned, boots, runs or may be rolled
  back to.
- **Fits your site and your scripts.** [Settings](docs/settings.md) add checks, hooks and other power tools. Every
  command has JSON output, and [`watch`](docs/watch.md) sends alerts and writes Prometheus metrics.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/pieces-dark.svg">
    <img alt="How xcat-tower fits together. On the left is how you use it: the screen, a command, a script, or a timer. In the middle is the management node. There xcat-tower goes through four steps over and over: it looks at what each node runs, decides what is next or whether to stop, records that on disk, and then acts on a few nodes. It does so through the commands of xCAT and Slurm. genimage, packimage and nodeset give a node its network boot, rsetboot and rpower restart it through its BMC, xdsh asks it over ssh which image it runs, and scontrol and squeue drain it and tell which jobs its slurmd runs. The records are plain files in one folder. Nothing is installed on the nodes. Service nodes, if there are any, get the image before their nodes." src="docs/assets/pieces-light.svg">
  </picture>
</p>

xcat-tower is a single program without a server, a database or an agent. It works through the commands of xCAT and
Slurm, and `--dry-run` shows them before anything runs.

- **xCAT stays in charge.** Which image a node is assigned is read from xCAT's tables every time. You can keep using
  `nodeset` and `lsdef` next to it.
- **A task is a process of its own.** The screen and the commands start it and follow it. Every step is on disk before
  it is carried out, so another process can take over at any point.
- **It is easy to remove.** The images are ordinary osimages, and the cluster keeps running without xcat-tower.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/rollout-dark.svg">
    <img alt="A rollout, node by node. One node goes through five stages, and each is verified: it is drained until no job is left, is assigned the image, which is checked in xCAT's tables, its boot file and its kernel, boots, is checked for the image's IMAGEUUID and the steps of your site, and returns to Slurm. Below that are fourteen nodes over time. A canary goes first while all others stay on the previous image and take jobs. Once it is ready, a few more start, and then the rest, each as soon as another one is done. Nodes with long jobs take longer and hold up nobody. One node fails and stays out of Slurm. Too many of these would stop the rollout." src="docs/assets/rollout-light.svg">
  </picture>
</p>

Each node goes through a rollout on its own, and counts as ready only when it reports the new image and has passed the
checks of your site. What could not be read counts as unknown and never as fine: no image is deleted on a guess, and a
rollout waits, and then stops, when xCAT or Slurm does not answer.

[Internals](docs/internals.md) goes deeper: the processes, the layers of the code, how each step is decided, what is
recorded, and how it is tested.

## What it runs on

| | |
|:---|:---|
| Management node | Linux on x86_64, ppc64le or aarch64, with xCAT 2.16 or newer |
| Images | diskless osimages (`netboot`). Nodes that boot from disk are shown, but never get an image |
| Scheduler | Slurm, or none |
| Service nodes | supported. Images are copied to them before their nodes reboot |

The exact versions are listed under [What it was tried with](docs/internals.md#what-it-was-tried-with).

## Documentation

| Guide | What it covers |
|:---|:---|
| [Install and set up](docs/install.md) | requirements, installing without internet access, first steps, several management nodes, removing it |
| [Images](docs/images.md) | building, modifying, comparing and deleting images |
| [Rollouts](docs/rollout.md) | what a deployment does, jobs, failures, rolling back, power, service nodes |
| [Watching and hooks](docs/watch.md) | alerts, a timer, Prometheus, your own commands, finding the cause of a failed boot |
| [Settings](docs/settings.md) | every setting, including the profiles and steps that get nodes ready |
| [The screen](docs/screen.md) | its pages and keys |
| [Commands](docs/commands.md) | every command and option, the signs, exit statuses, use in scripts |
| [Output for programs](docs/formats.md) | the JSON output of each command |
| [Internals](docs/internals.md) | how it decides and what it records, the tests, what it was tried with |

## Contributing

[CONTRIBUTING.md](.github/CONTRIBUTING.md) explains how to build and test, and what a change needs. Please report problems
in [Issues](https://github.com/kanggu12/xcat-tower/issues/new/choose), and security problems as described in
[SECURITY.md](.github/SECURITY.md). [CHANGELOG.md](CHANGELOG.md) lists what changed in each release.

## License

MIT ([LICENSE](LICENSE)). [THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md) lists the libraries that xcat-tower is
built from and the font of its logo, with their licenses.

xcat-tower is not part of the xCAT project. Its logo is an original drawing.
