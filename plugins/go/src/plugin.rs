use crate::{
    actions::{Found, Options, Shipped, Tested},
    inputs::input_sets,
    listed::{workers, Listed},
    manifest::{locked, Module},
    programs::{offered, programs},
};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, Evaluation};
use frontseat_plugin::{Excerpt, Plan};

pub(super) struct GoPlugin;

/// The options a repository or an entity sets, by name: each is said
/// here once, where it is declared and where it is read.
pub(super) const TEST_TIMEOUT: &str = "test-timeout";
pub(super) const TEST_SHARDS: &str = "test-shards";
pub(super) const TAGS: &str = "tags";
pub(super) const VERSION: &str = "version";

impl Plugin for GoPlugin {
    fn shared(&self, repo: &Repository, key: &str) -> Result<Vec<u8>, Error> {
        if key.rsplit('/').next() == Some("go.work") {
            crate::work::workspace_members(repo, key)
        } else {
            crate::work::workspace_sums(repo, key)
        }
    }

    fn describe(&self) -> Description {
        Description {
            name: "go".into(),
            interests: vec!["**/go.mod".into(), "**/go.work".into()],
            metadata: vec![
                MetadataProvider::embedded("go.mod", "modfile"),
                MetadataProvider {
                    environment: std::collections::BTreeMap::from([
                        ("GOTOOLCHAIN".into(), "local".into()),
                        ("GOWORK".into(), "off".into()),
                    ]),
                    ..MetadataProvider::command("go.work", "go", &["work", "edit", "-json"])
                },
            ],
            options: vec![
                // How long each action that runs tests may take, a
                // package's tests or one shard of them, as the go
                // command writes a duration: every test program is
                // started with it, and 0 is no limit, as it is the go
                // command's. What the go command would not read, or
                // would read as less than nothing, is refused.
                PluginOption::new(TEST_TIMEOUT, Value::String("10m".into())).entity_settable(),
                // Into how many actions a package's tests are cut at most,
                // each running a share of them.
                PluginOption::new(TEST_SHARDS, Value::Int(1)).entity_settable(),
                // The build tags a module is linted, compiled and tested with.
                PluginOption::new(TAGS, Value::StringList(Vec::new())).entity_settable(),
                // The variables a module's programs say their version by,
                // each "<package>.<variable>=<what>": a string variable of
                // a package, by its import path, and what of the release
                // it is set to when the program is linked: version, tag,
                // commit or unit.
                PluginOption::new(VERSION, Value::StringList(Vec::new())).entity_settable(),
            ],
            ..Default::default()
        }
    }

