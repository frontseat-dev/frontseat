use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{self, join};

/// The plugin: a package bundled as its build script runs esbuild.
pub(crate) const ESBUILD: Runner = Runner {
    name: "esbuild",
    tool: "esbuild",
    kind: "esbuild-package",
    uses: &["esbuild"],
    actions,
    plan: None,
};

const HELP: &str = "Write the build script as one esbuild command, each option as --name=value, with no shell operator or expansion, writing into a directory beneath the package.";

fn not_served(what: &str, manifest: &str, message: &str) -> Error {
    Error::not_served(what, message).at(manifest).help(HELP)
}

/// The value of the last of the command's options of `name`
/// (`--outdir=dist`), as esbuild takes the last one given.
fn option<'a>(words: &'a [String], name: &str) -> Option<&'a str> {
    words
        .iter()
        .rev()
        .find_map(|word| word.strip_prefix(name)?.strip_prefix('='))
}

/// What the command leaves beneath the package: the directory its
/// `--outdir` names; or the file its `--outfile` names and what esbuild
/// writes beside it (its source map, its CSS and the CSS's map, its
/// legal comments), those where they are written; and the file its
/// `--metafile` names where it is not in that directory. Nothing where it
/// writes to standard output. A place out of the package or in its
/// installation, where nothing left is kept, is refused by name; so is
/// the package's own directory as `--outdir`, where esbuild writes beside
/// the sources by names its entry points and options give, and a file
/// beside which esbuild writes the assets a loader copies, by names it
/// hashes: neither can be listed from the command.
fn written(root: &str, manifest: &str, words: &[String]) -> Result<Vec<Output>, Error> {
    let place = |relative: &str| {
        javascript::within(root, relative)
            .ok_or_else(|| javascript::written_outside("esbuild", manifest))
    };
    let outdir = option(words, "--outdir");
    let outfile = option(words, "--outfile");
    let mut outputs = Vec::new();
    match (outdir, outfile) {
        (Some(directory), _) => {
            let at_package = repository::resolve(root, directory)
                .is_some_and(|resolved| resolved.trim_end_matches('/') == root.trim_end_matches('/'));
            if at_package {
                return Err(not_served(
                    "output-at-package",
                    manifest,
                    "esbuild writes into the package's own directory, beside its sources, by names its entry points and options give: what it writes cannot be listed from its command",
                ));
            }
            outputs.push(Output::required(format!("{}/", place(directory)?)));
        }
        (None, Some(file)) => {
            if words.iter().any(|word| {
                word.starts_with("--loader:")
                    && (word.ends_with("=file") || word.ends_with("=copy"))
            }) {
                return Err(not_served(
                    "output-assets",
                    manifest,
                    "esbuild writes what a file or copy loader loads beside its --outfile, by names it hashes, which cannot be listed from its command",
                ));
            }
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
        (None, None) => {}
    }
    if let Some(metafile) = option(words, "--metafile") {
        let metafile = place(metafile)?;
        let kept = outputs.iter().any(|output| {
            output.path == metafile
                || (output.path.ends_with('/') && metafile.starts_with(output.path.as_str()))
        });
        if !kept {
            outputs.push(Output::required(metafile));
        }
    }
    Ok(outputs)
}

/// A package that depends on esbuild itself and whose build script is
/// an esbuild command, through what commonly wraps it, is a project,
/// whose compile runs that script as npm runs it. What esbuild reads (the
/// entry points, what they import, `tsconfig.json`, what is installed)
/// only esbuild knows, so the compile is given the whole repository and
/// the installation, and kept by what it was seen to read. What it leaves
/// is where the command's `--outdir`, `--outfile` and `--metafile` say it
/// writes (`written`).
fn actions(_repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    if !package.depends_on("esbuild") {
        return Ok(Vec::new());
    }
    let manifest = join(root, "package.json");
    let Some(run) = package.build_command(&manifest, "esbuild", HELP)? else {
        return Ok(Vec::new());
    };
    if run
        .arguments
        .iter()
        .any(|word| word.starts_with("--watch") || word.starts_with("--serve"))
    {
        return Err(not_served(
            "watch",
            &manifest,
            "a build that watches or serves never ends",
        ));
    }
    let command = Command::new(package.script(&manifest, "build", &[])?);
    let compile = written(root, &manifest, &run.arguments)?.into_iter().fold(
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
        assert_eq!(compile.name, "compile");
        assert_eq!(
            compile.command.as_ref().unwrap().arguments,
            ["npm", "run", "build", "--"]
        );
        assert!(compile.observed);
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
            ("esbuild a.ts", vec![]),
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
        ] {
            let projects = analyzed(package(script));
            let outputs: Vec<(&str, bool)> = projects[0].actions[0]
                .outputs
                .iter()
                .map(|output| (output.path.as_str(), output.optional))
                .collect();
            assert_eq!(outputs, left, "{script}");
        }
        assert!(analyzed(package("tsc && vite build")).is_empty());
        assert!(analyzed(Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"esbuild a.ts"}}"#
        ))
        .is_empty());
    }

    /// A build script that is more than one esbuild command, one beside a
    /// hook npm runs around it, one that never ends, and one that writes
    /// where nothing it leaves is kept are refused by name; the control
    /// is the same command alone.
    #[test]
    fn what_a_build_script_does_beside_esbuild_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["app"]);
        analyze(package("esbuild a.ts --outdir=dist")).answered();
        for (script, reason) in [
            (
                "esbuild a.ts --outdir=dist && cp x y",
                "build-script-not-served",
            ),
            ("esbuild a.ts --outdir=$OUT", "build-script-not-served"),
            ("esbuild a.ts > dist/out.js", "build-script-not-served"),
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
        let hooked = package("esbuild a.ts --outdir=dist").with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"esbuild a.ts --outdir=dist","prebuild":"rm -rf dist"},"devDependencies":{"esbuild":"0.28.2"}}"#,
        );
        analyze(hooked).refused("build-hooks-not-served");
    }
}
