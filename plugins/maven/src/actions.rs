//! The actions of a Maven project and the commands they run, each with
//! the JDK and the Maven the repository pins. Maven is run with mojo-io
//! (github.com/frontseat-dev/frontseat-maven), a core extension loaded
//! from a release of its own (`-Dmaven.ext.class.path`): it describes a
//! reactor as Maven's effective model says it, reading no plugin of the
//! reactor (`-b mojoio-describe`), resolves what the build reads, and runs one
//! project's executions against what its upstream projects' actions left
//! (`mojoio.only`), from a phase (`mojoio.from`), leaving goals out
//! (`mojoio.omit`). Every action but the fetch runs
//! with the whole repository and
//! offline (`-o`): the repository the fetch left is Maven's local
//! repository, which an offline build reads and does not write, and
//! where Tycho finds the p2 repositories it cached (`.cache/tycho`).
use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, placeholders, repository::join};

/// The JDK every action runs Maven on, as the repository pins it in mise.
pub(crate) const JAVA: &str = "java";
/// Maven, as the repository pins it in mise.
pub(crate) const MAVEN: &str = "maven";

/// mojo-io's release the plugin runs Maven with: its archive of jars, by
/// its URL and its sha256, kept by the grid's asset service for every
/// repository.
pub(crate) const MOJO_IO_VERSION: &str = "0.8.0";
pub(crate) const MOJO_IO_URL: &str =
    "https://github.com/frontseat-dev/frontseat-maven/releases/download/v0.8.0/mojo-io-0.8.0.tar.gz";
pub(crate) const MOJO_IO_SHA256: &str =
    "2d7d8899a423154034ee1d74a9c3ae34d125c790b7031f85f08fbe6737d55551";
const FETCH_PROGRAM: &str = "Fetch.java";

/// Where the archive is unpacked, in an action's home.
const MOJO_IO_HOME: &str = "mojo-io";
/// The jars of the archive, which Maven loads as its core extension.
const MOJO_IO_JARS: [&str; 2] = ["mojo-io-maven-extension.jar", "mojo-io-spec.jar"];
/// Where an action's home is beneath its root (`~/`).
const HOME: &str = ".frontseat/home";

/// The shared fetch of mojo-io's archive.
pub(crate) fn fetch_mojo_io_name() -> String {
    format!("fetch/mojo-io@{MOJO_IO_VERSION}")
}

/// The fetch of what a reactor's build reads, by Maven, online.
pub(crate) const FETCH: &str = "fetch/maven";
/// The evaluation of a reactor.
pub(crate) const EVALUATE: &str = "evaluate";

/// Where the plugin keeps what its actions leave beneath a project.
const KEPT: &str = ".frontseat-maven";

/// The local repository the fetch leaves: every artifact the reactor's
/// build reads, as Maven lays them out.
pub(crate) fn repository() -> String {
    format!("{KEPT}/repository/")
}

/// The file the evaluation leaves for each project it covers, in the
/// project's own directory: mojo-io's model of the reactor.
pub(crate) const MODEL: &str = ".frontseat-maven.model.json";

/// The shared fetch of mojo-io's archive, by its sha256, through the
/// grid's asset service, unpacked into the action's home.
pub(crate) fn fetch_mojo_io() -> Action {
    Action::shared_fetch(fetch_mojo_io_name(), [format!("~/{MOJO_IO_HOME}/")])
        .file(File {
            path: format!("~/{MOJO_IO_HOME}/{FETCH_PROGRAM}"),
            content: include_bytes!("Fetch.java").to_vec(),
            ..Default::default()
        })
        .download(Download {
            url: MOJO_IO_URL.into(),
            sha256: MOJO_IO_SHA256.into(),
            into: format!("~/{MOJO_IO_HOME}/"),
            ..Default::default()
        })
}