    // A module is built where its repository's go.work, or none, builds
    // it, each module of the repository it is handed where its directory
    // is (`crate::work`). Only what it requires by its coordinate alone,
    // which no checkout builds, is handed beneath it, and a go.work is
    // written for it that replaces each by where it is: the repository's
    // own go.work, its paths led from the module, where it has one, with
    // its go.work.sum beside it, so that the go command reads the same of
    // it; else one of the module alone, for the Go the repository pins.
    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        _actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let manifest = join(root, "go.mod");
        let beneath = format!("{}/", crate::actions::REQUIRED);
        let alone: Vec<&Handoff> = handed
            .iter()
            .filter(|each| each.into.starts_with(&beneath))
            .collect();
        if alone.is_empty() {
            return Ok(Vec::new());
        }
        let mut files = Vec::new();
        let mut work = match crate::work::of(repo, root)? {
            Some(workspace) => {
                let up = crate::work::up_to(root, workspace.directory());
                if let Some(sum) = repo.text(&workspace.sum())? {
                    files.push(File {
                        path: join(root, "go.work.sum"),
                        content: sum.into_bytes(),
                        ..Default::default()
                    });
                }
                crate::work::rebased(&workspace, &up)?
            }
            None => format!("go {}\n\nuse .\n", repo.pinned("go", &manifest)?),
        };
        work.push_str("\nreplace (\n");
        for each in alone {
            let coordinate = each.coordinate.as_ref().ok_or_else(|| {
                Error::invalid(
                    "invalid-handover",
                    &manifest,
                    "a handed Go module has no coordinate",
                    "Hand a module with its Go coordinate.",
                )
            })?;
            work.push_str(&format!("\t{} => ./{}\n", coordinate.name, each.into));
        }
        work.push_str(")\n");
        files.push(File {
            path: join(root, "go.work"),
            content: work.into_bytes(),
            ..Default::default()
        });
        Ok(files)
    }

    fn excerpt(&self, path: &str, content: &[u8]) -> Result<Excerpt, Error> {
        // go list -test also reads declarations and examples to write testmain.
        if path.ends_with("_test.go") {
            return Ok(Excerpt::Embedded("modfile".into()));
        }
        Ok(Excerpt::Content(if path.ends_with(".go") {
            crate::excerpt::excerpt(content)
        } else {
            content.to_vec()
        }))
    }

    fn report(
        &self,
        repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        crate::actions::report(repo.root(), root, action, printed)
    }

    // What a module is made of is the go command's to say: its
    // evaluations ask it, and the module is planned from what they left.
    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let manifest = join(root, "go.mod");
        let Some(raw) = repo.metadata(&manifest)? else {
            return Ok(Plan::keep(Vec::new()));
        };
        let module = Module::read(repo, root, &manifest, &raw)?;
        let workspace = crate::work::of(repo, root)?;
        let vendor = crate::work::vendored(repo, root, &module, workspace.as_ref())?;
        let locked = fetchable(repo, root, &module, workspace.as_ref(), vendor.as_deref())?;
        let options = Options::read(repo, root)?;
        let nested = repo.nested(root, "go.mod", &[])?;
        // The graph of modules it is built with, as the go command says
        // it, where the evaluation that asks it ran.
        let modules = crate::work::listed(repo, root, &manifest, evaluations)?;
        if let Some(modules) = &modules {
            crate::work::plain_flags(&manifest, &modules.goflags)?;
        }
        let mut graphs = crate::graph::Graphs::new(root, evaluations);
        // A workspace can import a sibling without requiring it. Empty
        // source placeholders then make go list -e report an incomplete
        // graph. Never plan from that partial result.
        if let Some(work) = workspace.as_ref().filter(|_| vendor.is_none()) {
            let expand = graphs.expand(root, evaluations);
            if !expand.is_empty() && !work.unrequired(repo, root, &module)?.is_empty() {
                let mut further = Vec::new();
                for name in expand {
                    let Some(platform) = name.rsplit('/').next().and_then(|p| p.split_once('-'))
                    else {
                        continue;
                    };
                    let mut action = crate::graph::evaluate(
                        repo,
                        &module.path,
                        Some(&work.work),
                        platform,
                        options.tags,
                        &locked,
                        Some(crate::graph::discovery()),
                    )?;
                    action.name = name;
                    further.push(action);
                }
                return Ok(Plan::keep(further));
            }
        }
        let handing = Handing::of(
            &module,
            &locked,
            modules.as_ref(),
            &graphs.imported,
            vendor.is_some(),
        );
        // What its actions read of the fetches, and of the workspace
        // above it, where it is built in one.
        // In a workspace, each go.mod of the graph through one action that
        // gathers them, and the archives of what the module's packages may
        // be built with, as the go command says them (`crate::work`). A
        // test is given every go.mod and archive locked, narrowed by
        // nothing, through one action that gathers them, built in a
        // workspace or alone: it may run the go command over its module
        // or the workspace (`Found::fetched_whole`).
        let narrowed = crate::work::narrowed(&locked, modules.as_ref(), graphs.paths.as_ref());
        let gathered = (workspace.is_some() && !narrowed.metadata.is_empty())
            .then(|| crate::work::gathered(&narrowed));
        let fetched: Vec<Input> = match &gathered {
            Some(_) => std::iter::once(Input::output(crate::work::GATHERED))
                .chain(crate::work::archive_inputs(&narrowed))
                .collect(),
            None if workspace.is_some() => crate::work::archive_inputs(&narrowed),
            None => crate::work::fetch_inputs(&locked),
        };
        if let Some(workspace) = &workspace {
            // A coordinate-only handoff rewrites go.work after evaluation.
            graphs.selected = Some(
                if handing.alone.is_empty()
                    && modules
                        .as_ref()
                        .is_some_and(|m| workspace.members_listed(m))
                {
                    narrowed.selected
                } else {
                    Default::default()
                },
            );
        }
        let mut work = match &workspace {
            Some(workspace) => crate::work::files(repo, root, workspace, modules.as_ref())?,
            None => Vec::new(),
        };
        // And what it is built with of other modules, where the go
        // command builds that from a vendor directory.
        if let Some(vendor) = &vendor {
            work.extend(crate::work::vendor_inputs(root, vendor));
        }
        let listed = crate::listed::read(
            repo,
            root,
            &module.path,
            evaluations,
            &graphs,
            options.tags,
            module.unpruned_replacing(),
        )?;
        if !listed.complete {
            return Ok(Plan::keep(listed.further));
        }
        let planned = Planned::of(repo, root, &listed, options.shards)?;
        // Whether its packages are vetted one at a time, or as today's
        // lint vets them: decided here, by name (`crate::graph`).
        let apart = crate::vet::apart(repo, root, &module, &graphs)?.ok();
        // And whether its programs are built one package at a time
        // (`crate::link`), or as today's compile and packages build them.
        let tested: Vec<String> = planned
            .tested
            .iter()
            .map(|tested| tested.directory.clone())
            .collect();
        let linked = crate::link::plan(
            repo,
            root,
            &crate::link::Asked {
                module: &module,
                locked: &locked,
                evaluations,
                graphs: &graphs,
                worker: modules.as_ref().and_then(|m| m.worker.as_deref()),
                vetted: apart.as_ref(),
                programs: &planned.programs,
                shipped: &planned.shipped,
                tags: options.tags,
                tested: &tested,
            },
        )?
        .ok();
        // Arrange adds replacements for modules handed by coordinate.
        // Only a listing in that workspace can see their dependencies.
        let dependencies = if handing.alone.is_empty() {
            graphs.into_worker_dependencies(repo)
        } else {
            drop(graphs);
            None
        };
        // Where its listing named a file with a directive that `go
        // generate ./...` reaches, the one action that runs them all, which
        // only a build that generates keeps.
        let generating = crate::generate::reached(&listed.directed, &nested);
        let whole = (!planned.tested.is_empty())
            .then(|| crate::work::gathered_whole(&locked))
            .flatten();
        let fetched_whole: Vec<Input> = whole
            .iter()
            .map(|_| Input::output(crate::work::GATHERED_WHOLE))
            .collect();
        let mut actions = listed.further;
        actions.extend(gathered);
        actions.extend(crate::actions::actions(
            repo,
            root,
            &module.path,
            &Found {
                packages: &planned.packages,
                nested: &nested,
                tested: &planned.tested,
                shipped: &planned.shipped,
                embeds: &planned.embeds,
                test_embeds: &listed.test_embeds,
                handed: &handing.inputs,
                fetched: &fetched,
                fetched_whole: &fetched_whole,
                work: &work,
                vendored: vendor.is_some(),
                dependencies: dependencies.as_deref(),
                apart: apart.as_ref(),
                linked: linked.as_ref(),
            },
        )?);
        if generating {
            let command = crate::actions::offline(crate::listed::of_every_package(
                &["go", "generate"],
                options.tags,
            ));
            let beside: Vec<Input> = [&fetched, &work, &handing.inputs]
                .into_iter()
                .flatten()
                .cloned()
                .collect();
            // Every go.mod and archive locked: through what gathers them for
            // its tests, where it has some, and else each fetch, so that no
            // build has an action more.
            let locked_whole = match &whole {
                Some(_) => fetched_whole.clone(),
                None => crate::work::fetch_inputs(&locked),
            };
            actions.push(crate::generate::producer(
                repo,
                &nested,
                command,
                &beside,
                &locked_whole,
            ));
        }
        actions.extend(whole);
        actions.extend(match &linked {
            Some(linked) if linked.builds_worker() => {
                crate::programs::linked(&planned.programs, linked)
            }
            _ => programs(&planned.programs),
        });
        let mut provides = Vec::new();
        for package in actions.iter().filter(|a| a.is_package()) {
            for output in &package.outputs {
                let path = join(root, &output.path);
                let held = format!("{}/**", literal(&output.path));
                if !repo.glob(root, &[&held])?.is_empty() {
                    return Err(Error::invalid(
                        "package-output-in-checkout",
                        &path,
                        format!("the checkout holds {path}, which {} builds", package.name),
                        "Remove the checkout copy so consumers receive the built program.",
                    ));
                }
                provides.push(Provision {
                    coordinate: Some(Coordinate::file(path)),
                    artifacts: vec![OutputRef {
                        action: package.name.clone(),
                        output: output.path.clone(),
                    }],
                    ..Default::default()
                });
            }
        }
        // Keep the analyzed interface unless Go found extra local modules
        // or resolved external requirements. A coordinate-only handoff
        // has no manifest read to justify replacing that interface.
        let resolved = handing.alone.is_empty() && !handing.external.is_empty();
        if handing.extras.is_empty() && !resolved {
            let handed = if planned.embeds.is_empty() {
                Vec::new()
            } else {
                vec![HandedFiles {
                    coordinate: Some(coordinate(module.path)),
                    files: planned.embeds,
                }]
            };
            return Ok(Plan::keep_providing(actions, handed, provides));
        }
        // What it requires by its coordinate alone no evaluation of it
        // reads, so it cannot be said beside what the go command named:
        // that the go.mod requires its module of the repository by its
        // coordinate alone and builds with another it does not require.
        if let (Some(alone), Some((extra, line))) = (handing.alone.first(), handing.extras.first())
        {
            return Err(Error::not_served(
                "requirement",
                format!("the module requires {alone} by its coordinate alone, which no checkout builds, and builds with {extra} of the repository, which its go.mod does not require"),
            )
            .at_line(&manifest, *line)
            .help(format!("Require {extra} in the go.mod (`go mod tidy` under the go.work), or replace {alone} by its directory.")));
        }
        // A replacement outside the workspace's main modules is absent
        // from work::files. Track its manifest where Go resolved it so
        // the host can verify the replacement interface on plain REAPI.
        if let Some(listed) = &modules {
            for of in listed.modules.iter().filter(|of| !of.main && of.local()) {
                let file = join(of.dir.as_deref().expect("local module directory"), "go.mod");
                if repo.read(&file)?.is_none() {
                    return Err(Error::not_served(
                        "requirement",
                        format!("Go resolved {} to a missing {file}", of.path),
                    )
                    .at(&manifest));
                }
            }
        }
        let (mut provided, mut requires) = interface(module, &manifest);
        for requirement in &mut requires {
            let path = &requirement.coordinate.as_ref().expect("a coordinate").name;
            requirement.outside = !handing.local.contains(path)
                && (handing.external.contains(path) || !handing.extras.is_empty());
        }
        requires.extend(handing.extras.iter().map(|(path, line)| Requirement {
            outside: false,
            coordinate: Some(coordinate(path.clone())),
            origin: Some(Origin {
                path: manifest.clone(),
                line: *line,
            }),
            version: String::new(),
        }));
        provided[0].files = planned.embeds;
        provided.extend(provides);
        Ok(Plan::replace(actions, requires, provided))
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "go.mod");
        let Some(raw) = repo.metadata(&manifest)? else {
            return Ok(Analysis::default());
        };
        let module = Module::read(repo, root, &manifest, &raw)?;
        let built_in = crate::work::of(repo, root)?;
        let vendor = crate::work::vendored(repo, root, &module, built_in.as_ref())?;
        let locked = fetchable(repo, root, &module, built_in.as_ref(), vendor.as_deref())?;
        // What is set for the module is refused where it is read, before
        // anything is asked of the go command.
        let options = Options::read(repo, root)?;
        let nested = repo.nested(root, "go.mod", &[])?;
        let mut actions: Vec<Action> = locked
            .entries
            .iter()
            .flat_map(crate::actions::fetch)
            .collect();
        // The standard library, compiled once for every module of the
        // repository built alike, for each platform the module's entity
        // ships for: the build runs those a layer of it reads.
        let mut shipped: Vec<(&str, &str)> = repo
            .platforms()
            .iter()
            .filter_map(|platform| platform.split_once('/'))
            .collect();
        // And for the platform its packages are vetted apart for, which
        // a layer of a module admitted to it reads (`crate::vet`): where
        // the go it pins lists what admits it.
        let listable = crate::graph::listable(repo);
        if listable && !shipped.contains(&crate::graph::vet_platform(repo)) {
            shipped.push(crate::graph::vet_platform(repo));
        }
        shipped.retain(|&target| crate::actions::cross_target(repo, target).is_some());
        actions.extend(crate::actions::standard_library(
            repo.profile()?,
            options.tags,
            &shipped,
        ));
        // Evaluate each worker platform and each declared target platform once.
        let mut platforms: Vec<(&str, &str)> = workers(repo).collect();
        for platform in repo.platforms() {
            if let Some(each) = platform.split_once('/') {
                if !platforms.contains(&each) {
                    platforms.push(each);
                }
            }
        }
        // What it is built of, whole, for the platform what is built of
        // each of its packages apart is built for (`crate::graph`).
        // What package listings are given of the fetches: every go.mod and
        // archive locked, in a workspace by its go.work.sum and each go.sum
        // of it, any of which the go command takes a module by. The
        // packages they list are what its actions are narrowed by
        // (`crate::work::narrowed`): what an evaluation is not given, an
        // action is not either.
        // And for each other platform it ships for, and the worker's,
        // which its programs are built apart for (`crate::link`).
        // Those are built apart only where its repository has a
        // workspace (`crate::link`), which is read once, where any is
        // evaluated.
        let workspace = match listable {
            true => built_in.as_ref().map(|workspace| workspace.work.clone()),
            false => None,
        };
        let graphs = if workspace.is_some() {
            platforms.clone()
        } else if listable {
            vec![crate::graph::vet_platform(repo)]
        } else {
            Vec::new()
        };
        // Each platform's own evaluation, where no graph is evaluated
        // for it: a graph says all of it (`crate::listed::read`).
        for (os, arch) in platforms {
            if !graphs.contains(&(os, arch)) {
                actions.push(crate::listed::evaluate(
                    os,
                    arch,
                    options.tags,
                    module.unpruned_replacing(),
                    true,
                ));
            }
        }
        // And the graph of modules it is built with, whatever the Go
        // the repository pins (`crate::work`), where it may be built with
        // a module of the repository: in a workspace, or where its go.mod
        // replaces one by a directory and it is not built from a vendor
        // directory. Only module metadata enters this listing.
        if built_in.is_some() || (!module.replacements.is_empty() && vendor.is_none()) {
            actions.push(crate::work::evaluate(
                repo,
                built_in.as_ref(),
                vendor.is_some(),
                &locked,
            ));
        }
        let discovery = match &built_in {
            _ if graphs.is_empty() => None,
            Some(work) if vendor.is_none() => {
                Some(crate::graph::scoped(&work.unrequired(repo, root, &module)?))
            }
            Some(_) => Some(crate::graph::discovery()),
            None => (!module.replacements.is_empty()).then(crate::graph::discovery),
        };
        for platform in graphs {
            actions.push(crate::graph::evaluate(
                repo,
                &module.path,
                workspace.as_deref(),
                platform,
                options.tags,
                &locked,
                discovery.clone(),
            )?);
        }
        let input_sets = input_sets(&nested);
        let name = module.path.clone();
        let (provides, requires) = interface(module, &manifest);
        let project = Project {
            root: root.into(),
            kind: "go-module".into(),
            name,
            provides,
            requires,
            actions,
            input_sets,
            manifest,
            ..Default::default()
        };
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
    }
}

