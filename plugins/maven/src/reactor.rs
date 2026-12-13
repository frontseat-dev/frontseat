//! What the plugin reads of the POMs as they stand, before Maven has run:
//! the modules each lists, as written, so that a reactor's root is known
//! with the projects it covers, and the files above a reactor's root that
//! Maven reads for it (a parent's POM, `.mvn`). Whatever only Maven can
//! say of a project, its effective model, its plugins and what it
//! resolves, is said by the reactor's evaluation (`plan.rs`).
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};

/// The file a directory is a Maven project by.
pub(crate) const POM: &str = "pom.xml";

/// The directory Maven reads a reactor's own configuration from
/// (`maven.config`, `jvm.config`, `extensions.xml`).
pub(crate) const MVN: &str = ".mvn";

/// A module a POM lists: the directory it names, relative to the
/// repository, and the line of the POM that names it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Module {
    pub(crate) directory: String,
    pub(crate) listed_by: String,
    pub(crate) line: i32,
    /// Whether a profile lists it, which Maven reads only where the
    /// profile is active.
    pub(crate) in_profile: bool,
}

/// What a POM says of the reactor as written: the modules it lists, and
/// the POM of the repository its parent is read from, where it is there
/// (`<relativePath>`, `../pom.xml` unless it says otherwise).
#[derive(Debug, Default)]
pub(crate) struct Listed {
    pub(crate) modules: Vec<Module>,
    pub(crate) parent: Option<String>,
}

/// The directory a repository-relative file is in ("" at the root).
pub(crate) fn directory_of(path: &str) -> &str {
    path.rsplit_once('/').map_or("", |(directory, _)| directory)
}

/// The modules a POM lists, in its `<modules>` and in each profile's, as
/// written: each a directory relative to the repository. A module written
/// through a property is refused by name, and left out where a profile
/// lists it, which Maven reads only where it is active; one that names
/// a file other than pom.xml, or a directory outside the repository, is
/// refused by name. Whether a module is beneath its reactor's root is the
/// reactor's to say (`reactor`), since a POM's modules are of the reactor
/// Maven builds from the top aggregator, whichever lists them.
pub(crate) fn listed(repo: &Repository, pom: &str) -> Result<Listed, Error> {
    let Some(text) = repo.text(pom)? else {
        return Ok(Listed::default());
    };
    let document = parse(pom, &text)?;
    let project = document.root_element();
    if project.tag_name().name() != "project" {
        return Err(Error::invalid(
            "invalid-manifest",
            pom,
            format!(
                "{pom} is no Maven project: its element is <{}>",
                project.tag_name().name()
            ),
            "A POM's element is <project>.",
        ));
    }
    let mut lists = vec![(project, false)];
    for profiles in children(project, "profiles") {
        lists.extend(children(profiles, "profile").map(|profile| (profile, true)));
    }
    let here = directory_of(pom);
    let mut out = Vec::new();
    for (list, in_profile) in lists {
        for modules in children(list, "modules") {
            for module in children(modules, "module") {
                let written = module.text().unwrap_or_default().trim();
                if written.is_empty() {
                    continue;
                }
                let line =
                    i32::try_from(document.text_pos_at(module.range().start).row).unwrap_or(1);
                if written.contains("${") {
                    // A profile's is read only where the profile is active,
                    // which the reactor's plan says (plan.rs).
                    if in_profile {
                        continue;
                    }
                    return Err(Error::not_served(
                        "module-named-through-a-property",
                        format!(
                            "{pom} names a module through a property, which only Maven resolves"
                        ),
                    )
                    .at_line(pom, line)
                    .help("Name each module by its directory, plainly, in <modules>."));
                }
                let directory = if written.ends_with(".xml") {
                    if written.rsplit('/').next() != Some(POM) {
                        return Err(Error::not_served(
                            "module-file",
                            format!("{pom} lists a module by a POM not named pom.xml"),
                        )
                        .at(pom)
                        .help("Name a module by its directory, whose POM is pom.xml."));
                    }
                    resolve(here, directory_of(written))
                } else {
                    resolve(here, written)
                };
                let Some(directory) = directory else {
                    return Err(outside(pom));
                };
                if out.iter().any(|m: &Module| m.directory == directory) {
                    continue;
                }
                out.push(Module {
                    directory,
                    listed_by: pom.to_string(),
                    line,
                    in_profile,
                });
            }
        }
    }
    Ok(Listed {
        modules: out,
        parent: parent(repo, project, here)?,
    })
}

/// The POM of the repository the parent of the project a POM is is read
/// from (`parent`).
fn parent_of(repo: &Repository, pom: &str) -> Result<Option<String>, Error> {
    let Some(text) = repo.text(pom)? else {
        return Ok(None);
    };
    let document = parse(pom, &text)?;
    parent(repo, document.root_element(), directory_of(pom))
}

