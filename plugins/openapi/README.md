# OpenAPI plugin

An OpenAPI spec is a project: the spec, and every file its references
reach, which a plugin that reads the spec requires and is handed. The
plugin runs nothing and declares no action; a plugin that lints,
bundles or generates from a spec requires it by its coordinate, as
the Redocly plugin (`plugins/redocly`) and the openapi-generator plugin
(`plugins/openapi-generator`) do.

A directory holds one spec. It is the file an API entity of the
directory's `catalog-info.yaml` names, where the entity's `spec.type` is
`openapi`: its `spec.definition`, a path from the catalog file, or
Backstage's `$text` substitution of one. The definition names a file
beside the catalog file. Where no entity names one, it is the
directory's `openapi.yaml`, `openapi.yml` or `openapi.json`, where that
file says `openapi` or `swagger` at its top; a file of the name that does
not is no spec. The project is named for the entity, or for its
directory.

```yaml
# orders/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: API
metadata:
  name: orders-api
spec:
  type: openapi
  lifecycle: production
  owner: team-orders
  definition: openapi.yaml
```

The project provides `openapi:<path of the spec in the repository>`
(`openapi:orders/openapi.yaml`), handing over the input set `spec`: the
spec and the files of its `$ref` closure, and nothing else of its
directory, so a change to a file the closure does not reach changes
nothing that requires the spec. Every file is read through the host, so
a change to any of them has the spec read again.

The closure is Redocly's: the plugin follows what Redocly's resolver
follows (`@redocly/cli` 2.77.0), and its tests hold it to Redocly itself,
case by case (`differs_from_redocly_nowhere`, run with the Redocly this
repository pins):

- A `$ref` is followed from the file it is written in, to the node its
  JSON Pointer names, and the rest of that file is not looked into.
- An `externalValue`, and a value of a discriminator's `mapping` that
  reads as a reference (`#…`, `./…`, `../…`, a `/`, or a name ending in
  `.yaml`, `.yml` or `.json`), are references too.
- What is followed is walked as what refers to it: of a schema,
  `default` and `const` are not looked into, nor the lists `enum`,
  `required`, `type` and `examples`, nor an example's `value`; what any
  other key holds, an extension's and an `example` among them, is.
- A file whose name ends in `.yaml`, `.yml` or `.json` is read as a
  document; any other a reference reaches (Markdown a description
  holds) is handed over and not read.

Refused, each by name, at the file and line that says it (a JSON file
says no line), and never by repeating what the reference says, which may
hold a credential:

| What | Reason |
|---|---|
| A reference to a URL (`https://…`, any scheme) | `remote-references-not-served` |
| A reference that leaves the repository | `reference-outside-repository` |
| A reference to a file that is not there | `missing-reference` |
| A reference to a file above the spec's directory, which is in the repository | `references-outside-project-not-served` |
| An entity's definition that is not beside its catalog file | `definition-elsewhere-not-served` |
| Two specs in one directory | `several-specs-not-served` |
| An entity's definition that is no OpenAPI document | `invalid-manifest` |

A file above the spec's directory is refused because what requires the
spec would not be handed it: a project hands over an input set, which
holds files beneath the project alone, and `Project.workspace_files` are
staged for the project's own actions, of which it has none.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  openapi: {}
```
