# gib plugin

Builds container images with [gib](https://github.com/jbadeau/gib), a
daemonless builder that reads Jib CLI's build file, `jib.yaml`, as Jib does.
The Rust plugin uses the shared SDK for strict YAML, source tracking, errors
and the plugin ABI. `template.rs` fills a build file's parameters as gib does;
`build_file.rs` reads what a build file names;
`actions.rs` declares the fetch and the build; `plugin.rs` implements
discovery. The common real-Wasm conformance harness uses independent fixtures
under `testdata/`.

## What it builds

A directory that holds `jib.yaml`, the build file gib reads where it is told
none, is a project of kind `jib-image`. A build file of another name is not
looked for.

Its action `package` runs, in the directory,

```
gib build --build-file jib.yaml --target tar://<tarball> --name image
```

with the gib the repository pins in mise, and leaves the image as one
tarball, named for the directory from the repository's root with each `/` a
`-` (`svc/api/jib.yaml` writes `svc-api.tar`; `image.tar` at the repository's
root): a `docker save` archive, or an OCI image layout where the build file
says `format: OCI`, as gib writes them. It is what the project ships (the
contract's action kind `Package`): a release lists the tarball as one of its
artifacts. The image in the tarball is named `image` whatever the directory.

The build reaches nothing. It reads the build file, what the image starts
from (`from.image`) and every file and directory a layer copies
(`layers.entries[].files[].src`), each relative to the directory. A path of
the directory is read as the checkout lists it: a directory a layer copies is
read with every file the checkout lists beneath it, whatever its `includes`
and `excludes` keep of it, so a change to any such file builds the image
again, and a change to nothing it names builds nothing. The checkout lists
no hidden directory (one whose name begins with `.`), no file or directory
its ignore files ignore and no empty directory, and the build is given
none of them. Jib's defaults make the image the same for the same files:
every file dated one second after the epoch, the image created at the epoch.
Whatever else the build file says is gib's to read, and gib fails the build
where it would fail: an archive layer, a property it refuses. A layer that
names a path the checkout does not hold is what another project's action
leaves there, as below, and is refused by name where no project leaves it.

The build file is read as gib reads it: its parameters filled first, as gib
fills them (a port of gib's own `gib/buildfile/template.go`, held to gib's
golden of what Jib makes of each case), with `os` and `arch` supplied when the catalog selects a platform. `${name:-default}` is its default, `$${name}` the text `${name}`,
and `${name}`, which gib cannot fill, is refused by name
(`unfilled-parameter`), without what gib says of it, which repeats the
file's text.

### A base of a registry

A base image of a registry is named by its digest
(`<image>@sha256:<digest>`, or `sha384` or `sha512`), so that it is the
same bytes every time. A fetch, `fetch/base`, the one action of the image
that reaches the network, runs

```
gib pull --platform <platform> -- <image>@sha256:<digest> <tarball>
```

with the gib the repository pins, for the platform gib builds for: the
first of the build file's `from.platforms`, or Jib's `linux/amd64`. Of an
index, it is the index's image for that platform. gib pulls it through the
mirrors the worker's registries.conf names
([containers-registries.conf(5)](https://github.com/containers/image/blob/main/docs/containers-registries.conf.5.md),
where Podman reads it), each held to the digest, and writes the tarball
`crane pull` writes, byte for byte, whichever place its bytes came from. A
repository that pins a gib older than 0.7.0, which has no `pull`, pulls
the same tarball with the crane it pins, `crane pull` in `gib pull`'s
place, and with no mirror; there, a base of `sha384` or `sha512` needs
crane 0.22.1 or later, and an older crane is refused it (`old-crane`). The
fetch leaves the base in its
home, and the build reads it there in place of the registry
(`gib build --from tar://<tarball>`): gib makes the same image of the same
bytes, whether it pulled them or was given them. Only public images are
pulled: no credential is given to the fetch. A worker that pulls one reaches
the registry's hosts only where the grid lets its egress slots reach them:
the local stack's reach Docker Hub, ghcr.io, quay.io, cgr.dev and gcr.io,
each by the hosts it was seen to serve from here (Not held, below); a base
of another registry fails its fetch there, unreached. registry.k8s.io is not
reached: it sends each client to the hosts of the region that answers it,
one of 22 of Artifact Registry's or, from inside AWS, one of 31 S3 buckets,
which its own deployment says (kubernetes/k8s.io,
`infra/gcp/terraform/modules/oci-proxy`) and changes.

### What another image leaves

A path beside the directory (`../base/base.tar`) that the checkout does not
hold is what another project's action leaves there. The image requires it by
its path from the repository's root (`file:base/base.tar`), at the line the
build file names it on, and is handed it where it is, built after it. One
that no project of the workspace provides is refused by name before anything
runs (`graph/file-provided-by-nothing`), at that line. Each
image provides its tarball so, and one image is built from another, or
copies it into a layer, by naming its tarball. A path beside the directory
that the checkout holds (`../shared/config.yaml`) is read of the repository,
which the build is then given whole, as gib reads it in the checkout: the
build is kept by what gib touched of it, so a change to another file of the
repository builds nothing again. Such a build is given nothing of the checkout
where another action leaves what it makes, nor of generated source not
handed to it: a file the checkout holds there that a layer copies, of its
own directory or of one beside it (`../shared`, which the image says it
reads of the repository, `WholeRepository.reads`), is refused before the
image is built, naming the file and that action or generator, and never
left out of the image. One that nothing
leaves is not
there when gib runs, and the build fails as gib fails it. A path written
through `..` back into the directory (`../app/static` in `app`) is read as
the directory's own.

### What gib reads and Jib does not

A copy may say `extract: true`, which unpacks the tarball its `src` names
at its `dest`, as Docker's `ADD` does, or `preserve: true`, which copies a
directory as Docker's `COPY` does, its symbolic links kept as links and
its executables runnable (gib's README says each whole). They are gib's,
read from gib 0.6.0 on; a build file that says either is no longer read
by Jib. What a copy unpacks is read as any `src` is: a tarball the
checkout does not hold, as a Backstage backend's `dist/bundle.tar.gz`,
is what another project's action leaves, required by its path.

### Pins

Pin gib by its own release archives, held to the checksums of
`checksums.txt` beside them, under its own name:

```toml
# mise.toml
[tools]
gib = "0.7.0"

[tool_alias]
gib = "github:jbadeau/gib"
```

A repository that pins no tool named `gib`, or, with a gib older than
0.7.0, no `crane` where a base is pulled, is refused (`unpinned-tool`).

The build file is read by the SDK's strict YAML reader, which refuses, as
`invalid-yaml`, some YAML gib reads: a flow list closed at its key's
indentation, a second document, a tag of its own. Write the list on one line
or as a block.

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `repository` | string | `` | the repository or an entity | Registry and repository path for the published image, such as `ghcr.io/example/app`. The release version supplies the tag. |

With catalog target platforms, the plugin runs gib for each platform and supplies `os` and `arch` as build-file parameters. Each package reads its platform's base tarball and layers. The publisher gives gib the packaged tarballs in platform order to create the tagged image index. A single archive publishes the image it contains. Registry credentials can be supplied through `DOCKER_CONFIG` in the daemon's publish environment.

## Refused by name

- A base image of a registry named by a tag (`unpinned-base`): a tag moves.
  The refusal says how to pin it.
- A base image from a Docker daemon (`docker://`, `docker-base-not-served`).
- A base whose name is not written as an image's is, or whose digest gib
  and crane do not read (`invalid-base`), and a platform whose `os` or
  `architecture` is missing or no word of lowercase letters and digits
  (`invalid-platform`): each reaches the command line of what pulls it
  only in a form it reads as one.
- A base of a sha384 or sha512 digest where the repository pins a gib
  older than 0.7.0 and a crane older than 0.22.1, which reads sha256 alone
  (`old-crane`): the refusal says the version needed.
- A parameter of no default (`${name}`, `unfilled-parameter`), which gib
  fills from its command line alone, and which the target platform does not define.
- A path that is absolute, that climbs after it descends (`a/../b`), or that
  leaves the repository (`path-outside-repository-not-served`).
- A layer of the repository's root, or of `.frontseat` there
  (`repository-root-layer-not-served`): an action's root holds Frontseat's
  tools and home there, and no version control, so gib would copy otherwise
  than in the checkout.
- A base or a layer that is the tarball the image is written to
  (`read-tarball-not-served`), and a base that is a directory, the image's
  own (`tar://`, `tar://.`) or one the checkout holds in it
  (`directory-base`).
- A layer or a base that is hidden, or beneath a hidden directory, where the
  checkout lists nothing of it (`hidden-path-not-served`), in the directory
  or beside it: the checkout lists no hidden directory, so an action is
  given none, and nothing provides one beside. A hidden file the checkout
  lists is read.
- A copy that says `extract` or `preserve` where the repository pins a
  gib older than 0.6.0 (`unsupported-copy-version`), at the line that
  says it.
- A build file that is not YAML of the form gib reads (`invalid-yaml`),
  said in the plugin's words and not the YAML reader's.
- Without a catalog platform override, several `from.platforms` (`platforms-not-served`): gib writes no tarball of
  an image for several platforms.

Each refusal says the field and the line of the build file it is about,
never what is written there.

## What is not built

- Two repositories of one workspace whose images are at one path: each
  provides its tarball by its path from its repository's root, and a
  coordinate two projects provide refuses the workspace.
- What the checkout lists nothing of, beneath what a layer copies: a hidden
  directory (`static/.well-known`), an ignored file or directory, and an
  empty directory. gib on the grid copies none of them, where gib in the
  checkout does, and the plugin, which sees only what the checkout lists,
  cannot see them to refuse them. A layer or a base that names a hidden
  directory, or a path beneath one, is refused (`hidden-path-not-served`);
  one that names an ignored path is not given it, and gib fails there.

## Not held

- That the registries the local stack's egress slots reach still serve from
  the hosts it lists: a registry may move its storage, and only Docker Hub is
  pulled from by a spec. The others' hosts are held to the list alone
  (`stack/local/egress_test.go`).
- That a base is no directory, where the checkout lists nothing beneath it:
  `directory-base` refuses a directory the checkout lists files beneath, and
  one that holds only hidden or ignored files, or nothing, is taken for a
  tarball and fails on the worker, where gib finds none.
