# The screen

- [What is on it](#what-is-on-it)
- [Keys](#keys)
- [Before something is done](#before-something-is-done)
- [A deployment](#a-deployment)
- [Images](#images)
- [In any terminal](#in-any-terminal)

`xcat-tower` in a terminal opens it. `xcat-tower --demo` opens it on a cluster that does not exist, with a deployment
that goes on while you look. Without installing anything, `docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo` opens
the same.

## What is on it

<p align="center">
  <img alt="A cluster of 222 nodes on the first page of the xcat-tower screen. A band over the whole width has a color for each state: 206 nodes match, 2 start from a disk, 2 are booting, 5 wait for a restart, 1 is off and 6 are to be looked at. Below it on the left is what needs a look: a node that does not answer, four that came up with another image, one whose boot file starts another image, and one that has waited two days for its restart. Then come a deployment with 11 of 25 nodes ready and one failed, and the assigned images, each with a bar for its nodes. On the right is the selected image: when it was packed, its size, its IMAGEUUID, its folder, and a sign for each of its 191 nodes." src="assets/home.png">
</p>

1. **The title** says which management node this is, how many nodes it has, and when they were last read. On the other
   pages it says which page you are on.
2. **The band** has all nodes, and below it is how many are in each [state](commands.md#the-signs). On a screen of fewer
   than 28 rows the title is one line, and only the numbers are there, at the bottom.
3. **To look at**: nodes that do not answer or run something other than they should. Nodes with the same trouble are one
   line. When nothing needs a look, it says so.
4. **Tasks** that are going on.
5. **The assigned images**, each with how many nodes it has and a bar for those. A few have a cell each. Where there are
   many, a cell is several.
6. **The selected line** in full, on the right. An image has a sign for each of its nodes there.

A list of nodes has a band as well, for those that are on it: what you type after <kbd>/</kbd> counts at once. The heavy
part of the line beside a long list is where you are in it.

It is read again by itself, and what you have selected stays selected. The time in the upper right is that of the last
answer: when xCAT does not answer, what was known before stays, with its age.

## Keys

| Key | What it does | The same as |
|:---|:---|:---|
| <kbd>↑</kbd> <kbd>↓</kbd> <kbd>PgUp</kbd> <kbd>PgDn</kbd> | select. The mouse and its wheel do, too | |
| <kbd>Enter</kbd> | open what is selected | `xcat-tower node NODE` |
| <kbd>Esc</kbd> | back | |
| <kbd>n</kbd> | every node, from the first page | `xcat-tower nodes` |
| <kbd>/</kbd> | find nodes by a part of their name | |
| <kbd>s</kbd> | sort a list of nodes another way | |
| <kbd>g</kbd> | on the first page, count by group, and by image again | |
| <kbd>c</kbd> | check what xcat-tower needs, from the first page | `xcat-tower doctor` |
| <kbd>r</kbd> | read everything again | `xcat-tower status` |
| <kbd>?</kbd> | the keys and the signs | |
| <kbd>q</kbd> | quit. Tasks go on | |

These do something, and take root:

| Key | On | What it does | The same as |
|:---|:---|:---|:---|
| <kbd>h</kbd> | the first page | what is being done and was done | `xcat-tower tasks` |
| <kbd>i</kbd> | the first page | the diskless osimages, and how they were made | `xcat-tower images` |
| <kbd>space</kbd> | nodes, images | pick several nodes, or two images | |
| <kbd>d</kbd> | nodes, images | give nodes an image and restart them, or only assign it | `xcat-tower deploy`, `assign` |
| <kbd>w</kbd> | nodes | restart them, or switch them on or off | `xcat-tower power` |
| <kbd>f</kbd> | nodes | make them ready, and give them back to Slurm | `xcat-tower recover`, `ready` |
| <kbd>y</kbd> | nodes | find out why they do not come up | `xcat-tower diagnose` |
| <kbd>b</kbd> | images | make the image anew | `xcat-tower build` |
| <kbd>e</kbd> | images | make a copy with changes | `xcat-tower commit` |
| <kbd>v</kbd> | images | compare it with the one before, or the two that are picked | `xcat-tower diff` |
| <kbd>x</kbd> | images | delete it, when no node needs it | `xcat-tower prune` |
| <kbd>p</kbd> | tasks | pause it, or have it go on | `xcat-tower pause`, `resume` |
| <kbd>a</kbd> | tasks | abort it | `xcat-tower abort` |
| <kbd>t</kbd> | an open task | do again what has failed | `xcat-tower retry` |
| <kbd>u</kbd> | an open task | give the nodes back what they had | `xcat-tower rollback` |

The last line has those that do something where you are, and a click on one presses it. The names of the [signs](commands.md#the-signs) are in the
help as well.

## Before something is done

<p align="center">
  <img alt="The page before a deployment. At the top are the fields: the image, the nodes, how, how many at a time, how many go first, what happens when those are ready, and a note. Below is what would happen: 9 nodes that run the image from before, 5 with jobs that are waited for, 14G to load, and the commands of xCAT and Slurm that it would run. At the bottom is the command line that does the same." src="assets/deploy.png">
</p>

Every key that changes something opens a page like this one first.

- The fields at the top are what can be chosen: <kbd>↑</kbd> <kbd>↓</kbd> go from one to the next, <kbd>←</kbd>
  <kbd>→</kbd> choose, and names and numbers are typed.
- Below them is what would happen, found out anew after each change.
- The command line is the one that does the same. It can be copied into a script or a ticket.
- <kbd>Enter</kbd> starts it, once all of it is known. To switch nodes off or to end jobs, you type how many nodes that
  is about. To delete an image, you type `yes`.
- <kbd>Esc</kbd> goes back, and nothing was done.

## A deployment

<p align="center">
  <img alt="A deployment on its way, 6 min 43 s after it began. A band shows how far it is: 11 of 25 nodes are ready and 1 has failed. Below it each state has a line with a sign for each node: 6 are to come, 3 are being drained, 1 is being assigned, 2 are starting and 1 is being made ready. The one that has failed is selected, and on the right is why: /scratch is not mounted on it. At the bottom are the nodes that have come to another state in the last seconds." src="assets/progress.png">
</p>

The band fills up as nodes become ready. Below it is a line for each state, with a sign for each node, and beside those
the names of the nodes on the selected line. When some have failed, that line is selected as the page opens, with why.
<kbd>Enter</kbd> lists its nodes. **Lately** has the nodes that have come to another state last.

Leaving the page or the program does not stop anything, and any terminal of the management node shows the same page.

## Images

<p align="center">
  <img alt="The page of the images. Each osimage has its builds below it, with how many nodes are assigned it, its state, when it was made and its size. On the right is the selected one, with its IMAGEUUID, its folder and a sign for each of its nodes." src="assets/images.png">
</p>

Each osimage has the images that were made from it below it, the last one first.

## In any terminal

| | |
|:---|:---|
| Size | it is made for 80 columns and 24 rows, and works from 60 and 16. From 110 columns on, what is selected is beside the list, and else behind <kbd>Enter</kbd> |
| Background | the terminal is asked which color it has. The lines, the keys and the selected row are laid over that color, so they fit a black, a gray, a blue or a white one. For a terminal that does not say, there is [`[screen] theme`](settings.md#the-rest) |
| Colors | blue is as it should be, light blue is on its way, yellow waits, red needs a look. Each state has a sign as well, so it works with 16 colors, and in black and white with `NO_COLOR` |
| Signs | `--ascii` has signs for a serial console. That is so by itself where the locale has no UTF-8 |
