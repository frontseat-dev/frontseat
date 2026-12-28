//! The plugin as the host asks it, through the testkit: each refusal
//! beside the same thing served.
use frontseat_plugin::prelude::*;
use frontseat_plugin::{Coverage, Evaluation};
use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};

const ROOT: &str = "/slot/build/action/root";

/// What mojo-io said of the reactor of `repository()`: a parent of two
/// modules, `lib` and `app`, which depends on `lib`, each tested with
/// JUnit.
const MODEL: &[u8] = include_bytes!("../testdata/model/reactor.json");

const PARENT: &str = "<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  <groupId>com.example.frontseat</groupId>\n  <artifactId>parent</artifactId>\n  <version>1.0.0</version>\n  <packaging>pom</packaging>\n  <modules>\n    <module>lib</module>\n    <module>app</module>\n  </modules>\n</project>\n";
const LIB: &str = "<project>\n  <parent>\n    <groupId>com.example.frontseat</groupId>\n    <artifactId>parent</artifactId>\n    <version>1.0.0</version>\n  </parent>\n  <artifactId>lib</artifactId>\n  <dependencies>\n    <dependency>\n      <groupId>org.junit.jupiter</groupId>\n      <artifactId>junit-jupiter</artifactId>\n      <scope>test</scope>\n    </dependency>\n  </dependencies>\n</project>\n";
const APP: &str = "<project>\n  <parent>\n    <groupId>com.example.frontseat</groupId>\n    <artifactId>parent</artifactId>\n    <version>1.0.0</version>\n  </parent>\n  <artifactId>app</artifactId>\n  <dependencies>\n    <dependency>\n      <groupId>com.example.frontseat</groupId>\n      <artifactId>lib</artifactId>\n      <version>${project.version}</version>\n    </dependency>\n    <dependency>\n      <groupId>org.junit.jupiter</groupId>\n      <artifactId>junit-jupiter</artifactId>\n      <scope>test</scope>\n    </dependency>\n  </dependencies>\n</project>\n";

fn context(plugin: &TestPlugin<impl Plugin>) -> TestContext {
    plugin
        .context(Profile::Development)
        .tool("java", "21.0.9+10")
        .tool("maven", "3.9.11")
        .root(ROOT)
}

/// The reactor at `services`, beneath a POM of the repository's root
/// that lists nothing, and a `.mvn` above it.
fn repository() -> Files {
    Files::new()
        .with(
            "pom.xml",
            "<project><artifactId>top</artifactId></project>\n",
        )
        .with(".mvn/maven.config", "-Dquiet=true\n")
        .with("services/pom.xml", PARENT)
        .with("services/lib/pom.xml", LIB)
        .with("services/app/pom.xml", APP)
        .with(
            "services/lib/src/test/java/com/example/lib/GreetingTest.java",
            "class GreetingTest {}\n",
        )
        .with(
            "services/app/src/test/java/com/example/app/AppTest.java",
            "class AppTest {}\n",
        )
}

/// A project with Surefire's executions taken out of it.
fn without_surefire(project: &mut serde_json::Value) {
    project["executions"]
        .as_array_mut()
        .unwrap()
        .retain(|e| e["plugin"] != "org.apache.maven.plugins:maven-surefire-plugin");
}

/// What an action runs, word by word.
fn arguments(action: &Action) -> Vec<&str> {
    let command = action.command.as_ref().expect("the action runs a command");
    command.arguments.iter().map(String::as_str).collect()
}

/// What an action holds a release to: its version, the property that sets
/// versions, why it is refused and the version the project's POM says.
fn held(action: &Action) -> [&str; 4] {
    let words = arguments(action);
    assert_eq!((words[0], words[3]), ("sh", "maven-release"), "{words:?}");
    assert_eq!(words[4], "{frontseat.version}");
    [words[4], words[5], words[6], words[7]]
}

/// The action of a name, which the plugin declared.
fn named<'a>(actions: &'a [Action], name: &str) -> &'a Action {
    let found = actions.iter().find(|action| action.name == name);
    let names: Vec<&str> = actions.iter().map(|a| a.name.as_str()).collect();
    found.unwrap_or_else(|| panic!("{name} is not declared, and {names:?} are"))
}

/// What the evaluation of the reactor whose root is `services` covers.
fn covered(
    plugin: &TestPlugin<impl Plugin>,
    host: &TestHost,
    context: &TestContext,
) -> Vec<Coverage> {
    let analysis = plugin.analyze(host, context, &["services"]).answered();
    named(&analysis.analyses[0].projects[0].actions, "evaluate")
        .as_evaluation()
        .unwrap()
        .covers
        .clone()
}

const EXTENSIONS: &str = "/slot/build/action/root/.frontseat/home/mojo-io/mojo-io-maven-extension.jar:/slot/build/action/root/.frontseat/home/mojo-io/mojo-io-spec.jar";

/// A reactor's root, a POM no POM above lists, declares the fetch of what
/// its build reads, by Maven over its POMs alone, and its evaluation,
/// given the whole repository and what the fetch left, which covers each
/// module its POMs list; what Maven reads above it is staged for each of
/// its actions. Every project fetches mojo-io by its sha256, and a module
/// declares nothing more.
#[test]
fn a_reactors_root_fetches_and_evaluates_the_reactor_and_covers_its_modules() {
    let plugin = TestPlugin::new(crate::served());
    let analysis = plugin
        .analyze(
            &TestHost::new(repository()),
            &context(&plugin),
            &["services", "services/lib"],
        )
        .answered();
    let root = &analysis.analyses[0].projects[0];
    assert_eq!(
        (
            root.name.as_str(),
            root.kind.as_str(),
            root.manifest.as_str()
        ),
        ("parent", "maven-project", "services/pom.xml")
    );
    // The POM above is no parent of the reactor's, and Maven reads none of
    // it; the nearest `.mvn` above is the one Maven reads.
    assert_eq!(root.workspace_files, [".mvn/maven.config"]);
    let mojo_io = named(&root.actions, "fetch/mojo-io@0.8.0");
    let shared = mojo_io.as_shared_fetch().unwrap();
    assert_eq!(
        (
            shared.downloads[0].url.as_str(),
            shared.downloads[0].sha256.as_str(),
            shared.downloads[0].into.as_str()
        ),
        (
            "https://github.com/frontseat-dev/frontseat-maven/releases/download/v0.8.0/mojo-io-0.8.0.tar.gz",
            "2d7d8899a423154034ee1d74a9c3ae34d125c790b7031f85f08fbe6737d55551",
            "~/mojo-io/"
        )
    );
    let fetch = named(&root.actions, "fetch/maven");
    assert!(fetch.is_fetch());
    assert_eq!(fetch.tools, ["java", "maven"]);
    assert_eq!(
        arguments(fetch),
        [
            "java",
            "../.frontseat/home/mojo-io/Fetch.java",
            "../.frontseat/home",
            "mvn",
            "-B",
            "-ntp",
            "-Dorg.slf4j.simpleLogger.logFile=System.err",
            "-f",
            "pom.xml",
            "-Dmaven.repo.local=.frontseat-maven/repository",
            "-Dmaven.ext.class.path=../.frontseat/home/mojo-io/mojo-io-maven-extension.jar:../.frontseat/home/mojo-io/mojo-io-spec.jar",
            "-Djava.io.tmpdir=../.frontseat/home",
            "-Dmojoio.resolve=build",
            "-Dmojoio.describe=.frontseat-maven/fetched.json",
            "-Declipse.p2.mirrors=false",
            "-DforceContextQualifier=qualifier",
            "-b",
            "mojoio-describe",
            "validate",
        ]
    );
    // Each project's POM, and what Tycho reads beside it as it loads.
    let mut read = Vec::new();
    for project in ["", "app", "lib"] {
        read.push(Input::source(frontseat_plugin::repository::join(
            project,
            crate::actions::LOADED[0],
        )));
    }
    read.extend([
        Input::source(".mvn/**"),
        Input::output("fetch/mojo-io@0.8.0"),
    ]);
    assert_eq!(fetch.inputs, read);
    assert_eq!(
        fetch.outputs,
        [Output::required(".frontseat-maven/repository/")]
    );
    let evaluate = named(&root.actions, "evaluate");
    assert_eq!(
        evaluate.as_evaluation().unwrap().result,
        Some(ResultSource::file(crate::actions::MODEL))
    );
    assert_eq!(
        arguments(evaluate),
        [
            "mvn",
            "-B",
            "-ntp",
            "-Dorg.slf4j.simpleLogger.logFile=System.err",
            "-o",
            "-f",
            "/slot/build/action/root/services/pom.xml",
            "-Dmaven.repo.local=/slot/build/action/root/services/.frontseat-maven/repository",
            &format!("-Dmaven.ext.class.path={EXTENSIONS}"),
            "-Djava.io.tmpdir=/slot/build/action/root/.frontseat/home",
            "-Declipse.p2.mirrors=false",
            "-DforceContextQualifier=qualifier",
            "-Dmojoio.resolve=dependencies",
            "-Dmojoio.describe=/slot/build/action/root/services/.frontseat-maven.model.json,/slot/build/action/root/services/app/.frontseat-maven.model.json,/slot/build/action/root/services/lib/.frontseat-maven.model.json",
            "-b",
            "mojoio-describe",
            "validate",
        ]
    );
    assert_eq!(
        evaluate.inputs,
        [
            Input::whole_repository(),
            Input::output("fetch/maven"),
            Input::output("fetch/mojo-io@0.8.0")
        ]
    );
    let covers = &evaluate.as_evaluation().unwrap().covers;
    assert_eq!(
        covers
            .iter()
            .map(|c| (c.root.as_str(), c.output.as_str()))
            .collect::<Vec<_>>(),
        [
            ("services/app", "app/.frontseat-maven.model.json"),
            ("services/lib", "lib/.frontseat-maven.model.json")
        ]
    );
    let lib = &analysis.analyses[1].projects[0];
    assert_eq!(lib.name, "lib");
    assert_eq!(
        lib.actions
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>(),
        ["fetch/mojo-io@0.8.0"]
    );
    assert!(lib.workspace_files.is_empty());
}

/// A repository that pins no JDK, or no Maven, is refused by name; the
/// control is `a_reactors_root_fetches_and_evaluates_the_reactor_and_covers_its_modules`.
#[test]
fn a_repository_that_pins_no_jdk_or_no_maven_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository());
    for (java, maven) in [(false, true), (true, false)] {
        let mut context = plugin.context(Profile::Development).root(ROOT);
        if java {
            context = context.tool("java", "21");
        }
        if maven {
            context = context.tool("maven", "3.9.11");
        }
        let refused = plugin
            .analyze(&host, &context, &["services"])
            .refused("unpinned-tool");
        assert_eq!(refused.path, "services/pom.xml");
    }
}

/// A module outside its reactor's root, and one named by a POM that is
/// not pom.xml, are refused by name; a module named as `lib/pom.xml` is
/// its directory, as `lib` is.
#[test]
fn a_module_outside_the_reactor_or_named_by_another_file_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    for (written, reason) in [
        ("../elsewhere", "module-outside-the-reactor-not-served"),
        ("lib/build.xml", "module-file-not-served"),
    ] {
        let host = TestHost::new(repository().with(
            "services/pom.xml",
            PARENT.replace(
                "<module>lib</module>",
                &format!("<module>{written}</module>"),
            ),
        ));
        let refused = plugin
            .analyze(&host, &context, &["services"])
            .refused(reason);
        // A refusal never repeats what it refused.
        assert!(!refused.message.contains(written), "{}", refused.message);
    }
    let host = TestHost::new(repository().with(
        "services/pom.xml",
        PARENT.replace("<module>lib</module>", "<module>lib/pom.xml</module>"),
    ));
    assert_eq!(covered(&plugin, &host, &context).len(), 2);
}

