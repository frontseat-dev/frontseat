# gib plugin

Builds container images with [gib](https://github.com/jbadeau/gib), a
daemonless builder that reads Jib CLI's build file, `jib.yaml`, as Jib does.
The Rust plugin uses the shared SDK for strict YAML, source tracking, errors
and the plugin ABI. `build_file.rs` reads what a build file names;
`actions.rs` declares the build; `plugin.rs` implements discovery. The common
real-Wasm conformance harness uses independent fixtures under `testdata/`.

## What it builds

A directory that holds `jib.yaml`, the build file gib reads where it is told
none, is a project of kind `jib-image`. A build file of another name is not
looked for.

It has one action, `package`, which runs, in the directory,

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

The build reaches nothing. It reads the build file, the tarball the image
starts from (`from.image: tar://<path>`) and every file and directory a
layer copies (`layers.entries[].files[].src`), each relative to the
directory. A directory a layer copies is read whole, whatever its `includes`
and `excludes` keep of it, so a change to any file beneath it builds the
image again, and a change to nothing it names builds nothing. Jib's
defaults make the image the same for the same files: every file dated one
second after the epoch, the image created at the epoch. Whatever else the
build file says is gib's to read, and gib fails the build where it would
fail: a layer that names a path that is not there, an archive layer, a
property it refuses, two `from.platforms`.

The build file is read by the SDK's strict YAML reader, which refuses, as
`invalid-yaml`, some YAML gib reads: a flow list closed at its key's
indentation, a second document, a tag of its own. Write the list on one line
or as a block.

Pin gib by its own release archives, held to the checksums of
`checksums.txt` beside them, under its own name:

```toml
# mise.toml
[tools]
gib = "0.4.0"

[tool_alias]
gib = "github:jbadeau/gib"
```

A repository that pins no tool named `gib` is refused (`unpinned-tool`).

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  gib: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.

## Not served yet, each refused by name

What a build file says that is valid and not built yet is refused
`UNIMPLEMENTED`, each by a reason of its own:

- A base image from a registry, named by tag or by digest
  (`registry-base-not-served`): nothing fetches one yet. An image starts from
  `scratch`, from no `from` at all, or from a tarball the repository holds
  (`tar://`).
- A base image from a Docker daemon (`docker://`, `docker-base-not-served`).
- A parameter (`${...}` anywhere in the file, comments too,
  `parameters-not-served`), which gib fills from its command line, and which
  no action is given. A `$${...}`, which gib reads as the text `${...}`, is
  refused alike.
- A path that is absolute or has a `..` part (`path-outside-project-not-served`),
  which reads what is not beneath the directory.
- A layer of the repository's root, or of `.frontseat` there
  (`repository-root-layer-not-served`): an action's root holds Frontseat's
  tools and home there, and no version control, so gib would copy otherwise
  than in the checkout.
- A base or a layer that is the tarball the image is written to
  (`read-tarball-not-served`).

## What is not built

- An image from what another action builds: a layer copies files of the
  checkout, and a path another action writes, a program another plugin
  compiles, is not there when gib runs, so the build fails.
- An image for several platforms: gib writes no tarball of one (a build file
  that names two `from.platforms` fails the build, as gib fails it), and the
  plugin builds no image for each platform a catalog names.
- Pushing an image to a registry.
- An empty directory beneath what a layer copies: only files are given to
  the build, so gib on the grid copies no entry for it, where gib in the
  checkout does.
