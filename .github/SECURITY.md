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

- anything that has it delete an image, a folder or a file that it did not show before;
- anything that restarts a node, or takes it out of the scheduler, that is not in the plan that somebody agreed to;
- a user of a node, a job or an image that can have it run a command on the management node or on other nodes;
- a name, a log or an answer of a node that sends control codes to the terminal, or that makes it hang or run out of
  memory;
- records or settings that somebody other than root can change and that it goes by all the same.

It opens no connection of its own. What it asks and does goes through the commands of xCAT, of Slurm and of the site,
and through ssh as xCAT set it up. [Internals](../docs/internals.md) has how a deletion keeps to its folder.
