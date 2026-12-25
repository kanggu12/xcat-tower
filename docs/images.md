# Images

- [Every build is an osimage of its own](#every-build-is-an-osimage-of-its-own)
- [Build an image](#build-an-image)
- [Modify an image](#modify-an-image)
- [Compare images](#compare-images)
- [List images](#list-images)
- [Images that were built by other means](#images-that-were-built-by-other-means)
- [Delete images that no node needs](#delete-images-that-no-node-needs)

## Every build is an osimage of its own

`genimage` and `packimage` overwrite the existing image. If the new one has a fault, there is nothing to go back to, and
a node that reboots in the middle gets half of each.

xcat-tower leaves your osimage alone and builds another one next to it, with its own name and folder:

```text
rocky9.6-x86_64-netboot-compute                 the recipe: the osimage that you have defined
rocky9.6-x86_64-netboot-compute.20261120-2      a build from November 20
rocky9.6-x86_64-netboot-compute.20261218-1      a build from December 18
rocky9.6-x86_64-netboot-compute.20261218-2      the same with one more package
```

Every build is an ordinary osimage that works with `lsdef -t osimage`, `nodeset` and `rinstall`. The recipe holds the
package lists, the postscripts and the kernel arguments, and you keep editing them there. A build is named after its
recipe, with the date and a number. [`build.name`](settings.md#build) changes that pattern.

For every build, xcat-tower records who built it, when, from what and with which note, the versions of its packages, its
kernel, its definition, and the contents of every list that the definition names.

## Build an image

```sh
xcat-tower build rocky9.6-x86_64-netboot-compute --note "kernel update"
```

| Step | What happens |
|:---|:---|
| `define` | an osimage with its own folder is defined, based on the recipe |
| `before` | your site's command that opens access to the packages runs, if [one is set](settings.md#build) |
| `genimage` | xCAT creates the root folder, the kernel and the initrd |
| `after` | the command that closes that access again runs |
| `packimage` | xCAT packs the image |
| `check` | the result is checked and recorded. Every file of the root folder has to be in the packed image, except those that `exlist` names |
| `build.done` | the [hooks](watch.md#hooks) that decide whether the image is good |

xCAT's programs can end with 0 even though an installation was interrupted, so the files are checked after each step.
An incomplete image, or one that a hook has rejected, cannot be deployed.

A build is a [task](rollout.md#tasks), so it continues if your connection drops. `xcat-tower attach t41` shows it again,
and `--output` includes everything that `genimage` and `packimage` wrote. `xcat-tower abort t41` ends it.

If a hook rejected an image for a reason that has been resolved, `build --check IMAGE` runs the hooks again without
rebuilding the image.

An image needs space for its root folder and for the packed file. `--dry-run` shows how much the last build of the
recipe took and how much is free. A build that would not fit does not start.

## Modify an image

`commit` copies an image and makes your changes in the copy. That takes a minute or two instead of a full build:

```sh
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --install htop,tmux --note tools
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --copy ./limits.conf:/etc/security/limits.d/50-site.conf
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --script ./driver.sh --note "driver 580"
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 -e 'systemctl disable --now postfix'
```

Without any of these options, a shell opens in the copy. When you leave it, you can pack the image, keep it for later,
or return to the shell.

- **Commands in the copy see its files and none of the management node.** They have their own `/proc`, `/dev` and
  `/tmp` and no access to the disks. The network is available.
- **Packages** are installed with the image's own package manager. `dnf`, `yum` and `zypper` use the repositories of the
  osimage (`pkgdir`, `otherpkgdir`). `apt-get` uses the image's `sources.list`, where `genimage` has put them.
- **The running kernel** is that of the management node, so no driver can be loaded and no kernel parameter set. You can
  build a driver for the image's kernel: pass its version to `make`, since `uname -r` shows the management node's.
- **The initrd** is rebuilt if the changes brought another kernel, or with `--initrd`.
- A script stops at the first line that fails, and the image is then unfinished.

`xcat-tower commit --continue IMAGE` continues an unfinished image, even if your connection dropped while the shell was
open.

What you install this way is in this one image only. To have it in every future build, add it to the lists of the
recipe as well.

## Compare images

```sh
xcat-tower diff rocky9.6-x86_64-netboot-compute.20261218-1    # with the image it was made from, or the previous build
xcat-tower diff IMAGE OTHER
```

This shows the packages that were added, removed and changed, the kernel, differences in the definition, and the changed
lines in the lists. Like `diff`, it ends with 1 if there are differences.

## List images

```sh
xcat-tower images               # all osimages, with how many nodes are assigned each and run it
xcat-tower show OSIMAGE         # everything about one, including its nodes
xcat-tower history              # the images that were built here, by recipe
xcat-tower history RECIPE       # the builds of one recipe
```

## Images that were built by other means

Osimages that you made with `genimage` yourself can be deployed, compared and copied like any other. xcat-tower does not
know how they were made, and never deletes them by itself. If your site has kept notes, you can import them:

```sh
cat notes.jsonl
{"image":"rocky9.6-compute-v41","recipe":"rocky9.6-x86_64-netboot-compute","date":"2026-10-02","by":"kim","note":"driver 570"}
{"image":"rocky9.6-compute-v42","recipe":"rocky9.6-x86_64-netboot-compute","parent":"rocky9.6-compute-v41","date":"2026-11-20"}

xcat-tower import notes.jsonl --dry-run
xcat-tower import notes.jsonl
```

Only `image` is required. The images themselves are not touched.

## Delete images that no node needs

```sh
xcat-tower prune --dry-run          # show what would be deleted, and do nothing
xcat-tower prune --dry-run --all    # also list what is kept, and why
xcat-tower prune                    # show it, ask, and delete
xcat-tower prune IMAGE              # delete this image, whoever made it, if no node needs it
```

An image is deleted only if none of the following applies, and all of it is known for certain:

| It is kept while | because |
|:---|:---|
| a node, a group or a table of xCAT is assigned it | the node could not boot any more |
| a boot file names it | the same, whatever the tables say |
| a node runs it | the node may still need its files, and could not go back to it |
| a task works with it | |
| a node ran it before its last deployment | `rollback` would return to it. `--no-way-back` gives that up |
| it is one of the two newest builds of its recipe | [`prune.keep`](settings.md#prune) changes that number |
| a program works in its folder, or something is mounted there | somebody is changing it |
| another osimage has files in the same folder | they would be deleted too |

Without a name, only images that were made here are considered. Your own osimages are safe.

**What is not known counts as in use.** If a node does not answer and is not known to be off, nothing is deleted, and
the node is named. For nodes that are broken for longer, `--without cn017,cn102` goes ahead without their answer.

The files are deleted by xCAT's own `rmimage` and by nothing else. `rmimage` has faults of its own: if a folder is a
link, or a definition has no folder, it deletes the files of another osimage or removes mounts of the management node.
xcat-tower does not run it for an image where that would happen, and only runs versions whose code has been reviewed:
those of xCAT 2.14 to 2.20. With any other version it says so and deletes nothing.

Images are deleted step by step, and each step is recorded first. If the machine goes down in the middle, the image is
shown as partly deleted and cannot be deployed, and the next `prune` finishes the job. There is one exception: if
`rmimage` itself was interrupted, and `rootimg` is gone while other files are left, `prune` names those files and leaves
them to you. Running `rmimage` again on such an image could remove mounts of the management node.
