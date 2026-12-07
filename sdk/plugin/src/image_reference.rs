//! An image's name as a registry's is written, held to the grammar of
//! the distribution project's reference package
//! (github.com/distribution/reference, `regexp.go`), before it reaches
//! crane's command line. crane reads a name with go-containerregistry's
//! `pkg/name`, which is looser; this grammar is the stricter, and every
//! name it takes crane reads as the same image. As crane does, it takes
//! the first part for the registry only where it is `localhost` or holds
//! a `.` or a `:` (`name.NewRepository`), and for the path, which is
//! lowercase, otherwise.

/// Whether a name, with its tag and without its digest, is written as an
/// image's is: `[<domain>[:<port>]/]<path>[:<tag>]`, at most 255
/// characters before its tag.
pub fn named(written: &str) -> bool {
    let slash = written.rfind('/').map_or(0, |at| at + 1);
    let (name, tag) = match written[slash..].find(':') {
        Some(colon) => (
            &written[..slash + colon],
            Some(&written[slash + colon + 1..]),
        ),
        None => (written, None),
    };
    if name.len() > 255 || !tag.is_none_or(tagged) {
        return false;
    }
    let mut parts = name.split('/');
    let first = parts.next().unwrap_or_default();
    let rest: Vec<&str> = parts.collect();
    let registry = first == "localhost" || first.contains(['.', ':']);
    let first_ok = if !rest.is_empty() && registry {
        domain(first)
    } else {
        component(first)
    };
    first_ok && rest.iter().all(|part| component(part))
}

/// `[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*`: lowercase letters and
/// digits, joined by a separator.
fn component(written: &str) -> bool {
    let bytes = written.as_bytes();
    let alnum = |byte: &u8| byte.is_ascii_lowercase() || byte.is_ascii_digit();
    if !bytes.first().is_some_and(alnum) || !bytes.last().is_some_and(alnum) {
        return false;
    }
    bytes
        .split(alnum)
        .filter(|run| !run.is_empty())
        .all(|run| matches!(run, b"." | b"_" | b"__") || run.iter().all(|byte| *byte == b'-'))
}

/// `(?:<domain-name>|\[[a-fA-F0-9:]+\])(?::[0-9]+)?`.
fn domain(written: &str) -> bool {
    let (host, port) = if let Some(ipv6) = written.strip_prefix('[') {
        let Some((address, after)) = ipv6.split_once(']') else {
            return false;
        };
        if address.is_empty()
            || !address
                .bytes()
                .all(|byte| byte.is_ascii_hexdigit() || byte == b':')
        {
            return false;
        }
        match after {
            "" => ("", None),
            _ => match after.strip_prefix(':') {
                Some(port) => ("", Some(port)),
                None => return false,
            },
        }
    } else {
        match written.split_once(':') {
            Some((host, port)) => (host, Some(port)),
            None => (written, None),
        }
    };
    let port_ok =
        port.is_none_or(|port| !port.is_empty() && port.bytes().all(|byte| byte.is_ascii_digit()));
    let host_ok = written.starts_with('[')
        || host.split('.').all(|label| {
            let bytes = label.as_bytes();
            bytes.first().is_some_and(u8::is_ascii_alphanumeric)
                && bytes.last().is_some_and(u8::is_ascii_alphanumeric)
                && bytes
                    .iter()
                    .all(|byte| byte.is_ascii_alphanumeric() || *byte == b'-')
        });
    port_ok && host_ok
}

/// `[\w][\w.-]{0,127}`.
fn tagged(tag: &str) -> bool {
    let word = |byte: &u8| byte.is_ascii_alphanumeric() || *byte == b'_';
    tag.len() <= 128
        && tag.as_bytes().first().is_some_and(word)
        && tag
            .bytes()
            .all(|byte| word(&byte) || byte == b'.' || byte == b'-')
}

/// A fully qualified OCI repository without a tag or digest. A publication
/// destination always names the registry explicitly.
pub fn repository(value: &str) -> bool {
    let Some((host, path)) = value.split_once('/') else {
        return false;
    };
    domain(host)
        && (host == "localhost" || host.contains(['.', ':']))
        && !path.contains(':')
        && named(value)
}