/// Maven, as every action runs it: in batch, printing no transfer, all it
/// says written to standard error (Maven's own logger, told its file),
/// which is what is shown where an action fails.
fn mvn(arguments: impl IntoIterator<Item = String>) -> Command {
    Command::new(
        [
            "mvn".to_string(),
            "-B".into(),
            "-ntp".into(),
            "-Dorg.slf4j.simpleLogger.logFile=System.err".into(),
        ]
        .into_iter()
        .chain(arguments),
    )
}

/// Where the JVM keeps its temporary files: the action's home, beneath
/// its root, since a JDK takes them to /tmp, which an action may not
/// write, whatever its environment says (TMPDIR). Tycho's p2 starts an
/// OSGi framework whose storage is made there.
fn temporaries(home: &str) -> String {
    format!("-Djava.io.tmpdir={home}")
}

/// Supply the directory when the JVM starts, including JVMs a test forks.
fn offline_maven(arguments: Vec<String>, top: &str) -> Command {
    let home = join(top, HOME);
    let mut command = mvn(arguments);
    if home.starts_with('/') {
        return command.env("JAVA_TOOL_OPTIONS", format!("-Djava.io.tmpdir=\"{home}\""));
    }
    // A forked JVM can start in a different directory. Resolve the
    // action home here, before Maven or its plugins change directories.
    command.arguments.splice(
        0..0,
        [
            "sh".into(),
            "-ec".into(),
            r#"home=$(cd "$1" && pwd -P)
shift
export JAVA_TOOL_OPTIONS="-Djava.io.tmpdir=\"$home\""
exec "$@" "-Djava.io.tmpdir=$home""#
                .into(),
            "maven".into(),
            home,
        ],
    );
    command
}

/// mojo-io's jars, as Maven is told where its extensions are, beneath
/// `home`.
fn extensions(home: &str) -> String {
    let jars: Vec<String> = MOJO_IO_JARS
        .iter()
        .map(|jar| format!("{home}/{MOJO_IO_HOME}/{jar}"))
        .collect();
    format!("-Dmaven.ext.class.path={}", jars.join(":"))
}

/// What every Maven a reactor is built by is told of Tycho's, and nothing
/// else reads: p2 downloads from the repository the build names, never a
/// mirror p2 picks, so the fetch is what its POMs say; and a bundle's
/// qualifier is one word, never the time it was built, so what a build
/// makes is the same each time (`forceContextQualifier`).
const TYCHO: [&str; 2] = [
    "-Declipse.p2.mirrors=false",
    "-DforceContextQualifier=qualifier",
];

/// A project's POM and the files beside it that Tycho reads while it
/// loads the project, before any mojo runs: a bundle's build.properties
/// and Eclipse's classpath, a feature, a category, a target definition
/// and a product.
pub(crate) const LOADED: [&str; 1] =
    ["{pom.xml,build.properties,.classpath,feature.xml,category.xml,*.target,*.product}"];

/// A bundle's manifest, at the top or in the Maven layout, which Tycho
/// reads as it loads a bundle (`reactor::bundle`), and Maven never reads.
const MANIFESTS: [&str; 2] = [
    "META-INF/MANIFEST.MF",
    "src/main/resources/META-INF/MANIFEST.MF",
];

/// What Maven is asked when mojo-io describes a reactor: its builder, which
/// writes the model and builds nothing, and a phase, never a goal, whose
/// plugin Maven would read.
const DESCRIBE: [&str; 3] = ["-b", "mojoio-describe", "validate"];

