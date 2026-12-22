use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::actions::{self, CHART, LINT, TEMPLATE};
use crate::chart::{self, coordinate_of};

pub(crate) struct HelmPlugin;

/// Whether a directory is a chart within another's `charts/`: a subchart,
/// which Helm reads as part of the chart that holds it, and no project of
/// its own.
fn subchart(repo: &Repository, root: &str) -> Result<bool, Error> {
    let parts: Vec<&str> = root.split('/').collect();
    // Helm loads no chart of charts/ whose name begins "_" or ".".
    for (at, window) in parts.windows(2).enumerate() {
        if window[0] == "charts" && !window[1].starts_with(['_', '.']) {
            let holder = parts[..at].join("/");
            if repo.read(&join(&holder, "Chart.yaml"))?.is_some() {
                return Ok(true);
            }
        }
    }
    Ok(false)
}

/// The kind an action is named, before the piece of it it is: `lint` of
/// `lint/k3d`, the lint with a chart's `ci/k3d-values.yaml`.
fn kind_of(action: &str) -> &str {
    action.split_once('/').map_or(action, |(kind, _)| kind)
}

impl Plugin for HelmPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "helm".into(),
            interests: vec!["**/Chart.yaml".into()],
            options: vec![
                PluginOption::new("repository", Value::String(String::new())).entity_settable(),
                PluginOption::new("release-app-version", Value::Bool(false)).entity_settable(),
            ],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        if subchart(repo, root)? {
            return Ok(Analysis::default());
        }
        let Some(chart) = chart::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        repo.pinned("helm", &chart.manifest)?;
        let destination = repo.option_str("repository")?;
        if !destination.is_empty()
            && !destination
                .strip_prefix("oci://")
                .is_some_and(frontseat_plugin::image_reference::repository)
        {
            return Err(Error::invalid(
                "invalid-repository",
                &chart.manifest,
                "Helm publication requires an OCI repository",
                "Set repository to oci://registry/path.",
            ));
        }
        let stamp_app = repo.option_bool("release-app-version")?;
        let requires = chart
            .local
            .iter()
            .map(|local| Requirement {
                outside: false,
                coordinate: Some(coordinate_of(&local.directory)),
                origin: Some(local.origin.clone()),
                version: local.version.clone(),
            })
            .collect();
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "helm-chart".into(),
                name: chart.name.clone(),
                manifest: chart.manifest.clone(),
                provides: vec![Provision {
                    coordinate: Some(coordinate_of(&chart.directory)),
                    sources: CHART.into(),
                    // What its fetch left in charts/ is handed with it,
                    // where Helm reads it.
                    artifacts: chart
                        .fetched
                        .iter()
                        .map(|_| OutputRef {
                            action: actions::FETCH.into(),
                            output: actions::FETCHED.into(),
                        })
                        .collect(),
                    ..Default::default()
                }],
                requires,
                actions: actions::of(&chart, destination, stamp_app, repo.profile()?)?,
                input_sets: vec![actions::chart_files(&chart)],
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    /// Helm finds a chart handed into `charts/` by itself: nothing is
    /// written for it.
    fn arrange(
        &self,
        _repo: &Repository,
        _root: &str,
        actions: &[String],
        _handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        if let Some(other) = actions.iter().find(|action| {
            *action != frontseat_plugin::kinds::PACKAGE
                && ![LINT, TEMPLATE].contains(&kind_of(action))
        }) {
            return Err(Error::new(
                Code::InvalidArgument,
                "unsupported-arrangement",
                format!("{other} is no action of a chart that is handed what it depends on"),
            )
            .help("Arrange the chart's lint, template or package action."));
        }
        Ok(Vec::new())
    }

    fn report(
        &self,
        repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        // Where a handed chart is, for a finding of its templates; a chart
        // that cannot be read now has its findings said of itself.
        let chart = chart::read(repo, root).ok().flatten();
        Ok(match kind_of(action) {
            LINT => actions::linted(root, chart.as_ref(), printed),
            TEMPLATE => actions::rendered(root, chart.as_ref(), printed),
            _ => Vec::new(),
        })
    }
}