/// The POM of the repository a project's parent is read from: the file
/// its `<relativePath>` names (a directory's pom.xml), `../pom.xml` where
/// it names none, and none where it is empty or the file is not there.
fn parent(
    repo: &Repository,
    project: roxmltree::Node<'_, '_>,
    here: &str,
) -> Result<Option<String>, Error> {
    let Some(parent) = children(project, "parent").next() else {
        return Ok(None);
    };
    let written = match children(parent, "relativePath").next() {
        Some(node) => node.text().unwrap_or_default().trim().to_string(),
        None => format!("../{POM}"),
    };
    if written.is_empty() || written.contains("${") {
        return Ok(None);
    }
    let Some(at) = resolve(here, &written) else {
        return Ok(None);
    };
    // A path to a file names the POM; one to a directory, its pom.xml.
    let candidate = if written.ends_with(".xml") {
        at
    } else {
        join(&at, POM)
    };
    Ok(repo.read(&candidate)?.is_some().then_some(candidate))
}

/// A POM read as Maven's XML, or refused by name.
fn parse<'t>(pom: &str, text: &'t str) -> Result<roxmltree::Document<'t>, Error> {
    roxmltree::Document::parse(text).map_err(|error| {
        Error::invalid(
            "invalid-manifest",
            pom,
            format!("{pom} is not XML Maven reads: {error}"),
            "Write the POM as Maven's XML.",
        )
    })
}

fn outside(pom: &str) -> Error {
    Error::not_served(
        "module-outside-the-reactor",
        format!("{pom} lists a module that is not beneath the directory of its reactor's root POM"),
    )
    .at(pom)
    .help("Keep a reactor's modules beneath the directory of its root POM.")
}

fn children<'a, 'input>(
    node: roxmltree::Node<'a, 'input>,
    name: &'a str,
) -> impl Iterator<Item = roxmltree::Node<'a, 'input>> + 'a {
    node.children()
        .filter(move |child| child.is_element() && child.tag_name().name() == name)
}

/// The POM above a directory that lists it as a module, the nearest
/// first, with the line that does; none where no POM above lists it.
fn lister(repo: &Repository, directory: &str) -> Result<Option<Module>, Error> {
    let mut at = directory;
    while !at.is_empty() {
        at = directory_of(at);
        let pom = join(at, POM);
        for module in listed(repo, &pom)?.modules {
            if module.directory == directory {
                return Ok(Some(module));
            }
        }
    }
    Ok(None)
}

/// The root of the reactor a directory is a project of, and the module
/// that lists it where it is not that root. A reactor's modules are
/// beneath its root, so the root is the directory or one above it: the
/// one the POMs that list modules reach it from, each by the nearest POM
/// above that lists it, or by an aggregator beside it that a POM above
/// lists (`<module>../core</module>`), the highest first.
pub(crate) fn reactor_of(
    repo: &Repository,
    directory: &str,
) -> Result<(String, Option<Module>), Error> {
    let own = lister(repo, directory)?;
    let mut root = directory.to_string();
    let mut listed = own.clone();
    while let Some(module) = listed {
        root = directory_of(&module.listed_by).to_string();
        listed = lister(repo, &root)?;
    }
    // A POM above the root that reaches it through an aggregator beside it.
    let mut above = Vec::new();
    let mut at = root.as_str();
    while !at.is_empty() {
        at = directory_of(at);
        above.push(at.to_string());
    }
    for at in above.iter().rev() {
        if repo.read(&join(at, POM))?.is_none() {
            continue;
        }
        let modules = modules(repo, at)?;
        if modules.iter().any(|m| m.directory == root) {
            let own = own.or_else(|| modules.into_iter().find(|m| m.directory == directory));
            return Ok((at.clone(), own));
        }
    }
    Ok((root, own))
}

/// A reactor as its POMs are written: every module of the reactor rooted
/// at `root`, however deep, each once, whose POM is there (what its
/// evaluation covers), and the POMs of the repository its projects'
/// parents are read from, however far, that are none of its projects'.
#[derive(Debug, Default)]
pub(crate) struct Reactor {
    pub(crate) modules: Vec<Module>,
    pub(crate) parents: Vec<String>,
}

/// The reactor rooted at `root`. A module its own `<modules>` list (no
/// profile's) whose directory holds no pom.xml is one whose POM Maven is
/// made to make itself (Tycho's pomless build, Polyglot Maven), which is
/// refused by name.
pub(crate) fn reactor(repo: &Repository, root: &str) -> Result<Reactor, Error> {
    let mut out: Vec<Module> = Vec::new();
    let mut parents: Vec<String> = Vec::new();
    let mut next = vec![root.to_string()];
    while let Some(directory) = next.pop() {
        let listed = listed(repo, &join(&directory, POM))?;
        parents.extend(listed.parent);
        for module in listed.modules {
            if module.directory != root && beneath(root, &module.directory).is_none() {
                return Err(outside(&module.listed_by));
            }
            if module.directory == root || out.iter().any(|m| m.directory == module.directory) {
                continue;
            }
            if repo.read(&join(&module.directory, POM))?.is_none() {
                if module.in_profile {
                    continue;
                }
                return Err(Error::not_served(
                    "module-without-a-pom",
                    format!(
                        "{} lists the module {}, which holds no pom.xml: a POM Maven makes itself, as Tycho's pomless build and Polyglot Maven do, is not read",
                        module.listed_by, module.directory
                    ),
                )
                .at(module.listed_by.as_str())
                .help("Write the module's pom.xml."));
            }
            next.push(module.directory.clone());
            out.push(module);
        }
    }
    out.sort_by(|a, b| a.directory.cmp(&b.directory));
    // The parents' own parents, as far as the repository holds them.
    let own =
        |pom: &str| pom == join(root, POM) || out.iter().any(|m| join(&m.directory, POM) == pom);
    let mut kept: Vec<String> = Vec::new();
    while let Some(pom) = parents.pop() {
        if own(&pom) || kept.contains(&pom) {
            continue;
        }
        parents.extend(parent_of(repo, &pom)?);
        kept.push(pom);
    }
    kept.sort();
    Ok(Reactor {
        modules: out,
        parents: kept,
    })
}