/// A bundle's manifest, which Tycho reads as it loads the project, is
/// given to the reactor's fetch where the project is one of Tycho's
/// bundles, or says its packaging through a property; a plain project's
/// is not, which Maven never reads.
#[test]
fn only_a_bundles_manifest_is_given_to_the_fetch() {
    let plugin = TestPlugin::new(crate::served());
    let manifests = |packaging: &str| {
        let lib = LIB.replace(
            "  <artifactId>lib</artifactId>\n",
            &format!("  <artifactId>lib</artifactId>\n  <packaging>{packaging}</packaging>\n"),
        );
        let host = TestHost::new(repository().with("services/lib/pom.xml", lib));
        let analysis = plugin
            .analyze(&host, &context(&plugin), &["services"])
            .answered();
        let fetch = named(&analysis.analyses[0].projects[0].actions, "fetch/maven");
        [
            "lib/META-INF/MANIFEST.MF",
            "lib/src/main/resources/META-INF/MANIFEST.MF",
        ]
        .iter()
        .filter(|m| fetch.inputs.contains(&Input::source(**m)))
        .count()
    };
    assert_eq!(manifests("jar"), 0);
    assert_eq!(manifests("eclipse-plugin"), 2);
    assert_eq!(manifests("eclipse-test-plugin"), 2);
    assert_eq!(manifests("${lib.packaging}"), 2);
}

/// Of what is above a reactor's root, Maven reads its projects' parents
/// and the nearest `.mvn` (bin/mvn's find_maven_basedir, from the
/// directory of the POM it is given), and nothing else: a `.mvn` of the
/// root's own is the one read, and is the fetch's own.
#[test]
fn only_the_nearest_mvn_above_a_reactor_is_staged_for_it() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(
        repository()
            .with(".mvn/jvm.config", "-Xmx1g\n")
            .with("services/.mvn/maven.config", "-B\n"),
    );
    let analysis = plugin
        .analyze(&host, &context(&plugin), &["services"])
        .answered();
    assert!(analysis.analyses[0].projects[0].workspace_files.is_empty());
}

/// A module beneath an aggregator that lists a sibling of its own
/// (`../lib`) is of the reactor Maven builds from the top aggregator,
/// which holds both: analyzed alone it is a module of that reactor, and
/// the reactor's evaluation covers it. The refusal of a module outside
/// the reactor is `a_module_outside_the_reactor_or_named_by_another_file_is_refused`.
#[test]
fn a_module_beneath_an_aggregator_that_lists_a_sibling_is_of_the_top_aggregators_reactor() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let aggregate = "<project>\n  <groupId>com.example.frontseat</groupId>\n  <artifactId>aggregate</artifactId>\n  <version>1.0.0</version>\n  <packaging>pom</packaging>\n  <modules>\n    <module>inner</module>\n    <module>../lib</module>\n  </modules>\n</project>\n";
    let host = TestHost::new(
        repository()
            .with(
                "services/pom.xml",
                PARENT.replace(
                    "<module>lib</module>\n    <module>app</module>",
                    "<module>aggregate</module>",
                ),
            )
            .with("services/aggregate/pom.xml", aggregate)
            .with(
                "services/aggregate/inner/pom.xml",
                APP.replace(
                    "<artifactId>app</artifactId>",
                    "<artifactId>inner</artifactId>",
                ),
            ),
    );
    for module in [
        "services/aggregate",
        "services/aggregate/inner",
        "services/lib",
    ] {
        let analysis = plugin.analyze(&host, &context, &[module]).answered();
        let actions = &analysis.analyses[0].projects[0].actions;
        assert!(
            actions.iter().all(|a| a.name != "evaluate"),
            "{module} is no reactor's root"
        );
    }
    let covers = covered(&plugin, &host, &context);
    assert_eq!(covers.len(), 3, "{covers:?}");
}

/// The POMs its projects' parents are read from that are none of its
/// projects' are given to the reactor's fetch: beneath its root, as what
/// it reads, and elsewhere, as what every action of the root is given,
/// however far the parents go. The control is
/// `a_reactors_root_fetches_and_evaluates_the_reactor_and_covers_its_modules`,
/// whose parents are its own projects and the POMs above it.
#[test]
fn a_parent_that_is_no_project_of_the_reactor_is_given_to_its_fetch() {
    let plugin = TestPlugin::new(crate::served());
    let inherits = |parent: &str| {
        LIB.replace(
            "    <version>1.0.0</version>\n  </parent>",
            &format!("    <version>1.0.0</version>\n    <relativePath>{parent}</relativePath>\n  </parent>"),
        )
    };
    let host = TestHost::new(
        repository()
            .with("services/lib/pom.xml", inherits("../build-parent"))
            .with(
                "services/build-parent/pom.xml",
                inherits("../../corporate/pom.xml"),
            )
            .with(
                "corporate/pom.xml",
                "<project><artifactId>corporate</artifactId></project>\n",
            ),
    );
    let analysis = plugin
        .analyze(&host, &context(&plugin), &["services"])
        .answered();
    let root = &analysis.analyses[0].projects[0];
    let fetch = named(&root.actions, "fetch/maven");
    assert!(fetch
        .inputs
        .contains(&Input::source("build-parent/pom.xml")));
    assert_eq!(
        root.workspace_files,
        [".mvn/maven.config", "corporate/pom.xml"]
    );
    // A parent named by its directory, or by none (`../pom.xml`), is read
    // as its pom.xml, and never as a path beneath a file, which the host
    // fails the call for.
    let beneath_a_file: Vec<String> = host
        .reads()
        .into_iter()
        .filter_map(|read| match read {
            frontseat_plugin_test::Read::File { path, .. } if path.contains(".xml/") => Some(path),
            _ => None,
        })
        .collect();
    assert!(beneath_a_file.is_empty(), "{beneath_a_file:?} were read");
}

/// A module an aggregator beside it lists (`<module>../lib</module>`),
/// which a POM above lists, is of that POM's reactor, and fetches and
/// describes nothing of its own. The control is
/// `a_reactors_root_fetches_and_evaluates_the_reactor_and_covers_its_modules`,
/// whose modules their parent lists.
#[test]
fn a_module_an_aggregator_beside_it_lists_is_of_its_reactor() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(
        repository()
            .with(
                "services/pom.xml",
                PARENT.replace(
                    "    <module>lib</module>\n    <module>app</module>\n",
                    "    <module>aggregate</module>\n",
                ),
            )
            .with(
                "services/aggregate/pom.xml",
                "<project><artifactId>aggregate</artifactId><modules><module>../lib</module><module>../app</module></modules></project>\n",
            ),
    );
    let analysis = plugin
        .analyze(&host, &context(&plugin), &["services", "services/lib"])
        .answered();
    let covers: Vec<&str> = named(&analysis.analyses[0].projects[0].actions, "evaluate")
        .as_evaluation()
        .unwrap()
        .covers
        .iter()
        .map(|c| c.root.as_str())
        .collect();
    assert_eq!(
        covers,
        ["services/aggregate", "services/app", "services/lib"]
    );
    let lib: Vec<&str> = analysis.analyses[1].projects[0]
        .actions
        .iter()
        .map(|a| a.name.as_str())
        .collect();
    assert_eq!(lib, ["fetch/mojo-io@0.8.0"]);
}

/// A module whose directory holds no pom.xml, whose POM Maven is made to
/// make itself (Tycho's pomless build), is refused by name; the control:
/// one a profile lists, which Maven reads only where the profile is
/// active, is passed over.
#[test]
fn a_module_without_a_pom_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let listing = |from: &str, to: &str| {
        TestHost::new(repository().with("services/pom.xml", PARENT.replace(from, to)))
    };
    let refused = plugin
        .analyze(
            &listing(
                "    <module>app</module>\n",
                "    <module>app</module>\n    <module>bundle</module>\n",
            ),
            &context(&plugin),
            &["services"],
        )
        .refused("module-without-a-pom-not-served");
    assert_eq!(refused.path, "services/pom.xml");
    plugin
        .analyze(
            &listing(
                "</project>",
                "  <profiles><profile><id>p</id><modules><module>bundle</module></modules></profile></profiles>\n</project>",
            ),
            &context(&plugin),
            &["services"],
        )
        .answered();
}

/// A POM that is not XML is refused by name; the control is
/// `a_reactors_root_fetches_and_evaluates_the_reactor_and_covers_its_modules`.
#[test]
fn a_pom_that_is_not_xml_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository().with("services/pom.xml", "<project><modules>"));
    let refused = plugin
        .analyze(&host, &context, &["services"])
        .refused("invalid-manifest");
    assert_eq!(refused.path, "services/pom.xml");
}

fn left(content: Vec<u8>) -> Evaluation {
    Evaluation {
        root: "services".into(),
        action: "evaluate".into(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
        path: String::new(),
    }
}

/// The model mojo-io wrote of the reactor, changed as `change` says.
fn model(change: impl FnOnce(&mut serde_json::Value)) -> Vec<u8> {
    let mut model: serde_json::Value = serde_json::from_slice(MODEL).unwrap();
    change(&mut model);
    serde_json::to_vec(&model).unwrap()
}

fn project<'a>(model: &'a mut serde_json::Value, path: &str) -> &'a mut serde_json::Value {
    model["projects"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|p| p["path"] == path)
        .unwrap()
}

/// Binds `plugin`'s `goal` in `project`, at `phase` (none where the model
/// says none).
fn bind(project: &mut serde_json::Value, plugin: &str, goal: &str, phase: Option<&str>) {
    project["executions"]
        .as_array_mut()
        .unwrap()
        .push(serde_json::json!({"plugin": plugin, "version": "1", "goal": goal, "id": goal, "phase": phase}));
}

/// Says that `consumer` needs the project `id`, as `why`, at `needs`.
fn needs(model: &mut serde_json::Value, consumer: &str, id: &str, why: &str, needs: Option<&str>) {
    let upstream = project(model, consumer)["upstream"].as_array_mut().unwrap();
    upstream.retain(|u| u["id"] != id);
    upstream.push(serde_json::json!({"id": id, "as": why, "needs": needs}));
}

const LIB_ID: &str = "com.example.frontseat:lib";
const SUREFIRE: &str = "-Dmojoio.omit=org.apache.maven.plugins:maven-surefire-plugin:test";

fn planned(
    root: &str,
    model: Vec<u8>,
) -> frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse> {
    planned_in(repository(), root, model)
}

fn planned_in(
    files: Files,
    root: &str,
    model: Vec<u8>,
) -> frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse> {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(files);
    plugin.plan(&host, &context, root, &[left(model)])
}

/// The coordinate a project's stage is handed by.
fn stage(id: &str, stage: &str) -> Coordinate {
    Coordinate {
        ecosystem: "maven-task".into(),
        name: format!("{id}:{stage}"),
    }
}

