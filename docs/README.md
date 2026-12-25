<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img alt="xcat-tower" src="assets/logo-light.svg" width="300">
  </picture>
</p>

# Documentation

| Guide | What it covers |
|:---|:---|
| [Install and set up](install.md) | what it needs, installing with and without the internet, the first look, the first image and rollout, several management nodes, updating, removing it |
| [Images](images.md) | why every build is an osimage of its own, building, changing and comparing them, images made by other means, deleting |
| [Rollouts](rollout.md) | what a deployment does, the first nodes, jobs, failures, taking it back, tasks, power, nodes without a BMC, service nodes, protected nodes |
| [Watching and hooks](watch.md) | what needs a look, a timer, Prometheus, commands of your own at certain times, finding out why a node does not start |
| [Settings](settings.md) | the files, an example, and every setting |
| [The screen](screen.md) | what is on it, its keys, and what comes before something is done |
| [Commands](commands.md) | every command and option, the signs, exit statuses, scripts |
| [Output for programs](formats.md) | the JSON of each command, and the codes of reasons |
| [Internals](internals.md) | the layers, how a rollout is decided, the records, how an image is made and deleted, the tests, what it was tried with |
| [Third-party notices](THIRD_PARTY_NOTICES.md) | the libraries xcat-tower is built from, and the font of its logo, with their licenses |

For working on the code, see [CONTRIBUTING](../.github/CONTRIBUTING.md).