/// The fetch of what a reactor's build reads: Maven run online over the
/// reactor's POMs alone, which resolves every artifact the build reads
/// into the local repository it leaves, and refuses by name a version no
/// fetch can hold (mojo-io's `mojoio.resolve`). It runs in the reactor
/// root's directory, where its worker puts it, so each place is said
/// relative to it. It is given each project's POM and what Tycho reads
/// beside it, a bundle's manifest where a project is one, and the POMs
/// beneath the root its projects' parents are read from that are none of
/// its projects'. Each project is its directory beneath the root, and
/// whether it is a bundle.
pub(crate) fn fetch(root: &str, projects: &[(String, String)], parents: &[String]) -> Action {
    let up = "../".repeat(if root.is_empty() {
        0
    } else {
        root.split('/').count()
    });
    let command = mvn([
        "-f".into(),
        "pom.xml".into(),
        format!("-Dmaven.repo.local={}", repository().trim_end_matches('/')),
        extensions(&format!("{up}{HOME}")),
        temporaries(&format!("{up}{HOME}")),
        "-Dmojoio.resolve=build".into(),
        format!("-Dmojoio.describe={KEPT}/fetched.json"),
    ]
    .into_iter()
    .chain(TYCHO.iter().map(|flag| (*flag).to_string()))
    .chain(DESCRIBE.iter().map(|word| (*word).to_string())));
    let mut command = command;
    command.arguments.splice(
        0..0,
        [
            JAVA.into(),
            format!("{up}{HOME}/{MOJO_IO_HOME}/{FETCH_PROGRAM}"),
            format!("{up}{HOME}"),
        ],
    );
    // Each project's POM, and what Tycho reads beside it while it loads.
    let read = projects.iter().flat_map(|(directory, packaging)| {
        let bundle = matches!(packaging.as_str(), "eclipse-plugin" | "eclipse-test-plugin")
            || packaging.contains("${");
        let manifests: &[&str] = if bundle { &MANIFESTS } else { &[] };
        LOADED
            .iter()
            .chain(manifests)
            .map(move |file| Input::source(join(directory, file)))
    });
    Action::new(FETCH, command)
        .tool(JAVA)
        .tool(MAVEN)
        .inputs(read)
        // The parents of its projects that are none of them.
        .inputs(parents.iter().map(|pom| Input::source(pom.as_str())))
        .inputs([
            Input::source(".mvn/**"),
            Input::output(fetch_mojo_io_name()),
        ])
        .output(Output::required(repository()))
        .fetch()
}

/// Plain workers choose their own execution directory on every run.
pub(crate) fn top(repo: &Repository, root: &str) -> Result<String, Error> {
    if repo.root().is_empty() {
        let up = frontseat_plugin::repository::up_from(root)?;
        Ok(up.trim_end_matches('/').to_owned())
    } else {
        Ok(repo.root().to_owned())
    }
}

/// Maven starts in the module, but mojo-io resolves its file options
/// from the reactor selected by -f.
pub(crate) fn mojo_path(top: &str, reactor: &str, path: &str) -> String {
    if top.starts_with('/') {
        join(top, path)
    } else {
        frontseat_plugin::repository::beneath(reactor, path)
            .unwrap_or(path)
            .to_owned()
    }
}

/// Paths from the current module to the reactor.
pub(crate) struct At<'a> {
    pub(crate) top: &'a str,
    pub(crate) reactor: &'a str,
}

impl At<'_> {
    /// Where something beneath the reactor's root is, beneath the root.
    fn root(&self, kept: &str) -> String {
        join(self.top, &join(self.reactor, kept.trim_end_matches('/')))
    }

    /// Maven offline over the reactor, its local repository what the
    /// fetch left.
    fn offline(&self) -> Vec<String> {
        let mut arguments = vec![
            "-o".into(),
            "-f".into(),
            self.root("pom.xml"),
            format!("-Dmaven.repo.local={}", self.root(&repository())),
            extensions(&join(self.top, HOME)),
        ];
        if self.top.starts_with('/') {
            arguments.push(temporaries(&join(self.top, HOME)));
        }
        arguments.extend(TYCHO.iter().map(|flag| (*flag).to_string()));
        arguments
    }
}