/// A module is compiled as mojo-io runs one project: Maven over it and the
/// projects it needs, offline, running its own executions alone up to its
/// compile's phase, observed and given the whole repository, mojo-io and
/// what the projects it needs left. What `mvn verify` runs after the
/// compile is run by the build with the goals that run tests left out,
/// and by its test with them, each from the phase after the compile. It
/// provides its coordinate, with what its compile left; it requires the
/// reactor's fetch, at the line that lists it, every project it needs, at
/// the line that names it, and what its dependencies resolve to, from
/// outside, at its version.
#[test]
fn a_module_is_compiled_and_tested_as_mojo_io_runs_a_project() {
    let planned = planned("services/app", model(|_| {})).answered();
    let compile = named(&planned.actions, "compile");
    assert!(compile.as_test().is_none());
    let extensions = format!("-Dmaven.ext.class.path={EXTENSIONS}");
    let expected: Vec<&str> = vec![
        "mvn",
        "-B",
        "-ntp",
        "-Dorg.slf4j.simpleLogger.logFile=System.err",
        "-o",
        "-f",
        "/slot/build/action/root/services/pom.xml",
        "-Dmaven.repo.local=/slot/build/action/root/services/.frontseat-maven/repository",
        &extensions,
        "-Djava.io.tmpdir=/slot/build/action/root/.frontseat/home",
        "-Declipse.p2.mirrors=false",
        "-DforceContextQualifier=qualifier",
        "-pl",
        "com.example.frontseat:app,com.example.frontseat:parent,com.example.frontseat:lib",
        "-am",
        "-Dmojoio.only=com.example.frontseat:app",
        "process-classes",
    ];
    assert_eq!(arguments(compile), expected);
    // The parent binds nothing up to verify, and is handed by nothing.
    assert_eq!(
        compile.inputs,
        [
            Input::whole_repository(),
            Input::output("fetch/mojo-io@0.8.0"),
            Input::dependency(crate::plan::coordinate(LIB_ID), "{root}"),
            Input::dependency(
                crate::plan::reactor_coordinate("services/pom.xml"),
                "{root}"
            )
        ]
    );
    assert_eq!(compile.outputs, [Output::required("target/")]);
    let verify = named(&planned.actions, "compile/verify");
    assert!(verify.as_test().is_none());
    let words = arguments(verify);
    assert_eq!(
        words[words.len() - 4..],
        [
            "-Dmojoio.only=com.example.frontseat:app",
            "-Dmojoio.from=generate-test-sources",
            SUREFIRE,
            "verify",
        ]
    );
    assert!(verify.inputs.contains(&Input::output("compile")));
    let test = named(&planned.actions, "test");
    assert!(test.as_test().is_some());
    let words = arguments(test);
    assert_eq!(
        words[words.len() - 4..],
        [
            "-Dmojoio.only=com.example.frontseat:app",
            "-Dmojoio.from=generate-test-sources",
            "-Dmojoio.testReport=/slot/build/action/root/services/app/.frontseat-maven-tests.json",
            "verify",
        ]
    );
    assert!(test.inputs.contains(&Input::output("compile")));
    assert!(!test.inputs.contains(&Input::output("compile/verify")));
    assert_eq!(
        planned.replaced().unwrap().provides[..1],
        [Provision {
            coordinate: Some(crate::plan::coordinate("com.example.frontseat:app")),
            artifacts: vec![OutputRef {
                action: "compile".into(),
                output: "target/".into()
            }],
            ..Default::default()
        }]
    );
    let required: Vec<(String, String, i32, String, bool)> = planned
        .replaced()
        .unwrap()
        .requires
        .iter()
        .map(|r| {
            let c = r.coordinate.as_ref().unwrap();
            let o = r.origin.as_ref().unwrap();
            (
                format!("{}:{}", c.ecosystem, c.name),
                o.path.clone(),
                o.line,
                r.version.clone(),
                r.outside,
            )
        })
        .collect();
    let at = |coordinate: &str, path: &str, line: i32, version: &str, outside: bool| {
        (
            coordinate.to_string(),
            path.to_string(),
            line,
            version.to_string(),
            outside,
        )
    };
    assert_eq!(
        required[..3],
        [
            at(
                "maven-reactor:services/pom.xml",
                "services/pom.xml",
                9,
                "",
                false
            ),
            at(
                "maven:com.example.frontseat:parent",
                "services/app/pom.xml",
                4,
                "",
                false
            ),
            at(
                "maven:com.example.frontseat:lib",
                "services/app/pom.xml",
                11,
                "",
                false
            ),
        ]
    );
    assert!(required.contains(&at(
        "maven:org.junit.jupiter:junit-jupiter-api",
        "services/app/pom.xml",
        16,
        "5.11.4",
        true
    )));
}

/// The reactor's root provides what its fetch left, beside its
/// coordinate; a POM's project, which binds nothing up to verify but its
/// other lifecycles' goals, provides no classes and declares no action.
#[test]
fn the_reactors_root_provides_what_its_fetch_left() {
    let planned = planned("services", model(|_| {})).answered();
    assert!(planned.actions.is_empty());
    assert_eq!(
        planned.replaced().unwrap().provides[1],
        Provision {
            coordinate: Some(Coordinate {
                ecosystem: "maven-reactor".into(),
                name: "services/pom.xml".into()
            }),
            artifacts: vec![OutputRef {
                action: "fetch/maven".into(),
                output: ".frontseat-maven/repository/".into()
            }],
            ..Default::default()
        }
    );
    assert!(planned.replaced().unwrap().provides[0].artifacts.is_empty());
}

/// What the clean and site lifecycles bind, what is bound to `none`, and
/// what runs after `verify`, are in no build: a project of them alone
/// plans nothing. The control: an execution the model gives no phase,
/// which only its plugin's descriptor places, plans every stage.
#[test]
fn executions_of_other_lifecycles_plan_nothing() {
    let only = |phase: Option<&'static str>| {
        model(move |model| {
            let app = project(model, "app");
            app["executions"] = serde_json::json!([]);
            for other in [
                "clean",
                "site",
                "site-deploy",
                "install",
                "deploy",
                "none",
                "before:clean",
                "after:site",
            ] {
                bind(app, "org.example:other-plugin", other, Some(other));
            }
            if let Some(phase) = phase {
                bind(app, "org.example:codegen-plugin", "generate", Some(phase));
            }
        })
    };
    let none = planned("services/app", only(None)).answered();
    assert!(none.actions.is_empty(), "{:?}", none.actions);
    let placed = planned(
        "services/app",
        model(|model| {
            let app = project(model, "app");
            app["executions"] = serde_json::json!([]);
            bind(app, "org.example:codegen-plugin", "generate", None);
        }),
    )
    .answered();
    named(&placed.actions, "compile");
    named(&placed.actions, "compile/verify");
    let late = planned("services/app", only(Some("post-site"))).answered();
    assert!(late.actions.is_empty());
    // Maven 4's priority and hooks place an execution where its phase is.
    let prioritized = planned("services/app", only(Some("package[100]"))).answered();
    assert!(prioritized.actions.iter().all(|a| a.name != "compile"));
    named(&prioritized.actions, "compile/verify");
    let hooked = planned("services/app", only(Some("after:sources"))).answered();
    named(&hooked.actions, "compile");
    // Maven 4's compile leaves `ready` out: what is bound there runs after.
    let ready = planned("services/app", only(Some("before:ready"))).answered();
    assert!(ready.actions.iter().all(|a| a.name != "compile"));
    named(&ready.actions, "compile/verify");
}

/// A POM project whose only execution the model gives no phase (a source
/// jar or failsafe bound by its descriptor) is compiled, and its compile,
/// which may leave nothing, leaves its build directory where it makes one.
#[test]
fn a_pom_projects_compile_may_leave_nothing() {
    let parent = model(|model| {
        let parent = project(model, "");
        bind(
            parent,
            "org.apache.maven.plugins:maven-source-plugin",
            "jar-no-fork",
            None,
        );
    });
    let planned = planned("services", parent).answered();
    assert_eq!(
        named(&planned.actions, "compile").outputs,
        [Output::optional("target/")]
    );
}

/// Every project a project needs is required, however far: the host
/// follows no other project's requirements for it.
#[test]
fn every_project_a_project_needs_is_required() {
    let model = model(|model| {
        let mut core = project(model, "lib").clone();
        core["id"] = "com.example.frontseat:core".into();
        core["path"] = "core".into();
        model["projects"].as_array_mut().unwrap().push(core);
        needs(model, "app", "com.example.frontseat:core", "maven", None);
    });
    let planned = planned("services/app", model).answered();
    let requires = &planned.replaced().unwrap().requires;
    assert!(requires
        .iter()
        .any(|r| r.coordinate.as_ref().unwrap().name == "com.example.frontseat:core"));
    // Needed for all it binds: handed what verifies it.
    assert!(named(&planned.actions, "compile")
        .inputs
        .contains(&Input::dependency(
            stage("com.example.frontseat:core", "verify"),
            "{root}"
        )));
}

/// A test Maven is configured to skip is no longer known before Maven
/// runs (the model reads no plugin): a project with a runner bound is
/// tested, and its run says it ran none, which the host keeps as no test
/// found. What else Maven does after the compile is run by the build all
/// the same, the runner left out. The control: a project of no runner
/// has no test, and leaves nothing out.
#[test]
fn a_test_maven_is_configured_to_skip_is_a_test_whose_run_says_whether_it_ran_one() {
    let without =
        || repository().without("services/app/src/test/java/com/example/app/AppTest.java");
    let none = planned_in(without(), "services/app", model(|_| {})).answered();
    let test = named(&none.actions, "test");
    assert_eq!(
        test.as_test().unwrap().report.as_ref().unwrap().source,
        Some(ResultSource::file(crate::actions::TEST_REPORT))
    );
    assert!(arguments(test).contains(
        &"-Dmojoio.testReport=/slot/build/action/root/services/app/.frontseat-maven-tests.json"
    ));
    assert!(arguments(named(&none.actions, "compile/verify")).contains(&SUREFIRE));

    let runnerless = model(|model| without_surefire(project(model, "app")));
    let unrun = planned_in(without(), "services/app", runnerless).answered();
    assert!(unrun.actions.iter().all(|a| a.as_test().is_none()));
    let verified = arguments(named(&unrun.actions, "compile/verify"));
    assert!(!verified.iter().any(|w| w.starts_with("-Dmojoio.omit")));
    assert_eq!(verified.last(), Some(&"verify"));
}

/// A project another needs packaged, as a bundle of a Tycho reactor needs
/// another's, packages over what its compile left, its tests compiled and
/// none run, and hands that; what verifies it runs after, over its
/// package. The needing project names it among the projects it selects.
/// The control: a project no one needs packaged hands what its compile
/// left, and has no package of its own.
#[test]
fn a_project_another_needs_packaged_hands_its_package() {
    let tycho = model(|model| {
        needs(model, "app", LIB_ID, "dependency", Some("package"));
        project(model, "app")["packaging"] = "eclipse-plugin".into();
        project(model, "lib")["packaging"] = "eclipse-plugin".into();
        bind(
            project(model, "lib"),
            "org.eclipse.tycho:tycho-packaging-plugin",
            "build-qualifier",
            Some("none"),
        );
    });
    let lib = planned("services/lib", tycho.clone()).answered();
    let package = named(&lib.actions, "compile/package");
    let words = arguments(package);
    assert_eq!(
        words[words.len() - 3..],
        ["-Dmojoio.from=generate-test-sources", SUREFIRE, "package",]
    );
    assert!(package.inputs.contains(&Input::output("compile")));
    assert_eq!(
        package.outputs,
        [
            Output::required("target/"),
            Output::optional("target/lib-1.0.0.jar")
        ]
    );
    let verify = named(&lib.actions, "compile/verify");
    assert!(arguments(verify).contains(&"-Dmojoio.from=pre-integration-test"));
    assert!(verify.inputs.contains(&Input::output("compile/package")));
    assert!(!verify.inputs.contains(&Input::output("compile")));
    // What it is required by, as p2 knows it, hands its package too.
    assert_eq!(
        lib.replaced().unwrap().provides[1],
        Provision {
            coordinate: Some(Coordinate {
                ecosystem: "p2".into(),
                name: "osgi.bundle/lib".into()
            }),
            artifacts: vec![OutputRef {
                action: "compile/package".into(),
                output: "target/".into()
            }],
            ..Default::default()
        }
    );
    let app = planned("services/app", tycho).answered();
    let compile = named(&app.actions, "compile");
    assert!(arguments(compile).windows(2).any(|w| w
        == [
            "-pl",
            "com.example.frontseat:app,com.example.frontseat:parent,com.example.frontseat:lib"
        ]));
    assert!(compile
        .inputs
        .contains(&Input::dependency(stage(LIB_ID, "package"), "{root}")));
    assert!(app
        .replaced()
        .unwrap()
        .requires
        .iter()
        .any(|r| r.coordinate.as_ref().unwrap().name == "osgi.bundle/lib"));
    // A dependency of test scope is packaged with nothing, so nothing
    // needs lib packaged.
    let tested_with = lib_of_test_scope();
    let plain = planned("services/lib", tested_with).answered();
    assert_eq!(
        plain.replaced().unwrap().provides[0].artifacts[0].action,
        "compile"
    );
    assert!(plain.actions.iter().all(|a| a.name != "compile/package"));
}

