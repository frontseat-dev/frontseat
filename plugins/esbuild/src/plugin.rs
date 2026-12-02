use frontseat_plugin::javascript::{self, Build, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{self, join};

/// The plugin: a package bundled as its build runs esbuild.
pub(crate) const ESBUILD: Runner = Runner {
    name: "esbuild",
    tool: "esbuild",
    kind: "esbuild-package",
    uses: &["esbuild"],
    actions,
    plan: None,
};

const HELP: &str = "Give each esbuild command of the build script --outdir or --outfile, writing into a directory beneath the package.";

/// What the build leaves beneath the package, as each esbuild command
/// of it says by its options, wherever they are: each directory an
/// `--outdir` names; each file an `--outfile` names and what esbuild
/// writes beside it (its source map, its CSS and the CSS's map, its
/// legal comments), those where they are written; and each file a
/// `--metafile` names where no directory of these holds it. A place out
/// of the package or in its installation, where nothing left is kept, is
/// refused by name; so is the package's own directory as `--outdir`,
/// where esbuild writes beside the sources by names its entry points and
/// options give, a file beside which esbuild writes the assets a loader
/// copies, by names it hashes: neither can be listed from the build; and
/// a build that names neither, whose esbuild writes to standard output,
/// which nothing keeps.
fn written(root: &str, manifest: &str, build: &Build) -> Result<Vec<Output>, Error> {
    let place = |relative: &str| {
        javascript::within(root, relative)
            .ok_or_else(|| javascript::written_outside("esbuild", manifest))
    };
    let paths = |name: &str| build.paths(("esbuild", &[name], false), (manifest, "esbuild"));
    let outdirs = paths("--outdir")?;
    let outfiles = paths("--outfile")?;
    if outdirs.is_empty() && outfiles.is_empty() {
        return Err(javascript::not_served(
            "output",
            manifest,
            "esbuild writes to standard output where it is given no --outdir or --outfile, and nothing keeps that",
            HELP,
        ));
    }
    let mut outputs: Vec<Output> = Vec::new();
    for directory in outdirs {
        let at_package = repository::resolve(root, directory)
            .is_some_and(|resolved| resolved.trim_end_matches('/') == root.trim_end_matches('/'));
        if at_package {
            return Err(javascript::not_served(
                "output-at-package",
                manifest,
                "esbuild writes into the package's own directory, beside its sources, by names its entry points and options give: what it writes cannot be listed from its build",
                HELP,
            ));
        }
        outputs.push(Output::required(format!("{}/", place(directory)?)));
    }
    let copies = build.words().iter().any(|word| {
        word.starts_with("--loader:") && (word.ends_with("=file") || word.ends_with("=copy"))
    });
    if copies && !outfiles.is_empty() {
        return Err(javascript::not_served(
            "output-assets",
            manifest,
            "esbuild writes what a file or copy loader loads beside its --outfile, by names it hashes, which cannot be listed from its build",
            HELP,
        ));
    }
    for file in outfiles {
        let file = place(file)?;
        let (directory, name) = file
            .rsplit_once('/')
            .map_or(("", file.as_str()), |(directory, name)| (directory, name));
        let stem = name.rsplit_once('.').map_or(name, |(stem, _)| stem);
        let at = |name: String| {
            if directory.is_empty() {
                name
            } else {
                format!("{directory}/{name}")
            }
        };
        outputs.push(Output::required(file.clone()));
        for beside in [
            format!("{name}.map"),
            format!("{name}.LEGAL.txt"),
            format!("{stem}.css"),
            format!("{stem}.css.map"),
        ] {
            let beside = at(beside);
            if beside != file {
                outputs.push(Output::optional(beside));
            }
        }
    }
    for metafile in paths("--metafile")? {
        outputs.push(Output::required(place(metafile)?));
    }
    // What is beneath a directory of them is kept by it, and what is said
    // twice once, required where either says so.
    javascript::moved(root, (manifest, "esbuild"), &[], outputs)
}

/// A package that depends on esbuild itself and whose build runs esbuild
/// is a project, whose compile runs that build as npm runs it. What
/// esbuild reads (the entry points, what they import, `tsconfig.json`,
/// what is installed) only esbuild knows, so the compile is given the
/// whole repository and the installation, and kept by what it was seen
/// to read. What it leaves is where the build's `--outdir`, `--outfile`
/// and `--metafile` say esbuild writes (`written`). A build that watches
/// or serves is refused by name, since it never ends.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    if !package.depends_on("esbuild") {
        return Ok(Vec::new());
    }
    let manifest = join(root, "package.json");
    let Some(build) = Build::of(repo, root, package)?.filter(|build| build.runs("esbuild")) else {
        return Ok(Vec::new());
    };
    if build.watches("esbuild") || build.gives("esbuild", &["--servedir"]).is_some() {
        return Err(javascript::not_served(
            "watch",
            &manifest,
            "a build that watches or serves never ends",
            HELP,
        ));
    }
    let command = Command::new(package.script(&manifest, "build", &[])?);
    let compile = written(root, &manifest, &build)?.into_iter().fold(
        javascript::observed(kinds::COMPILE, command, package),
        Action::output,
    );
    Ok(vec![compile])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn package(build: &str) -> Files {
        Files::new().with(
            "app/package.json",
            format!(
                r#"{{"name":"web","scripts":{{"build":"{build}"}},"devDependencies":{{"esbuild":"0.28.2"}}}}"#
            ),
        )
    }

    fn analyzed(files: Files) -> Vec<Project> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects()
    }

    /// What an action leaves: each place, and whether it is optional.
    fn left_by(action: &Action) -> Vec<(&str, bool)> {
        action
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect()
    }

    /// A package whose build script is an esbuild command is compiled by
    /// that script, observed, given the whole repository and its own
    /// installation, and leaves where its --outdir, --outfile and
    /// --metafile say, with what esbuild writes beside a file at the
    /// package's root; the
    /// controls: a package with no esbuild of its own, and one whose build
    /// script runs something else, are no project.
    #[test]
    fn a_build_script_of_esbuild_is_compiled_where_its_options_say() {
        let projects = analyzed(package(
            "esbuild src/index.ts --bundle --platform=node --outfile=dist/index.js",
        ));
        let compile = &projects[0].actions[0];
        frontseat_plugin_test::assert_compiled_by_its_build(compile);
        assert_eq!(
            (
                compile.outputs[0].path.as_str(),
                compile.outputs[0].optional
            ),
            ("dist/index.js", false)
        );
        for (script, left) in [
            (
                "esbuild a.ts b.ts --outdir=out/js",
                vec![("out/js/", false)],
            ),
            (
                "esbuild a.ts --outdir=./build --minify",
                vec![("build/", false)],
            ),
            (
                "esbuild a.ts --outfile=bundle.js --sourcemap",
                vec![
                    ("bundle.js", false),
                    ("bundle.js.map", true),
                    ("bundle.js.LEGAL.txt", true),
                    ("bundle.css", true),
                    ("bundle.css.map", true),
                ],
            ),
            (
                "esbuild a.ts --outdir=dist --metafile=meta.json",
                vec![("dist/", false), ("meta.json", false)],
            ),
            (
                "esbuild a.ts --outdir=dist --metafile=dist/meta.json",
                vec![("dist/", false)],
            ),
            (
                "esbuild src/a.ts --outfile=src/bundle.js",
                vec![
                    ("src/bundle.js", false),
                    ("src/bundle.js.map", true),
                    ("src/bundle.js.LEGAL.txt", true),
                    ("src/bundle.css", true),
                    ("src/bundle.css.map", true),
                ],
            ),
            (
                "esbuild a.ts --outfile=dist/out.mjs --metafile=dist/meta.json",
                vec![
                    ("dist/out.mjs", false),
                    ("dist/out.mjs.map", true),
                    ("dist/out.mjs.LEGAL.txt", true),
                    ("dist/out.css", true),
                    ("dist/out.css.map", true),
                    ("dist/meta.json", false),
                ],
            ),
            (
                r#"npx esbuild a.ts --define:process.env.NODE_ENV='\"production\"' --outdir='dist'"#,
                vec![("dist/", false)],
            ),
            (
                "rimraf dist && esbuild a.ts --outdir=dist && cp x y",
                vec![("dist/", false)],
            ),
            (
                "esbuild a.ts --format=esm --outfile=dist/a.mjs && esbuild a.ts --format=cjs --outfile dist/a.cjs",
                vec![
                    ("dist/a.mjs", false),
                    ("dist/a.mjs.map", true),
                    ("dist/a.mjs.LEGAL.txt", true),
                    ("dist/a.css", true),
                    ("dist/a.css.map", true),
                    ("dist/a.cjs", false),
                    ("dist/a.cjs.map", true),
                    ("dist/a.cjs.LEGAL.txt", true),
                ],
            ),
        ] {
            let projects = analyzed(package(script));
            assert_eq!(left_by(&projects[0].actions[0]), left, "{script}");
        }
        assert!(analyzed(package("tsc && vite build")).is_empty());
        assert!(analyzed(Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"esbuild a.ts"}}"#
        ))
        .is_empty());
    }

    /// A build that never ends, one that writes where nothing it leaves is
    /// kept or cannot be listed, one that names where it writes by what
    /// the shell expands, and one that writes to standard output are
    /// refused by name; the controls: the same build writing into a
    /// directory, and one that runs its esbuild through scripts it names,
    /// with a hook npm runs before it.
    #[test]
    fn what_a_build_gives_esbuild_that_cannot_be_kept_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["app"]);
        analyze(package("esbuild a.ts --outdir=dist")).answered();
        // What another command gives another tool is no option of
        // esbuild's.
        analyze(package("nodemon --watch src && esbuild a.ts --outdir=dist")).answered();
        for (script, reason) in [
            ("esbuild a.ts --outdir=$OUT", "build-arguments-not-served"),
            ("esbuild a.ts > dist/out.js", "output-not-served"),
            ("esbuild a.ts", "output-not-served"),
            ("esbuild a.ts --outdir=dist --watch", "watch-not-served"),
            ("esbuild a.ts --servedir=www", "watch-not-served"),
            (
                "esbuild a.ts --outdir=../elsewhere",
                "output-outside-not-served",
            ),
            ("esbuild a.ts --outdir=.", "output-at-package-not-served"),
            ("esbuild a.ts --outdir=./", "output-at-package-not-served"),
            (
                "esbuild a.ts --outfile=dist/a.js --loader:.png=file",
                "output-assets-not-served",
            ),
            (
                "esbuild a.ts --outdir=node_modules/.cache",
                "output-outside-not-served",
            ),
            (
                "esbuild a.ts --outfile=../out.js",
                "output-outside-not-served",
            ),
            (
                "esbuild a.ts --outdir=dist --metafile=../meta.json",
                "output-outside-not-served",
            ),
        ] {
            analyze(package(script)).refused(reason);
        }
        let named = Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"npm run build:esm && npm run build:cjs","prebuild":"rm -rf dist","build:esm":"esbuild a.ts --outdir=dist/esm","build:cjs":"esbuild a.ts --format=cjs --outdir=dist/cjs"},"devDependencies":{"esbuild":"0.28.2"}}"#,
        );
        let projects = analyze(named).projects();
        assert_eq!(
            left_by(&projects[0].actions[0]),
            [("dist/esm/", false), ("dist/cjs/", false)]
        );
    }
}
