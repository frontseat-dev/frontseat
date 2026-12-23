# [Frontseat](https://www.frontseat.dev)

**A build orchestrator for the AI age.**

Agents write code at machine speed. Your builds should keep up. Frontseat gives every agent and developer the freedom to build, test and experiment at full speed, without slowing each other down.

- **Build less. Move faster.** Frontseat builds only what changed and shares results across your team. No duplicated work, no stale results. Just fast, correct builds that get smarter with every run.

- **Your tools. Supercharged.** Keep your existing compilers, linters and test runners. Frontseat works with the project files you already have, and asks your project's own tool what the project is made of where only that tool can say. No new build language, no migrations, no rewrites.

- **One agent or a hundred.** Give every agent its own isolated workspace for any repository or branch. Run locally, in containers or virtual machines, with the same seamless experience everywhere. Everyone builds, tests and experiments independently, without getting in each other's way.

- **Let agents loose. Not your secrets.** Every build runs in an isolated sandbox with access only to what it needs. Agents can experiment freely while your machines and credentials stay safely out of reach.

- **Many repos. One connected world.** Frontseat uses your developer portal's software catalog, with [Backstage](https://backstage.io/) as the default format, to connect dependencies across repositories. Get monorepo ergonomics without the monorepo, while every team keeps its own code and ownership.

- **Bring your infrastructure along.** Frontseat speaks Bazel's Remote Execution API (REAPI), giving you the freedom to run your own build infrastructure or use managed services like [BuildBuddy](https://www.buildbuddy.io/) and [EngFlow](https://www.engflow.com/). Your builds, your infrastructure, your choice.

## Get started

**More agents. More code. No more waiting.**

AI is changing how software gets written. Frontseat changes how it gets built.

Get started at [frontseat.dev](https://www.frontseat.dev).

`frontseat build` and `frontseat test` show live progress in your terminal.
See [build output](docs/command-line.md#following-a-build-or-test) for CI logs,
per-action details and JSON events.

Everything a repository writes for Frontseat is in the [configuration reference](docs/configuration.md).

## Community

- **Go SDK:** Calling Frontseat from your own programs? See the [Go SDK](sdk/go/README.md).
- **Contributing:** Want to help build Frontseat? See [CONTRIBUTING.md](CONTRIBUTING.md).
- **Security:** Found a vulnerability? Please report it privately following [SECURITY.md](SECURITY.md), not through public issues.
- **License:** [Apache License 2.0](LICENSE).