/// The model with app's dependency on lib of test scope, which nothing
/// packages with app.
fn lib_of_test_scope() -> Vec<u8> {
    model(|model| {
        for upstream in project(model, "app")["upstream"].as_array_mut().unwrap() {
            if upstream["id"] == LIB_ID {
                upstream["scope"] = "test".into();
            }
        }
    })
}

/// What runs after a project's compile, which packages it, is handed each
/// dependency of compile or runtime scope packaged, as Maven packages a
/// war, a Spring Boot jar or an assembly with them; its compile, what the
/// model says it needs. The control: a dependency of test scope is handed
/// at its compile alone.
#[test]
fn what_packages_a_project_is_handed_its_dependencies_packaged() {
    let app = planned("services/app", model(|_| {})).answered();
    let lib = crate::plan::coordinate(LIB_ID);
    assert!(named(&app.actions, "compile")
        .inputs
        .contains(&Input::dependency(lib.clone(), "{root}")));
    for action in ["compile/verify", "test"] {
        assert!(named(&app.actions, action)
            .inputs
            .contains(&Input::dependency(stage(LIB_ID, "package"), "{root}")));
    }
    let lib_planned = planned("services/lib", model(|_| {})).answered();
    named(&lib_planned.actions, "compile/package");

    let tested_with = lib_of_test_scope();
    let app = planned("services/app", tested_with).answered();
    assert!(named(&app.actions, "compile/verify")
        .inputs
        .contains(&Input::dependency(lib, "{root}")));
}

/// What `mvn verify` runs after a module's tests (a check bound to
/// verify) is run by the build, with the goals that run tests left out,
/// and by the test: whether a test is skipped is Maven's to know as it
/// runs, so the build checks what it checks whatever it is. This is
/// stricter than before the model, where a project that ran tests left
/// its checks to its test.
#[test]
fn what_maven_verifies_after_the_tests_is_run_by_the_build_and_the_test() {
    let checked = model(|model| {
        bind(
            project(model, "app"),
            "org.apache.maven.plugins:maven-enforcer-plugin",
            "enforce",
            Some("verify"),
        );
    });
    let planned = planned("services/app", checked).answered();
    let build = arguments(named(&planned.actions, "compile/verify"));
    assert_eq!(build.last(), Some(&"verify"));
    assert!(build.contains(&SUREFIRE));
    assert!(!build.iter().any(|w| w.contains("enforcer")));
    assert_eq!(
        arguments(named(&planned.actions, "test")).last(),
        Some(&"verify")
    );
}

/// An integration test's setup, its tests, its teardown and failsafe's
/// verify run in the test, in the order Maven runs them; the build runs
/// what `mvn verify` runs with failsafe's tests left out, its setup and
/// teardown among it, which the model cannot tell from any other goal.
#[test]
fn an_integration_test_runs_between_its_setup_and_its_teardown_in_the_test() {
    let integrated = model(|model| {
        let app = project(model, "app");
        without_surefire(app);
        for (plugin, goal, phase) in [
            (
                "org.eclipse.jetty:jetty-maven-plugin",
                "start",
                "pre-integration-test",
            ),
            (
                "org.apache.maven.plugins:maven-failsafe-plugin",
                "integration-test",
                "integration-test",
            ),
            (
                "org.eclipse.jetty:jetty-maven-plugin",
                "stop",
                "post-integration-test",
            ),
            (
                "org.apache.maven.plugins:maven-failsafe-plugin",
                "verify",
                "verify",
            ),
        ] {
            bind(app, plugin, goal, Some(phase));
        }
    });
    let planned = planned("services/app", integrated).answered();
    let test = arguments(named(&planned.actions, "test"));
    assert_eq!(test.last(), Some(&"verify"));
    assert!(!test.iter().any(|w| w.starts_with("-Dmojoio.omit")));
    let build = arguments(named(&planned.actions, "compile/verify"));
    assert!(build.contains(
        &"-Dmojoio.omit=org.apache.maven.plugins:maven-failsafe-plugin:integration-test"
    ));
}

/// A bundle Tycho tests is tested in one Maven over the whole lifecycle up
/// to `verify`, from nothing its compile left: Tycho resolves the OSGi
/// test class path from the bundle model its compiler builds in the
/// session that runs them. It is what verifies the bundle, and no build
/// runs what `mvn verify` runs there. The control: a module Surefire
/// tests has what the build verifies.
#[test]
fn a_bundle_tycho_tests_is_tested_in_one_maven_over_its_whole_lifecycle() {
    let tested = model(|model| {
        let app = project(model, "app");
        without_surefire(app);
        bind(
            app,
            "org.eclipse.tycho:tycho-surefire-plugin",
            "plugin-test",
            Some("integration-test"),
        );
    });
    let planned = planned("services/app", tested).answered();
    assert!(planned.actions.iter().all(|a| a.name != "compile/verify"));
    let test = named(&planned.actions, "test");
    let words = arguments(test);
    assert_eq!(words.last(), Some(&"verify"));
    assert!(!words
        .iter()
        .any(|w| w.starts_with("-Dmojoio.from") || w.starts_with("-Dmojoio.omit")));
    assert!(!test.inputs.contains(&Input::output("compile")));
    assert!(test.outputs.contains(&Output::required("target/")));
    let verified = planned
        .replaced()
        .unwrap()
        .provides
        .iter()
        .find(|p| p.coordinate == Some(stage("com.example.frontseat:app", "verify")))
        .unwrap();
    assert_eq!(verified.artifacts[0].action, "test");
    named(&planned.actions, "compile");
    let plain = planned_in(repository(), "services/app", model(|_| {})).answered();
    named(&plain.actions, "compile/verify");
}

/// A model that names a project by no id, an upstream it does not
/// describe or that is no id, a resolved artifact by no coordinate, or is
/// of another format, is refused, without repeating what it refused:
/// what reaches Maven's command line is what mojo-io writes. The control:
/// the model as mojo-io wrote it.
#[test]
fn a_model_naming_what_is_no_project_it_describes_is_refused() {
    let id = model(|model| project(model, "app")["id"] = "-o:secret".into());
    let refused = planned("services/app", id).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let coordinate = model(|model| {
        let resolved = project(model, "app")["resolved"].as_array_mut().unwrap();
        let dependency = resolved
            .iter_mut()
            .find(|r| r["for"] == "dependency")
            .unwrap();
        dependency["coordinate"] = "secret".into();
    });
    let refused = planned("services/app", coordinate).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let format = model(|model| model["format"] = "secret".into());
    let refused = planned("services/app", format).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let option = model(|model| needs(model, "app", "lib,-X", "dependency", None));
    planned("services/app", option).refused("unreadable-evaluation");
    let ghost = model(|model| {
        needs(
            model,
            "app",
            "com.example.frontseat:ghost",
            "dependency",
            None,
        );
    });
    planned("services/app", ghost).refused("unreadable-evaluation");
    planned("services/app", model(|_| {})).answered();
}

/// A bundle is required at the line of its manifest that names it, word
/// for word: a bundle whose name holds another's is not it.
#[test]
fn a_bundle_is_required_where_its_manifest_names_it_word_for_word() {
    let tycho = model(|model| {
        project(model, "app")["packaging"] = "eclipse-plugin".into();
        project(model, "lib")["packaging"] = "eclipse-plugin".into();
    });
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository().with(
        "services/app/META-INF/MANIFEST.MF",
        "Manifest-Version: 1.0\nBundle-SymbolicName: app\nRequire-Bundle: library,\n lib;bundle-version=\"1.0.0\"\n",
    ));
    let planned = plugin
        .plan(&host, &context(&plugin), "services/app", &[left(tycho)])
        .answered();
    let origin = planned
        .replaced()
        .unwrap()
        .requires
        .iter()
        .find(|r| r.coordinate.as_ref().unwrap().name == "osgi.bundle/lib")
        .and_then(|r| r.origin.clone())
        .unwrap();
    assert_eq!(
        (origin.path.as_str(), origin.line),
        ("services/app/META-INF/MANIFEST.MF", 4)
    );
}

/// Eclipse's JUnit classpath container is refused by name: Tycho resolves
/// its bundles only as it compiles the tests, and no fetch brings them.
/// The control is every other reactor here, whose JUnit a POM names.
#[test]
fn eclipses_junit_container_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository().with(
        "services/app/.classpath",
        "<classpath><classpathentry kind=\"con\" path=\"org.eclipse.jdt.junit.JUNIT_CONTAINER/5\"/></classpath>",
    ));
    let refused = plugin
        .analyze(&host, &context(&plugin), &["services/app"])
        .refused("junit-classpath-container-not-served");
    assert_eq!(refused.path, "services/app/.classpath");
}

/// A plugin the reactor builds that another of its projects loads as a
/// build extension, by `<extensions>true</extensions>` or `<extension>`,
/// is refused by name at the line of the POM that loads it: Maven loads
/// an extension as it reads the reactor, before the extension is built.
/// So is a core extension `.mvn/extensions.xml` names. The control: the
/// same plugin loaded as an ordinary plugin is served.
#[test]
fn an_extension_the_reactor_builds_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let uses = |extensions: &str| {
        APP.replace(
            "</project>",
            &format!("  <build>\n    <plugins>\n      <plugin>\n        <groupId>com.example.frontseat</groupId>\n        <artifactId>lib</artifactId>{extensions}\n      </plugin>\n    </plugins>\n  </build>\n</project>"),
        )
    };
    let refused_at = |pom: String| {
        let host = TestHost::new(repository().with("services/app/pom.xml", pom));
        let refused = plugin
            .analyze(&host, &context, &["services"])
            .refused("extension-built-in-reactor-not-served");
        (refused.path, refused.line)
    };
    let at = ("services/app/pom.xml".to_string(), 22);
    assert_eq!(
        refused_at(uses("\n        <extensions>true</extensions>")),
        at
    );
    let listed = APP.replace(
        "</project>",
        "  <build>\n    <extensions>\n      <extension>\n        <groupId>com.example.frontseat</groupId>\n        <artifactId>lib</artifactId>\n      </extension>\n    </extensions>\n  </build>\n</project>",
    );
    assert_eq!(refused_at(listed), at);
    let host = TestHost::new(repository().with(
        "services/.mvn/extensions.xml",
        "<extensions>\n  <extension>\n    <groupId>com.example.frontseat</groupId>\n    <artifactId>lib</artifactId>\n    <version>1.0.0</version>\n  </extension>\n</extensions>\n",
    ));
    let refused = plugin
        .analyze(&host, &context, &["services"])
        .refused("core-extension-built-in-reactor-not-served");
    assert_eq!(
        (refused.path.as_str(), refused.line),
        ("services/.mvn/extensions.xml", 2)
    );
    let host = TestHost::new(repository().with("services/app/pom.xml", uses("")));
    plugin.analyze(&host, &context, &["services"]).answered();
    // Another version of it, from outside, and one a profile names, which
    // Maven reads only where it is active, are no refusal: Maven says what
    // it cannot load.
    let elsewhere = uses("\n        <version>9.9</version>\n        <extensions>true</extensions>");
    let host = TestHost::new(repository().with("services/app/pom.xml", elsewhere));
    plugin.analyze(&host, &context, &["services"]).answered();
    let profiled = APP.replace(
        "</project>",
        "  <profiles>\n    <profile>\n      <id>x</id>\n      <build>\n        <extensions>\n          <extension>\n            <groupId>com.example.frontseat</groupId>\n            <artifactId>lib</artifactId>\n          </extension>\n        </extensions>\n      </build>\n    </profile>\n  </profiles>\n</project>",
    );
    let host = TestHost::new(repository().with("services/app/pom.xml", profiled.clone()));
    plugin.analyze(&host, &context, &["services"]).answered();
    // A profile active by default is read whatever Maven is told: refused.
    let by_default = profiled.replace(
        "<id>x</id>",
        "<id>x</id>\n      <activation>\n        <activeByDefault>true</activeByDefault>\n      </activation>",
    );
    let host = TestHost::new(repository().with("services/app/pom.xml", by_default));
    plugin
        .analyze(&host, &context, &["services"])
        .refused("extension-built-in-reactor-not-served");
    // So is a plugin the parent's plugin management marks an extension,
    // used by a project that inherits it.
    let managed = PARENT.replace(
        "</project>",
        "  <build>\n    <pluginManagement>\n      <plugins>\n        <plugin>\n          <groupId>com.example.frontseat</groupId>\n          <artifactId>lib</artifactId>\n          <extensions>true</extensions>\n        </plugin>\n      </plugins>\n    </pluginManagement>\n  </build>\n</project>",
    );
    let host = TestHost::new(
        repository()
            .with("services/pom.xml", managed)
            .with("services/app/pom.xml", uses("")),
    );
    let refused = plugin
        .analyze(&host, &context, &["services"])
        .refused("extension-built-in-reactor-not-served");
    assert_eq!(refused.path, "services/app/pom.xml");
}