/// A Go module's coordinate: its path.
fn coordinate(path: String) -> Coordinate {
    Coordinate {
        ecosystem: "go".into(),
        name: path,
    }
}

/// What a module provides and requires: it is required by its path, and
/// whatever requires it is handed its source, since the go command
/// builds a module it requires from source (what its packages embed its
/// Plan hands beside it); it requires what its go.mod says.
fn interface(module: Module, manifest: &str) -> (Vec<Provision>, Vec<Requirement>) {
    let provides = vec![Provision {
        coordinate: Some(coordinate(module.path)),
        sources: "module".into(),
        ..Default::default()
    }];
    let requires = module
        .requires
        .into_iter()
        .map(|required| Requirement {
            outside: false,
            coordinate: Some(coordinate(required.path)),
            origin: Some(Origin {
                path: manifest.to_string(),
                line: required.line,
            }),
            version: required.version,
        })
        .collect();
    (provides, requires)
}

/// What a module's actions are planned from: what the go command said
/// of it on each platform, gathered.
struct Planned {
    /// The directories of its packages, on any worker.
    packages: Vec<String>,
    tested: Vec<Tested>,
    /// Its programs on the workers, offered.
    programs: Vec<(String, String)>,
    shipped: Vec<Shipped>,
    /// What its packages embed, on any platform it was evaluated for.
    embeds: Vec<String>,
}

