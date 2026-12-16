//! The plugin as the host asks it, through the testkit: each refusal
//! beside the same thing served.
use frontseat_plugin::prelude::*;
use frontseat_plugin::{Coverage, Evaluation};
use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};

const ROOT: &str = "/slot/build/action/root";

/// What mojo-io said of the reactor of `repository()`: a parent of two
/// modules, `lib` and `app`, which depends on `lib`, each tested with
/// JUnit.
const GRAPH: &[u8] = include_bytes!("../testdata/graph/reactor.json");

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

/// A project with Surefire's executions taken out of it and its tasks.
fn without_surefire(project: &mut serde_json::Value) {
    project["executions"]
        .as_array_mut()
        .unwrap()
        .retain(|e| e["plugin"] != "org.apache.maven.plugins:maven-surefire-plugin");
    for task in project["tasks"].as_array_mut().unwrap() {
        task["executions"]
            .as_array_mut()
            .unwrap()
            .retain(|i| !i.as_str().unwrap().contains("maven-surefire-plugin"));
    }
}

/// What an action runs, word by word.
fn arguments(action: &Action) -> Vec<&str> {
    let command = action.command.as_ref().expect("the action runs a command");
    command.arguments.iter().map(String::as_str).collect()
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
    let mojo_io = named(&root.actions, "fetch/mojo-io@0.6.0");
    let shared = mojo_io.as_shared_fetch().unwrap();
    assert_eq!(
        (
            shared.downloads[0].url.as_str(),
            shared.downloads[0].sha256.as_str(),
            shared.downloads[0].into.as_str()
        ),
        (
            "https://github.com/frontseat-dev/frontseat-maven/releases/download/v0.6.0/mojo-io-0.6.0.tar.gz",
            "908fc94cdbf4fa1a70cc82c877e6d55a14c15494b544c8389a477974a7ca818e",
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
            "-Dmojoio.resolve=true",
            "-Dmojoio.graph.output=.frontseat-maven/fetched.json",
            "-Declipse.p2.mirrors=false",
            "-DforceContextQualifier=qualifier",
            "verify",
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
        Input::output("fetch/mojo-io@0.6.0"),
    ]);
    assert_eq!(fetch.inputs, read);
    assert_eq!(
        fetch.outputs,
        [Output::required(".frontseat-maven/repository/")]
    );
    let evaluate = named(&root.actions, "evaluate");
    assert_eq!(
        evaluate.as_evaluation().unwrap().result,
        Some(ResultSource::file(crate::actions::GRAPH))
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
            "-Dmojoio.resolve=true",
            "-Dmojoio.graph.output=/slot/build/action/root/services/.frontseat-maven.graph.json,/slot/build/action/root/services/app/.frontseat-maven.graph.json,/slot/build/action/root/services/lib/.frontseat-maven.graph.json",
            "-Dmojoio.graph.granularity=stage",
            "verify",
        ]
    );
    assert_eq!(
        evaluate.inputs,
        [
            Input::whole_repository(),
            Input::output("fetch/maven"),
            Input::output("fetch/mojo-io@0.6.0")
        ]
    );
    let covers = &evaluate.as_evaluation().unwrap().covers;
    assert_eq!(
        covers
            .iter()
            .map(|c| (c.root.as_str(), c.output.as_str()))
            .collect::<Vec<_>>(),
        [
            ("services/app", "app/.frontseat-maven.graph.json"),
            ("services/lib", "lib/.frontseat-maven.graph.json")
        ]
    );
    let lib = &analysis.analyses[1].projects[0];
    assert_eq!(lib.name, "lib");
    assert_eq!(
        lib.actions
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>(),
        ["fetch/mojo-io@0.6.0"]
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
    assert_eq!(lib, ["fetch/mojo-io@0.6.0"]);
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

fn graph(change: impl FnOnce(&mut serde_json::Value)) -> Vec<u8> {
    let mut graph: serde_json::Value = serde_json::from_slice(GRAPH).unwrap();
    change(&mut graph);
    serde_json::to_vec(&graph).unwrap()
}

fn project<'a>(graph: &'a mut serde_json::Value, path: &str) -> &'a mut serde_json::Value {
    graph["projects"]
        .as_array_mut()
        .unwrap()
        .iter_mut()
        .find(|p| p["path"] == path)
        .unwrap()
}

fn planned(
    root: &str,
    graph: Vec<u8>,
) -> frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse> {
    planned_in(repository(), root, graph)
}

fn planned_in(
    files: Files,
    root: &str,
    graph: Vec<u8>,
) -> frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse> {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(files);
    plugin.plan(&host, &context, root, &[left(graph)])
}