/// A plugin the reactor builds and one of its projects uses is loaded from
/// what its package left, which mojo-io replays before Maven plans the
/// project: every action of the project waits on that package and names
/// the plugin among the projects it selects. The control: a project that
/// uses no plugin of the reactor waits on no package of one.
#[test]
fn a_plugin_the_reactor_builds_is_handed_to_the_project_that_uses_it() {
    let package = Input::dependency(stage(CODEGEN, "package"), "{root}");
    let planned = planned("services/app", uses_codegen("1.0.0")).answered();
    for action in &planned.actions {
        assert!(action.inputs.contains(&package), "{}", action.name);
        assert!(
            arguments(action)
                .windows(2)
                .any(|w| w[0] == "-pl" && w[1].split(',').any(|id| id == CODEGEN)),
            "{}",
            action.name
        );
    }
    let plain = planned_in(repository(), "services/app", model(|_| {})).answered();
    for action in &plain.actions {
        assert!(!action.inputs.contains(&package), "{}", action.name);
    }
}

const CODEGEN: &str = "com.example.frontseat:codegen-maven-plugin";

/// The reactor with a plugin of its own, at a version, that app uses.
fn uses_codegen(version: &str) -> Vec<u8> {
    model(|model| {
        let mut plugin = project(model, "lib").clone();
        plugin["id"] = CODEGEN.into();
        plugin["version"] = version.into();
        plugin["path"] = "codegen".into();
        plugin["packaging"] = "maven-plugin".into();
        plugin["buildDirectory"] = "codegen/target".into();
        plugin["artifact"] = serde_json::json!({"path": format!("codegen/target/codegen-maven-plugin-{version}.jar"), "extension": "jar"});
        model["projects"].as_array_mut().unwrap().push(plugin);
        needs(model, "app", CODEGEN, "plugin", Some("package"));
    })
}

/// A project of the reactor that no module names as it is written, as one
/// named through a property, is refused by name where the reactor is
/// planned; the control is the reactor as its modules name it.
#[test]
fn a_module_named_through_a_property_is_refused() {
    let unnamed = model(|model| {
        let mut extra = project(model, "lib").clone();
        extra["path"] = "extra".into();
        extra["id"] = "com.example.frontseat:extra".into();
        model["projects"].as_array_mut().unwrap().push(extra);
    });
    planned("services", unnamed).refused("module-named-through-a-property-not-served");
    planned("services", model(|_| {})).answered();
}

/// A module a POM's own `<modules>` names through a property, which Maven
/// always reads, is refused by name when the reactor is analyzed, before
/// anything is fetched; the control is the same module named plainly.
#[test]
fn a_module_a_pom_names_through_a_property_is_refused_before_the_fetch() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    for analyzed in ["services", "services/app"] {
        let host = TestHost::new(repository().with(
            "services/pom.xml",
            PARENT.replace("<module>lib</module>", "<module>${lib.module}</module>"),
        ));
        let refused = plugin
            .analyze(&host, &context, &[analyzed])
            .refused("module-named-through-a-property-not-served");
        assert_eq!(refused.path, "services/pom.xml");
    }
    let host = TestHost::new(repository());
    plugin.analyze(&host, &context, &["services"]).answered();
}

/// A project whose build directory is not beneath it is refused by name.
#[test]
fn a_build_directory_outside_the_project_is_refused() {
    for outside in ["elsewhere/target", "app", "app/../target"] {
        let model = model(|model| project(model, "app")["buildDirectory"] = outside.into());
        planned("services/app", model).refused("output-outside-the-project-not-served");
    }
    // The control: the build directory beneath the project is planned.
    planned("services/app", model(|_| {})).answered();
}

/// A module of a profile Maven did not activate is not in the reactor's
/// model, and is planned with nothing to do.
#[test]
fn a_module_maven_did_not_put_in_its_reactor_is_planned_with_nothing() {
    let without = model(|model| {
        model["projects"]
            .as_array_mut()
            .unwrap()
            .retain(|p| p["path"] != "app");
        needs(model, "lib", "com.example.frontseat:parent", "parent", None);
    });
    let planned = planned("services/app", without).answered();
    assert!(planned.actions.is_empty() && planned.kept().is_some());
}

/// What is not mojo-io's model is refused by name, mojo-io's task graph of
/// before among it.
#[test]
fn what_is_not_mojo_ios_model_is_refused() {
    planned("services/app", b"{}".to_vec()).refused("unreadable-evaluation");
    let other = model(|model| model["version"] = 2.into());
    planned("services/app", other).refused("unreadable-evaluation");
    let graph = model(|model| model["format"] = "mojo-io-task-graph".into());
    planned("services/app", graph).refused("unreadable-evaluation");
    // The control: mojo-io's model is read.
    planned("services/app", model(|_| {})).answered();
}

/// What a project is handed needs no file of the plugin's: Maven finds
/// each project of its reactor at its own directory.
#[test]
fn what_a_project_is_handed_is_arranged_with_nothing_written() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository());
    let handed = Handoff {
        coordinate: Some(Coordinate {
            ecosystem: "maven".into(),
            name: "com.example.frontseat:lib".into(),
        }),
        ..Default::default()
    };
    let written = plugin
        .arrange(
            &host,
            &context(&plugin),
            "services/app",
            &["compile", "package"],
            &[handed],
        )
        .answered();
    assert!(written.files.is_empty());
}

/// An action the plugin hands nothing to is refused; the control is
/// `what_a_project_is_handed_is_arranged_with_nothing_written`.
#[test]
fn an_action_handed_nothing_is_refused_its_arrangement() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository());
    let refused = plugin
        .arrange(
            &host,
            &context(&plugin),
            "services/app",
            &["fetch/maven"],
            &[],
        )
        .refused("unsupported-arrangement");
    assert_eq!(refused.path, "services/app/pom.xml");
}

