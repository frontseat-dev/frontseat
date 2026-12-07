//! The cases the closure is held to Redocly by, each written to be hard
//! to read, and Redocly's own closure of each, for
//! `differs_from_redocly_nowhere`.
use std::path::Path;
use std::process::Command;

/// Each case: its name, and its files, `openapi.yaml` the spec.
pub(crate) const CASES: &[(&str, &[(&str, &str)])] = &[
    (
        "instances, examples, mappings, extensions and text",
        &[
            (
                "Fish",
                r#"Fish:
  type: object
"#,
            ),
            (
                "birds/bird",
                r#"type: object
"#,
            ),
            (
                "body.yaml",
                r#"type: object
description: body.yaml
"#,
            ),
            (
                "cat.yaml",
                r#"type: object
description: cat.yaml
"#,
            ),
            (
                "const.yaml",
                r#"type: object
description: const.yaml
"#,
            ),
            (
                "default.yaml",
                r#"type: object
description: default.yaml
"#,
            ),
            (
                "desc.md",
                r#"# Hello
"#,
            ),
            (
                "dog.yaml",
                r#"type: object
description: dog.yaml
"#,
            ),
            (
                "enc-header.yaml",
                r#"type: object
description: enc-header.yaml
"#,
            ),
            (
                "enum.yaml",
                r#"type: object
description: enum.yaml
"#,
            ),
            (
                "ex-example.yaml",
                r#"type: object
description: ex-example.yaml
"#,
            ),
            (
                "ex-external.json",
                r#"{"a":1}
"#,
            ),
            (
                "ex-ref.yaml",
                r#"type: object
description: ex-ref.yaml
"#,
            ),
            (
                "ex-value.yaml",
                r#"type: object
description: ex-value.yaml
"#,
            ),
            (
                "examples-array.yaml",
                r#"type: object
description: examples-array.yaml
"#,
            ),
            (
                "ext.yaml",
                r#"type: object
description: ext.yaml
"#,
            ),
            (
                "named-example.yaml",
                r#"type: object
description: named-example.yaml
"#,
            ),
            (
                "openapi.yaml",
                r#"openapi: 3.1.0
info: {title: t, version: '1', description: {$ref: 'desc.md'}, x-logo: {$ref: 'ext.yaml'}}
paths:
  /p:
    get:
      responses:
        default: {$ref: 'resp.yaml'}
      requestBody:
        content:
          application/json:
            schema: {$ref: 'body.yaml'}
            example: {$ref: 'ex-example.yaml'}
            examples:
              one: {$ref: 'ex-ref.yaml'}
              two: {value: {$ref: 'ex-value.yaml'}}
              three: {externalValue: 'ex-external.json'}
            encoding:
              default: {headers: {X: {$ref: 'enc-header.yaml'}}}
components:
  schemas:
    Pet:
      oneOf: [{$ref: dog.yaml}]
      discriminator: {propertyName: kind, mapping: {cat: cat.yaml, fish: Fish, bird: 'birds/bird'}}
      default: {$ref: 'default.yaml'}
      const: {$ref: 'const.yaml'}
      enum: [{$ref: 'enum.yaml'}]
      examples: [{$ref: 'examples-array.yaml'}]
      properties:
        example: {$ref: 'prop-example.yaml'}
    example: {$ref: 'named-example.yaml'}
"#,
            ),
            (
                "prop-example.yaml",
                r#"type: object
description: prop-example.yaml
"#,
            ),
            (
                "resp.yaml",
                r#"description: ok
"#,
            ),
            (
                "unrelated.yaml",
                r#"type: object
description: unrelated.yaml
"#,
            ),
        ],
    ),
    (
        "pointers, chains, local references and typed maps",
        &[
            ("Y.JSON", r#"{"type":"object"}"#),
            (
                "chain.yaml",
                r#"$ref: 'chain2.yaml'
"#,
            ),
            (
                "chain2.yaml",
                r#"type: string
"#,
            ),
            (
                "enc-enum.yaml",
                r#"type: string
description: enc-enum
"#,
            ),
            (
                "enc-example.yaml",
                r#"type: string
description: enc-example
"#,
            ),
            (
                "frag-unreached.yaml",
                r#"type: string
"#,
            ),
            (
                "frag.yaml",
                r#"One: {type: string}
Two: {$ref: 'frag-unreached.yaml'}
"#,
            ),
            (
                "hdr-default.yaml",
                r#"type: string
description: hdr-default
"#,
            ),
            (
                "local-deep.yaml",
                r#"type: string
description: local-deep
"#,
            ),
            (
                "local-into.yaml",
                r#"components:
  schemas:
    B: {$ref: '#/components/schemas/C'}
    C: {properties: {d: {$ref: 'local-deep.yaml'}}}
    Unreached: {$ref: 'local-unreached.yaml'}
"#,
            ),
            (
                "local-unreached.yaml",
                r#"type: string
description: local-unreached
"#,
            ),
            (
                "openapi.yaml",
                r#"openapi: 3.0.3
info: {title: t, version: '1'}
paths:
  /p:
    parameters:
      - name: q
        in: query
        schema: {$ref: 'frag.yaml#/One'}
        example: {$ref: 'param-example.yaml'}
    post:
      requestBody:
        content:
          multipart/form-data:
            schema: {type: object}
            encoding:
              example: {headers: {X: {$ref: 'enc-example.yaml'}}}
              enum: {headers: {Y: {$ref: 'enc-enum.yaml'}}}
      responses:
        '200':
          description: ok
          headers:
            default: {$ref: 'hdr-default.yaml'}
          content:
            application/json:
              schema:
                type: object
                example: {$ref: 'schema-example.yaml'}
                properties:
                  a: {$ref: 'chain.yaml'}
                  b: {$ref: 'local-into.yaml#/components/schemas/B'}
components:
  schemas:
    Pet:
      discriminator: {propertyName: k, mapping: {x: '#/components/schemas/X', y: 'Y.JSON'}}
      oneOf: [{$ref: '#/components/schemas/X'}]
    X: {type: object}
"#,
            ),
            (
                "param-example.yaml",
                r#"type: string
description: param-example
"#,
            ),
            (
                "schema-example.yaml",
                r#"type: string
description: schema-example
"#,
            ),
        ],
    ),
    (
        "extensions, loops, names with spaces and named schemas",
        &[
            (
                "const.yaml",
                r#"type: string
description: const
"#,
            ),
            (
                "ext-tags.yaml",
                r#"type: string
description: ext-tags
"#,
            ),
            (
                "items-list.yaml",
                r#"type: string
description: items-list
"#,
            ),
            (
                "loop-a.yaml",
                r#"$ref: 'loop-b.yaml'
"#,
            ),
            (
                "loop-b.yaml",
                r#"properties: {next: {$ref: 'loop-a.yaml'}}
"#,
            ),
            (
                "my pet.yaml",
                r#"type: string
"#,
            ),
            (
                "named-ref.yaml",
                r#"type: string
description: named-ref
"#,
            ),
            (
                "named-value.yaml",
                r#"type: string
description: named-value
"#,
            ),
            (
                "openapi.yaml",
                r#"openapi: 3.1.0
info: {title: t, version: '1'}
x-tags: {$ref: 'ext-tags.yaml'}
paths:
  /a: {$ref: 'paths/a.yaml'}
components:
  schemas:
    Loop: {$ref: 'loop-a.yaml'}
    Spaced: {$ref: 'my pet.yaml'}
    WithX:
      type: object
      x-default: {default: {$ref: 'x-default.yaml'}}
      properties:
        default: {$ref: 'prop-default.yaml'}
        enum: {$ref: 'prop-enum.yaml'}
      items: [{$ref: 'items-list.yaml'}]
      const: {$ref: 'const.yaml'}
  examples:
    Named: {summary: s, value: {$ref: 'named-value.yaml'}}
    Other: {$ref: 'named-ref.yaml'}
"#,
            ),
            (
                "path-schema.yaml",
                r#"type: string
description: path-schema
"#,
            ),
            (
                "paths/a.yaml",
                r#"get:
  responses:
    '200': {description: ok, content: {text/plain: {schema: {$ref: '../path-schema.yaml'}}}}
"#,
            ),
            (
                "prop-default.yaml",
                r#"type: string
description: prop-default
"#,
            ),
            (
                "prop-enum.yaml",
                r#"type: string
description: prop-enum
"#,
            ),
            (
                "x-default.yaml",
                r#"type: string
description: x-default
"#,
            ),
        ],
    ),
];

/// Redocly's closure of a case, each file by its path in the case,
/// sorted: the spec, and each file whose taking away changes what
/// `redocly bundle` makes of it, or has it fail.
pub(crate) fn redocly(name: &str, case: &[(&str, &str)]) -> Vec<String> {
    let base = std::env::temp_dir().join(format!(
        "openapi-differential-{}-{}",
        std::process::id(),
        name.replace(|c: char| !c.is_ascii_alphanumeric(), "-")
    ));
    let bundle = |without: Option<&str>| -> (bool, Vec<u8>) {
        let dir = base.join(without.unwrap_or("all").replace('/', "_"));
        let _ = std::fs::remove_dir_all(&dir);
        for (path, content) in case {
            if Some(*path) != without {
                let file = dir.join(path);
                std::fs::create_dir_all(file.parent().unwrap()).unwrap();
                std::fs::write(file, content).unwrap();
            }
        }
        let out = dir.with_extension("bundled.yaml");
        // Run from the crate, so that a mise shim finds the repository's
        // pin; the case is named by its path.
        let ran = Command::new("redocly")
            .arg("bundle")
            .arg(dir.join("openapi.yaml"))
            .arg("-o")
            .arg(&out)
            .current_dir(env!("CARGO_MANIFEST_DIR"))
            .env("REDOCLY_TELEMETRY", "off")
            .env("REDOCLY_SUPPRESS_UPDATE_NOTICE", "true")
            .output()
            .expect("the redocly this test holds the plugin to is not found");
        (
            ran.status.success(),
            std::fs::read(&out).unwrap_or_default(),
        )
    };
    let all = bundle(None);
    assert!(all.0, "{name}: Redocly does not bundle the case whole");
    let mut reached = vec!["openapi.yaml".to_string()];
    for (path, _) in case {
        if *path != "openapi.yaml" && bundle(Some(path)) != all {
            reached.push(path.to_string());
        }
    }
    reached.sort();
    let _ = std::fs::remove_dir_all(Path::new(&base));
    reached
}
