# Images

- [Every build is an osimage of its own](#every-build-is-an-osimage-of-its-own)
- [Build one](#build-one)
- [Change one](#change-one)
- [Compare two](#compare-two)
- [What there is](#what-there-is)
- [Images that were made by other means](#images-that-were-made-by-other-means)
- [Delete those that nobody needs](#delete-those-that-nobody-needs)

## Every build is an osimage of its own

`genimage` and `packimage` write over the image that is there. Whoever finds a fault in the new one has nothing to go
back to, and a node that restarts in between gets half of each.

xcat-tower leaves an osimage as it is, and makes another one beside it with a name and a folder of its own:

```text
rocky9.6-x86_64-netboot-compute                 the recipe: the osimage that you have defined
rocky9.6-x86_64-netboot-compute.20261120-2      a build of it, of November 20
rocky9.6-x86_64-netboot-compute.20261218-1      a build of December 18
rocky9.6-x86_64-netboot-compute.20261218-2      the same with a package more
```

Each of them is an ordinary osimage: `lsdef -t osimage`, `nodeset` and `rinstall` know it. The recipe has the lists of
packages, the postscripts and the kernel arguments, and you go on changing them there. The name is the recipe's with the
day and a number. [`build.name`](settings.md#build) has another pattern.

With each build it keeps who made it, when, from what and with which note, the packages with their versions, the kernel,
the definition, and the text of every list that the definition names.

## Build one

```sh
xcat-tower build rocky9.6-x86_64-netboot-compute --note "kernel update"
```

| Step | What is done |
|:---|:---|
| `define` | an osimage with a folder of its own, from the definition of the recipe |
| `before` | the command of your site that opens a way to the packages, where [one is set](settings.md#build) |
| `genimage` | xCAT makes the root folder, the kernel and the initrd |
| `after` | the command that closes that way again |
| `packimage` | xCAT packs it |
| `check` | it is looked at whether all of it is there, and what it is. Every file of the image has to be in the packed one, but for those that `exlist` names |
| `build.done` | the [hooks](watch.md#hooks) that have a say in whether the image is good |

xCAT's programs can end with 0 although an installation was cut off. So the files are looked at after each of them. An
image that is not whole, or that a hook has turned down, cannot be given to a node.

A build goes on when your connection breaks: it is a [task](rollout.md#tasks). `xcat-tower attach t41` shows it again,
with `--output` everything that `genimage` and `packimage` have said. `xcat-tower abort t41` ends it.

If a hook has turned an image down for a reason that is out of the way now, `build --check IMAGE` asks the hooks again
without building anew.

An image takes the room of the unpacked root folder and of the packed one. `--dry-run` says how much the last build of
the recipe took and how much is free, and a build that would not fit does not begin.

## Change one

`commit` copies an image and makes the changes in the copy. That takes a minute or two in place of a whole build:

```sh
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --install htop,tmux --note tools
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --copy ./limits.conf:/etc/security/limits.d/50-site.conf
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 --script ./driver.sh --note "driver 580"
xcat-tower commit rocky9.6-x86_64-netboot-compute.20261218-1 -e 'systemctl disable --now postfix'
```

Without any of them, a shell opens in the copy. When you leave it, you are asked whether to pack the image, to leave it
for later, or to go back into the shell.

- **What runs in there sees the files of the image and none of the management node**: it has its own `/proc`, `/dev` and
  `/tmp`, and no way to the disks. It can reach the network.
- **Packages** are installed with the package manager of the image. `dnf`, `yum` and `zypper` get the repositories of the
  osimage (`pkgdir`, `otherpkgdir`). `apt-get` goes by the `sources.list` of the image, where `genimage` has put them.
- **The kernel** is that of the management node. No driver can be loaded in there and no kernel parameter be set. A
  driver can be built for the kernel of the image: give `make` its version, since `uname -r` is that of the management
  node.
- **The initrd** is made anew when the changes have brought another kernel, or with `--initrd`.
- A script stops at the first line that fails, and the image is unfinished then.

`xcat-tower commit --continue IMAGE` goes on with an unfinished one, also after a connection broke in the middle of the
shell.

What you install in there is in this one image. To have it in each one from now on, add it to the lists of the recipe
as well.

## Compare two

```sh
xcat-tower diff rocky9.6-x86_64-netboot-compute.20261218-1    # with the one that it came from, or the one before it
xcat-tower diff IMAGE OTHER
```

It shows the packages that were added, removed and changed, the kernel, what is another in the definition, and the
lines that have changed in the lists. Like `diff`, it ends with 1 when there is a difference.

## What there is

```sh
xcat-tower images               # every osimage: how many nodes are assigned it and run it, when it was packed, its size
xcat-tower show OSIMAGE         # everything about one, with its nodes
xcat-tower history              # the images that were made here, by recipe
xcat-tower history RECIPE       # those of one
```

## Images that were made by other means

An osimage that `genimage` made by hand can be deployed, compared and copied like any other. xcat-tower knows nothing of
how it came to be, and never deletes it by itself. If your site has kept notes, it can take them over:

```sh
cat notes.jsonl
{"image":"rocky9.6-compute-v41","recipe":"rocky9.6-x86_64-netboot-compute","date":"2026-10-02","by":"kim","note":"driver 570"}
{"image":"rocky9.6-compute-v42","recipe":"rocky9.6-x86_64-netboot-compute","parent":"rocky9.6-compute-v41","date":"2026-11-20"}

xcat-tower import notes.jsonl --dry-run
xcat-tower import notes.jsonl
```

Only `image` has to be there. The images themselves are not touched.

## Delete those that nobody needs

```sh
xcat-tower prune --dry-run          # what would go, and nothing is done
xcat-tower prune --dry-run --all    # what stays as well, and why
xcat-tower prune                    # show it, ask, and delete
xcat-tower prune IMAGE              # this one, whoever made it, when no node needs it
```

An image goes only when all of this is known, and known not to be so:

| It stays | because |
|:---|:---|
| while a node, a group or a table of xCAT is assigned it | the node would not start any more |
| while a boot file names it | the same, whatever the tables say |
| while a node runs it | a node can need its files, and could not go back to it |
| while a task works with it | |
| while it is what a node ran before its last deployment | `rollback` goes there. `--no-way-back` gives that up |
| while it is one of the last two of its recipe | [`prune.keep`](settings.md#prune) has another number |
| while a program works in its folder, or something is mounted there | somebody is changing it |
| while another osimage has files in the same folder | they would go with it |

Without a name, only images that were made here are looked at. Your own osimages are safe from it.

**What is not known counts as in use.** If a node does not answer and is not known to be off, nothing is deleted, and
the nodes are named. For nodes that are broken for longer, `--without cn017,cn102` says that they may stay silent.

xCAT's own `rmimage` deletes the files, and nothing else does. It has faults of its own: with a folder that is a link,
or a definition without a folder, it deletes the files of another osimage or takes the mounts of the management node
away. xcat-tower does not call it for an image where one of them would strike, and calls only versions of it whose code
was read: those of xCAT 2.14 to 2.20. With another one it says so and deletes nothing.

An image is deleted one step at a time, with a note before each one. When the machine goes down in the middle, the image
is shown as half gone, cannot be given to nodes, and the next `prune` goes on with it. When that comes in the middle of
`rmimage` itself, and `rootimg` is gone while other files are left, `prune` names them and leaves them to you: `rmimage`
cannot be run once more on such an image without harm to the mounts of the management node.
