# The screen

- [The first page](#the-first-page)
- [Keys](#keys)
- [Before anything starts](#before-anything-starts)
- [A running deployment](#a-running-deployment)
- [Images](#images)
- [In any terminal](#in-any-terminal)

Run `xcat-tower` in a terminal to open it. `xcat-tower --demo` opens it on a made-up cluster, with a deployment that
makes progress while you watch. To try that without installing anything, run
`docker run --rm -it ghcr.io/kanggu12/xcat-tower-demo`.

## The first page

<p align="center">
  <img alt="The first page of the xcat-tower screen for a cluster of 222 nodes. A band across the full width has a color for each state: 206 nodes match, 2 boot from disk, 2 are booting, 5 have a reboot pending, 1 is off, 4 run the wrong image, 1 has a boot mismatch and 1 does not answer. Below it on the left are the nodes that need attention: one that does not answer, four that run the wrong image, one whose boot file points to another image, and one whose reboot has been pending for two days. Then come a running deployment with 11 of 25 nodes ready and 1 failed, and the assigned images, each with a bar for its nodes. On the right are the details of the selected image: when it was packed, its size, its IMAGEUUID, its folder, and a sign for each of its 191 nodes." src="assets/home.png">
</p>

1. **The title** shows the management node, the number of nodes, and when they were last read. On other pages it also
   names the page.
2. **The band** represents all nodes, with the number in each [state](commands.md#the-signs) below it. On a terminal
   with fewer than 28 rows the title takes one line, and only the numbers are shown, at the bottom.
3. **Needs attention** lists nodes that do not answer or that run something other than they should. Nodes with the same
   problem share a line. When there are no problems, it says so.
4. **Tasks** that are running, if there are any.
5. **Assigned images**, each with its number of nodes and a bar for their states. For a large number of nodes, one cell
   of the bar stands for several.
6. **Details** of the selected line, on the right. For an image they include a sign for each of its nodes.

Lists of nodes have a band as well. It covers the nodes in the list, so it changes as you type after <kbd>/</kbd>. The
thick part of the line beside a long list shows how far you have scrolled.

The screen refreshes by itself and keeps your selection. The time in the upper right is when xCAT last answered. If xCAT
stops answering, the last known state stays on the screen, with its age.

## Keys

| Key | What it does | Command |
|:---|:---|:---|
| <kbd>↑</kbd> <kbd>↓</kbd> <kbd>PgUp</kbd> <kbd>PgDn</kbd> | move the selection. The mouse and its wheel work too | |
| <kbd>Enter</kbd> | open what is selected | `xcat-tower node NODE` |
| <kbd>Esc</kbd> | go back | |
| <kbd>n</kbd> | list all nodes (first page) | `xcat-tower nodes` |
| <kbd>/</kbd> | find nodes by part of their name | |
| <kbd>s</kbd> | change how a list of nodes is sorted | |
| <kbd>g</kbd> | switch between images and groups (first page) | |
| <kbd>c</kbd> | check what xcat-tower needs (first page) | `xcat-tower doctor` |
| <kbd>r</kbd> | refresh | `xcat-tower status` |
| <kbd>?</kbd> | show the keys and signs | |
| <kbd>q</kbd> | quit. Tasks keep running | |

These keys act on tasks, images and nodes, and need root:

| Key | Where | What it does | Command |
|:---|:---|:---|:---|
| <kbd>h</kbd> | first page | list running and past tasks | `xcat-tower tasks` |
| <kbd>i</kbd> | first page | list the diskless osimages and their builds | `xcat-tower images` |
| <kbd>space</kbd> | nodes, images | select several nodes, or two images | |
| <kbd>d</kbd> | nodes, images | deploy an image to nodes, or only assign it | `xcat-tower deploy`, `assign` |
| <kbd>w</kbd> | nodes | reboot nodes, or power them on or off | `xcat-tower power` |
| <kbd>f</kbd> | nodes | get nodes ready and return them to Slurm | `xcat-tower recover`, `ready` |
| <kbd>y</kbd> | nodes | find out why nodes do not come up | `xcat-tower diagnose` |
| <kbd>b</kbd> | images | rebuild the image | `xcat-tower build` |
| <kbd>e</kbd> | images | make a modified copy | `xcat-tower commit` |
| <kbd>v</kbd> | images | compare with the previous image, or the two that are selected | `xcat-tower diff` |
| <kbd>x</kbd> | images | delete the image if no node needs it | `xcat-tower prune` |
| <kbd>p</kbd> | tasks | pause or resume the task | `xcat-tower pause`, `resume` |
| <kbd>a</kbd> | tasks | abort the task | `xcat-tower abort` |
| <kbd>t</kbd> | tasks | retry the nodes that failed | `xcat-tower retry` |
| <kbd>u</kbd> | tasks | return the nodes to their previous image | `xcat-tower rollback` |

The bottom line shows the keys that work where you are, and you can click them. The help also explains the
[signs](commands.md#the-signs).

## Before anything starts

<p align="center">
  <img alt="The page that opens before a deployment. At the top are its fields: the image, the nodes, when to start, how many nodes at once, how many canary nodes, what to do after the canary, and a note. Below is the plan: 9 nodes that run the previous image, 5 of them with jobs that will be waited for, a download of 14G, and the commands of xCAT and Slurm that would run. At the bottom is the equivalent command line." src="assets/deploy.png">
</p>

Every key that changes something opens a page like this first.

- The fields at the top are the options. <kbd>↑</kbd> <kbd>↓</kbd> move between them, <kbd>←</kbd> <kbd>→</kbd> change a
  choice, and names and numbers are typed. An empty field shows the default that applies.
- The plan below them is updated after every change.
- The command line at the bottom does the same thing. You can copy it into a script or a ticket.
- <kbd>Enter</kbd> starts it once the plan is complete. Three things need more than that: to power nodes off, type how
  many there are, to cancel running jobs, type how many nodes have some, and to delete an image, type `yes`. Changing
  another field clears that again.
- An image cannot be deleted while some nodes do not answer. The page then has a field for nodes to ignore.
- <kbd>Esc</kbd> goes back without doing anything.

In the demo, <kbd>Enter</kbd> only tells you that nothing was started.

## A running deployment

<p align="center">
  <img alt="The page of a running deployment, 6 min 45 s after it started. A band shows the progress: 11 of 25 nodes are ready and 1 has failed. Below it each state has a line with a sign for each of its nodes: ready, failed, getting ready, starting, draining and waiting. The failed line is selected, and on the right is the node and the reason: /scratch is not mounted. At the bottom left are the nodes whose state changed most recently." src="assets/progress.png">
</p>

The band fills up as nodes become ready. Below it is a line for each state with a sign for each of its nodes, and next
to them are the names of the nodes on the selected line. If some nodes have failed, that line is selected when the page
opens, and the reasons are shown. <kbd>Enter</kbd> lists the nodes. **Recent** shows the latest changes.

Closing the page or the program does not stop the task. Any terminal on the management node can open the same page.

## Images

<p align="center">
  <img alt="The Images page. Below each osimage are its builds, the newest first, each with the number of nodes that are assigned it, its state, its age and its size. On the right are the details of the selected build, with its IMAGEUUID, its folder and a sign for each of its nodes." src="assets/images.png">
</p>

Below each osimage are the images that were built from it, the newest first.

## In any terminal

| | |
|:---|:---|
| Size | designed for 80 columns and 24 rows, and works down to 60 by 16. From 110 columns on, the details of the selected line are shown next to the list. In a narrower terminal, <kbd>Enter</kbd> opens those of a node or a task, and `xcat-tower show` has those of an image |
| Background | xcat-tower asks the terminal for its background color and blends the lines, keys and selection into it, so they fit a black, gray, blue or white one. If your terminal does not answer, set [`[screen] theme`](settings.md#the-rest) |
| Colors | blue is fine, light blue is in progress, yellow is pending, red needs attention. Every state has a sign as well, so the screen also works with 16 colors, and in black and white with `NO_COLOR` |
| Signs | `--ascii` uses only ASCII characters, for example on a serial console. In a locale without UTF-8 this is the default |
