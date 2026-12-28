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
pub(crate) fn project_element(
    repo: &Repository,
    pom: &str,
    path: &[&str],
) -> Result<Option<String>, Error> {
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

/// The version of Maven's model a POM is of: the one it writes, or, where
/// it writes none, the one its namespace ends in, as Maven 4 reads it.
pub(crate) fn model_version(repo: &Repository, pom: &str) -> Result<Option<String>, Error> {
    if let Some(version) = project_element(repo, pom, &["modelVersion"])? {
        return Ok(Some(version));
    }
    let Some(text) = repo.text(pom)? else {
        return Ok(None);
    };
    Ok(roxmltree::Document::parse(&text).ok().and_then(|document| {
        document
            .root_element()
            .tag_name()
            .namespace()?
            .strip_prefix("http://maven.apache.org/POM/")
            .map(|version| version.trim_end_matches('/').to_string())
    }))
}

/// The artifactId a POM names its project by, where it writes one plainly.
pub(crate) fn artifact_id(repo: &Repository, pom: &str) -> Result<Option<String>, Error> {
    Ok(project_element(repo, pom, &["artifactId"])?
        .filter(|id| !id.is_empty() && !id.contains("${")))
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

/// A project as a POM names it, `groupId:artifactId`, its group its
/// parent's where it names none, where both are written plainly, and its
/// version, its parent's where it names none, where written plainly.
fn named_project(project: roxmltree::Node<'_, '_>) -> Option<(String, Option<String>)> {
    let text = |node: Option<roxmltree::Node<'_, '_>>| {
        node.and_then(|n| n.text())
            .map(str::trim)
            .filter(|t| !t.is_empty() && !t.contains("${"))
            .map(String::from)
    };
    let inherited = |name: &str| {
        text(children(project, name).next()).or_else(|| {
            text(
                children(project, "parent")
                    .next()
                    .and_then(|p| children(p, name).next()),
            )
        })
    };
    let artifact = text(children(project, "artifactId").next())?;
    let group = inherited("groupId")?;
    Some((format!("{group}:{artifact}"), inherited("version")))
}

/// The builds Maven reads of a POM whatever it is told: its own, and each
/// profile's that is active by default; one Maven reads only where it is
/// activated otherwise may not be read.
fn builds<'a, 'input>(project: roxmltree::Node<'a, 'input>) -> Vec<roxmltree::Node<'a, 'input>> {
    let mut builds: Vec<roxmltree::Node<'a, 'input>> = children(project, "build").collect();
    for profiles in children(project, "profiles") {
        for profile in children(profiles, "profile") {
            let by_default = children(profile, "activation")
                .flat_map(|a| children(a, "activeByDefault"))
                .any(|n| n.text().is_some_and(|t| t.trim() == "true"));
            if by_default {
                builds.extend(children(profile, "build"));
            }
        }
    }
    builds
}

/// `groupId:artifactId` as a plugin or an extension writes it, its group
/// `group` where it writes none.
fn coordinate_of(node: roxmltree::Node<'_, '_>, group: &str) -> Option<String> {
    let text = |name: &str| {
        children(node, name)
            .next()
            .and_then(|n| n.text())
            .map(|t| t.trim().to_string())
    };
    let artifact = text("artifactId")?;
    Some(format!(
        "{}:{artifact}",
        text("groupId").unwrap_or_else(|| group.to_string())
    ))
}

/// Whether a plugin says it is an extension.
fn extends(plugin: roxmltree::Node<'_, '_>) -> bool {
    children(plugin, "extensions")
        .next()
        .and_then(|n| n.text())
        .is_some_and(|t| t.trim() == "true")
}

/// The plugins a POM's plugin management marks as extensions, by
/// `groupId:artifactId`: what Maven merges into a plugin of the POM, or
/// of a POM that inherits it, of the same coordinate.
fn managed_extensions(project: roxmltree::Node<'_, '_>) -> Vec<String> {
    let mut out = Vec::new();
    for build in builds(project) {
        for management in children(build, "pluginManagement") {
            for plugins in children(management, "plugins") {
                for plugin in children(plugins, "plugin").filter(|p| extends(*p)) {
                    out.extend(coordinate_of(plugin, "org.apache.maven.plugins"));
                }
            }
        }
    }
    out
}

/// The extensions a POM's builds name (`builds`): each plugin it marks
/// `<extensions>true</extensions>`, or that `managed` (the plugin
/// management it inherits) marks so, and each `<extension>` it lists, by
/// `groupId:artifactId` as written, with its version where written
/// plainly, and the node that names it.
fn build_extensions<'a, 'input>(
    project: roxmltree::Node<'a, 'input>,
    managed: &[String],
) -> Vec<(String, Option<String>, roxmltree::Node<'a, 'input>)> {
    let version = |node: roxmltree::Node<'a, 'input>| {
        children(node, "version")
            .next()
            .and_then(|n| n.text())
            .map(str::trim)
            .filter(|v| !v.is_empty() && !v.contains("${"))
            .map(String::from)
    };
    let mut out = Vec::new();
    for build in builds(project) {
        for plugins in children(build, "plugins") {
            for plugin in children(plugins, "plugin") {
                if let Some(id) = coordinate_of(plugin, "org.apache.maven.plugins")
                    .filter(|id| extends(plugin) || managed.contains(id))
                {
                    out.push((id, version(plugin), plugin));
                }
            }
        }
        for extensions in children(build, "extensions") {
            for extension in children(extensions, "extension") {
                if let Some(id) = coordinate_of(extension, "") {
                    out.push((id, version(extension), extension));
                }
            }
        }
    }
    out
}

/// The line of a file a node starts at.
fn line_of(document: &roxmltree::Document<'_>, node: roxmltree::Node<'_, '_>) -> i32 {
    i32::try_from(document.text_pos_at(node.range().start).row).unwrap_or(1)
}

/// Refuses by name a build extension, or a core extension, that is a
/// project of the reactor rooted at `root`: Maven loads an extension
/// while it reads the reactor's POMs, before any project is built, and it
/// changes how Maven reads them (participants, lifecycles, packagings),
/// so the reactor cannot be described before the extension is built, nor
/// the extension built before the reactor is described. A plugin the
/// reactor builds and uses as an ordinary plugin is served; an extension
/// named through a property falls to Maven's own failure to resolve it.
pub(crate) fn no_extension_built_in(
    repo: &Repository,
    root: &str,
    reactor: &Reactor,
) -> Result<(), Error> {
    let mut poms = vec![join(root, POM)];
    poms.extend(reactor.modules.iter().map(|m| join(&m.directory, POM)));
    let mut texts = Vec::new();
    for pom in &poms {
        if let Some(text) = repo.text(pom)? {
            texts.push((pom.clone(), text));
        }
    }
    let mut projects = Vec::new();
    for (pom, text) in &texts {
        let document = parse(pom, text)?;
        projects.extend(named_project(document.root_element()));
    }
    // A project of the reactor is what an extension names where its
    // coordinate is the project's and its version, where both are written
    // plainly, is too: another version of it is from outside.
    let built = |id: &str, version: Option<&str>| {
        projects
            .iter()
            .any(|(project, own): &(String, Option<String>)| {
                project == id && (version.is_none() || own.is_none() || version == own.as_deref())
            })
    };
    let help = |id: &str| format!("Build {id} in a reactor of its own, and use it by its version.");
    for (pom, text) in &texts {
        let document = parse(pom, text)?;
        // The plugin management it inherits, as far as the repository holds
        // its parents, its own first.
        let mut managed = Vec::new();
        let mut at = Some(pom.clone());
        let mut seen = Vec::new();
        while let Some(current) = at.filter(|p| !seen.contains(p)) {
            if let Some(text) = repo.text(&current)? {
                if let Ok(parent) = roxmltree::Document::parse(&text) {
                    managed.extend(managed_extensions(parent.root_element()));
                }
            }
            at = parent_of(repo, &current)?;
            seen.push(current);
        }
        for (id, version, node) in build_extensions(document.root_element(), &managed) {
            if built(&id, version.as_deref()) {
                return Err(Error::not_served(
                    "extension-built-in-reactor",
                    format!("{pom} loads {id} as a build extension, which its reactor builds: Maven loads an extension as it reads the reactor, before any project is built"),
                )
                .at_line(pom.as_str(), line_of(&document, node))
                .help(help(&id)));
            }
        }
    }
    let own = join(&join(root, MVN), "extensions.xml");
    let core = if repo.read(&own)?.is_some() {
        Some(own)
    } else {
        above(repo, root)?
            .into_iter()
            .find(|f| f.ends_with(&format!("{MVN}/extensions.xml")))
    };
    if let Some(file) = core {
        if let Some(text) = repo.text(&file)? {
            let document = parse(&file, &text)?;
            for extension in children(document.root_element(), "extension") {
                let text = |name: &str| {
                    children(extension, name)
                        .next()
                        .and_then(|n| n.text())
                        .map(|t| t.trim().to_string())
                };
                let (Some(group), Some(artifact)) = (text("groupId"), text("artifactId")) else {
                    continue;
                };
                let id = format!("{group}:{artifact}");
                let version = text("version").filter(|v| !v.is_empty() && !v.contains("${"));
                if built(&id, version.as_deref()) {
                    return Err(Error::not_served(
                        "core-extension-built-in-reactor",
                        format!("{file} loads {id} as a core extension, which the reactor rooted at {} builds: Maven loads a core extension before it reads any POM", join(root, POM)),
                    )
                    .at_line(file.as_str(), line_of(&document, extension))
                    .help(help(&id)));
                }
            }
        }
    }
    Ok(())
}