impl Planned {
    fn of(repo: &Repository, root: &str, listed: &Listed, shards: usize) -> Result<Self, Error> {
        let workers: Vec<_> = workers(repo)
            .filter_map(|(os, arch)| listed.of(os, arch))
            .collect();
        let mut packages = std::collections::BTreeSet::new();
        // Each directory with tests, by how many workers build them and
        // the files that declare them.
        let mut tests = std::collections::BTreeMap::<&str, (usize, Vec<&str>)>::new();
        for listing in &workers {
            for package in &listing.packages {
                packages.insert(package.directory.clone());
                if !package.tests.is_empty() {
                    let held = tests.entry(&package.directory).or_default();
                    held.0 += 1;
                    held.1.extend(package.tests.iter().map(String::as_str));
                }
            }
        }
        let mut tested = Vec::with_capacity(tests.len());
        for (directory, (built, files)) in tests {
            let mut names = std::collections::BTreeSet::new();
            // A package's tests are read for their names only where
            // they are cut into shards.
            if shards > 1 {
                let mut files = files;
                files.sort_unstable();
                files.dedup();
                for file in files {
                    if let Some(source) = repo.text(&join(root, file))? {
                        crate::programs::test_names(&source, &mut names);
                    }
                }
            }
            tested.push(Tested {
                directory: directory.to_string(),
                names,
                everywhere: built == workers.len(),
            });
        }
        let programs_of = |listing: &crate::listed::Listing| {
            listing
                .packages
                .iter()
                .filter_map(|package| Some((package.program.clone()?, package.directory.clone())))
                .collect::<Vec<_>>()
        };
        let on_workers: Vec<(String, String)> = workers
            .iter()
            .flat_map(|listing| programs_of(listing))
            .collect();
        let programs = offered(on_workers.iter().map(|(n, d)| (n.as_str(), d.as_str())));
        let mut shipped = Vec::new();
        for platform in repo.platforms() {
            let Some((os, arch)) = platform.split_once('/') else {
                continue;
            };
            let Some(listing) = listed.of(os, arch) else {
                continue;
            };
            let on = programs_of(listing);
            shipped.push(Shipped {
                os: os.to_string(),
                arch: arch.to_string(),
                programs: offered(on.iter().map(|(n, d)| (n.as_str(), d.as_str()))),
            });
        }
        let mut embeds: Vec<String> = listed
            .listings
            .iter()
            .flat_map(|listing| listing.packages.iter())
            .flat_map(|package| package.embeds.iter().cloned())
            .collect();
        embeds.sort();
        embeds.dedup();
        Ok(Self {
            packages: packages.into_iter().collect(),
            tested,
            programs,
            shipped,
            embeds,
        })
    }
}

