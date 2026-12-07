//! The files a spec's references reach: its `$ref` closure, as Redocly
//! resolves it.
//!
//! The rules are Redocly's (`@redocly/cli` 2.77.0, its openapi-core's
//! resolver, `lib/chunks/KSRBMNUH.js`), ported to the few types that
//! change what is followed, and held to Redocly itself by a differential
//! run (`differs_from_redocly_nowhere`, below):
//!
//! - A reference is an object whose `$ref` is a string, resolved against
//!   the file it is written in; what follows its `#` is a JSON Pointer to
//!   the node that is walked, and the rest of that file is not.
//! - An object's `externalValue` is a reference too, as is a value of a
//!   discriminator's `mapping` that reads as one (`#…`, `./`, `../`, a
//!   `/`, a URL, or a name ending in `.yaml`, `.yml` or `.json`).
//! - What is walked is walked with the type of the place that refers to
//!   it. Of a schema, `default` and `const` are not looked into, nor the
//!   lists `enum`, `required`, `type` and `examples`; of an example, its
//!   `value` and `dataValue`. Everything else is, `example` among it.
//! - A file whose name ends in `.yaml`, `.yml` or `.json` is read as a
//!   document; any other a reference reaches (Markdown a description
//!   holds) is an input, and not read as one.
use crate::tree::{Json, Tree, Yaml};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::resolve;
use std::collections::{BTreeMap, BTreeSet};

/// At most so many files are read for one spec: a bound on what a
/// repository can make the plugin read, far above any spec's.
pub(crate) const AT_MOST: usize = 4096;

/// The help of every refusal of a reference.
const HELP: &str =
    "Refer only to files of the repository, by a path relative to the file that refers to them.";

/// A reference that names a scheme, and so a file on the network: said
/// by where it is, never by what it says, which may hold a credential.
pub(crate) fn remote(path: &str, line: i32, what: &str) -> Error {
    Error::not_served(
        "remote-references",
        format!("{what} names a URL, and no build fetches one"),
    )
    .at_line(path, line)
    .help(HELP)
}

/// A reference that leaves the repository, said by where it is.
pub(crate) fn outside(path: &str, line: i32, what: &str) -> Error {
    Error::invalid(
        "reference-outside-repository",
        path,
        format!("{what} leaves the repository"),
        HELP,
    )
    .at_line(path, line)
}

/// A reference to a file that is not there, said by where it is.
pub(crate) fn missing(path: &str, line: i32, what: &str) -> Error {
    Error::invalid(
        "missing-reference",
        path,
        format!("{what} names a file that is not there"),
        "Add the file, or correct the reference.",
    )
    .at_line(path, line)
}

/// Whether a reference names a scheme (`https:`, `file:`), and so no
/// path of the repository: a name, then a colon, before any slash.
pub(crate) fn schemed(target: &str) -> bool {
    let Some((scheme, _)) = target.split_once(':') else {
        return false;
    };
    let mut bytes = scheme.bytes();
    bytes.next().is_some_and(|b| b.is_ascii_alphabetic())
        && bytes.all(|b| b.is_ascii_alphanumeric() || matches!(b, b'+' | b'-' | b'.'))
}

/// The directory of a path of the repository.
pub(crate) fn parent(path: &str) -> &str {
    path.rsplit_once('/').map_or("", |(directory, _)| directory)
}

/// Whether Redocly reads a file as a document, by its name: it reads
/// one ending so, and takes any other's text as it is.
fn read_as_document(path: &str) -> bool {
    path.ends_with(".yaml") || path.ends_with(".yml") || path.ends_with(".json")
}

/// Whether a value of a discriminator's mapping is a reference, as
/// Redocly's `isMappingRef` says, rather than a schema's name.
fn mapping_refers(value: &str) -> bool {
    let lower = value.to_ascii_lowercase();
    value.starts_with('#')
        || schemed(value)
        || value.starts_with("./")
        || value.starts_with("../")
        || value.contains('/')
        || [".yaml", ".yml", ".json"]
            .iter()
            .any(|end| lower.ends_with(end))
}

