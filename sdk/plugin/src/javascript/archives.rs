use crate::{checksum, Action, Download, Input};
use std::collections::BTreeMap;

/// Public npm tarballs identified by the integrity in the native lock.
#[derive(Default, Debug, PartialEq)]
pub struct Archives(BTreeMap<String, String>);

impl Archives {
    /// Leave other sources and checksum formats to the native manager.
    pub fn add(&mut self, url: &str, integrity: &str) {
        let Some(path) = url.strip_prefix("https://registry.npmjs.org/") else {
            return;
        };
        let Some((name, file)) = path.split_once("/-/") else {
            return;
        };
        let plain = |s: &str| {
            !s.is_empty()
                && s != "."
                && s != ".."
                && s.bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b"._-+~".contains(&b))
        };
        let package = if let Some((scope, pkg)) = name.split_once('/') {
            scope.strip_prefix('@').is_some_and(plain) && plain(pkg)
        } else {
            plain(name)
        };
        if path.len() + "fetch/".len() + 1 + 12 > 1024
            || !package
            || !plain(file)
            || !file.ends_with(".tgz")
        {
            return;
        }
        if let Some(raw) = checksum::decode(integrity, "sha512", 64) {
            let selected = self
                .0
                .entry(checksum::hex(&raw))
                .or_insert_with(|| path.into());
            if path < selected.as_str() {
                *selected = path.into();
            }
        }
    }

    /// Each archive has its own cache key independent of the consuming lock.
    pub fn actions(&self, mut fetch: Action, install: Action) -> Vec<Action> {
        let mut actions = Vec::new();
        for (hash, path) in &self.0 {
            // The label is for display. The declaration and output retain all 512 bits.
            let name = format!("fetch/{path}/{}", &hash[..12]);
            let output = format!("~/.npm-archives/{hash}.tgz");
            fetch.inputs.push(Input::output(&name));
            actions.push(
                Action::shared_fetch(name, std::iter::empty::<String>())
                    .output(crate::Output::optional(&output))
                    .download(Download {
                        url: format!("https://registry.npmjs.org/{path}"),
                        sha512: hash.clone(),
                        file: output,
                        ..Default::default()
                    }),
            );
        }
        actions.extend([fetch, install]);
        actions
    }
}