/// What may be fetched for a module: what its go.sum locks, built alone;
/// in a workspace, what any go.sum of the repository or the go.work.sum
/// locks (`crate::work::locked`); nothing, where the go command builds
/// it from a vendor directory, as it fetches nothing then.
fn fetchable(
    repo: &Repository,
    root: &str,
    module: &Module,
    workspace: Option<&crate::work::Workspace>,
    vendor: Option<&str>,
) -> Result<crate::manifest::Locked, Error> {
    match (vendor, workspace) {
        (Some(_), _) => Ok(crate::manifest::Locked::default()),
        (None, Some(workspace)) => crate::work::locked(repo, module, workspace),
        (None, None) => locked(repo, root, module),
    }
}

/// What a module is handed of the modules of the workspace, and where.
struct Handing {
    /// Of the repository, each where its directory is (`{root}`): a
    /// main module of its go.work, or one replaced by a directory, that
    /// the go command builds it with.
    local: Vec<String>,
    /// Required by its coordinate alone, which nothing locks, the go.mod
    /// does not replace, no go.work uses and nothing vendors: the workspace's, beneath
    /// the module, where the go.work its Arrange writes replaces it.
    alone: Vec<String>,
    external: std::collections::BTreeSet<String>,
    /// Of `local`, what its go.mod does not require, with the line that
    /// says it: its replace line, or its module line.
    extras: Vec<(String, i32)>,
    inputs: Vec<Input>,
}