/// The type of a place of a spec, as far as it changes what is followed.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
enum Kind {
    /// An object of OpenAPI's own: a path, an operation, a response.
    Node,
    /// An extension or a place OpenAPI types no further: all of it is.
    Unknown,
    Schema,
    /// A map of schemas by their names.
    Schemas,
    /// A list of schemas.
    SchemaList,
    /// A map of examples by their names.
    Examples,
    Example,
    Discriminator,
}

impl Kind {
    /// What a key of an object of this kind holds, or none where it is
    /// not looked into.
    fn of(self, key: &str, value: &Tree) -> Option<Kind> {
        let list = matches!(value, Tree::List(_));
        if key.starts_with("x-") {
            return Some(Kind::Unknown);
        }
        Some(match self {
            Kind::Unknown => Kind::Unknown,
            Kind::Schemas => Kind::Schema,
            Kind::Examples => Kind::Example,
            Kind::SchemaList => Kind::Schema,
            Kind::Node => match key {
                "schema" => Kind::Schema,
                "schemas" | "definitions" => Kind::Schemas,
                "examples" if list => return None,
                "examples" => Kind::Examples,
                "example" => Kind::Unknown,
                _ => Kind::Node,
            },
            Kind::Example => match key {
                "value" | "dataValue" => return None,
                _ => Kind::Unknown,
            },
            Kind::Discriminator => Kind::Unknown,
            Kind::Schema => match key {
                "default" | "const" => return None,
                "enum" | "required" | "type" | "examples" if list => return None,
                "properties" | "patternProperties" | "$defs" | "definitions"
                | "dependentSchemas" => Kind::Schemas,
                "allOf" | "anyOf" | "oneOf" | "prefixItems" => Kind::SchemaList,
                "items" | "additionalItems" if list => return None,
                "items"
                | "additionalItems"
                | "additionalProperties"
                | "not"
                | "if"
                | "then"
                | "else"
                | "contains"
                | "propertyNames"
                | "unevaluatedItems"
                | "unevaluatedProperties"
                | "contentSchema" => Kind::Schema,
                "discriminator" => Kind::Discriminator,
                _ => Kind::Unknown,
            },
        })
    }

    /// Whether a list of this kind is looked into.
    fn lists(self) -> bool {
        !matches!(
            self,
            Kind::Schemas | Kind::Examples | Kind::Schema | Kind::Example
        )
    }
}

/// A reference as it is written: the file, its line there, and what is
/// said of it in a refusal.
struct Written<'a> {
    file: &'a str,
    line: i32,
    what: &'static str,
}

struct Closure<'a> {
    repo: &'a Repository<'a>,
    /// Each file reached, with its tree where it is read as a document.
    files: BTreeMap<String, Option<Tree>>,
    /// What has been walked: a file, a pointer and a kind.
    walked: BTreeSet<(String, String, Kind)>,
    /// What is to be walked.
    queue: Vec<(String, String, Kind)>,
}

