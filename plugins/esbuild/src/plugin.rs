use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};

/// The plugin: a package bundled as its build script runs esbuild.
pub(crate) const ESBUILD: Runner = Runner {
    name: "esbuild",
    tool: "esbuild",
    kind: "esbuild-package",
    uses: &["esbuild"],
    actions,
    plan: None,
};

/// What the shell that npm runs a script with reads otherwise than as
/// words of one command: operators, quotes, expansions and comments. A
/// script that holds one may write elsewhere than its options say.
const SHELL: [char; 15] = [
    '|', '&', ';', '<', '>', '(', ')', '$', '`', '\\', '"', '\'', '\n', '#', '~',
];

const HELP: &str = "Write the build script as one esbuild command, each option as --name=value, with no shell operator, quote or expansion.";

fn not_served(what: &str, manifest: &str, message: &str) -> Error {
    Error::not_served(what, message).at(manifest).help(HELP)
}

/// Where the command writes, beneath the package: the directory its
/// `--outdir` names, or the directory of the file its `--outfile` names,
/// that file where it is at the package's own root. Nothing where it
/// writes to standard output, or out of the package, or into its
/// installation.
fn written(root: &str, words: &[&str]) -> Option<String> {
    let (place, directory) = words.iter().rev().find_map(|word| {
        word.strip_prefix("--outdir=")
            .map(|place| (place, true))
            .or_else(|| word.strip_prefix("--outfile=").map(|place| (place, false)))
    })?;
    let place = resolve(root, place)?;
    let within = beneath(root, &place)?;
    if within == "node_modules" || within.starts_with("node_modules/") {
        return None;
    }
    if directory {
        return Some(format!("{within}/"));
    }
    Some(match within.rsplit_once('/') {
        Some((parent, _)) => format!("{parent}/"),
        None => within.to_string(),
    })
}

/// A package that depends on esbuild itself and whose build script is
/// an esbuild command is a project, whose compile runs that script as npm
/// runs it. What esbuild reads (the entry points, what they import,
/// `tsconfig.json`, what is installed) only esbuild knows, so the compile
/// is given the whole repository and the installation, and kept by what
/// it was seen to read. What it leaves is where the command's `--outdir`
/// or `--outfile` says it writes.
fn actions(_repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let script = package
        .scripts
        .get("build")
        .map(String::as_str)
        .unwrap_or_default();
    let words: Vec<&str> = script.split_whitespace().collect();
    if !package.depends_on("esbuild") || words.first() != Some(&"esbuild") {
        return Ok(Vec::new());
    }
    let manifest = join(root, "package.json");
    if script.contains(SHELL) {
        return Err(not_served(
            "build-script",
            &manifest,
            "the build script is more than one esbuild command",
        ));
    }
    package.unhooked(&manifest, "build", HELP)?;
    if words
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
    let compile = javascript::observed(kinds::COMPILE, command, package);
    Ok(vec![match written(root, &words) {
        Some(place) => compile.output(Output::required(place)),
        None => compile,
    }])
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
    /// installation, and leaves where its --outdir or --outfile says; the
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
        assert_eq!(compile.outputs.len(), 1);
        assert_eq!(
            (
                compile.outputs[0].path.as_str(),
                compile.outputs[0].optional
            ),
            ("dist/", false)
        );
        for (script, left) in [
            ("esbuild a.ts b.ts --outdir=out/js", Some("out/js/")),
            ("esbuild a.ts --outfile=bundle.js", Some("bundle.js")),
            ("esbuild a.ts --outdir=./build --minify", Some("build/")),
            ("esbuild a.ts", None),
            ("esbuild a.ts --outdir=../elsewhere", None),
            ("esbuild a.ts --outdir=node_modules/.cache", None),
        ] {
            let projects = analyzed(package(script));
            let outputs: Vec<&str> = projects[0].actions[0]
                .outputs
                .iter()
                .map(|output| output.path.as_str())
                .collect();
            assert_eq!(outputs, left.into_iter().collect::<Vec<_>>(), "{script}");
        }
        assert!(analyzed(package("tsc && vite build")).is_empty());
        assert!(analyzed(Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"esbuild a.ts"}}"#
        ))
        .is_empty());
    }

    /// A build script that is more than one esbuild command, one beside a
    /// hook npm runs around it, and one that never ends are refused by
    /// name; the control is the same command alone.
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