#[test]
fn maven_uses_the_extension_report_even_when_the_exit_code_is_zero() {
    use crate::report::result;

    assert_eq!(
        result(br#"{"executed":2,"complete":true}"#).unwrap(),
        TestResult {
            executed: 2,
            complete: true
        }
    );
    assert_eq!(
        result(br#"{"executed":0,"complete":true}"#).unwrap(),
        TestResult {
            executed: 0,
            complete: true
        }
    );
    assert!(
        !result(br#"{"executed":1,"complete":false}"#)
            .unwrap()
            .complete
    );
    assert!(result(br#"{"executed":1}"#).is_err());
    assert!(result(br#"{"executed":1,"complete":tr"#).is_err());
}

#[test]
fn tycho_fetches_nested_and_shared_target_definitions() {
    let plugin = TestPlugin::new(crate::served());
    let files = repository()
        .with(
            "services/lib/pom.xml",
            LIB.replace(
                "<dependencies>",
                "<packaging>eclipse-target-definition</packaging><dependencies>",
            ),
        )
        .with("services/platform/config/main.target", "<target/>")
        .with("platform/common.target", "<target/>");
    let host = TestHost::new(files);
    let analysis = plugin
        .analyze(&host, &context(&plugin), &["services"])
        .answered();
    let root = &analysis.analyses[0].projects[0];
    assert!(root
        .workspace_files
        .contains(&"platform/common.target".into()));
    assert!(named(&root.actions, "fetch/maven")
        .inputs
        .contains(&Input::source("platform/config/main.target")));
}

/// A project that binds nothing before its package, needed packaged, is
/// packaged by what verifies it, over nothing a compile left, which hands
/// its package and its main artifact. The control: a project that
/// compiles leaves its build directory from what verifies it.
#[test]
fn a_package_only_project_hands_its_artifact_from_what_verifies_it() {
    let app = planned("services/app", model(|_| {})).answered();
    assert!(named(&app.actions, "compile/verify")
        .outputs
        .contains(&Output::required("target/")));

    let lib = planned(
        "services/lib",
        model(|model| {
            let lib = project(model, "lib");
            lib["executions"]
                .as_array_mut()
                .unwrap()
                .retain(|e| e["phase"] == "package");
            needs(model, "app", LIB_ID, "dependency", Some("package"));
        }),
    )
    .answered();
    assert!(lib.actions.iter().all(|a| a.name != "compile"));
    let packaged = &lib.replaced().unwrap().provides[0].artifacts;
    assert_eq!(packaged.len(), 1);
    let action = named(&lib.actions, &packaged[0].action);
    assert_eq!(action.name, "compile/verify");
    assert_eq!(
        action.outputs,
        [
            Output::required("target/"),
            Output::optional("target/lib-1.0.0.jar")
        ]
    );
    assert!(!action.inputs.contains(&Input::output("compile")));
    assert!(!arguments(action)
        .iter()
        .any(|w| w.starts_with("-Dmojoio.from")));
}

/// A project another needs verified (the Shade plugin's jar, which
/// replaces the main artifact at verify) hands what the build's
/// verification left, which runs no test: verified needs no test run.
#[test]
fn a_consumer_of_a_verify_stage_receives_what_verification_left() {
    let native = model(|model| needs(model, "app", LIB_ID, "dependency", Some("verify")));
    let producer = planned("services/lib", native).answered();
    let verified = producer
        .replaced()
        .unwrap()
        .provides
        .iter()
        .find(|p| p.coordinate == Some(stage(LIB_ID, "verify")))
        .unwrap();
    let output = &verified.artifacts[0];
    assert_eq!(output.action, "compile/verify");
    assert_eq!(output.output, "target/");
    assert!(named(&producer.actions, &output.action)
        .outputs
        .contains(&Output::required("target/")));
}

/// Each project is handed what it needs of another, and no more: one that
/// needs its compile is handed its compile, while another needs it
/// verified.
#[test]
fn a_compile_consumer_does_not_schedule_verification_another_consumer_needs() {
    let native = model(|model| {
        let mut other = project(model, "app").clone();
        other["id"] = "com.example.frontseat:other".into();
        other["path"] = "other".into();
        other["buildDirectory"] = "other/target".into();
        model["projects"].as_array_mut().unwrap().push(other);
        needs(model, "other", LIB_ID, "dependency", Some("verify"));
    });
    let lib = planned("services/lib", native.clone()).answered();
    let app = planned("services/app", native.clone()).answered();
    let other = planned("services/other", native).answered();
    for (plan, expected) in [(&app, "compile"), (&other, "compile/verify")] {
        let compile = named(&plan.actions, "compile");
        let selected: Vec<_> = lib
            .replaced()
            .unwrap()
            .provides
            .iter()
            .filter(|p| {
                compile
                    .inputs
                    .contains(&Input::dependency(p.coordinate.clone().unwrap(), "{root}"))
            })
            .flat_map(|p| p.artifacts.iter().map(|a| a.action.as_str()))
            .collect();
        assert_eq!(selected, [expected]);
    }
}

/// A reactor parent that binds goals up to verify is handed to its
/// children for all it binds, as its upstream entry says (`as: parent`,
/// needing everything), though no dependency names it: Maven replays its
/// state. The control: a parent that binds nothing up to verify is handed
/// by nothing.
#[test]
fn an_action_replays_what_its_reactor_parent_produced() {
    let native = model(|g| {
        let lib = project(g, "lib").clone();
        project(g, "")["executions"] = lib["executions"].clone();
    });
    let app = planned("services/app", native).answered();
    let state = Input::dependency(stage("com.example.frontseat:parent", "verify"), "{root}");
    assert!(named(&app.actions, "compile").inputs.contains(&state));
    let model_only = planned("services/app", model(|_| {})).answered();
    assert!(named(&model_only.actions, "compile")
        .inputs
        .iter()
        .all(|i| !format!("{i:?}").contains("frontseat:parent")));
}

/// The file a project's packaging leaves as its main artifact, as mojo-io
/// predicts it from the model, is provided by its path, an output the
/// action that first packages the project may leave (a prediction: where
/// Maven makes it elsewhere, only a reader of the path fails): what the build verifies, or its
/// package where another needs it packaged. The controls: a project of
/// no main artifact, and one whose artifact is outside it or is no path
/// the host takes as an output, provide no file, and are planned all the
/// same.
#[test]
fn a_projects_main_artifact_is_provided_from_the_action_that_packages_it() {
    let jar = |plan: &frontseat_plugin::PlanResponse, path: &str| {
        plan.replaced()
            .unwrap()
            .provides
            .iter()
            .find(|p| p.coordinate == Some(Coordinate::file(path)))
            .cloned()
    };
    let app = planned("services/app", model(|_| {})).answered();
    assert_eq!(
        jar(&app, "services/app/target/app-1.0.0.jar"),
        Some(Provision {
            coordinate: Some(Coordinate::file("services/app/target/app-1.0.0.jar")),
            artifacts: vec![OutputRef {
                action: "compile/verify".into(),
                output: "target/app-1.0.0.jar".into()
            }],
            ..Default::default()
        })
    );
    let verify = named(&app.actions, "compile/verify");
    assert!(verify
        .outputs
        .contains(&Output::optional("target/app-1.0.0.jar")));
    let test = named(&app.actions, "test");
    assert!(!test.outputs.iter().any(|o| o.path.ends_with(".jar")));

    // Where its package writes it elsewhere, from the package another needs.
    let needed = model(|model| {
        needs(model, "app", LIB_ID, "dependency", Some("package"));
        project(model, "lib")["artifact"]["path"] = "lib/dist/lib-1.0.0.jar".into();
    });
    let lib = planned("services/lib", needed).answered();
    assert_eq!(
        jar(&lib, "services/lib/dist/lib-1.0.0.jar")
            .unwrap()
            .artifacts,
        [OutputRef {
            action: "compile/package".into(),
            output: "dist/lib-1.0.0.jar".into()
        }]
    );
    assert!(named(&lib.actions, "compile/package")
        .outputs
        .contains(&Output::optional("dist/lib-1.0.0.jar")));
    assert!(!named(&lib.actions, "compile/verify")
        .outputs
        .iter()
        .any(|o| o.path.ends_with(".jar")));

    // The controls.
    assert_eq!(
        provided_files(&planned("services", model(|_| {})).answered()),
        0
    );
    for main in [
        serde_json::json!(null),
        serde_json::json!({"path": "app/target/a\\b.jar", "extension": "jar"}),
        serde_json::json!({"path": "app/target/./app.jar", "extension": "jar"}),
        serde_json::json!({"path": "dist/app.jar", "extension": "jar"}),
        serde_json::json!({"path": "app/.frontseat/app.jar", "extension": "jar"}),
    ] {
        let unsaid = model(|model| project(model, "app")["artifact"] = main.clone());
        let plan = planned("services/app", unsaid).answered();
        assert_eq!(provided_files(&plan), 0, "{main}");
        let verify = named(&plan.actions, "compile/verify");
        assert!(verify.outputs.iter().all(|o| !o.path.contains("app")));
    }
}

/// Why a release of a project that is not served is refused.
fn not_served(id: &str) -> String {
    format!("REFUSED release-not-served: the project {id} would be released at {{frontseat.version}} with what this build releases, and releasing it is not served by what builds it.")
}

/// How many files a plan's project provides.
fn provided_files(plan: &frontseat_plugin::PlanResponse) -> usize {
    plan.replaced()
        .unwrap()
        .provides
        .iter()
        .filter(|p| p.coordinate.as_ref().unwrap().ecosystem == "file")
        .count()
}

/// A copy of the main artifact in the checkout is provided by nothing, as
/// what reads the file would be given the copy beside what Maven built,
/// and the project is planned all the same: a reader is refused by name,
/// for want of what provides it. The control: a checkout that holds none
/// provides it (a_projects_main_artifact_is_provided_from_the_action_that_packages_it).
#[test]
fn a_copy_of_the_main_artifact_in_the_checkout_is_provided_by_nothing() {
    for copy in [
        "services/app/target/app-1.0.0.jar",
        "services/app/target/app-1.0.0.jar/inside",
    ] {
        let held = repository().with(copy, "a jar built by hand");
        let plan = planned_in(held, "services/app", model(|_| {})).answered();
        assert_eq!(provided_files(&plan), 0, "{copy}");
        assert!(!named(&plan.actions, "compile/verify")
            .outputs
            .contains(&Output::optional("target/app-1.0.0.jar")));
    }
    let plan = planned("services/app", model(|_| {})).answered();
    assert!(named(&plan.actions, "compile/verify")
        .outputs
        .contains(&Output::optional("target/app-1.0.0.jar")));
}

/// The main artifact is provided only by an action that runs what the
/// project binds after its compile: a project that binds nothing after it
/// provides no file. The control: a bundle Tycho tests provides it from
/// its test, the one Maven that packages it.
#[test]
fn a_main_artifact_no_action_packages_is_provided_by_nothing() {
    let compiled = model(|model| {
        project(model, "app")["executions"]
            .as_array_mut()
            .unwrap()
            .retain(|e| matches!(e["phase"].as_str(), Some("compile" | "process-resources")));
    });
    let plan = planned("services/app", compiled).answered();
    assert_eq!(provided_files(&plan), 0);
    assert!(plan
        .actions
        .iter()
        .all(|a| a.outputs.iter().all(|o| !o.path.ends_with(".jar"))));

    let tycho = model(|model| {
        bind(
            project(model, "app"),
            "org.eclipse.tycho:tycho-surefire-plugin",
            "plugin-test",
            Some("integration-test"),
        );
    });
    let plan = planned("services/app", tycho).answered();
    assert!(named(&plan.actions, "test")
        .outputs
        .contains(&Output::optional("target/app-1.0.0.jar")));
    assert_eq!(
        plan.replaced()
            .unwrap()
            .provides
            .iter()
            .find(|p| p.coordinate == Some(Coordinate::file("services/app/target/app-1.0.0.jar")))
            .unwrap()
            .artifacts,
        [OutputRef {
            action: "test".into(),
            output: "target/app-1.0.0.jar".into()
        }]
    );
}

/// The plan of a project in the production profile, the context changed
/// as `change` says.
fn produced(
    files: Files,
    root: &str,
    model: Vec<u8>,
    change: impl FnOnce(TestContext) -> TestContext,
) -> frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse> {
    let plugin = TestPlugin::new(crate::served());
    let context = change(
        plugin
            .context(Profile::Production)
            .tool("java", "21.0.9+10")
            .tool("maven", "3.9.11")
            .root(ROOT),
    );
    plugin.plan(&TestHost::new(files), &context, root, &[left(model)])
}

/// A model in which `app` deploys to `url`, by the id `github`, and
/// inherits from no POM of the reactor where `alone`.
fn deploying(url: &str, alone: bool) -> Vec<u8> {
    model(|model| {
        let app = project(model, "app");
        app["deploy"] = serde_json::json!({"id": "github", "url": url});
        if alone {
            app["poms"] = serde_json::json!(["app/pom.xml"]);
        }
    })
}

const PACKAGES: &str = "https://maven.pkg.github.com/example/app";

/// The variables a publish may be given, as it names them.
fn given(publish: &Action) -> Vec<String> {
    publish
        .as_publish()
        .map(|p| p.environment.clone())
        .unwrap_or_default()
}

/// In the production profile, a project whose packaging leaves a file
/// packages what a release ships of it: its main artifact and its POM,
/// by names of their own, which mojo-io leaves over what its compile
/// left, its tests compiled and none run, held to the release's version,
/// at which a POM of another version is refused. The controls: a POM of
/// Maven 4's model is refused in a release, by the version it writes or
/// its namespace; a development build packages nothing; and a project
/// that names no repository publishes nothing.
#[test]
fn a_release_ships_a_projects_main_artifact_and_its_pom_told_the_releases_version() {
    let planned = produced(repository(), "services/app", model(|_| {}), |c| c).answered();
    let package = named(&planned.actions, "package");
    assert!(package.versioned);
    assert!(package.is_package());
    assert_eq!(
        package.outputs,
        [
            Output::required(".frontseat-maven/release/app.jar"),
            Output::required(".frontseat-maven/release/app.pom"),
        ]
    );
    let words = arguments(package);
    for word in [
        "-Dmojoio.only=com.example.frontseat:app",
        "-Dmojoio.from=generate-test-sources",
        SUREFIRE,
        "-Dmojoio.release.artifact=/slot/build/action/root/services/app/.frontseat-maven/release/app.jar",
        "-Dmojoio.release.pom=/slot/build/action/root/services/app/.frontseat-maven/release/app.pom",
    ] {
        assert!(words.contains(&word), "{word} not in {words:?}");
    }
    assert_eq!(words.last(), Some(&"package"));
    assert!(
        !words.iter().any(|w| w.starts_with("-Drevision")),
        "{words:?}"
    );
    assert_eq!(held(package), ["{frontseat.version}", "", "", "1.0.0"]);
    for (pom, refused) in [
        (
            "<project><modelVersion>4.0.0</modelVersion></project>",
            false,
        ),
        (
            "<project><modelVersion>4.1.0</modelVersion></project>",
            true,
        ),
        (
            "<project xmlns=\"http://maven.apache.org/POM/4.0.0\"/>",
            false,
        ),
        (
            "<project xmlns=\"http://maven.apache.org/POM/4.1.0\"/>",
            true,
        ),
    ] {
        let files = repository().with("services/app/pom.xml", pom);
        let planned = produced(files, "services/app", model(|_| {}), |c| c).answered();
        let [_, _, refusal, _] = held(named(&planned.actions, "package"));
        assert_eq!(
            refusal.starts_with("REFUSED release-pom-model: "),
            refused,
            "{pom}: {refusal}"
        );
    }
    assert!(package.inputs.contains(&Input::output("compile")));
    assert!(!planned
        .actions
        .iter()
        .any(|a| a.name.starts_with("publish")));

    let development = planned_in(repository(), "services/app", model(|_| {})).answered();
    assert!(!development.actions.iter().any(|a| a.name == "package"));
    let parent = produced(repository(), "services", model(|_| {}), |c| c).answered();
    assert!(!parent.actions.iter().any(|a| a.name == "package"));
}

/// A project whose model says where a deploy publishes is published as
/// `mvn deploy` publishes it: Maven's deploy plugin run on what the
/// release shipped, at its version, to that repository, with settings
/// that read the user and password from the variables the options name,
/// and a prerelease skipped. Where it inherits from a POM project of its
/// reactor, which nothing publishes, a release is refused. The controls: a project that inherits
/// from none is refused nothing, and the options name other variables.
#[test]
fn a_project_that_names_a_repository_is_published_there_by_mavens_deploy() {
    let planned = produced(
        repository(),
        "services/app",
        deploying(PACKAGES, true),
        |c| c,
    )
    .answered();
    let publish = named(&planned.actions, "publish/maven");
    assert_eq!(
        given(publish),
        ["MAVEN_USERNAME", "MAVEN_PASSWORD", "MAVEN_MIRROR"]
    );
    let words = arguments(publish);
    for word in [
        "-s",
        "{frontseat.files}/settings.xml",
        "org.apache.maven.plugins:maven-deploy-plugin:3.1.4:deploy-file",
        "-Dfile=app.jar",
        "-DpomFile=app.pom",
        "-DgroupId=com.example.frontseat",
        "-DartifactId=app",
        "-Dversion={frontseat.version}",
        "-Dpackaging=jar",
        "-DrepositoryId=frontseat-deploy",
        "-Durl=https://maven.pkg.github.com/example/app",
        "-Dmaven.deploy.file.skip={frontseat.prerelease}",
    ] {
        assert!(words.contains(&word), "{word} not in {words:?}");
    }
    let settings = String::from_utf8(publish.files[0].content.clone()).unwrap();
    assert_eq!(publish.files[0].path, "settings.xml");
    assert!(settings.contains("<id>frontseat-deploy</id>"), "{settings}");
    assert!(
        settings.contains("<name>env.MAVEN_MIRROR</name>"),
        "{settings}"
    );
    assert!(
        settings.contains("<username>${env.MAVEN_USERNAME}</username>"),
        "{settings}"
    );
    assert!(
        settings.contains("<password>${env.MAVEN_PASSWORD}</password>"),
        "{settings}"
    );
    assert_eq!(held(named(&planned.actions, "package"))[2], "");

    let inheriting = produced(
        repository(),
        "services/app",
        deploying(PACKAGES, false),
        |c| c,
    )
    .answered();
    assert_eq!(
        held(named(&inheriting.actions, "package"))[2],
        not_served("com.example.frontseat:parent")
    );

    let named_otherwise = produced(
        repository(),
        "services/app",
        deploying(PACKAGES, true),
        |c| {
            c.option("publish-username", "GITHUB_ACTOR")
                .option("publish-password", "GITHUB_TOKEN")
        },
    )
    .answered();
    let publish = named(&named_otherwise.actions, "publish/maven");
    let settings = String::from_utf8(publish.files[0].content.clone()).unwrap();
    assert!(
        settings.contains("${env.GITHUB_ACTOR}") && settings.contains("${env.GITHUB_TOKEN}"),
        "{settings}"
    );
    assert_eq!(
        given(publish),
        ["GITHUB_ACTOR", "GITHUB_TOKEN", "MAVEN_MIRROR"]
    );
}

/// Where a release runs reaches Maven Central only through a mirror (a
/// CI runner that reaches its forge and its tenant's mirror alone), the
/// publish fetches what Maven asks of Central through the mirror the
/// variable the option `publish-mirror` names holds: a profile of its
/// settings, on where that variable is set, puts the mirror in Central's
/// place, and Maven's blocker of repositories over plain http spares
/// Central alone, which only that profile makes one. The repository it
/// deploys to is known by an id of the publish's own, so that one its
/// model calls `central` hands its credentials to no mirror. The control:
/// where the variable is not set, the profile is off and Central is
/// Central; that, and the mirror asked where it is set, are held against
/// Maven 3.9.16 by hand alone.
#[test]
fn a_publish_fetches_mavens_plugins_through_the_mirror_a_variable_names() {
    let central = model(|model| {
        let app = project(model, "app");
        app["deploy"] = serde_json::json!({"id": "central", "url": PACKAGES});
        app["poms"] = serde_json::json!(["app/pom.xml"]);
    });
    let planned = produced(repository(), "services/app", central, |c| {
        c.option("publish-mirror", "CENTRAL_MIRROR")
    })
    .answered();
    let publish = named(&planned.actions, "publish/maven");
    assert_eq!(
        given(publish),
        ["MAVEN_USERNAME", "MAVEN_PASSWORD", "CENTRAL_MIRROR"]
    );
    assert!(arguments(publish).contains(&"-DrepositoryId=frontseat-deploy"));
    let settings = String::from_utf8(publish.files[0].content.clone()).unwrap();
    assert_eq!(
        settings,
        r#"<settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
  <servers>
    <server>
      <id>frontseat-deploy</id>
      <username>${env.MAVEN_USERNAME}</username>
      <password>${env.MAVEN_PASSWORD}</password>
    </server>
  </servers>
  <mirrors>
    <mirror>
      <id>maven-default-http-blocker</id>
      <mirrorOf>external:http:*,!central</mirrorOf>
      <url>http://0.0.0.0/</url>
      <blocked>true</blocked>
    </mirror>
  </mirrors>
  <profiles>
    <profile>
      <id>central-mirror</id>
      <activation><property><name>env.CENTRAL_MIRROR</name></property></activation>
      <repositories><repository><id>central</id><url>${env.CENTRAL_MIRROR}</url></repository></repositories>
      <pluginRepositories><pluginRepository><id>central</id><url>${env.CENTRAL_MIRROR}</url></pluginRepository></pluginRepositories>
    </profile>
  </profiles>
</settings>
"#
    );
    for (option, value) in [
        ("publish-mirror", "MAVEN_USERNAME"),
        ("publish-mirror", "MAVEN_PASSWORD"),
    ] {
        let refused = produced(
            repository(),
            "services/app",
            deploying(PACKAGES, true),
            |c| c.option(option, value),
        )
        .refused("invalid-publish-variable");
        assert!(
            refused.message.contains("publish-mirror"),
            "{}",
            refused.message
        );
    }
}

/// A repository a publish does not reach, one not over https or with a
/// user or password in its address, is published to by nothing, and a
/// release of the project is refused by mojo-io; the address is said
/// nowhere. An option that names no variable is refused by name. The
/// control: an address over https is published to
/// (a_project_that_names_a_repository_is_published_there_by_mavens_deploy).
#[test]
fn a_repository_a_publish_does_not_reach_is_refused_in_a_release() {
    for url in [
        "file:///tmp/repository",
        "http://repo.example.com/maven",
        "https://user:secret@repo.example.com/maven",
        "https://repo.example.com/maven two",
        "https://repo.example.com:bad/maven",
        "https://repo.example.com:70000/maven",
        "https://[::1/maven",
        "https://[repo]/maven",
        "https://repo.example.com/maven%zz",
        "https://repo.example.com/maven|repo",
        "https://-repo.example.com/maven",
        "https://repo..example.com/maven",
    ] {
        let planned =
            produced(repository(), "services/app", deploying(url, true), |c| c).answered();
        assert!(
            !planned
                .actions
                .iter()
                .any(|a| a.name.starts_with("publish")),
            "{url}"
        );
        assert_eq!(
            held(named(&planned.actions, "package"))[2],
            not_served("com.example.frontseat:app"),
            "{url}"
        );
        assert!(
            !format!("{:?}", planned.actions).contains("example.com"),
            "{url}"
        );
    }
    // The control: hosts and ports as a URI writes them.
    for url in [
        "https://repo.example.com:8443/maven",
        "https://[2001:db8::1]/maven",
        "https://[2001:db8::1]:8443/maven",
        "https://repo.example./maven",
        "https://repo.example.com:000443/maven",
        "https://repo.example.com:/maven",
        "https://repo.example.com/maven%20repo?x=1",
    ] {
        let planned =
            produced(repository(), "services/app", deploying(url, true), |c| c).answered();
        assert!(
            planned.actions.iter().any(|a| a.name == "publish/maven"),
            "{url}"
        );
    }
    for (option, value) in [
        ("publish-password", "$(id)"),
        ("publish-username", "maven_user"),
        ("publish-password", "PATH"),
        ("publish-password", "FRONTSEAT_TOKEN"),
        ("publish-password", "MAVEN_USERNAME"),
        ("publish-mirror", "HOME"),
        ("publish-mirror", "central_url"),
    ] {
        let refused = produced(
            repository(),
            "services/app",
            deploying(PACKAGES, true),
            |c| c.option(option, value),
        )
        .refused("invalid-publish-variable");
        assert!(!refused.message.contains(value), "{}", refused.message);
    }
}

/// A POM versioned by Maven's CI-friendly `${revision}` is told nothing
/// of it: it is built at the version it says, by every build, and a
/// release of another version is refused, as one written plainly is
/// (a_release_ships_a_projects_main_artifact_and_its_pom_told_the_releases_version).
#[test]
fn a_pom_versioned_by_revision_is_told_nothing_of_it() {
    let files = repository().with(
        "services/app/pom.xml",
        "<project>\n  <groupId>com.example.frontseat</groupId>\n  <artifactId>app</artifactId>\n  <version>${revision}</version>\n  <properties><revision>0.1.0</revision></properties>\n</project>\n",
    );
    let planned = produced(files, "services/app", model(|_| {}), |c| c).answered();
    for action in &planned.actions {
        assert!(
            !arguments(action)
                .iter()
                .any(|w| w.starts_with("-Drevision")),
            "{}",
            action.name
        );
    }
    for name in ["compile", "compile/verify", "test"] {
        assert!(!named(&planned.actions, name).versioned, "{name}");
    }
    let package = named(&planned.actions, "package");
    assert!(package.versioned);
    assert_eq!(held(package), ["{frontseat.version}", "", "", "1.0.0"]);
}

/// A POM project its model says is deployed is packaged by its POM alone,
/// by its validate phase, and is not served: a release of it is refused.
/// The control: one deployed nowhere has no package.
#[test]
fn a_deployed_pom_project_is_refused_in_a_release() {
    let parent = |deployed: bool| {
        model(|model| {
            if deployed {
                project(model, "")["deploy"] = serde_json::json!({"id": "github", "url": PACKAGES});
            }
        })
    };
    let planned = produced(repository(), "services", parent(true), |c| c).answered();
    let package = named(&planned.actions, "package");
    assert!(package.versioned && package.is_package());
    let said = arguments(package);
    assert_eq!(held(package)[2], not_served("com.example.frontseat:parent"));
    assert_eq!(said.last(), Some(&"validate"));
    let left: Vec<&str> = package.outputs.iter().map(|o| o.path.as_str()).collect();
    assert_eq!(left, [".frontseat-maven/release/parent.pom"]);
    assert!(!planned
        .actions
        .iter()
        .any(|a| a.name.starts_with("publish")));

    let control = produced(repository(), "services", parent(false), |c| c).answered();
    assert!(!control.actions.iter().any(|a| a.name == "package"));
}

/// A project its model says is deployed, of no main artifact mojo-io can
/// say (one of a classifier), is packaged by its POM alone and is not
/// served: a release of it is refused, and nothing publishes it. The control: one deployed nowhere has no package.
#[test]
fn a_deployed_project_of_no_main_artifact_is_refused_in_a_release() {
    let classified = |deployed: bool| {
        model(|model| {
            let app = project(model, "app");
            app["artifact"] = serde_json::Value::Null;
            if deployed {
                app["deploy"] = serde_json::json!({"id": "github", "url": PACKAGES});
            }
            app["poms"] = serde_json::json!(["app/pom.xml"]);
        })
    };
    let planned = produced(repository(), "services/app", classified(true), |c| c).answered();
    let package = named(&planned.actions, "package");
    assert!(package.versioned && package.is_package());
    assert_eq!(held(package)[2], not_served("com.example.frontseat:app"));
    assert!(!arguments(package)
        .iter()
        .any(|a| a.starts_with("-Dmojoio.release.artifact=")));
    let left: Vec<&str> = package.outputs.iter().map(|o| o.path.as_str()).collect();
    assert_eq!(left, [".frontseat-maven/release/app.pom"]);
    assert!(!planned
        .actions
        .iter()
        .any(|a| a.name.starts_with("publish")));

    let control = produced(repository(), "services/app", classified(false), |c| c).answered();
    assert!(!control.actions.iter().any(|a| a.name == "package"));
}

/// A project that says no version is packaged at the release's over the
/// compile every build keeps: what the compile wrote of the version is
/// written again (`mojoio.rerun`), and the compile is given no version.
#[test]
fn a_versionless_project_is_packaged_at_the_planned_version_over_the_kept_compile() {
    for (version, property) in [
        ("${revision}", "-Drevision={frontseat.version}"),
        ("0.0.0", "-Dmojoio.versions=.={frontseat.version}"),
    ] {
        let files = repository().with("services/pom.xml", format!("<project><groupId>com.example.frontseat</groupId><artifactId>lib</artifactId><version>{version}</version></project>"));
        let single = model(|m| {
            let lib = project(m, "lib");
            lib["version"] = "0.0.0".into();
            lib["path"] = "".into();
            lib["buildDirectory"] = "target".into();
            lib["poms"] = serde_json::json!(["pom.xml"]);
            lib["artifact"]["path"] = "target/lib-0.0.0.jar".into();
            lib["upstream"] = serde_json::json!([]);
            let only = lib.clone();
            m["projects"] = serde_json::json!([only]);
        });
        let plan = produced(files, "services", single, |c| c).answered();
        packaged_over_the_kept_compile(&plan.actions, property);
    }
    let reactor = model(|m| project(m, "lib")["version"] = "0.0.0".into());
    let plan = produced(repository(), "services/lib", reactor, |c| c).answered();
    packaged_over_the_kept_compile(&plan.actions, "-Dmojoio.versions=lib={frontseat.version}");
}

/// Holds that a release packages at a mapping over a compile it is not
/// part of.
fn packaged_over_the_kept_compile(actions: &[Action], property: &str) {
    let compile = named(actions, "compile");
    assert!(!compile.versioned);
    assert_eq!(arguments(compile)[0], "mvn");
    let package = named(actions, "package");
    assert_eq!(held(package), ["{frontseat.version}", property, "", ""]);
    assert!(package.inputs.contains(&Input::output("compile")));
    let words = arguments(package);
    assert!(words.contains(&"-Dmojoio.from=generate-test-sources"));
    assert!(
        words.contains(&"-Dmojoio.rerun=org.apache.maven.plugins:maven-resources-plugin:resources"),
        "{words:?}"
    );
}

#[test]
fn a_mapped_consumer_asks_for_its_librarys_own_version() {
    let reactor = model(|m| {
        for path in ["lib", "app"] {
            project(m, path)["version"] = "0.0.0".into();
        }
    });
    let plan = produced(repository(), "services/app", reactor, |c| c).answered();
    assert!(!named(&plan.actions, "compile").versioned);
    for name in ["compile/verify", "package"] {
        let action = named(&plan.actions, name);
        assert!(action.versioned);
        assert_eq!(
            held(action)[1],
            "-Dmojoio.versions=lib={frontseat.version:maven:com.example.frontseat:lib},app={frontseat.version}"
        );
    }
}

#[test]
fn osgi_tests_build_required_bundles_without_running_other_projects_tests() {
    for has_tests in [false, true] {
        let reactor = model(|m| {
            needs(
                m,
                "",
                "com.example.frontseat:app",
                "dependency",
                Some("package"),
            );
            let lib = project(m, "lib");
            lib["packaging"] = "eclipse-plugin".into();
            if !has_tests {
                without_surefire(lib);
            }
            let app = project(m, "app");
            app["packaging"] = "eclipse-test-plugin".into();
            without_surefire(app);
            bind(
                app,
                "org.eclipse.tycho:tycho-surefire-plugin",
                "test",
                Some("integration-test"),
            );
        });
        let app = planned("services/app", reactor).answered();
        let only = if has_tests {
            "-Dmojoio.only=com.example.frontseat:app"
        } else {
            "-Dmojoio.only=com.example.frontseat:app,com.example.frontseat:lib"
        };
        assert!(arguments(named(&app.actions, "test")).contains(&only));
        let package = arguments(named(&app.actions, "compile/package"));
        assert!(package.contains(&"-Dmojoio.from=generate-test-sources"));
        assert!(package.contains(&"-Dmojoio.only=com.example.frontseat:app"));
    }
}

#[test]
fn tycho_assembles_features_with_live_bundle_metadata() {
    let reactor = model(|m| {
        needs(m, "app", LIB_ID, "dependency", Some("package"));
        project(m, "lib")["packaging"] = "eclipse-plugin".into();
        bind(
            project(m, "lib"),
            "org.eclipse.tycho:tycho-surefire-plugin",
            "plugin-test",
            Some("integration-test"),
        );
        let feature = project(m, "app");
        feature["packaging"] = "eclipse-feature".into();
        bind(
            feature,
            "org.eclipse.tycho:tycho-packaging-plugin",
            "build-qualifier-aggregator",
            Some("validate"),
        );
    });
    let app = produced(repository(), "services/app", reactor, |c| c).answered();
    let verify = named(&app.actions, "compile/verify");
    assert!(arguments(verify)
        .contains(&"-Dmojoio.only=com.example.frontseat:app,com.example.frontseat:lib"));
    assert!(!verify
        .inputs
        .contains(&Input::dependency(stage(LIB_ID, "package"), "{root}")));
    for name in ["test", "package"] {
        assert!(arguments(named(&app.actions, name))
            .contains(&"-Dmojoio.only=com.example.frontseat:app"));
    }
    assert!(arguments(verify).contains(
        &format!("{SUREFIRE},org.eclipse.tycho:tycho-surefire-plugin:plugin-test").as_str()
    ));
}

#[test]
fn tycho_expands_the_version_in_each_packaging_session() {
    for goal in ["build-qualifier", "build-qualifier-aggregator"] {
        let reactor = model(|m| {
            needs(m, "app", LIB_ID, "dependency", Some("package"));
            bind(
                project(m, "lib"),
                "org.eclipse.tycho:tycho-packaging-plugin",
                goal,
                Some("validate"),
            );
        });
        let lib = produced(repository(), "services/lib", reactor, |c| c).answered();
        for name in ["compile/package", "compile/verify", "test", "package"] {
            let action = named(&lib.actions, name);
            assert!(
                arguments(action)
                    .iter()
                    .all(|a| !a.starts_with("-Dmojoio.from=")),
                "{goal} in {name}"
            );
            for earlier in ["compile", "compile/package"] {
                assert!(!action.inputs.contains(&Input::output(earlier)));
            }
        }
    }
}

/// The POM flatten chose lies beside pom.xml: each action that builds the
/// project hands it on beside the build directory, for what needs the
/// project, and flatten runs again in each, over what the compile left.
/// The control: where nothing flattens, nothing of an unversioned build
/// runs again, and there is no such POM to hand on.
#[test]
fn flatten_runs_again_in_each_maven_session() {
    const FLATTEN: &str = "-Dmojoio.rerun=org.codehaus.mojo:flatten-maven-plugin:flatten";
    let plan = |flattens: bool| {
        let reactor = model(|m| {
            if flattens {
                bind(
                    project(m, "app"),
                    "org.codehaus.mojo:flatten-maven-plugin",
                    "flatten",
                    Some("process-resources"),
                );
            }
        });
        produced(repository(), "services/app", reactor, |c| c).answered()
    };
    let (flattened, control) = (plan(true), plan(false));
    for name in ["compile/verify", "test", "package"] {
        let action = named(&flattened.actions, name);
        assert!(action.inputs.contains(&Input::output("compile")), "{name}");
        assert!(arguments(action).contains(&FLATTEN), "{name}");
        // It writes over what the compile left, which is read-only.
        let words = arguments(action);
        let own = words.iter().position(|w| *w == "maven-rerun").unwrap();
        assert_eq!(words[own - 3..own - 1], ["sh", "-ec"], "{name}");
        assert_eq!(
            words[own + 1..own + 4],
            [
                "/slot/build/action/root/services/app/target",
                "/slot/build/action/root/services/app/.flattened-pom.xml",
                "mvn"
            ],
            "{name}"
        );
        assert!(
            !arguments(named(&control.actions, name))
                .iter()
                .any(|a| a.starts_with("-Dmojoio.rerun=") || *a == "maven-rerun"),
            "{name}"
        );
    }
    let pom = Output::optional(".flattened-pom.xml");
    for name in ["compile", "compile/verify"] {
        assert!(named(&flattened.actions, name).outputs.contains(&pom));
        assert!(!named(&control.actions, name).outputs.contains(&pom));
    }
    let handed = |plan: &frontseat_plugin::PlanResponse| -> Vec<String> {
        let provides = &plan.replaced().unwrap().provides;
        provides[0]
            .artifacts
            .iter()
            .map(|a| a.output.clone())
            .collect()
    };
    assert_eq!(handed(&flattened), ["target/", ".flattened-pom.xml"]);
    assert_eq!(handed(&control), ["target/"]);
}

#[test]
fn shipping_a_fixed_consumer_maps_its_versionless_library() {
    let reactor = model(|m| project(m, "lib")["version"] = "0.0.0".into());
    let plan = produced(repository(), "services/app", reactor, |c| c).answered();
    assert!(!named(&plan.actions, "compile").versioned);
    for name in ["compile/verify", "package"] {
        assert_eq!(
            held(named(&plan.actions, name))[1],
            "-Dmojoio.versions=lib={frontseat.version:maven:com.example.frontseat:lib}"
        );
    }
    assert_eq!(held(named(&plan.actions, "package"))[3], "1.0.0");
}

#[test]
fn shipping_a_versionless_parent_preserves_nested_fixed_versions() {
    let reactor = model(|m| project(m, "")["version"] = "0.0.0".into());
    let plan = produced(repository(), "services/app", reactor, |c| c).answered();
    assert!(arguments(named(&plan.actions, "package"))
        .contains(&"-Dmojoio.versions=.={frontseat.version:maven:com.example.frontseat:parent},lib=1.0.0,app=1.0.0"));
}

/// A plugin of the reactor that says no version is packaged at its
/// release's, so what loads it is at the same versions, its compile too.
/// The control: a plugin whose POM says its version moves nothing.
#[test]
fn a_compile_that_loads_a_versionless_plugin_of_the_reactor_is_at_its_releases_version() {
    let plan = |version: &str| {
        produced(repository(), "services/app", uses_codegen(version), |c| c).answered()
    };
    let (moving, control) = (plan("0.0.0"), plan("1.0.0"));
    for name in ["compile", "compile/verify", "package"] {
        let [_, property, refusal, _] = held(named(&moving.actions, name));
        assert_eq!(
            property,
            "-Dmojoio.versions=codegen={frontseat.version:maven:com.example.frontseat:codegen-maven-plugin}",
            "{name}"
        );
        assert_eq!(refusal, "", "{name}");
    }
    for name in ["compile", "compile/verify"] {
        assert!(!named(&control.actions, name).versioned, "{name}");
    }
    assert_eq!(held(named(&control.actions, "package"))[1], "");
}