/// The evaluation of a reactor: mojo-io's model of it, every project as
/// Maven's effective model says it, with the dependencies each resolves,
/// written to the root's file and to each module's (`covers`), offline,
/// from what the fetch left.
pub(crate) fn evaluate(top: &str, root: &str, modules: &[String]) -> Action {
    let at = At { top, reactor: root };
    let mut files = vec![mojo_path(top, root, &join(root, MODEL))];
    files.extend(
        modules
            .iter()
            .map(|module| mojo_path(top, root, &join(module, MODEL))),
    );
    let mut arguments = at.offline();
    arguments.extend([
        "-Dmojoio.resolve=dependencies".into(),
        format!("-Dmojoio.describe={}", files.join(",")),
    ]);
    arguments.extend(DESCRIBE.iter().map(|word| (*word).to_string()));
    let mut action = Action::new(EVALUATE, offline_maven(arguments, top))
        .tool(JAVA)
        .tool(MAVEN)
        .evaluate(ResultSource::file(MODEL))
        .inputs([
            Input::whole_repository(),
            Input::output(FETCH),
            Input::output(fetch_mojo_io_name()),
        ]);
    for module in modules {
        let relative = frontseat_plugin::repository::beneath(root, module).unwrap_or(module);
        let output = join(relative, MODEL);
        action = action.covers(module, output);
    }
    action
}

/// A task of a project, as mojo-io runs one: Maven over the project and
/// the projects it needs (`-pl … -am`), running the selected projects'
/// mojos (`mojoio.only`) and replaying the others' state from their outputs.
pub(crate) struct Task<'a> {
    pub(crate) top: &'a str,
    pub(crate) reactor: &'a str,
    /// The project as Maven names it: `groupId:artifactId`.
    pub(crate) id: &'a str,
    /// Projects whose goals run, including any units Tycho assembles.
    pub(crate) only: &'a str,
    /// Every project of the reactor it needs, however far (mojo-io's
    /// `upstream`): what Tycho adds while it loads and what a plugin's
    /// configuration names among them, which Maven's `-am` does not know.
    pub(crate) upstream: Vec<String>,
    pub(crate) dependencies: Vec<Coordinate>,
    /// Artifacts of the reactor Maven is handed by path, where its reactor
    /// has none (`mojoio.artifacts`): a plugin the reactor builds and uses,
    /// and what that plugin needs at run time, each
    /// `groupId:artifactId:version:extension=path`.
    pub(crate) handed: Vec<String>,
    /// Whether the reactor's root is this project, which reads what the
    /// fetch left as its own output.
    pub(crate) own_fetch: bool,
}

/// What one Maven of a task runs of the project: what its lifecycle binds
/// up to `phase`, from `from` on where it says (what is bound before is
/// replayed from what an earlier action left), the goals `omit` names
/// (`groupId:artifactId:goal`) left out, and where the action expects the
/// project's main artifact, which mojo-io says by name where Maven made
/// it elsewhere (`mojoio.artifact.expect`).
#[derive(Clone, Default)]
pub(crate) struct Run {
    pub(crate) phase: &'static str,
    pub(crate) from: Option<&'static str>,
    pub(crate) omit: Vec<String>,
    pub(crate) expect: Option<String>,
}

