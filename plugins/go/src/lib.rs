//! Reference Go plugin: discovers modules and declares Go tool actions.
// Shared by link and vet. Shell expansion avoids a dirname process
// for every archive, and siblings share their parent directory.
macro_rules! copy_package {
    () => {
        "copy_package() { parent=${2%/*}; [ -d \"$parent\" ] || mkdir -p \"$parent\"; cp \"$1\" \"$2\"; }\n"
    };
}

#[cfg(target_arch = "wasm32")]
#[link_section = "frontseat.metadata.modfile"]
pub static MODFILE: [u8; include_bytes!("../modfile/_package/modfile-wasip1-wasm").len()] =
    *include_bytes!("../modfile/_package/modfile-wasip1-wasm");

mod actions;
mod duration;
mod excerpt;
#[macro_use]
mod generate;
mod graph;
mod inputs;
mod link;
mod listed;
mod manifest;
mod plugin;
mod programs;
mod vet;
mod work;

frontseat_plugin::serve!(plugin::GoPlugin);

#[cfg(test)]
fn prepared(host: frontseat_plugin_test::TestHost) -> frontseat_plugin_test::TestHost {
    test_plugin().prepare(host)
}

#[cfg(test)]
mod composition_tests;
#[cfg(test)]
mod excerpt_tests;
#[cfg(test)]
mod generate_tests;
#[cfg(test)]
mod go_command_tests;
#[cfg(test)]
mod link_tests;
#[cfg(test)]
mod listed_tests;
#[cfg(test)]
mod vet_tests;
#[cfg(test)]
mod work_tests;

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();

#[cfg(test)]
fn test_plugin() -> frontseat_plugin_test::TestPlugin<impl frontseat_plugin::Plugin> {
    frontseat_plugin_test::TestPlugin::new(served()).with_provider("modfile", parse_fixture)
}

#[cfg(test)]
fn parse_fixture(data: &[u8]) -> Vec<u8> {
    run_provider(data, &[])
}

#[cfg(test)]
fn run_provider(data: &[u8], args: &[&str]) -> Vec<u8> {
    use std::{
        io::Write,
        process::{Command, Stdio},
    };
    let os = match std::env::consts::OS {
        "macos" => "darwin",
        other => other,
    };
    let arch = match std::env::consts::ARCH {
        "aarch64" => "arm64",
        "x86_64" => "amd64",
        other => other,
    };
    let path = format!("modfile/_package/modfile-{os}-{arch}");
    let mut command = Command::new(&path)
        .args(args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap_or_else(|err| panic!("{path}: {err}"));
    let mut input = command.stdin.take().unwrap();
    input
        .write_all(&u32::try_from(data.len()).unwrap().to_le_bytes())
        .unwrap();
    input.write_all(data).unwrap();
    drop(input);
    let result = command.wait_with_output().unwrap();
    assert!(result.status.success());
    let (length, content) = result.stdout.split_at(4);
    assert_eq!(
        u32::from_le_bytes(length.try_into().unwrap()) as usize,
        content.len()
    );
    content.to_vec()
}
