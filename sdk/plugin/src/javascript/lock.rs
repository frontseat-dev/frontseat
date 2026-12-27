//! Streaming view of the layout pnpm and Yarn emit. Full workspace locks
//! can exceed document limits. Consumers need installation inputs before
//! either manager can run. The manager validates the complete lock.

/// One non-comment line and its enclosing top-level section.
pub struct LockLine<'a> {
    /// Original one-based line for diagnostics.
    pub number: i32,
    /// Top-level key, including the heading on its own line.
    pub section: &'a str,
    /// Original text, including indentation.
    pub text: &'a str,
}

impl<'a> LockLine<'a> {
    /// Direct fields only. A nested dependency may also be called resolution.
    #[must_use]
    pub fn field(&self) -> Option<&'a str> {
        self.text
            .strip_prefix("  ")
            .filter(|field| !field.starts_with(' '))
    }

    /// The package path of a pnpm importer. A colon inside a path is
    /// part of the key unless followed by whitespace or the end of line.
    #[must_use]
    pub fn importer(&self) -> Option<std::borrow::Cow<'a, str>> {
        if self.section != "importers" {
            return None;
        }
        let field = self.field()?;
        if field.starts_with('"') {
            let mut stream = serde_json::Deserializer::from_str(field).into_iter::<String>();
            let key = stream.next()?.ok()?;
            return field[stream.byte_offset()..]
                .trim_start()
                .starts_with(':')
                .then(|| key.into());
        }
        if let Some(quoted) = field.strip_prefix('\'') {
            let mut chars = quoted.char_indices().peekable();
            while let Some((i, ch)) = chars.next() {
                if ch != '\'' {
                    continue;
                }
                if chars.next_if(|(_, c)| *c == '\'').is_some() {
                    continue;
                }
                if !quoted[i + 1..].trim_start().starts_with(':') {
                    return None;
                }
                let key = &quoted[..i];
                return Some(if key.contains("''") {
                    key.replace("''", "'").into()
                } else {
                    key.into()
                });
            }
            return None;
        }
        let end = field
            .match_indices(':')
            .find(|(i, _)| {
                let rest = &field[i + 1..];
                rest.is_empty() || rest.starts_with(char::is_whitespace)
            })?
            .0;
        Some(field[..end].trim().into())
    }

    /// A direct field of a Yarn package entry.
    #[must_use]
    pub fn yarn_field(&self) -> Option<(&'a str, &'a str)> {
        if self.section == "__metadata" {
            return None;
        }
        let (name, value) = self.field()?.split_once(':')?;
        Some((name, value.trim().trim_matches('"')))
    }
}

/// Iterate a workspace lock once without copying package records.
pub fn lock_lines(text: &str) -> impl Iterator<Item = LockLine<'_>> {
    let mut section = "";
    text.lines().enumerate().filter_map(move |(index, text)| {
        let trimmed = text.trim_start();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            return None;
        }
        if !text.starts_with(' ') {
            section = text.split_once(':').map_or(text, |(key, _)| key);
        }
        Some(LockLine {
            number: i32::try_from(index + 1).unwrap_or(i32::MAX),
            section,
            text,
        })
    })
}