impl Task<'_> {
    /// Its action, with Maven told `properties` besides.
    fn told(&self, name: &str, run: &Run, properties: &[&str]) -> Action {
        let at = At {
            top: self.top,
            reactor: self.reactor,
        };
        let mut arguments = at.offline();
        let selected: Vec<&str> = std::iter::once(self.id)
            .chain(self.upstream.iter().map(String::as_str))
            .collect();
        arguments.extend([
            "-pl".into(),
            selected.join(","),
            "-am".into(),
            format!("-Dmojoio.only={}", self.only),
        ]);
        if let Some(from) = run.from {
            arguments.push(format!("-Dmojoio.from={from}"));
        }
        if !run.omit.is_empty() {
            arguments.push(format!("-Dmojoio.omit={}", run.omit.join(",")));
        }
        if !self.handed.is_empty() {
            arguments.push(format!("-Dmojoio.artifacts={}", self.handed.join(",")));
        }
        if let Some(expect) = &run.expect {
            arguments.push(format!("-Dmojoio.artifact.expect={expect}"));
        }
        arguments.extend(properties.iter().map(|p| (*p).to_string()));
        arguments.push(run.phase.into());
        let mut action = Action::new(name, offline_maven(arguments, self.top))
            .tool(JAVA)
            .tool(MAVEN)
            .inputs([
                Input::whole_repository(),
                Input::output(fetch_mojo_io_name()),
            ])
            .inputs(
                self.dependencies
                    .iter()
                    .cloned()
                    .map(|c| Input::dependency(c, "{root}")),
            );
        if self.own_fetch {
            action = action.inputs([Input::output(FETCH)]);
        } else {
            action = action.inputs([Input::dependency(
                crate::plan::reactor_coordinate(&join(self.reactor, "pom.xml")),
                "{root}",
            )]);
        }
        action
    }
}

/// A project's compile: what its lifecycle binds before its tests, which
/// leaves its build directory.
pub(crate) fn compile(task: &Task, run: &Run, build: &str) -> Action {
    task.told(kinds::COMPILE, run, &[])
        .output(Output::required(format!(
            "{}/",
            build.trim_end_matches('/')
        )))
}

/// What a project's package leaves, run over what its compile left,
/// for the projects of the reactor that need it: a bundle's jar and the
/// p2 metadata Tycho resolves a bundle of the reactor by. It is a piece of
/// the compile: what others compile against.
pub(crate) const PACKAGED: &str = "compile/package";

/// A project's package, run over what its compile left, which leaves its
/// build directory with what it packaged.
pub(crate) fn package(task: &Task, run: &Run, build: &str) -> Action {
    task.told(PACKAGED, run, &[])
        .inputs(run.from.map(|_| Input::output(kinds::COMPILE)))
        .output(Output::required(format!(
            "{}/",
            build.trim_end_matches('/')
        )))
}

pub(crate) const TEST_REPORT: &str = ".frontseat-maven-tests.json";

/// Maven runs the whole verification lifecycle. The extension summarizes
/// the XML each test mojo wrote in its configured report directory.
pub(crate) fn test(task: &Task, run: &Run, root: &str) -> Action {
    let report = mojo_path(task.top, task.reactor, &join(root, TEST_REPORT));
    task.told(
        kinds::TEST,
        run,
        &[&format!("-Dmojoio.testReport={report}")],
    )
    .inputs(run.from.map(|_| Input::output(kinds::COMPILE)))
    .test_report(ResultSource::file(TEST_REPORT))
}

/// What `mvn verify` runs after a project's compile, with the goals that
/// run tests left out: its tests compiled, its package and its checks. It
/// is no test, and says none passed. It leaves its build directory, where
/// it makes one.
pub(crate) const VERIFIED: &str = "compile/verify";

/// What `mvn verify` runs of a project after what `over` left (its compile
/// or its package), the goals that run tests left out.
pub(crate) fn verify(task: &Task, run: &Run, build: &str, over: &str) -> Action {
    task.told(VERIFIED, run, &[])
        .inputs(run.from.map(|_| Input::output(over)))
        .output(Output::optional(format!(
            "{}/",
            build.trim_end_matches('/')
        )))
}

/// Where a project's package leaves what a release ships of it, beneath
/// the project: its main artifact and its POM, by the project's
/// artifactId, the same at every version.
pub(crate) const RELEASED: &str = ".frontseat-maven/release";

/// What a project's release is: its main artifact's file name, where
/// mojo-io says its main artifact, and its POM's, as its package leaves
/// them (`RELEASED`), and the projects of the reactor that are not
/// released with it, which a release refuses.
pub(crate) struct Release {
    pub(crate) artifact: Option<String>,
    pub(crate) pom: String,
    pub(crate) unserved: Vec<String>,
    /// The Maven property prefix for a standalone versionless release.
    pub(crate) mapping: Option<&'static str>,
}