impl Closure<'_> {
    /// Follows a reference written in a file, to a file and a pointer
    /// there, to be walked as a kind.
    fn follow(&mut self, written: &Written, reference: &str, kind: Kind) -> Result<(), Error> {
        let (target, pointer) = reference.split_once('#').unwrap_or((reference, ""));
        // An anchor (`#Name`) names a place of the file by a name of its
        // own, and reaches no other file.
        if !pointer.is_empty() && !pointer.starts_with('/') && target.is_empty() {
            return Ok(());
        }
        let file = if target.is_empty() {
            written.file.to_string()
        } else {
            if schemed(target) {
                return Err(remote(written.file, written.line, written.what));
            }
            match resolve(parent(written.file), target) {
                Some(file) if !file.is_empty() => file,
                _ => return Err(outside(written.file, written.line, written.what)),
            }
        };
        if !self.files.contains_key(&file) {
            if self.files.len() >= AT_MOST {
                return Err(Error::invalid(
                    "too-many-references",
                    written.file,
                    format!("the spec reaches more than {AT_MOST} files"),
                    "Split the spec into specs of their own.",
                ));
            }
            let tree = self.load(&file, written)?;
            self.files.insert(file.clone(), tree);
        }
        let job = (file, pointer.to_string(), kind);
        if !self.walked.contains(&job) {
            self.walked.insert(job.clone());
            self.queue.push(job);
        }
        Ok(())
    }

    /// A file a reference reaches: its tree where it is read as a
    /// document, and none where it is taken as text.
    fn load(&self, file: &str, written: &Written) -> Result<Option<Tree>, Error> {
        if !read_as_document(file) {
            return match self.repo.read(file)? {
                Some(_) => Ok(None),
                None => Err(missing(written.file, written.line, written.what)),
            };
        }
        match document(self.repo, file)? {
            Some(tree) => Ok(Some(tree)),
            None => Err(missing(written.file, written.line, written.what)),
        }
    }

    /// The references of a node of a file, walked as a kind.
    fn walk(&mut self, file: &str, node: &Tree, kind: Kind) -> Result<(), Error> {
        match node {
            Tree::Map(entries) => {
                for (key, value, line) in entries {
                    let written = |what| Written {
                        file,
                        line: *line,
                        what,
                    };
                    if let Tree::Text(reference) = value {
                        match key.as_str() {
                            "$ref" => self.follow(&written("a $ref"), reference, kind)?,
                            "externalValue" => {
                                self.follow(&written("an externalValue"), reference, Kind::Unknown)?
                            }
                            "defaultMapping"
                                if kind == Kind::Discriminator && mapping_refers(reference) =>
                            {
                                self.follow(&written("a mapping"), reference, Kind::Schema)?
                            }
                            _ => {}
                        }
                    }
                    if kind == Kind::Discriminator && key == "mapping" {
                        self.mapping(file, value)?;
                        continue;
                    }
                    if let Some(inner) = kind.of(key, value) {
                        self.walk(file, value, inner)?;
                    }
                }
            }
            Tree::List(items) if kind.lists() => {
                let inner = if kind == Kind::SchemaList {
                    Kind::Schema
                } else {
                    kind
                };
                for item in items {
                    self.walk(file, item, inner)?;
                }
            }
            _ => {}
        }
        Ok(())
    }

    /// The references of a discriminator's mapping, each to a schema.
    fn mapping(&mut self, file: &str, node: &Tree) -> Result<(), Error> {
        if let Tree::Map(entries) = node {
            for (_, value, line) in entries {
                if let Tree::Text(reference) = value {
                    if mapping_refers(reference) {
                        let written = Written {
                            file,
                            line: *line,
                            what: "a mapping",
                        };
                        self.follow(&written, reference, Kind::Schema)?;
                    }
                }
            }
        }
        Ok(())
    }
}

/// The files of a spec's closure, the spec among them, each by its path
/// in the repository, sorted; each read through the host, so that a
/// change to any of them has the spec read again.
pub(crate) fn closure(repo: &Repository, spec: &str) -> Result<Vec<String>, Error> {
    let Some(root) = document(repo, spec)? else {
        return Err(missing(spec, 0, "the spec"));
    };
    let mut closure = Closure {
        repo,
        files: BTreeMap::from([(spec.to_string(), Some(root))]),
        walked: BTreeSet::from([(spec.to_string(), String::new(), Kind::Node)]),
        queue: vec![(spec.to_string(), String::new(), Kind::Node)],
    };
    while let Some((file, pointer, kind)) = closure.queue.pop() {
        // What is walked is taken out while it is walked, and put back.
        let Some(Some(tree)) = closure.files.get_mut(&file).map(Option::take) else {
            continue;
        };
        let walked = match tree.at(&pointer) {
            Some(node) => closure.walk(&file, node, kind),
            None => Ok(()),
        };
        closure.files.insert(file, Some(tree));
        walked?;
    }
    Ok(closure.files.into_keys().collect())
}