/// A module is compiled and tested as mojo-io runs a task: Maven over it
/// and the projects it needs, offline, running its own mojos alone,
/// observed and given the whole repository, mojo-io and what the
/// projects it needs left. It provides its coordinate, with what its
/// compile left; it requires the reactor's fetch, at the line that lists
/// it, every project Maven puts before it, at the line that names it, and
/// what its dependencies resolve to, from outside, at its version.
#[test]
fn a_module_is_compiled_and_tested_as_mojo_io_runs_a_task() {
    let planned = planned("services/app", graph(|_| {})).answered();
    let compile = named(&planned.actions, "compile");
    assert!(compile.as_test().is_none());
    let extensions = format!("-Dmaven.ext.class.path={EXTENSIONS}");
    let mut expected: Vec<&str> = vec![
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
        "com.example.frontseat:app,com.example.frontseat:lib",
        "-am",
        "-Dmojoio.only=com.example.frontseat:app",
    ];
    expected.extend([
        "org.apache.maven.plugins:maven-resources-plugin:3.3.1:resources@default-resources",
        "org.apache.maven.plugins:maven-compiler-plugin:3.13.0:compile@default-compile",
    ]);
    assert_eq!(arguments(compile), expected);
    assert_eq!(
        compile.inputs,
        [
            Input::whole_repository(),
            Input::output("fetch/mojo-io@0.6.0"),
            Input::dependency(
                crate::plan::coordinate("com.example.frontseat:lib"),
                "{root}"
            ),
            Input::dependency(
                crate::plan::reactor_coordinate("services/pom.xml"),
                "{root}"
            )
        ]
    );
    assert_eq!(compile.outputs, [Output::required("target/")]);
    let test = named(&planned.actions, "test");
    assert!(test.as_test().is_some());
    // Its tests compiled and its package made, by a build, which runs no
    // test; its test runs its test task and the tasks `mvn verify` runs
    // after it, over its compile alone.
    let package = arguments(named(&planned.actions, "compile/package"));
    assert_eq!(
        package[package.len() - 3..],
        [
            "org.apache.maven.plugins:maven-resources-plugin:3.3.1:testResources@default-testResources",
            "org.apache.maven.plugins:maven-compiler-plugin:3.13.0:testCompile@default-testCompile",
            "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar",
        ]
    );
    let arguments_of_test = arguments(test);
    assert_eq!(
        arguments_of_test[arguments_of_test.len() - 4..],
        [
            "org.apache.maven.plugins:maven-resources-plugin:3.3.1:testResources@default-testResources",
            "org.apache.maven.plugins:maven-compiler-plugin:3.13.0:testCompile@default-testCompile",
            "org.apache.maven.plugins:maven-surefire-plugin:3.2.5:test@default-test",
            "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar",
        ]
    );
    assert!(test.inputs.contains(&Input::output("compile")));
    assert!(!test.inputs.contains(&Input::output("compile/package")));
    assert_eq!(
        planned.replaced().unwrap().provides[..1],
        [Provision {
            coordinate: Some(Coordinate {
                ecosystem: "maven".into(),
                name: "com.example.frontseat:app".into()
            }),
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
                "maven:com.example.frontseat:lib",
                "services/app/pom.xml",
                11,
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
/// coordinate; a POM's project, which runs no compile, provides no
/// classes and declares no action.
#[test]
fn the_reactors_root_provides_what_its_fetch_left() {
    let planned = planned("services", graph(|_| {})).answered();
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

/// Every project Maven puts before a project is required, however far:
/// the host follows no other project's requirements for it.
#[test]
fn every_project_maven_puts_before_one_is_required() {
    let graph = graph(|graph| {
        let lib = project(graph, "lib");
        lib["dependsOn"] =
            serde_json::json!(["com.example.frontseat:parent", "com.example.frontseat:core"]);
        let mut core = lib.clone();
        core["id"] = "com.example.frontseat:core".into();
        core["path"] = "core".into();
        core["dependsOn"] = serde_json::json!([]);
        graph["projects"].as_array_mut().unwrap().push(core);
    });
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(
        repository()
            .with(
                "services/pom.xml",
                PARENT.replace(
                    "<module>app</module>",
                    "<module>app</module><module>core</module>",
                ),
            )
            .with("services/core/pom.xml", LIB),
    );
    let planned = plugin
        .plan(&host, &context, "services/app", &[left(graph)])
        .answered();
    assert!(planned.replaced().unwrap().requires.iter().any(|r| r
        .coordinate
        .as_ref()
        .unwrap()
        .name
        == "com.example.frontseat:core"));
}

/// Tests Maven is configured to skip are no test: none runs, and none
/// is said to have passed, and what else Maven does then is done. The control: a test whose skip nobody can say
/// before the build runs is declared, and Maven says when it runs.
#[test]
fn tests_maven_is_configured_to_skip_are_no_action() {
    let skip = |value: serde_json::Value| {
        graph(move |graph| {
            for execution in project(graph, "app")["executions"].as_array_mut().unwrap() {
                execution["skip"] = value.clone();
            }
        })
    };
    let skipped = planned("services/app", skip(true.into())).answered();
    assert!(skipped.actions.iter().all(|a| a.name != "test"));
    // What skips its tests compiles them: Maven compiles a test it skips
    // (`skipTests`), unless told to compile none (`maven.test.skip`),
    // which the compiler's own execution says.
    let compiled = named(&skipped.actions, "compile/verify");
    assert!(compiled.as_test().is_none());
    assert!(arguments(compiled).contains(
        &"org.apache.maven.plugins:maven-compiler-plugin:3.13.0:testCompile@default-testCompile"
    ));
    let unknown = planned("services/app", skip(serde_json::Value::Null)).answered();
    named(&unknown.actions, "test");
}

/// A project whose runner Maven is not configured to skip is tested,
/// whether or not anything gives it a test class: the run says whether
/// it ran one. An extension report with zero executed tests and complete
/// evidence is idle. The control: a
/// project of no runner runs what Maven does after its compile, and is
/// no test.
#[test]
fn a_project_whose_runner_is_not_skipped_is_tested_and_its_run_says_whether_it_ran_one() {
    let without =
        || repository().without("services/app/src/test/java/com/example/app/AppTest.java");
    let none = planned_in(without(), "services/app", graph(|_| {})).answered();
    let test = named(&none.actions, "test");
    assert_eq!(
        test.as_test().unwrap().report.as_ref().unwrap().source,
        Some(ResultSource::file(crate::actions::TEST_REPORT))
    );
    assert!(arguments(test).contains(
        &"-Dmojoio.testReport=/slot/build/action/root/services/app/.frontseat-maven-tests.json"
    ));
    assert!(none.actions.iter().all(|a| a.name != "compile/verify"));

    let runnerless = graph(|graph| without_surefire(project(graph, "app")));
    let unrun = planned_in(without(), "services/app", runnerless).answered();
    assert!(unrun.actions.iter().all(|a| a.as_test().is_none()));
    let verified = named(&unrun.actions, "compile/verify");
    assert!(!arguments(verified).contains(&"-Dorg.slf4j.simpleLogger.showLogName=true"));
}

/// A project whose package another project's task needs, as a bundle of
/// a Tycho reactor needs another's, runs its package task over what its
/// compile left and hands what that left; the needing project names it
/// among the projects it selects, as Tycho added it. The control: a
/// project no task needs packaged hands what its compile left.
#[test]
fn a_project_another_needs_packaged_hands_its_package() {
    let tycho = graph(|graph| {
        let app = project(graph, "app");
        app["tasks"][0]["dependsOn"] = serde_json::json!(["com.example.frontseat:lib:package"]);
        app["reactorReferences"] = serde_json::json!(["com.example.frontseat:lib"]);
        app["packaging"] = "eclipse-plugin".into();
        project(graph, "lib")["packaging"] = "eclipse-plugin".into();
    });
    let lib = planned("services/lib", tycho.clone()).answered();
    let package = named(&lib.actions, "compile/package");
    assert!(arguments(package)
        .ends_with(&["org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar"]));
    assert!(package.inputs.contains(&Input::output("compile")));
    assert_eq!(
        package.outputs,
        [
            Output::required("target/"),
            Output::required("target/lib-1.0.0.jar")
        ]
    );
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
    assert!(arguments(compile)
        .windows(2)
        .any(|w| w == ["-pl", "com.example.frontseat:app,com.example.frontseat:lib"]));
    assert!(app
        .replaced()
        .unwrap()
        .requires
        .iter()
        .any(|r| r.coordinate.as_ref().unwrap().name == "osgi.bundle/lib"));
    let plain = planned("services/app", graph(|_| {})).answered();
    assert_eq!(
        plain.replaced().unwrap().provides[0].artifacts[0].action,
        "compile"
    );
}

/// What a project's package task leaves for others is made after what its
/// test task makes but its tests, as a test-jar packages its test
/// classes: test classes compiled, no test run.
#[test]
fn a_package_another_needs_is_made_after_its_test_classes() {
    let lib = planned("services/lib", graph(|_| {})).answered();
    let package = named(&lib.actions, "compile/package");
    let words = arguments(package);
    assert_eq!(
        words[words.len() - 3..],
        [
            "org.apache.maven.plugins:maven-resources-plugin:3.3.1:testResources@default-testResources",
            "org.apache.maven.plugins:maven-compiler-plugin:3.13.0:testCompile@default-testCompile",
            "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar",
        ]
    );
    assert!(!words.iter().any(|w| w.contains("surefire")));
}

/// What `mvn verify` runs after a module's tests (an integration test, a
/// check) is run with them, in the test, where it runs tests, and not by
/// the build's package; where it runs none, it is run all the same, and
/// is no test. The control: a module with nothing bound after its package
/// tests and packages.
#[test]
fn what_maven_verifies_after_the_tests_is_run_with_them() {
    let enforce = "org.apache.maven.plugins:maven-enforcer-plugin:3.5.0:enforce@no-forbidden-file";
    let verified = |skip: bool| {
        graph(move |graph| {
            let app = project(graph, "app");
            let mut check = app["executions"][0].clone();
            check["id"] = enforce.into();
            check["plugin"] = "org.apache.maven.plugins:maven-enforcer-plugin".into();
            check["goal"] = "enforce".into();
            check["invocation"] = enforce.into();
            check["skip"] = false.into();
            app["executions"].as_array_mut().unwrap().push(check);
            app["tasks"]
                .as_array_mut()
                .unwrap()
                .push(serde_json::json!({"name": "verify", "executions": [enforce], "dependsOn": ["com.example.frontseat:app:package"]}));
            if skip {
                for execution in app["executions"].as_array_mut().unwrap() {
                    if execution["goal"] == "test" {
                        execution["skip"] = true.into();
                    }
                }
            }
        })
    };
    let tested = planned("services/app", verified(false)).answered();
    let test = named(&tested.actions, "test");
    assert_eq!(arguments(test).last(), Some(&enforce));
    let skipped = planned("services/app", verified(true)).answered();
    assert!(skipped.actions.iter().all(|a| a.as_test().is_none()));
    let checked = named(&skipped.actions, "compile/verify");
    assert_eq!(arguments(checked).last(), Some(&enforce));
    assert!(!arguments(named(&tested.actions, "compile/package")).contains(&enforce));
    let plain = planned("services/app", graph(|_| {})).answered();
    assert!(arguments(named(&plain.actions, "test"))
        .last()
        .unwrap()
        .ends_with("jar@default-jar"));
}

/// An integration test's setup, its tests, its teardown and failsafe's
/// verify run in the test, in the order Maven runs them, where no unit
/// test runs; the build compiles and packages, and runs none of them.
#[test]
fn an_integration_test_runs_between_its_setup_and_its_teardown_in_the_test() {
    let goals = [
        ("org.eclipse.jetty:jetty-maven-plugin", "start"),
        (
            "org.apache.maven.plugins:maven-failsafe-plugin",
            "integration-test",
        ),
        ("org.eclipse.jetty:jetty-maven-plugin", "stop"),
        ("org.apache.maven.plugins:maven-failsafe-plugin", "verify"),
    ];
    let invocation = |(plugin, goal): (&str, &str)| format!("{plugin}:1:{goal}@{goal}");
    let integrated = graph(move |graph| {
        let app = project(graph, "app");
        let template = app["executions"][0].clone();
        without_surefire(app);
        let mut names = Vec::new();
        for (plugin, goal) in goals {
            let mut execution = template.clone();
            let name = invocation((plugin, goal));
            execution["id"] = name.clone().into();
            execution["plugin"] = plugin.into();
            execution["goal"] = goal.into();
            execution["invocation"] = name.clone().into();
            execution["skip"] = false.into();
            app["executions"].as_array_mut().unwrap().push(execution);
            names.push(name);
        }
        app["tasks"].as_array_mut().unwrap().push(serde_json::json!(
            {"name": "verify", "executions": names, "dependsOn": ["com.example.frontseat:app:package"]}
        ));
    });
    let planned = planned("services/app", integrated).answered();
    let expected: Vec<String> = goals.into_iter().map(invocation).collect();
    let test = arguments(named(&planned.actions, "test"));
    assert_eq!(test[test.len() - 4..], expected);
    let package = arguments(named(&planned.actions, "compile/package"));
    assert!(package.last().unwrap().ends_with("jar@default-jar"));
    assert!(!expected.iter().any(|goal| package.contains(&goal.as_str())));
}

/// A graph grouped otherwise than by stage is refused, as .mvn/maven.config
/// could ask; so is one that names a project by no id or a mojo by no
/// invocation, which mojo-io never writes, and which would reach Maven's
/// command line. The control: the graph as mojo-io writes it.
#[test]
fn a_graph_grouped_otherwise_or_naming_what_is_no_id_or_invocation_is_refused() {
    let phase = graph(|graph| graph["granularity"] = "phase".into());
    planned("services/app", phase).refused("unreadable-evaluation");
    let option = graph(|graph| {
        project(graph, "app")["executions"][0]["invocation"] =
            "-Dmaven.repo.local=/elsewhere".into();
    });
    let refused = planned("services/app", option).refused("unreadable-evaluation");
    // A refusal never repeats what it refused.
    assert!(
        !refused.message.contains("/elsewhere"),
        "{}",
        refused.message
    );
    let id = graph(|graph| project(graph, "app")["id"] = "-o:secret".into());
    let refused = planned("services/app", id).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let coordinate = graph(|graph| {
        let resolved = project(graph, "app")["resolved"].as_array_mut().unwrap();
        let dependency = resolved
            .iter_mut()
            .find(|r| r["for"] == "dependency")
            .unwrap();
        dependency["coordinate"] = "secret".into();
    });
    let refused = planned("services/app", coordinate).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let format = graph(|graph| graph["format"] = "secret".into());
    let refused = planned("services/app", format).refused("unreadable-evaluation");
    assert!(!refused.message.contains("secret"), "{}", refused.message);
    let reference = graph(|graph| {
        project(graph, "app")["reactorReferences"] = serde_json::json!(["lib,-X"]);
    });
    planned("services/app", reference).refused("unreadable-evaluation");
    let unknown = graph(|graph| {
        project(graph, "app")["tasks"][0]["executions"] = serde_json::json!(["-Dskip"]);
    });
    planned("services/app", unknown).refused("unreadable-evaluation");
    planned("services/app", graph(|_| {})).answered();
}

/// A bundle is required at the line of its manifest that names it, word
/// for word: a bundle whose name holds another's is not it.
#[test]
fn a_bundle_is_required_where_its_manifest_names_it_word_for_word() {
    let tycho = graph(|graph| {
        project(graph, "app")["packaging"] = "eclipse-plugin".into();
        project(graph, "lib")["packaging"] = "eclipse-plugin".into();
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

/// A project of the reactor that no module names as it is written, as one
/// named through a property, is refused by name where the reactor is
/// planned; the control is the reactor as its modules name it.
#[test]
fn a_module_named_through_a_property_is_refused() {
    let unnamed = graph(|graph| {
        let mut extra = project(graph, "lib").clone();
        extra["path"] = "extra".into();
        extra["id"] = "com.example.frontseat:extra".into();
        graph["projects"].as_array_mut().unwrap().push(extra);
    });
    planned("services", unnamed).refused("module-named-through-a-property-not-served");
    planned("services", graph(|_| {})).answered();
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
    let outside = graph(|graph| {
        project(graph, "app")["buildDirectory"] = "{workspaceRoot}/build/app".into();
    });
    planned("services/app", outside).refused("output-outside-the-project-not-served");
    // The control: the build directory beneath the project is planned.
    planned("services/app", graph(|_| {})).answered();
}

/// A module of a profile Maven did not activate is not in the reactor's
/// graph, and is planned with nothing to do.
#[test]
fn a_module_maven_did_not_put_in_its_reactor_is_planned_with_nothing() {
    let without = graph(|graph| {
        graph["projects"]
            .as_array_mut()
            .unwrap()
            .retain(|p| p["path"] != "app");
    });
    let planned = planned("services/app", without).answered();
    assert!(planned.actions.is_empty() && planned.kept().is_some());
}

/// What is not mojo-io's graph is refused by name.
#[test]
fn what_is_not_mojo_ios_graph_is_refused() {
    planned("services/app", b"{}".to_vec()).refused("unreadable-evaluation");
    let other = graph(|graph| graph["version"] = 2.into());
    planned("services/app", other).refused("unreadable-evaluation");
    // The control: mojo-io's graph is read.
    planned("services/app", graph(|_| {})).answered();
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

#[test]
fn the_final_jar_is_kept_and_a_package_only_project_hands_its_artifact_to_consumers() {
    let app = planned("services/app", graph(|_| {})).answered();
    assert!(named(&app.actions, "compile/package")
        .outputs
        .contains(&Output::required("target/")));

    let lib = planned(
        "services/lib",
        graph(|graph| {
            project(graph, "lib")["tasks"]
                .as_array_mut()
                .unwrap()
                .retain(|t| t["name"] == "package");
            project(graph, "app")["tasks"][0]["dependsOn"] =
                serde_json::json!(["com.example.frontseat:lib:package"]);
        }),
    )
    .answered();
    let packaged = &lib.replaced().unwrap().provides[0].artifacts;
    assert_eq!(packaged.len(), 1);
    let action = named(&lib.actions, &packaged[0].action);
    assert_eq!(
        action.outputs,
        [
            Output::required("target/"),
            Output::required("target/lib-1.0.0.jar")
        ]
    );
    assert!(!action.inputs.contains(&Input::output("compile")));
}

#[test]
fn a_consumer_of_a_verify_stage_receives_what_verification_left() {
    let native = graph(|graph| {
        let producer = project(graph, "lib");
        let mut verify = producer["tasks"]
            .as_array()
            .unwrap()
            .last()
            .unwrap()
            .clone();
        verify["name"] = "verify".into();
        producer["tasks"].as_array_mut().unwrap().push(verify);
        project(graph, "app")["tasks"][0]["dependsOn"] =
            serde_json::json!(["com.example.frontseat:lib:verify"]);
    });
    let producer = planned("services/lib", native).answered();
    let verified = producer
        .replaced()
        .unwrap()
        .provides
        .iter()
        .find(|p| p.coordinate.as_ref().unwrap().name.ends_with(":lib:verify"))
        .unwrap();
    let output = &verified.artifacts[0];
    assert_eq!(output.action, "test");
    assert_eq!(output.output, "target/");
    assert!(named(&producer.actions, &output.action)
        .outputs
        .contains(&Output::required("target/")));
}

#[test]
fn a_compile_consumer_does_not_schedule_verification_another_consumer_needs() {
    let native = graph(|graph| {
        let mut other = project(graph, "app").clone();
        other["id"] = "com.example.frontseat:other".into();
        other["path"] = "other".into();
        other["tasks"][0]["dependsOn"] = serde_json::json!(["com.example.frontseat:lib:verify"]);
        graph["projects"].as_array_mut().unwrap().push(other);
        let lib = project(graph, "lib");
        let mut verify = lib["tasks"][2].clone();
        verify["name"] = "verify".into();
        lib["tasks"].as_array_mut().unwrap().push(verify);
    });
    let lib = planned("services/lib", native.clone()).answered();
    let app = planned("services/app", native.clone()).answered();
    let other = planned("services/other", native).answered();
    for (plan, expected) in [(&app, "compile"), (&other, "test")] {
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

#[test]
fn an_action_replays_what_its_reactor_parent_produced_without_a_task_edge() {
    let native = graph(|g| {
        project(g, "app")["reactorReferences"] =
            serde_json::json!(["com.example.frontseat:lib", "com.example.frontseat:parent"]);
        let lib = project(g, "lib").clone();
        let parent = project(g, "");
        parent["executions"] = lib["executions"].clone();
        parent["tasks"] = serde_json::json!([lib["tasks"][0]]);
    });
    let mut dependency: serde_json::Value = serde_json::from_slice(&native).unwrap();
    project(&mut dependency, "lib")["dependencies"] =
        serde_json::json!([{"id":"com.example.frontseat:parent"}]);
    let as_dependency =
        planned("services/app", serde_json::to_vec(&dependency).unwrap()).answered();
    let app = planned("services/app", native).answered();
    let state = Input::dependency(
        crate::plan::coordinate("com.example.frontseat:parent"),
        "{root}",
    );
    assert!(named(&app.actions, "compile").inputs.contains(&state));
    assert!(!named(&as_dependency.actions, "compile")
        .inputs
        .contains(&state));
    let model_only = planned("services/app", graph(|_| {})).answered();
    assert!(!named(&model_only.actions, "compile")
        .inputs
        .contains(&state));
}

/// The file a project's packaging leaves as its main artifact, where
/// mojo-io says the execution that writes it does, is provided by its
/// path, a required output of the first action whose Maven runs that
/// execution: the build's package, which runs no test. The controls: a project whose artifact is its POM, and one whose
/// artifact mojo-io cannot say, is a directory, or is no path the host
/// takes as an output, provide no file, and the project is planned all
/// the same.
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
    let app = planned("services/app", graph(|_| {})).answered();
    assert_eq!(
        jar(&app, "services/app/target/app-1.0.0.jar"),
        Some(Provision {
            coordinate: Some(Coordinate::file("services/app/target/app-1.0.0.jar")),
            artifacts: vec![OutputRef {
                action: "compile/package".into(),
                output: "target/app-1.0.0.jar".into()
            }],
            ..Default::default()
        })
    );
    // An action that passed leaves it, or whatever reads it would be
    // handed nothing.
    assert!(named(&app.actions, "compile/package")
        .outputs
        .contains(&Output::required("target/app-1.0.0.jar")));
    assert!(!named(&app.actions, "test")
        .outputs
        .iter()
        .any(|o| o.path.ends_with(".jar")));

    // Where mojo-io says the execution writes it, moved,
    // from the package another task needs.
    let needed = graph(|graph| {
        project(graph, "app")["tasks"][0]["dependsOn"] =
            serde_json::json!(["com.example.frontseat:lib:package"]);
        project(graph, "lib")["mainArtifact"]["path"] = "{projectRoot}/dist/lib-1.0.0.jar".into();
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
        .contains(&Output::required("dist/lib-1.0.0.jar")));
    assert!(!named(&lib.actions, "test")
        .outputs
        .iter()
        .any(|o| o.path.ends_with(".jar")));

    // The controls.
    assert_eq!(
        provided_files(&planned("services", graph(|_| {})).answered()),
        0
    );
    for main in [
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-war-plugin:3.4.0:war@default-war", "path": null, "kind": null, "reason": "no plugin-io declaration"}),
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": "{projectRoot}/target/exploded", "kind": "directory", "reason": null}),
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": "{projectRoot}/target/a\\b.jar", "kind": "file", "reason": null}),
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": "{projectRoot}/target/./app.jar", "kind": "file", "reason": null}),
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": "{workspaceRoot}/dist/app.jar", "kind": "file", "reason": null}),
        serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": "{projectRoot}/.frontseat/app.jar", "kind": "file", "reason": null}),
        serde_json::json!(null),
    ] {
        let unsaid = graph(|graph| project(graph, "app")["mainArtifact"] = main.clone());
        let plan = planned("services/app", unsaid).answered();
        assert_eq!(provided_files(&plan), 0, "{main}");
        assert!(named(&plan.actions, "compile/package")
            .outputs
            .iter()
            .all(|o| !o.path.contains("app")));
    }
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
        let plan = planned_in(held, "services/app", graph(|_| {})).answered();
        assert_eq!(provided_files(&plan), 0, "{copy}");
        assert!(!named(&plan.actions, "compile/package")
            .outputs
            .contains(&Output::required("target/app-1.0.0.jar")));
    }
    let plan = planned("services/app", graph(|_| {})).answered();
    assert!(named(&plan.actions, "compile/package")
        .outputs
        .contains(&Output::required("target/app-1.0.0.jar")));
}

/// The main artifact is provided only from an action whose Maven runs the
/// execution that writes it: an execution in no task, or in a task no
/// action runs, provides nothing. The control: where no runner runs, what
/// verifies the project without one leaves it, a required output.
#[test]
fn a_main_artifact_no_action_writes_is_provided_by_nothing() {
    let in_no_task = graph(|graph| {
        project(graph, "app")["mainArtifact"]["execution"] =
            "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@elsewhere".into();
    });
    let plan = planned("services/app", in_no_task).answered();
    assert_eq!(provided_files(&plan), 0);
    assert!(plan
        .actions
        .iter()
        .all(|a| a.outputs.iter().all(|o| !o.path.ends_with(".jar"))));

    let unrun = graph(|graph| {
        let app = project(graph, "app");
        let jar = "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar";
        for task in app["tasks"].as_array_mut().unwrap() {
            if task["name"] == "package" {
                task["name"] = "deploy".into();
            }
        }
        assert!(app["tasks"]
            .as_array()
            .unwrap()
            .iter()
            .any(|t| t["executions"].as_array().unwrap().iter().any(|e| e == jar)));
    });
    let plan = planned("services/app", unrun).answered();
    assert_eq!(provided_files(&plan), 0);

    let untested = graph(|graph| {
        for execution in project(graph, "app")["executions"].as_array_mut().unwrap() {
            if execution["id"].as_str().unwrap().contains("surefire") {
                execution["skip"] = true.into();
            }
        }
    });
    let plan = planned("services/app", untested).answered();
    assert!(plan.actions.iter().all(|a| a.name != "test"));
    assert!(named(&plan.actions, "compile/verify")
        .outputs
        .contains(&Output::required("target/app-1.0.0.jar")));
    assert_eq!(
        plan.replaced()
            .unwrap()
            .provides
            .iter()
            .find(|p| p.coordinate == Some(Coordinate::file("services/app/target/app-1.0.0.jar")))
            .unwrap()
            .artifacts,
        [OutputRef {
            action: "compile/verify".into(),
            output: "target/app-1.0.0.jar".into()
        }]
    );
}

/// The plan of a project in the production profile, the context changed
/// as `change` says.
fn produced(
    files: Files,
    root: &str,
    graph: Vec<u8>,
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
    plugin.plan(&TestHost::new(files), &context, root, &[left(graph)])
}

/// A graph in which `app` deploys to `url`, by the id `github`, and
/// inherits from no POM of the reactor where `alone`.
fn deploying(url: &str, alone: bool) -> Vec<u8> {
    graph(|graph| {
        let app = project(graph, "app");
        app["distributionManagement"] = serde_json::json!({"repository": {"id": "github", "url": url}, "snapshotRepository": null});
        if alone {
            app["poms"] = serde_json::json!(["{projectRoot}/pom.xml"]);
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
/// left, told the release's version, which it refuses a POM of another
/// version at. The control: a development build packages nothing, and a
/// project that names no repository publishes nothing.
#[test]
fn a_release_ships_a_projects_main_artifact_and_its_pom_told_the_releases_version() {
    let planned = produced(repository(), "services/app", graph(|_| {}), |c| c).answered();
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
        "-Dmojoio.release.version={frontseat.version}",
        "-Dmojoio.release.artifact=/slot/build/action/root/services/app/.frontseat-maven/release/app.jar",
        "-Dmojoio.release.pom=/slot/build/action/root/services/app/.frontseat-maven/release/app.pom",
    ] {
        assert!(words.contains(&word), "{word} not in {words:?}");
    }
    assert!(
        !words.iter().any(|w| w.starts_with("-Drevision")),
        "{words:?}"
    );
    assert!(!words.iter().any(|w| w.contains("unserved")), "{words:?}");
    assert!(package.inputs.contains(&Input::output("compile")));
    assert!(!planned
        .actions
        .iter()
        .any(|a| a.name.starts_with("publish")));

    let development = planned_in(repository(), "services/app", graph(|_| {})).answered();
    assert!(!development.actions.iter().any(|a| a.name == "package"));
    let parent = produced(repository(), "services", graph(|_| {}), |c| c).answered();
    assert!(!parent.actions.iter().any(|a| a.name == "package"));
}

/// A project whose distributionManagement names a repository is
/// published as `mvn deploy` publishes it: Maven's deploy plugin run on
/// what the release shipped, at its version, to that repository, with
/// settings that read the user and password from the variables the
/// options name, and a prerelease skipped. Where it inherits from a POM
/// project of its reactor, which nothing publishes, a release is refused
/// by mojo-io (`mojoio.release.unserved`). The controls: a project that
/// inherits from none is refused nothing, and the options name other
/// variables.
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
    assert!(!arguments(named(&planned.actions, "package"))
        .iter()
        .any(|w| w.contains("unserved")));

    let inheriting = produced(
        repository(),
        "services/app",
        deploying(PACKAGES, false),
        |c| c,
    )
    .answered();
    assert!(arguments(named(&inheriting.actions, "package"))
        .contains(&"-Dmojoio.release.unserved=com.example.frontseat:parent"));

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
/// distributionManagement calls `central` hands its credentials to no
/// mirror. The control: where the variable is not set, the profile is
/// off and Central is Central; that, and the mirror asked where it is
/// set, are held against Maven 3.9.16 by hand alone.
#[test]
fn a_publish_fetches_mavens_plugins_through_the_mirror_a_variable_names() {
    let central = graph(|graph| {
        let app = project(graph, "app");
        app["distributionManagement"] = serde_json::json!({"repository": {"id": "central", "url": PACKAGES}, "snapshotRepository": null});
        app["poms"] = serde_json::json!(["{projectRoot}/pom.xml"]);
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
        let package = named(&planned.actions, "package");
        assert!(
            arguments(package).contains(&"-Dmojoio.release.unserved=com.example.frontseat:app"),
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
/// release of another version is refused by mojo-io's own check
/// (`mojoio.release.version`), as one written plainly is
/// (a_release_ships_a_projects_main_artifact_and_its_pom_told_the_releases_version).
#[test]
fn a_pom_versioned_by_revision_is_told_nothing_of_it() {
    let files = repository().with(
        "services/app/pom.xml",
        "<project>\n  <groupId>com.example.frontseat</groupId>\n  <artifactId>app</artifactId>\n  <version>${revision}</version>\n  <properties><revision>0.1.0</revision></properties>\n</project>\n",
    );
    let planned = produced(files, "services/app", graph(|_| {}), |c| c).answered();
    for action in &planned.actions {
        assert!(
            !arguments(action)
                .iter()
                .any(|w| w.starts_with("-Drevision")),
            "{}",
            action.name
        );
    }
    for name in ["compile", "compile/package", "test"] {
        assert!(!named(&planned.actions, name).versioned, "{name}");
    }
    let package = named(&planned.actions, "package");
    assert!(package.versioned);
    assert!(arguments(package).contains(&"-Dmojoio.release.version={frontseat.version}"));
}

/// A POM project its POM says is deployed is packaged by its POM alone,
/// by its validate phase, and is not served: a release of it is refused
/// by mojo-io. The control: one deployed nowhere has no package.
#[test]
fn a_deployed_pom_project_is_refused_in_a_release() {
    let parent = |deployed: bool| {
        graph(|graph| {
            if deployed {
                project(graph, "")["distributionManagement"] = serde_json::json!({"repository": {"id": "github", "url": PACKAGES}, "snapshotRepository": null});
            }
        })
    };
    let planned = produced(repository(), "services", parent(true), |c| c).answered();
    let package = named(&planned.actions, "package");
    assert!(package.versioned && package.is_package());
    let said = arguments(package);
    assert!(said.contains(&"-Dmojoio.release.unserved=com.example.frontseat:parent"));
    assert!(said.contains(&"validate"));
    let left: Vec<&str> = package.outputs.iter().map(|o| o.path.as_str()).collect();
    assert_eq!(left, [".frontseat-maven/release/parent.pom"]);
    assert!(!planned
        .actions
        .iter()
        .any(|a| a.name.starts_with("publish")));

    let control = produced(repository(), "services", parent(false), |c| c).answered();
    assert!(!control.actions.iter().any(|a| a.name == "package"));
}

/// A project its POM says is deployed, of no main artifact mojo-io can
/// say (one of a classifier), is packaged by its POM alone and is not
/// served: a release of it is refused by mojo-io, and nothing publishes
/// it. The control: one deployed nowhere has no package.
#[test]
fn a_deployed_project_of_no_main_artifact_is_refused_in_a_release() {
    let classified = |deployed: bool| {
        graph(|graph| {
            let app = project(graph, "app");
            app["mainArtifact"] = serde_json::json!({"execution": "org.apache.maven.plugins:maven-jar-plugin:3.4.1:jar@default-jar", "path": null, "kind": null, "reason": "classified"});
            if deployed {
                app["distributionManagement"] = serde_json::json!({"repository": {"id": "github", "url": PACKAGES}, "snapshotRepository": null});
            }
            app["poms"] = serde_json::json!(["{projectRoot}/pom.xml"]);
        })
    };
    let planned = produced(repository(), "services/app", classified(true), |c| c).answered();
    let package = named(&planned.actions, "package");
    assert!(package.versioned && package.is_package());
    assert!(arguments(package).contains(&"-Dmojoio.release.unserved=com.example.frontseat:app"));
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