#[cfg(test)]
mod analysis_tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};

    const WEB: &str = "apiVersion: v2\nname: web\nversion: 0.1.0\n";

    fn pinned<P: Plugin>(plugin: &TestPlugin<P>) -> TestContext {
        plugin.context(Profile::Development).tool("helm", "4.3.1")
    }

    #[test]
    fn production_ships_a_chart_without_a_registry() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Production).tool("helm", "4.3.1");
        let host = TestHost::new(Files::new().with("web/Chart.yaml", WEB));
        let answer = plugin.analyze(&host, &context, &["web"]).answered();
        let actions = &answer.analyses[0].projects[0].actions;
        assert!(actions.iter().any(|a| a.is_package() && a.versioned));
        assert!(!actions.iter().any(|a| a.as_publish().is_some()));
    }

    #[test]
    fn a_chart_publishes_its_own_package_to_its_registry() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin).option("repository", "oci://ghcr.io/example/charts");
        let host = TestHost::new(Files::new().with("web/Chart.yaml", WEB));
        let answer = plugin.analyze(&host, &context, &["web"]).answered();
        let actions = &answer.analyses[0].projects[0].actions;
        let package = actions.iter().find(|a| a.is_package()).unwrap();
        assert!(package.versioned);
        assert_eq!(package.outputs[0].path, "web.tgz");
        assert!(package.inputs.contains(&Input::source("!web.tgz")));
        let publish = actions.iter().find(|a| a.as_publish().is_some()).unwrap();
        assert_eq!(
            publish.as_publish().unwrap().environment,
            ["HELM_REGISTRY_CONFIG", "DOCKER_CONFIG"]
        );
        assert_eq!(
            publish.command.as_ref().unwrap().arguments,
            ["helm", "push", "./web.tgz", "oci://ghcr.io/example/charts"]
        );
    }

    /// A directory that holds a Chart.yaml is a chart, named as its
    /// Chart.yaml names it, linted and rendered by checks over its own
    /// files. The control: a chart beneath another's charts/ is part of
    /// that one, and no project, while a directory named charts that no
    /// chart holds is any directory.
    #[test]
    fn a_chart_is_a_directory_that_holds_a_chart_yaml() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let host = TestHost::new(Files::new().with("charts/web/Chart.yaml", WEB).with(
            "charts/web/charts/sub/Chart.yaml",
            "apiVersion: v2\nname: sub\nversion: 0.1.0\n",
        ));
        let analysis = plugin
            .analyze(&host, &context, &["charts/web", "charts/web/charts/sub"])
            .answered();
        let project = &analysis.analyses[0].projects[0];
        assert_eq!(
            (
                project.name.as_str(),
                project.kind.as_str(),
                project.manifest.as_str()
            ),
            ("web", "helm-chart", "charts/web/Chart.yaml")
        );
        let actions: Vec<(&str, &[String], bool)> = project
            .actions
            .iter()
            .map(|action| {
                (
                    action.name.as_str(),
                    action.command.as_ref().unwrap().arguments.as_slice(),
                    action.as_check().is_some(),
                )
            })
            .collect();
        assert_eq!(
            actions,
            [
                (
                    "lint",
                    &[
                        "helm".to_string(),
                        "lint".into(),
                        "--strict".into(),
                        ".".into()
                    ][..],
                    true
                ),
                (
                    "template",
                    &["helm".to_string(), "template".into(), ".".into()][..],
                    true
                ),
            ]
        );
        assert!(project.requires.is_empty());
        assert!(analysis.analyses[1].projects.is_empty());
    }

    /// A chart's actions run helm as the repository pins it: one that pins
    /// none is refused when it is analysed, beside a pinned control.
    #[test]
    fn a_repository_that_pins_no_helm_is_refused() {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(Files::new().with("web/Chart.yaml", WEB));
        plugin.analyze(&host, &pinned(&plugin), &["web"]).answered();
        plugin
            .analyze(&host, &plugin.context(Profile::Development), &["web"])
            .refused("unpinned-tool");
    }

    /// A chart that depends on another of the repository by file:// is
    /// served: it requires that chart, at the line it names it, at the
    /// version its lock says, and is handed its files into charts/, where
    /// Helm looks, and not a copy the checkout holds there. One that
    /// depends on a chart fetched from outside, with no lock to fetch it
    /// from, is refused by name, as is a
    /// dependency's own dependency outside it; a dependency in the chart's
    /// own charts/ is in its files, and requires nothing.
    #[test]
    fn a_local_dependency_is_served_and_a_remote_one_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let common = "apiVersion: v2\nname: common\nversion: 0.2.0\n";
        let depending = |repository: &str| {
            format!("apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: vendored\n    version: 1.0.0\n  - name: common\n    version: 0.2.0\n    repository: {repository}\n")
        };
        let files = |web: String| {
            Files::new()
                .with("web/Chart.yaml", web)
                .with("web/Chart.lock", "dependencies:\n- name: common\n  repository: file://../library\n  version: 0.2.0\ndigest: sha256:0\ngenerated: \"2026-11-26T00:00:00Z\"\n")
                .with("library/Chart.yaml", common)
        };
        // With no lock, which a fetch fetches from, as `helm dependency
        // build` does.
        let unlocked = |web: String| {
            Files::new()
                .with("web/Chart.yaml", web)
                .with("library/Chart.yaml", common)
        };
        let analysis = plugin
            .analyze(
                &TestHost::new(files(depending("file://../library"))),
                &context,
                &["web"],
            )
            .answered();
        let project = &analysis.analyses[0].projects[0];
        assert_eq!(
            project.requires,
            [Requirement {
                outside: false,
                coordinate: Some(Coordinate {
                    ecosystem: "helm".into(),
                    name: "library".into()
                }),
                origin: Some(Origin {
                    path: "web/Chart.yaml".into(),
                    line: 7
                }),
                version: "0.2.0".into(),
            }]
        );
        assert_eq!(
            project.actions[0].inputs,
            [
                Input::set("chart"),
                Input::source("!charts/common/**"),
                Input::source("!charts/common-[0-9]*.tgz"),
                Input::dependency(
                    Coordinate {
                        ecosystem: "helm".into(),
                        name: "library".into()
                    },
                    "charts/common"
                ),
            ]
        );
        let provided = plugin
            .analyze(
                &TestHost::new(files(depending("file://../library"))),
                &context,
                &["library"],
            )
            .answered();
        assert_eq!(
            provided.analyses[0].projects[0].provides[0].sources,
            "chart"
        );

        // With no lock, and nothing in charts/, Helm fetches the chart
        // and writes the lock (`helm dependency update`); one named by an
        // alias of a machine's own Helm is refused by name.
        let fetches = |files: Files| -> bool {
            plugin
                .analyze(&TestHost::new(files), &context, &["web"])
                .answered()
                .analyses[0]
                .projects[0]
                .actions
                .iter()
                .any(|action| action.is_fetch())
        };
        for remote in [
            "oci://registry.example.com/charts",
            "https://charts.example.com",
        ] {
            assert!(fetches(unlocked(depending(remote))), "{remote}");
        }
        let refused = plugin
            .analyze(
                &TestHost::new(unlocked(depending("\"@stable\""))),
                &context,
                &["web"],
            )
            .refused("repository-aliases-not-served");
        assert_eq!(refused.code, Code::Unimplemented);
        // A remote dependency whose chart the checkout holds in charts/,
        // with no lock, is read there, as Helm reads it, and fetches
        // nothing.
        for held in [
            "web/charts/common-0.2.0.tgz",
            "web/charts/common/Chart.yaml",
            "web/charts/by-hand/Chart.yaml",
            "web/charts/common-v0.2.0.tgz",
        ] {
            let held = unlocked(depending("oci://registry.example.com/charts")).with(held, "held");
            assert!(!fetches(held.clone()));
            let served = plugin
                .analyze(&TestHost::new(held), &context, &["web"])
                .answered();
            assert!(served.analyses[0].projects[0].requires.is_empty());
        }
        // Helm knows a chart of charts/ by the name inside it, whatever
        // its directory or archive is named (by-hand, common-v0.2.0.tgz,
        // above), and loads none whose name begins "_" or ".": whether
        // one is the dependency is Helm's to say, as its lint and
        // template do. A chart Helm passes over is none, and the chart is
        // fetched.
        assert!(fetches(
            unlocked(depending("oci://registry.example.com/charts"))
                .with("web/charts/_passed/Chart.yaml", common)
        ));
        // A directory within the chart that is not of its charts/ is not
        // where Helm looks.
        let within = files(depending("file://./sub")).with("web/sub/Chart.yaml", common);
        let refused = plugin
            .analyze(&TestHost::new(within), &context, &["web"])
            .refused("invalid-manifest");
        assert!(refused.message.contains("charts/"), "{}", refused.message);
        let deeper = files(depending("file://../library")).with(
            "library/Chart.yaml",
            "apiVersion: v2\nname: common\nversion: 0.2.0\ndependencies:\n  - name: base\n    repository: file://../base\n",
        );
        plugin
            .analyze(&TestHost::new(deeper), &context, &["web"])
            .refused("transitive-dependencies-not-served");
        // Helm says nothing of a dependency's own dependency that is
        // missing: it renders without it. One fetched from outside, where
        // the dependency's charts/ holds a chart and it holds no lock, is
        // fetched by nothing and refused by name; the control, one of no
        // repository, which nothing fetches, is served as Helm renders it.
        let library = |dependency: &str| {
            files(depending("file://../library"))
                .with(
                    "library/Chart.yaml",
                    format!("apiVersion: v2\nname: common\nversion: 0.2.0\ndependencies:\n  - name: base\n    version: 1.0.0\n{dependency}"),
                )
                .with("library/charts/other/Chart.yaml", "apiVersion: v2\nname: other\nversion: 1.0.0\n")
        };
        plugin
            .analyze(
                &TestHost::new(library(
                    "    repository: oci://registry.example.com/charts\n",
                )),
                &context,
                &["web"],
            )
            .refused("transitive-dependencies-not-served");
        plugin
            .analyze(&TestHost::new(library("")), &context, &["web"])
            .answered();
        // A dependency that holds nothing in its charts/ and no lock is
        // fetched by its own fetch, which writes its lock, and handed with
        // what it left.
        let fetching = files(depending("file://../library")).with(
            "library/Chart.yaml",
            "apiVersion: v2\nname: common\nversion: 0.2.0\ndependencies:\n  - name: base\n    version: 1.0.0\n    repository: oci://registry.example.com/charts\n",
        );
        let analysis = plugin
            .analyze(&TestHost::new(fetching), &context, &["web", "library"])
            .answered();
        assert_eq!(analysis.analyses[0].projects[0].requires.len(), 1);
        assert_eq!(
            analysis.analyses[1].projects[0].provides[0].artifacts.len(),
            1
        );
        for (wrong, why) in [
            ("file://../elsewhere", "holds no chart"),
            ("file://../../outside", "outside the repository"),
        ] {
            let refused = plugin
                .analyze(&TestHost::new(files(depending(wrong))), &context, &["web"])
                .refused("invalid-manifest");
            assert!(
                refused.message.contains(why),
                "{wrong}: {}",
                refused.message
            );
        }
    }

    /// A chart that depends on charts fetched from outside, and holds the
    /// lock `helm dependency update` wrote, is fetched as `helm
    /// dependency build` fetches it: by Helm, from the lock, on the grid,
    /// given the chart's manifest and lock and nothing else, so that only
    /// a change to them fetches again, and told the chart repositories it
    /// fetches from, which Helm reads from its own file. What it leaves
    /// in charts/ is what lint and template read there, in place of what
    /// the checkout holds, and what the chart hands to a chart that
    /// depends on it. The control: a chart that fetches nothing has no
    /// fetch.
    #[test]
    fn a_chart_that_depends_on_charts_fetched_from_outside_is_fetched_from_its_lock() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let web = "apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n  - name: podinfo\n    alias: legacy\n    version: 6.6.3\n    repository: https://stefanprodan.github.io/podinfo\n";
        let host = TestHost::new(
            Files::new()
                .with("web/Chart.yaml", web)
                .with("web/Chart.lock", "dependencies:\n- name: podinfo\n  repository: oci://ghcr.io/stefanprodan/charts\n  version: 6.7.1\n- name: podinfo\n  repository: https://stefanprodan.github.io/podinfo\n  version: 6.6.3\ndigest: sha256:0\ngenerated: \"2026-12-05T00:00:00Z\"\n")
                .with("web/charts/podinfo-6.0.0.tgz", "stale"),
        );
        let analysis = plugin.analyze(&host, &context, &["web"]).answered();
        let project = &analysis.analyses[0].projects[0];
        let action = |name: &str| {
            project
                .actions
                .iter()
                .find(|action| action.name == name)
                .unwrap_or_else(|| panic!("no {name} among {:?}", project.actions))
        };
        let repositories = action("fetch/helm/repositories/web");
        assert_eq!(
            repositories.files,
            [File {
                path: "~/.config/helm/repositories.yaml".into(),
                content: b"repositories:\n- name: \"0\"\n  url: \"https://stefanprodan.github.io/podinfo\"\n".to_vec(),
                executable: false,
            }]
        );
        let fetch = action("fetch");
        assert!(fetch.is_fetch());
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments,
            ["helm", "dependency", "build", "."]
        );
        assert_eq!(fetch.tools, ["helm"]);
        assert_eq!(
            fetch.inputs,
            [
                Input::source("Chart.yaml"),
                Input::source("Chart.lock"),
                Input::source("requirements.yaml"),
                Input::source("requirements.lock"),
                Input::output("fetch/helm/repositories/web"),
            ]
        );
        assert_eq!(fetch.outputs, [Output::required("charts/")]);
        for name in ["lint", "template"] {
            assert_eq!(
                action(name).inputs,
                [Input::set("chart"), Input::output("fetch")],
                "{name}"
            );
        }
        assert!(project.input_sets[0]
            .inputs
            .contains(&Input::source("!charts/**")));
        assert_eq!(
            project.provides[0].artifacts,
            [OutputRef {
                action: "fetch".into(),
                output: "charts/".into()
            }]
        );

        // An OCI registry alone is told no chart repository.
        let oci = TestHost::new(
            Files::new()
                .with("web/Chart.yaml", "apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n")
                .with("web/Chart.lock", "dependencies: []\n"),
        );
        let names: Vec<String> = plugin.analyze(&oci, &context, &["web"]).answered().analyses[0]
            .projects[0]
            .actions
            .iter()
            .map(|action| action.name.clone())
            .collect();
        assert_eq!(names, ["fetch", "lint", "template"]);

        // The control.
        let none = TestHost::new(
            Files::new()
                .with(
                    "web/Chart.yaml",
                    "apiVersion: v2\nname: web\nversion: 0.1.0\n",
                )
                .with("web/Chart.lock", "dependencies: []\n"),
        );
        let project = plugin
            .analyze(&none, &context, &["web"])
            .answered()
            .analyses[0]
            .projects[0]
            .clone();
        assert!(project
            .actions
            .iter()
            .all(|action| !action.is_fetch() && action.as_shared_fetch().is_none()));
        assert!(project.provides[0].artifacts.is_empty());
    }

    /// A chart with no lock is fetched by `helm dependency update`, which
    /// resolves each dependency and writes the lock, kept beside what it
    /// fetched. Only a version that is one version, as Helm reads a
    /// constraint (Masterminds' semver: no operator or `=`, a `v` or not,
    /// all three numbers), resolves the same whenever it is fetched: any
    /// other floats, and is refused by name at its line, a constraint Helm
    /// cannot read among them. The controls are the exact ones, served.
    #[test]
    fn a_chart_with_no_lock_is_fetched_where_each_version_is_one_version() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let chart = |version: &str| {
            Files::new().with(
                "web/Chart.yaml",
                format!("apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: podinfo\n    version: {version}\n    repository: oci://ghcr.io/stefanprodan/charts\n"),
            )
        };
        for exact in [
            "6.7.1",
            "\"=6.7.1\"",
            "v6.7.1",
            "\" = v6.7.1 \"",
            "6.7.1-rc.1",
            "6.7.1+build.5",
        ] {
            let project = plugin
                .analyze(&TestHost::new(chart(exact)), &context, &["web"])
                .answered()
                .analyses[0]
                .projects[0]
                .clone();
            let fetch = project
                .actions
                .iter()
                .find(|action| action.is_fetch())
                .unwrap_or_else(|| panic!("{exact} is fetched"));
            assert_eq!(
                fetch.command.as_ref().unwrap().arguments,
                ["helm", "dependency", "update", "."],
                "{exact}"
            );
            assert_eq!(
                fetch.outputs,
                [
                    Output::required("charts/"),
                    Output::optional("Chart.lock"),
                    Output::optional("requirements.lock"),
                ],
                "{exact}"
            );
        }
        for floating in [
            "^6.7.1",
            "~6.7.1",
            "\">=6.7.1\"",
            "\"!=6.7.1\"",
            "\"6.7\"",
            "6.x",
            "\"*\"",
            "\"\"",
            "\"6.7.1 || 6.7.2\"",
            "\"6.7.1 - 6.7.2\"",
            "\">6.7.0 <6.7.2\"",
            "06.7.1",
            "6.7.1-01",
            "\"==6.7.1\"",
        ] {
            let refused = plugin
                .analyze(&TestHost::new(chart(floating)), &context, &["web"])
                .refused("floating-version");
            assert_eq!(
                (refused.path.as_str(), refused.line),
                ("web/Chart.yaml", 5),
                "{floating}"
            );
        }
        // A dependency that names no version floats too.
        plugin
            .analyze(
                &TestHost::new(Files::new().with(
                    "web/Chart.yaml",
                    "apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: podinfo\n    repository: oci://ghcr.io/stefanprodan/charts\n",
                )),
                &context,
                &["web"],
            )
            .refused("floating-version");
        // The lock holds it: with one, a range is Helm's to build from it.
        plugin
            .analyze(
                &TestHost::new(chart("^6.7.1").with("web/Chart.lock", "dependencies: []\n")),
                &context,
                &["web"],
            )
            .answered();
    }

    /// What a fetch from the lock does not serve beside it is refused by
    /// name: a chart repository named by an alias of the machine's own
    /// Helm, a dependency on a chart of the repository, which Helm would
    /// archive from where it is, and a chart the checkout holds in
    /// charts/ as a directory, which Helm would read beside what it
    /// fetched. A dependency of a chart of the repository that is fetched
    /// from its own lock is the dependency's to fetch, and served. The
    /// controls: each chart without what is refused.
    #[test]
    fn what_a_fetch_does_not_serve_beside_it_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let chart = |more: &str| {
            format!("apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n{more}")
        };
        let files = |chart: String| {
            Files::new()
                .with("web/Chart.yaml", chart)
                .with("web/Chart.lock", "dependencies: []\n")
                .with(
                    "library/Chart.yaml",
                    "apiVersion: v2\nname: common\nversion: 0.2.0\n",
                )
        };
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["web"]);
        analyze(files(chart(""))).answered();
        for (files, reason) in [
            (
                files(chart(
                    "  - name: other\n    version: 1.0.0\n    repository: \"@stable\"\n",
                )),
                "repository-aliases-not-served",
            ),
            (
                files(chart(
                    "  - name: common\n    version: 0.2.0\n    repository: file://../library\n",
                )),
                "fetched-beside-local-not-served",
            ),
            (
                files(chart("")).with(
                    "web/charts/held/Chart.yaml",
                    "apiVersion: v2\nname: held\nversion: 1.0.0\n",
                ),
                "fetched-beside-held-not-served",
            ),
        ] {
            assert_eq!(
                analyze(files).refused(reason).code,
                Code::Unimplemented,
                "{reason}"
            );
        }
        // A chart Helm passes over, and an archive the fetch replaces.
        analyze(
            files(chart(""))
                .with("web/charts/_held/Chart.yaml", "x")
                .with("web/charts/podinfo-1.0.0.tgz", "x"),
        )
        .answered();

        // web depends on library by file://, which depends on podinfo,
        // fetched from library's own lock: web is handed library with
        // what library's fetch left.
        let transitive = Files::new()
            .with("web/Chart.yaml", "apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: common\n    version: 0.2.0\n    repository: file://../library\n")
            .with("library/Chart.yaml", "apiVersion: v2\nname: common\nversion: 0.2.0\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n")
            .with("library/Chart.lock", "dependencies: []\n");
        let analysis = plugin
            .analyze(&TestHost::new(transitive), &context, &["web", "library"])
            .answered();
        assert_eq!(analysis.analyses[0].projects[0].requires.len(), 1);
        assert_eq!(
            analysis.analyses[1].projects[0].provides[0].artifacts,
            [OutputRef {
                action: "fetch".into(),
                output: "charts/".into()
            }]
        );
    }

    /// Helm reads a chart's dependencies from requirements.yaml over
    /// Chart.yaml, and its lock from requirements.lock over Chart.lock,
    /// as its loader does; a lock that is not one is refused, as Helm
    /// refuses to load the chart.
    #[test]
    fn dependencies_and_their_lock_are_read_as_helm_reads_them() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let host = |lock: &str| {
            TestHost::new(
                Files::new()
                    .with(
                        "web/Chart.yaml",
                        "apiVersion: v1\nname: web\nversion: 0.1.0\n",
                    )
                    .with(
                        "web/requirements.yaml",
                        "dependencies:\n  - name: common\n    repository: file://../library\n",
                    )
                    .with(
                        "web/Chart.lock",
                        "dependencies:\n- name: common\n  version: 0.1.0\n",
                    )
                    .with("web/requirements.lock", lock)
                    .with(
                        "library/Chart.yaml",
                        "apiVersion: v1\nname: common\nversion: 0.3.0\n",
                    ),
            )
        };
        let analysis = plugin
            .analyze(
                &host("dependencies:\n- name: common\n  version: 0.3.0\n"),
                &context,
                &["web"],
            )
            .answered();
        let required = &analysis.analyses[0].projects[0].requires[0];
        assert_eq!(
            (
                required.origin.as_ref().unwrap().path.as_str(),
                required.origin.as_ref().unwrap().line,
                required.version.as_str()
            ),
            ("web/requirements.yaml", 2, "0.3.0")
        );
        plugin
            .analyze(&host("dependencies: [\n"), &context, &["web"])
            .refused("invalid-yaml");
    }

    /// Two charts of one name, in two directories, are two charts: each is
    /// provided by its directory, and a file:// dependency requires the
    /// one it names.
    #[test]
    fn two_charts_of_one_name_are_provided_apart() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let host = TestHost::new(
            Files::new()
                .with(
                    "a/Chart.yaml",
                    "apiVersion: v2\nname: app\nversion: 0.1.0\n",
                )
                .with(
                    "b/Chart.yaml",
                    "apiVersion: v2\nname: app\nversion: 0.1.0\n",
                )
                .with("Chart.yaml", "apiVersion: v2\nname: top\nversion: 0.1.0\n"),
        );
        let analysis = plugin.analyze(&host, &context, &["a", "b", ""]).answered();
        let provided: Vec<&str> = analysis
            .analyses
            .iter()
            .map(|a| {
                a.projects[0].provides[0]
                    .coordinate
                    .as_ref()
                    .unwrap()
                    .name
                    .as_str()
            })
            .collect();
        assert_eq!(provided, ["a", "b", "."]);
    }

    /// A chart is linted and rendered with each values file of its ci/
    /// whose name ends -values.yaml, as chart-testing finds them
    /// (`ci/*-values.yaml`), by one action of each kind for each, named
    /// for the file: and then not bare, as chart-testing does not. What
    /// is no such file, or beneath ci/'s own directories, is none. The
    /// control: a chart with none is linted and rendered bare.
    #[test]
    fn a_chart_is_checked_with_each_of_its_ci_values_files() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let files = Files::new()
            .with("web/Chart.yaml", WEB)
            .with("web/ci/k3d-values.yaml", "a: 1\n")
            .with("web/ci/cilium-values.yaml", "a: 2\n")
            .with("web/ci/values.yaml", "not one\n")
            .with("web/ci/k3d-values.yml", "not one\n")
            .with("web/ci/deeper/x-values.yaml", "not one\n")
            .with("web/values-values.yaml", "not one\n");
        let projects = plugin
            .analyze(&TestHost::new(files), &context, &["web"])
            .projects();
        let actions: Vec<(&str, Vec<&str>, bool)> = projects[0]
            .actions
            .iter()
            .map(|action| {
                (
                    action.name.as_str(),
                    action
                        .command
                        .as_ref()
                        .unwrap()
                        .arguments
                        .iter()
                        .map(String::as_str)
                        .collect(),
                    action.as_check().is_some(),
                )
            })
            .collect();
        assert_eq!(
            actions,
            [
                (
                    "lint/cilium",
                    vec![
                        "helm",
                        "lint",
                        "--strict",
                        "--values",
                        "ci/cilium-values.yaml",
                        "."
                    ],
                    true
                ),
                (
                    "template/cilium",
                    vec!["helm", "template", "--values", "ci/cilium-values.yaml", "."],
                    true
                ),
                (
                    "lint/k3d",
                    vec![
                        "helm",
                        "lint",
                        "--strict",
                        "--values",
                        "ci/k3d-values.yaml",
                        "."
                    ],
                    true
                ),
                (
                    "template/k3d",
                    vec!["helm", "template", "--values", "ci/k3d-values.yaml", "."],
                    true
                ),
            ]
        );
        // Each reads the whole chart, as Helm loads it.
        assert_eq!(projects[0].actions[0].inputs.len(), 1);
        // The control: without ci/, the chart's own lint and template.
        let bare = plugin
            .analyze(
                &TestHost::new(Files::new().with("web/Chart.yaml", WEB)),
                &context,
                &["web"],
            )
            .projects();
        let names: Vec<&str> = bare[0].actions.iter().map(|a| a.name.as_str()).collect();
        assert_eq!(names, ["lint", "template"]);
    }

    /// Every values file chart-testing would use names checks of its own,
    /// and no two alike: a name before -values.yaml that could be no
    /// piece of an action's name is written with each byte it may not
    /// hold as ~ and its hex, and one that can is written as it is.
    #[test]
    fn every_ci_values_file_names_checks_of_its_own() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        for (name, piece) in [
            ("", "~"),
            ("a b", "a~20b"),
            ("é", "~c3~a9"),
            (".", "~2e"),
            ("..", "~2e~2e"),
            ("a~20b", "a~7e20b"),
            ("A.b_c+e@f", "A.b_c+e@f"),
        ] {
            let files = Files::new()
                .with("web/Chart.yaml", WEB)
                .with(&format!("web/ci/{name}-values.yaml"), "a: 1\n");
            let projects = plugin
                .analyze(&TestHost::new(files), &context, &["web"])
                .projects();
            assert_eq!(projects[0].actions[0].name, format!("lint/{piece}"));
            assert_eq!(
                projects[0].actions[0].command.as_ref().unwrap().arguments[4],
                format!("ci/{name}-values.yaml")
            );
        }
    }

    /// What a ci values file's lint and template found is reported as the
    /// chart's lint and template report it, and each is arranged as they
    /// are.
    #[test]
    fn a_ci_values_files_checks_are_reported_and_arranged_as_the_charts_are() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let host = TestHost::new(
            Files::new()
                .with("web/Chart.yaml", WEB)
                .with("web/ci/k3d-values.yaml", "a: 1\n"),
        );
        let failed = Printed::new(
            1,
            Vec::new(),
            "Error: parse error at (web/templates/a.yaml:2): unclosed action\n",
        );
        let found = plugin
            .report(&host, &context, "web", "template/k3d", &failed)
            .answered();
        assert_eq!(found.diagnostics[0].rule_id, "helm/template");
        let linted = Printed::new(
            1,
            "[ERROR] templates/: parse error at (web/templates/a.yaml:2): x\n",
            Vec::new(),
        );
        let found = plugin
            .report(&host, &context, "web", "lint/k3d", &linted)
            .answered();
        assert_eq!(found.diagnostics[0].rule_id, "helm/lint");
        plugin
            .arrange(&host, &context, "web", &["lint/k3d", "template/k3d"], &[])
            .answered();
        plugin
            .arrange(&host, &context, "web", &["fetch/k3d"], &[])
            .refused("unsupported-arrangement");
        plugin
            .arrange(&host, &context, "web", &["package/k3d"], &[])
            .refused("unsupported-arrangement");
    }

    /// What Helm reads as nothing is nothing: a repository or a name that
    /// is null, a requirements.yaml or a lock that holds no document, a
    /// requirements.yaml whose dependencies are null, which clears
    /// Chart.yaml's. A chart beneath charts/_x is one Helm does not load,
    /// and no subchart.
    #[test]
    fn what_helm_reads_as_nothing_is_nothing() {
        let plugin = TestPlugin::new(crate::served());
        let context = pinned(&plugin);
        let analyze = |files: Files, root: &str| {
            plugin
                .analyze(&TestHost::new(files), &context, &[root])
                .answered()
                .analyses
                .remove(0)
                .projects
        };
        let web = |dependencies: &str| {
            Files::new().with(
                "web/Chart.yaml",
                format!("apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n{dependencies}"),
            )
        };
        let null = analyze(
            web("  - name: common\n    repository:\n  - name: other\n    repository: ~\n"),
            "web",
        );
        assert!(null[0].requires.is_empty());
        let empty = web("  - name: gone\n    repository: file://../gone\n")
            .with("web/requirements.yaml", "# nothing\n")
            .with("web/Chart.lock", "")
            .with("web/requirements.lock", "# nothing\n");
        plugin
            .analyze(&TestHost::new(empty.clone()), &context, &["web"])
            .refused("invalid-manifest");
        let cleared = empty.with("web/requirements.yaml", "dependencies: null\n");
        assert!(analyze(cleared, "web")[0].requires.is_empty());
        let ignored = Files::new()
            .with(
                "web/Chart.yaml",
                "apiVersion: v2\nname: web\nversion: 0.1.0\n",
            )
            .with(
                "web/charts/_x/Chart.yaml",
                "apiVersion: v2\nname: x\nversion: 0.1.0\n",
            );
        assert_eq!(analyze(ignored, "web/charts/_x").len(), 1);
    }
}
