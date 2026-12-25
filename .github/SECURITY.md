# Security

## Reporting a vulnerability

Report a security problem privately: on GitHub, open the repository's **Security** tab and choose **Report a
vulnerability**.

Say what an attacker can do, how to reproduce it, and which version you ran (a release tag or a commit). The
maintainer replies, agrees on a fix with you, and publishes an advisory with the fixed release. It credits you unless
you ask otherwise.

The latest release and `main` get security fixes.

## What matters most

xcat-tower runs as root on the management node of a cluster. Report any of these:

- anything that makes it delete an image, a folder or a file that it did not show before;
- anything that reboots a node, or drains it in the scheduler, without that being in the confirmed plan;
- a way for a user of a node, a job or an image to run a command on the management node or on other nodes;
- a name, a log or an answer from a node that sends control codes to the terminal, or that makes xcat-tower hang or run
  out of memory;
- records or settings that it uses although somebody other than root can change them.

It opens no connections of its own. Everything goes through the commands of xCAT, of Slurm and of your site, and through
ssh as xCAT has set it up. [Internals](../docs/internals.md#how-an-image-is-deleted) explains how a deletion stays within
its folder.