/// Every module of the reactor rooted at `root` (`reactor`).
pub(crate) fn modules(repo: &Repository, root: &str) -> Result<Vec<Module>, Error> {
    Ok(reactor(repo, root)?.modules)
}

/// The `.mvn` above a reactor's root that Maven reads for it, what it
/// holds, staged for each of the reactor's actions: the nearest, from the
/// directory of the POM Maven is given (Maven 3.9's bin/mvn,
/// `find_maven_basedir`; Maven 4's `DefaultRootLocator.findRoot`), and
/// none where the root holds its own, which its actions read as theirs.
/// A POM above is read only as a parent of the reactor's projects
/// (`Reactor::parents`).
pub(crate) fn above(repo: &Repository, root: &str) -> Result<Vec<String>, Error> {
    if !repo.glob(&join(root, MVN), &["**"])?.is_empty() {
        return Ok(Vec::new());
    }
    let mut at = root;
    while !at.is_empty() {
        at = directory_of(at);
        let held = repo.glob(&join(at, MVN), &["**"])?;
        if !held.is_empty() {
            return Ok(held);
        }
    }
    Ok(Vec::new())
}

/// The packaging written in this POM. A property can stand for a Tycho
/// project, so staging includes the metadata a bundle can read then.
pub(crate) fn packaging(repo: &Repository, pom: &str) -> Result<String, Error> {
    let Some(text) = repo.text(pom)? else {
        return Ok(String::new());
    };
    let document = parse(pom, &text)?;
    let packaging = children(document.root_element(), "packaging")
        .next()
        .and_then(|node| node.text())
        .unwrap_or_default()
        .trim()
        .to_string();
    Ok(packaging)
}

/// What a POM writes in the element of its project at a path of names
/// (`["parent", "version"]`), trimmed, where it is XML and writes one.
fn project_element(repo: &Repository, pom: &str, path: &[&str]) -> Result<Option<String>, Error> {
    let Some(text) = repo.text(pom)? else {
        return Ok(None);
    };
    let Ok(document) = roxmltree::Document::parse(&text) else {
        return Ok(None);
    };
    let mut node = Some(document.root_element());
    for name in path {
        node = node.and_then(|node| children(node, name).next());
    }
    Ok(node
        .and_then(|node| node.text())
        .map(|value| value.trim().to_string()))
}

/// The artifactId a POM names its project by, where it writes one plainly.
pub(crate) fn artifact_id(repo: &Repository, pom: &str) -> Result<Option<String>, Error> {
    Ok(project_element(repo, pom, &["artifactId"])?
        .filter(|id| !id.is_empty() && !id.contains("${")))
}

/// Whether a POM versions its project by `${revision}`, Maven's
/// CI-friendly version: its version is exactly that, or it writes none
/// and its parent's is.
pub(crate) fn revisioned(repo: &Repository, pom: &str) -> Result<bool, Error> {
    let written = match project_element(repo, pom, &["version"])? {
        Some(version) => Some(version),
        None => project_element(repo, pom, &["parent", "version"])?,
    };
    Ok(written.as_deref() == Some("${revision}"))
}

/// Eclipse's JUnit classpath container (`.classpath`), with which Tycho's
/// compiler resolves JUnit's bundles from p2 only when it compiles the
/// tests: what it resolves then is no part of what the reactor's POMs
/// and manifests say, so a fetch does not bring it, and the tests would
/// not compile offline. It is refused by name; JUnit named as a test
/// dependency of the POM (Tycho's Maven layout) is fetched.
pub(crate) fn no_junit_container(repo: &Repository, root: &str) -> Result<(), Error> {
    let path = join(root, ".classpath");
    if !repo.matched(&path) {
        return Ok(());
    }
    let Some(text) = repo.text(&path)? else {
        return Ok(());
    };
    if text.contains("org.eclipse.jdt.junit.JUNIT_CONTAINER") {
        return Err(Error::not_served(
            "junit-classpath-container",
            format!("{path} names Eclipse's JUnit container, whose bundles Tycho resolves only as it compiles the tests"),
        )
        .at(path.as_str())
        .help("Name JUnit as a test dependency in the project's POM, as Tycho's Maven layout does."));
    }
    Ok(())
}
