# Helm plugin

A directory that holds a `Chart.yaml` is a Helm chart, named as its
`Chart.yaml` names it (a project of the kind `helm-chart`). A chart
beneath another chart's `charts/` is part of that chart, as Helm reads
it, and no project of its own; a directory named `charts` that no chart
holds is any directory.

```yaml
# frontseat.yaml
plugins:
  helm: {}
```

```toml
# mise.toml
[tools]
helm = "4.3.1"
```

## Actions

| Action | Kind | Command | Reads |
|---|---|---|---|
| `lint` | check | `helm lint --strict .` | the chart's files, and what it depends on |
| `template` | check | `helm template .` | the same |
| `lint/<name>` | check | `helm lint --strict --values ci/<name>-values.yaml .` | the same |
| `template/<name>` | check | `helm template --values ci/<name>-values.yaml .` | the same |

A chart is checked with the values files of its `ci/`, as chart-testing
(`ct lint`, `ct install`) finds them: each file `ci/*-values.yaml`, and
nothing beneath `ci/`'s own directories, is linted and rendered with
that file alone, by `lint/<name>` and `template/<name>`, named for what
comes before `-values.yaml`. A chart that has one is not checked bare,
as chart-testing does not; one that has none is checked bare, by `lint`
and `template`. A name before `-values.yaml` that could be no piece of an
action's name (empty, `.` or `..`, or holding anything but letters, digits and
`. _ + @ -`) names its checks with each byte it may not hold written `~` and
its two hex digits (`ci/a b-values.yaml` is `lint/a~20b`), and an empty one
`~`, so that every file chart-testing takes is checked, and no two alike. Each
check reads the whole chart, `ci/` with it, as Helm loads it: a template may
read any file Helm does not ignore.

`helm lint` is a check: each error and warning it prints (`--strict`
fails on a warning) is a finding (`helm/lint`). Helm names a template by
the chart's name, `[ERROR] templates/: parse error at
(web/templates/a.yaml:2): ...`, and the finding is at that file and line
of the chart's directory, wherever it is in the repository; a finding of
a file Helm names without a line is at the file, and one of the chart's
directory at its `Chart.yaml`. Information (`[INFO]`) is no finding.

`helm template` renders the chart as an install would, with no cluster,
and fails where it cannot; what it could not render is a finding
(`helm/template`) at the template it names. Its output is not checked
against Kubernetes' schemas: kubeconform needs the schemas, which are
fetched from the network, and is not run yet.

## Dependencies

Helm reads a chart's dependencies from `Chart.yaml`, or from
`requirements.yaml` where that says some (null there says none), and its
lock from `Chart.lock`, or from `requirements.lock` where that is there,
as Helm's loader reads them; a file that holds no document is read as
empty, as Helm reads it.

A chart is provided by its directory (`helm:<directory>`, `helm:.` at the
repository's root), not its name: two charts of one name, in two
directories, are two charts.

- **None**: the chart is served.
- **In the chart's own `charts/`** (a dependency with no repository, a
  `file://` directory beneath `charts/`, or, where the chart holds no
  lock, one fetched from outside whose chart the checkout holds there
  already): they are the chart's files, and served.
  A `file://` directory within the chart and not beneath its `charts/` is
  refused (`invalid-manifest`): Helm looks for a dependency in `charts/`
  alone.
- **Another chart of the repository, by `file://`**: served. The chart
  requires it (by its directory, at the line that names it, at the
  version the lock resolved it to), and its lint and template are handed
  that chart's files into `charts/<name>/`, where Helm looks for it; what
  the checkout holds there of it, a copy or the archive `helm dependency
  build` leaves (`charts/<name>-<version>.tgz`), is not read. A finding of
  its templates, which Helm names by the dependency's alias where it has
  one, is at its own directory. The directory must hold a chart of the
  name the dependency says, and that chart may depend on nothing outside
  its own directory, nor on a chart fetched from outside unless it holds a
  lock to fetch it from (`transitive-dependencies-not-served`): what it
  depends on would be handed beside it, where Helm does not look, and
  Helm renders a dependency without its own dependency that is missing,
  saying nothing. What its own fetch left is handed with it.
- **Fetched from outside** (`oci://`, an `https` or `http` repository),
  where the chart holds its lock (`Chart.lock`, or `requirements.lock`):
  served. The action `fetch` runs `helm dependency build .` on a worker
  that reaches the network, given the chart's `Chart.yaml`, its lock and
  any `requirements.yaml`, and nothing else, so that only a change to them
  fetches again. Helm holds the lock to the dependencies the chart says,
  and refuses one that is not; fetches each at the version the lock says;
  and leaves them in `charts/`. A chart repository over HTTP is told to
  Helm by its own file of repositories, which a shared fetch writes into
  the action's home and which reaches nothing; an OCI registry needs no
  telling. Lint and template read `charts/` as the fetch left it, and
  nothing the checkout holds there; a chart that depends on this one is
  handed it with what its fetch left. A worker reaches only the hosts the
  grid lets it (the local stack's are
  `stack/image/rootfs/etc/frontseat/egress-hosts`): a fetch from another
  fails, and Helm's error names it. Beside a fetch, refused by name: a
  repository named by an alias of a machine's own Helm (`@stable`,
  `alias:stable`; `repository-aliases-not-served`), a dependency on a
  chart of this repository by `file://` (`fetched-beside-local-not-served`)
  and a chart the checkout holds in `charts/` as a directory
  (`fetched-beside-held-not-served`).
- **Fetched from outside, with no lock**: where `charts/` holds no chart
  Helm loads (a directory or a `.tgz` archive whose name begins with
  neither `_` nor `.`), refused by name, `remote-dependencies-not-served`.
  Where it holds one, Helm knows it by the name inside it, and its lint
  and template fail where none is the dependency.

Not held: the lock's digest of the dependencies is held to `Chart.yaml`
only where a fetch runs, as Helm holds it only when it builds them (`helm
dependency build`); a lock names a version and no digest of a chart, so
a version a repository or a registry serves again with other bytes is
fetched as it is served; a `name` that `requirements.yaml` gives the chart is not read; a
copy of a `file://` dependency the checkout holds in `charts/` is left out
of what Helm reads by its file's name, not by the name inside it; two repositories of a workspace with a chart in the same
directory provide one coordinate twice: each repository's charts are given
their own, and a chart of a third repository that requires it is refused.

Not served yet: fetching with no lock, a chart repository or registry that asks who
fetches, and checking a render against Kubernetes'
schemas.

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `repository` | string | `` | the repository or an entity | An OCI destination such as `oci://ghcr.io/example/charts`. Enables OCI push and packaging in development. Production always packages the chart. |
| `release-app-version` | bool | `false` | the repository or an entity | Set the packaged chart's appVersion to the release version. The default preserves the chart's declared appVersion. |

The chart packages the same inputs as its template action. Helm writes the release version into the chart and the package action leaves `<chart>.tgz`. With a repository configured, the publish action runs `helm push` with that archive in the directory of its Component's artifacts. Helm uses its registry credentials and falls back to Docker credentials. The publisher requests `HELM_REGISTRY_CONFIG` and `DOCKER_CONFIG` from the daemon’s allowed publish environment. A development build uses Frontseat's development version.
