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

xcat-tower runs on the management node of an [xCAT](https://xcat.org) cluster with diskless nodes. `genimage` and
`packimage` overwrite the image that every node boots from. xcat-tower builds a new one next to it each time, tries it on
a canary node, and rolls it out to the rest while jobs keep running. If the new image turns out to be a mistake, one
command returns the nodes to what they ran before.

## Quick start

As root on the management node (Linux on x86_64, ppc64le or aarch64):

```sh
# 1. Install v0.1.1 into /usr/local/bin. It is a single file and needs no setup.
curl -fsSL https://github.com/kanggu12/xcat-tower/releases/download/v0.1.1/xcat-tower-0.1.1-linux-installer.sh | sh

# 2. Check that everything is there, then open the screen.
xcat-tower doctor
xcat-tower

# 3. Build an image from one of your osimages, preview the rollout, and start it.
xcat-tower build rocky9.6-x86_64-netboot-compute
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261225-1 compute --dry-run
xcat-tower deploy rocky9.6-x86_64-netboot-compute.20261225-1 compute

# 4. Roll it back.
xcat-tower rollback t2
```

No cluster at hand? The demo opens the same screen on a made-up one:

```sh
docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo
```

## What it does

- **Shows what each node really runs.** It compares the `IMAGEUUID` that a node booted from with the one it is assigned,
  and checks what its boot file and kernel would start next. A node that came up with an old image is not just "booted".
- **Keeps every build.** Each build is an osimage of its own, with its date, its packages and who made it. `diff`
  compares two of them, and `commit` makes a modified copy of one in a minute or two.
- **Rolls out while jobs run.** Nodes are drained in Slurm, finish their jobs, reboot, and return once they run the new
  image and pass your site's checks. A canary node goes first, and the rollout stops by itself when too many nodes fail.
- **Rolls back.** `rollback` returns each node to what it ran before, and that image is kept for as long as it may be
  needed.
- **Survives interruptions.** Every step is on disk before it is carried out. If your connection drops, the task keeps
  running. If the management node goes down, `resume` checks every node and continues.
- **Finds the cause.** `diagnose` reads the logs of DHCP, TFTP and the web server and the console, and tells you how far
  a node got and what went wrong there.
- **Deletes only what no node needs.** `prune` deletes an image only when it is certain that no node is assigned it,
  boots it, runs it or would be rolled back to it.
- **Fits your site.** [Settings](docs/settings.md) cover checks before a node takes jobs, hooks, another power tool, a
  proxy, a scheduler on another machine, and nodes without a BMC. A standard xCAT needs none of them.
- **Works in scripts and monitoring.** Every command has JSON output and stable exit statuses, and
  [`watch`](docs/watch.md) sends messages and writes Prometheus metrics.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/pieces-dark.svg">
    <img alt="How xcat-tower fits together. On the left is how you use it: the screen, a command, or a script or timer. In the middle is the management node, where xcat-tower checks what each node really runs, decides what is next and when to stop, records each step before it is done, and acts on a few nodes at a time. It works with xCAT (genimage, nodeset, rpower), with Slurm (scontrol, squeue) and with its records, which are files in one folder. On the right are the nodes: some run the new build, some are booting it, some are finishing their jobs, and the others are still on the previous one. A canary goes first, the rollout stops if too many nodes fail, and rollback returns each node to what it ran before. It is easy to remove: the images are ordinary xCAT osimages, and the cluster keeps running without it." src="docs/assets/pieces-light.svg">
  </picture>
</p>

`--dry-run` shows the plan and the commands behind it:

```text
$ xcat-tower deploy rocky9.6-x86_64-netboot-gpu.20261222-1 gpu --dry-run
deploy  rocky9.6-x86_64-netboot-gpu.20261222-1
  Nodes      20   gpu01-gpu20
  Running    20   rocky9.6-x86_64-netboot-gpu.20261201-1
  With jobs  16   will wait up to 24 h for them
  Download   31G  1.5G each
  Canary     1    then up to 25 at once. Stops after 2 failures

Commands, run in batches
  scontrol update NodeName=gpu[01-20] State=DRAIN Reason="xcat-tower tN: deploy"
  nodeset gpu01-gpu20 osimage=rocky9.6-x86_64-netboot-gpu.20261222-1
  rsetboot gpu01-gpu20 net
  rpower gpu01-gpu20 boot
  scontrol update NodeName=gpu[01-20] State=RESUME
```

There is no server and no database. xcat-tower works through the commands of xCAT and Slurm, and shows them before it
runs them. You can keep using `nodeset` and `lsdef` next to it.

<p align="center">
  <img alt="The page of a running deployment, 6 min 45 s after it started. A band shows the progress: 11 of 25 nodes are ready and 1 has failed. Below it each state has a line with a sign for each of its nodes: ready, failed, getting ready, starting, draining and waiting. The failed line is selected, and on the right is the node and the reason: /scratch is not mounted. At the bottom left are the nodes whose state changed most recently." src="docs/assets/progress.png">
</p>

[Internals](docs/internals.md) explains how it decides what to do next, what it records, and how it is tested.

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