/// A project's package: what a release ships of the project, its main
/// artifact and its POM, as its package task leaves them over what its
/// compile left, with the goals that run tests left out, copied and
/// written by mojo-io to names of their own (`mojoio.release.artifact`,
/// `mojoio.release.pom`). It is versioned: mojo-io refuses by name a
/// project whose version is not the release's, and a release of a
/// project that is not served (`mojoio.release.unserved`), before
/// anything runs. A project mojo-io says no main artifact of ships its
/// POM alone, and is not served: a release of it is refused. Every build
/// but a release's is given "0.0.0-dev", for which mojo-io refuses
/// nothing.
pub(crate) fn released(task: &Task, run: &Run, root: &str, release: &Release) -> Action {
    let at = |file: &str| mojo_path(task.top, task.reactor, &join(root, &join(RELEASED, file)));
    let mut properties = vec![format!(
        "-Dmojoio.release.version={}",
        placeholders::VERSION
    )];
    if let Some(artifact) = &release.artifact {
        properties.push(format!("-Dmojoio.release.artifact={}", at(artifact)));
    }
    properties.push(format!("-Dmojoio.release.pom={}", at(&release.pom)));
    if !release.unserved.is_empty() {
        properties.push(format!(
            "-Dmojoio.release.unserved={}",
            release.unserved.join(",")
        ));
    }
    let properties: Vec<&str> = properties.iter().map(String::as_str).collect();
    let mut action = task.told(kinds::PACKAGE, run, &properties);
    if let Some(prefix) = release.mapping {
        map_versions(
            &mut action,
            &format!("{prefix}{}", placeholders::VERSION),
            "",
        );
    }
    action = action.inputs(run.from.map(|_| Input::output(kinds::COMPILE)));
    if let Some(artifact) = &release.artifact {
        action = action.output(Output::required(join(RELEASED, artifact)));
    }
    action
        .output(Output::required(join(RELEASED, &release.pom)))
        .package()
        .versioned()
}

/// Only a release supplies a mapping. The values are arguments, never
/// shell source. A versionless dependency without a planned version must
/// not silently become a development dependency of a released POM.
pub(crate) fn map_versions(action: &mut Action, property: &str, refusal: &str) {
    let command = action.command.as_mut().expect("a Maven task runs Maven");
    command.arguments.splice(0..0, [
        "sh".into(), "-ec".into(),
        r#"version=$1
property=$2
refusal=$3
shift 3
if [ "$version" != 0.0.0-dev ]; then
    if [ -n "$refusal" ]; then echo "$refusal" >&2; exit 1; fi
    case "$property," in
        *=0.0.0-dev,*) echo "Maven release needs a planned version for every versionless dependency: $property" >&2; exit 1 ;;
    esac
    set -- "$@" "$property"
fi
exec "$@""#.into(),
        "maven-release".into(), placeholders::VERSION.into(), property.into(), refusal.into(),
    ]);
    action.versioned = true;
}

/// The deploy plugin a publish runs, by its version, so that what
/// publishes is the same each time: Maven's own, which `mvn deploy`
/// runs.
const DEPLOY_FILE: &str = "org.apache.maven.plugins:maven-deploy-plugin:3.1.4:deploy-file";

/// Where a project is published to and how: its coordinate as Maven
/// names it, its packaging, what its package leaves (`Release`), the
/// address of the repository its distributionManagement names, and the
/// variables of where the release runs that hold the repository's user
/// and password and a mirror of Maven Central.
pub(crate) struct Deploy<'a> {
    pub(crate) group: &'a str,
    pub(crate) artifact: &'a str,
    pub(crate) packaging: &'a str,
    pub(crate) release: &'a Release,
    /// The main artifact's file, as its package leaves it.
    pub(crate) file: &'a str,
    pub(crate) url: &'a str,
    pub(crate) username: &'a str,
    pub(crate) password: &'a str,
    /// The variable that holds a mirror of Maven Central, where it is set.
    pub(crate) mirror: &'a str,
}