impl Handing {
    fn of(
        module: &Module,
        locked: &crate::manifest::Locked,
        listed: Option<&crate::work::Listed>,
        imported: &std::collections::BTreeSet<String>,
        vendored: bool,
    ) -> Self {
        // A main module of the workspace is handed where the module is
        // built with it: its go.mod requires it, or a package of it is
        // among what the go command lists the module built with. Of every
        // other the go command reads only the go.mod, which the files of
        // the workspace hold (`crate::work::files`).
        let local: Vec<String> = match listed {
            Some(listed) => listed
                .modules
                .iter()
                .filter(|of| of.local() && of.path != module.path)
                .filter(|of| {
                    !of.main
                        || imported.contains(&of.path)
                        || module
                            .requires
                            .iter()
                            .any(|required| required.path == of.path)
                })
                .map(|of| of.path.clone())
                .collect(),
            None => module
                .requires
                .iter()
                .filter(|required| module.replaces(&required.path))
                .map(|required| required.path.clone())
                .collect(),
        };
        // A version in go.mod alone cannot distinguish a sibling from
        // an external dependency. Use the selected module from go list
        // and its lock, including a go.work replacement at another path.
        let required: std::collections::BTreeSet<_> =
            module.requires.iter().map(|r| r.path.as_str()).collect();
        let locks: std::collections::BTreeSet<_> = locked
            .entries
            .iter()
            .map(|entry| entry.module.as_str())
            .collect();
        let mut external = std::collections::BTreeSet::new();
        for of in listed.iter().flat_map(|listed| &listed.modules) {
            if of.main || !required.contains(of.path.as_str()) {
                continue;
            }
            let (path, version) = of
                .replace
                .as_ref()
                .map_or((&of.path, &of.version), |(p, v)| (p, v));
            if !version.is_empty() && locks.contains(format!("{path}@{version}").as_str()) {
                external.insert(of.path.clone());
            }
        }
        let alone: Vec<String> = module
            .requires
            .iter()
            .map(|required| required.path.clone())
            // What is vendored is built from there, whoever provides it.
            .filter(|_| !vendored)
            .filter(|path| {
                !local.contains(path)
                    && !external.contains(path)
                    && !module.replaces(path)
                    && !locked.entries.iter().any(|entry| entry.path == *path)
            })
            .collect();
        let extras = local
            .iter()
            .filter(|path| {
                !module
                    .requires
                    .iter()
                    .any(|required| required.path == **path)
            })
            .map(|path| {
                let line = module
                    .replacements
                    .iter()
                    .find(|(name, _, _)| name == path)
                    .map_or(module.line, |(_, _, line)| *line);
                (path.clone(), line)
            })
            .collect();
        let inputs = local
            .iter()
            .map(|path| Input::dependency(coordinate(path.clone()), "{root}"))
            .chain(alone.iter().map(|path| {
                Input::dependency(
                    coordinate(path.clone()),
                    format!("{}/{{name}}", crate::actions::REQUIRED),
                )
            }))
            .collect();
        Self {
            local,
            alone,
            external,
            extras,
            inputs,
        }
    }
}