/// A document of a spec, read strictly: JSON where its name says so,
/// else YAML. It and its text, or none where it is not there.
pub(crate) fn document(repo: &Repository, path: &str) -> Result<Option<Tree>, Error> {
    Ok(if path.ends_with(".json") {
        repo.json::<Json>(path)?.map(|document| document.value.0)
    } else {
        repo.yaml::<Yaml>(path)?.map(|document| document.value.0)
    })
}

#[cfg(test)]
mod tests {
    use super::{closure, mapping_refers, schemed, AT_MOST};
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn reached(files: Files) -> Result<Vec<String>, Error> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(files);
        closure(&context.repository(&host), "orders/openapi.yaml")
    }

    /// A reference is followed across files, from the file it is written
    /// in, in YAML and in JSON, in a list too, to the node its pointer
    /// names and not the rest of its file; a discriminator's mapping and
    /// an externalValue are followed; what holds an instance of a schema
    /// is not, nor an example's value; a file that is no document is an
    /// input and not read as one.
    #[test]
    fn a_spec_reaches_the_files_its_references_name() {
        let files = Files::new()
            .with(
                "orders/openapi.yaml",
                "openapi: 3.1.0\ninfo: {title: t, version: '1', description: {$ref: 'desc.md'}}\npaths:\n  /pets:\n    get:\n      responses:\n        200:\n          $ref: 'responses/ok.yaml'\n      requestBody:\n        content:\n          application/json:\n            examples:\n              one: {value: {$ref: 'value.yaml'}}\n              two: {externalValue: 'external.json'}\ncomponents:\n  schemas:\n    Pet:\n      allOf:\n        - $ref: 'schemas/pet.json#/Pet'\n      default: {$ref: 'default.yaml'}\n      enum: [{$ref: 'enum.yaml'}]\n      discriminator: {propertyName: k, mapping: {cat: cat.yaml, fish: Fish}}\n    example: {$ref: 'schemas/named-example.yaml'}\n",
            )
            .with("orders/desc.md", "# Orders\n$ref: 'not-followed.yaml'\n")
            .with("orders/responses/ok.yaml", "description: ok\ncontent:\n  application/json:\n    schema: {$ref: '../schemas/pet.json#/Pet'}\n")
            .with("orders/schemas/pet.json", "{\"Pet\": {\"type\": \"object\"}, \"Other\": {\"$ref\": \"other.yaml\"}}")
            .with("orders/schemas/named-example.yaml", "type: string\n")
            .with("orders/external.json", "{}")
            .with("orders/cat.yaml", "type: object\n")
            .with("orders/unrelated.yaml", "type: string\n");
        assert_eq!(
            reached(files).unwrap(),
            [
                "orders/cat.yaml",
                "orders/desc.md",
                "orders/external.json",
                "orders/openapi.yaml",
                "orders/responses/ok.yaml",
                "orders/schemas/named-example.yaml",
                "orders/schemas/pet.json",
            ]
        );
    }

    /// The examples of a media type are looked into, each a reference,
    /// and the list of a schema's examples is not; the control is the
    /// same reference that is followed.
    #[test]
    fn what_examples_hold_is_followed_where_it_is_an_example_and_not_an_instance() {
        let spec = |examples: &str| {
            Files::new()
                .with("orders/openapi.yaml", format!("openapi: 3.1.0\npaths:\n  /p:\n    get:\n      responses:\n        '200':\n          description: ok\n          content:\n            application/json:\n              {examples}\n"))
                .with("orders/ex.yaml", "value: 1\n")
        };
        assert_eq!(
            reached(spec("examples: {one: {$ref: 'ex.yaml'}}")).unwrap(),
            ["orders/ex.yaml", "orders/openapi.yaml"]
        );
        assert_eq!(
            reached(spec("schema: {examples: [{$ref: 'ex.yaml'}]}")).unwrap(),
            ["orders/openapi.yaml"]
        );
    }

    /// A reference a build cannot follow is refused by name at the line
    /// that says it, and the refusal does not repeat what the reference
    /// says, which may hold a credential; the control is the same
    /// reference to a file that is there.
    #[test]
    fn a_reference_a_build_cannot_follow_is_refused_by_name_at_its_line() {
        let spec = |reference: &str| {
            Files::new().with(
                "orders/openapi.yaml",
                format!("openapi: 3.1.0\ncomponents:\n  schemas:\n    Pet:\n      $ref: '{reference}'\n"),
            )
        };
        for (reference, reason) in [
            (
                "https://user:s3cr3t@example.com/pet.yaml",
                "remote-references-not-served",
            ),
            (
                "http://example.com/pet.yaml#/Pet",
                "remote-references-not-served",
            ),
            ("file:pet.yaml", "remote-references-not-served"),
            ("../../pet-s3cr3t.yaml", "reference-outside-repository"),
            ("..", "reference-outside-repository"),
            ("pet-s3cr3t.yaml", "missing-reference"),
        ] {
            let refused = reached(spec(reference)).expect_err(reference);
            assert_eq!(refused.reason, reason, "{reference}: {refused}");
            assert_eq!(
                (refused.path.as_str(), refused.line),
                ("orders/openapi.yaml", 5),
                "{reference}"
            );
            assert!(!refused.to_string().contains("s3cr3t"), "{refused}");
        }
        let control = spec("pet.yaml").with("orders/pet.yaml", "type: object\n");
        assert_eq!(
            reached(control).unwrap(),
            ["orders/openapi.yaml", "orders/pet.yaml"]
        );
    }

    /// A spec that reaches more files than the bound is refused by name;
    /// the control is one that reaches as many as the bound.
    #[test]
    fn a_spec_that_reaches_too_many_files_is_refused_by_name() {
        let spec = |files: usize| {
            let mut spec = String::from("openapi: 3.1.0\ncomponents:\n  schemas:\n");
            let mut held = Files::new();
            for n in 0..files {
                spec.push_str(&format!("    S{n}: {{$ref: 's{n}.yaml'}}\n"));
                held = held.with(&format!("orders/s{n}.yaml"), "type: string\n");
            }
            held.with("orders/openapi.yaml", spec)
        };
        assert_eq!(reached(spec(AT_MOST - 1)).unwrap().len(), AT_MOST);
        assert_eq!(
            reached(spec(AT_MOST)).unwrap_err().reason,
            "too-many-references"
        );
    }

    #[test]
    fn a_scheme_is_a_name_and_a_colon_before_any_slash() {
        for schemed_ in [
            "https://x",
            "http://x",
            "file:x.yaml",
            "urn:a",
            "s3:bucket/x",
        ] {
            assert!(schemed(schemed_), "{schemed_}");
        }
        for plain in [
            "x.yaml",
            "../x.yaml",
            "a/b:c.yaml",
            "./x:y",
            "1x:y",
            "a/b://c",
        ] {
            assert!(!schemed(plain), "{plain}");
        }
        for refers in ["#/components/schemas/X", "cat.yaml", "Y.JSON", "./x", "a/b"] {
            assert!(mapping_refers(refers), "{refers}");
        }
        assert!(!mapping_refers("Fish"));
    }

    /// The differential run that holds the closure to Redocly's own
    /// resolution, with the Redocly the test is given
    /// (`spec.frontseat.test.tools` of the plugin's catalog file, and
    /// mise): for each case of files written to be hard to read
    /// (`differential.rs`), a file is in Redocly's closure where taking
    /// it away changes what `redocly bundle` makes of the spec, or makes
    /// it fail.
    #[test]
    fn differs_from_redocly_nowhere() {
        let mut differences = Vec::new();
        for (name, case) in crate::differential::CASES {
            let mut files = Files::new();
            for (path, content) in *case {
                files = files.with(&format!("orders/{path}"), *content);
            }
            let here: Vec<String> = reached(files)
                .unwrap_or_else(|refused| panic!("{name}: {refused}"))
                .into_iter()
                .map(|file| file.strip_prefix("orders/").unwrap().to_string())
                .collect();
            let there = crate::differential::redocly(name, case);
            if here != there {
                differences.push(format!("{name}: here {here:?}, Redocly {there:?}"));
            }
        }
        assert!(differences.is_empty(), "{}", differences.join("\n"));
    }
}