/// The id a publish's settings know the repository it deploys to by,
/// whatever its distributionManagement calls it: `deploy-file` is told
/// the repository's address itself, and a repository called `central`
/// would hand its user and password to the mirror that takes Central's
/// place, in the clear.
const SERVER: &str = "frontseat-deploy";

/// What a publish is given beside the artifacts: Maven's settings, whose
/// one server, the repository's, reads its user and password from the
/// environment when Maven runs (`${env.…}`), so that no credential is
/// written anywhere. Where the mirror's variable is set, a profile it
/// turns on puts the mirror in Central's place (a mirror cannot be turned
/// on by a variable, a profile can), and Maven's blocker of repositories
/// over plain http (`maven-default-http-blocker`, in Maven's own
/// settings) spares Central alone, which only that profile makes one: a
/// tenant's mirror inside its cluster is served over http.
const SETTINGS: &str = "settings.xml";

/// The publish of a project, as `mvn deploy` deploys it: Maven's deploy
/// plugin run on the main artifact and the POM the release shipped, in
/// the directory of its Component's artifacts, at the release's version,
/// to the repository its distributionManagement names. A prerelease is
/// published nowhere: the deploy skips it (`maven.deploy.file.skip`).
/// Its local repository is in the directory of its own files, which
/// goes once it has run.
pub(crate) fn publish(deploy: &Deploy) -> Action {
    let settings = format!(
        "<settings xmlns=\"http://maven.apache.org/SETTINGS/1.0.0\">\n  <servers>\n    <server>\n      <id>{repository}</id>\n      <username>${{env.{username}}}</username>\n      <password>${{env.{password}}}</password>\n    </server>\n  </servers>\n  <mirrors>\n    <mirror>\n      <id>maven-default-http-blocker</id>\n      <mirrorOf>external:http:*,!central</mirrorOf>\n      <url>http://0.0.0.0/</url>\n      <blocked>true</blocked>\n    </mirror>\n  </mirrors>\n  <profiles>\n    <profile>\n      <id>central-mirror</id>\n      <activation><property><name>env.{mirror}</name></property></activation>\n      <repositories><repository><id>central</id><url>${{env.{mirror}}}</url></repository></repositories>\n      <pluginRepositories><pluginRepository><id>central</id><url>${{env.{mirror}}}</url></pluginRepository></pluginRepositories>\n    </profile>\n  </profiles>\n</settings>\n",
        repository = SERVER,
        username = deploy.username,
        password = deploy.password,
        mirror = deploy.mirror,
    );
    let artifact = deploy.file;
    let extension = artifact.rsplit_once('.').map_or("jar", |(_, e)| e);
    let command = mvn([
        "-s".into(),
        format!("{}/{SETTINGS}", placeholders::FILES),
        format!("-Dmaven.repo.local={}/repository", placeholders::FILES),
        DEPLOY_FILE.into(),
        format!("-Dfile={artifact}"),
        format!("-DpomFile={}", deploy.release.pom),
        format!("-DgroupId={}", deploy.group),
        format!("-DartifactId={}", deploy.artifact),
        format!("-Dversion={}", placeholders::VERSION),
        format!("-Dpackaging={}", deploy.packaging),
        format!("-Dextension={extension}"),
        format!("-DrepositoryId={SERVER}"),
        format!("-Durl={}", deploy.url),
        format!("-Dmaven.deploy.file.skip={}", placeholders::PRERELEASE),
    ]);
    Action::new(format!("{}/maven", kinds::PUBLISH), command)
        .tool(JAVA)
        .tool(MAVEN)
        .file(File {
            path: SETTINGS.into(),
            content: settings.into_bytes(),
            ..Default::default()
        })
        .publishes([deploy.username, deploy.password, deploy.mirror])
}
