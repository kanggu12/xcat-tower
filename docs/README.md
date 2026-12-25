<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img alt="xcat-tower" src="assets/logo-light.svg" width="300">
  </picture>
</p>

# Documentation

| Guide | What it covers |
|:---|:---|
| [Install and set up](install.md) | requirements, installing with and without internet access, first steps, the first image and rollout, several management nodes, updating, removing it |
| [Images](images.md) | why every build is an osimage of its own, building, modifying and comparing images, images built by other means, deleting images |
| [Rollouts](rollout.md) | what a deployment does, canary nodes, jobs, failures, rolling back, tasks, power, nodes without a BMC, service nodes, protected nodes |
| [Watching and hooks](watch.md) | alerts, a timer, Prometheus, your own commands at certain points, finding out why a node does not boot |
| [Settings](settings.md) | the files, an example, and every setting |
| [The screen](screen.md) | its pages and keys, and the plan before anything starts |
| [Commands](commands.md) | every command and option, the signs, exit statuses, use in scripts |
| [Output for programs](formats.md) | the JSON output of each command, and the codes of reasons |
| [Internals](internals.md) | the layers, how a rollout is decided, the records, how an image is built and deleted, the tests, what it was tried with |
| [Third-party notices](THIRD_PARTY_NOTICES.md) | the libraries that xcat-tower is built from and the font of its logo, with their licenses |

For working on the code, see [CONTRIBUTING](../.github/CONTRIBUTING.md).
