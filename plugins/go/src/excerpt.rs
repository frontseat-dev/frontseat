//! What the go command reads of a Go file where it lists packages: the
//! file up to the end of its imports, as go/build's import reader stops
//! (go1.27.3, `readGoInfo` in go/build's read.go and the `importReader`
//! it reads with, which the go command's module index repeats).
//! It parses that much alone, and takes from it the package clause, the
//! imports, the build constraints and the directives before the clause,
//! and a cgo preamble where there is one, which is the comment of an
//! import.
//!
//! The file is given whole where the go command reads more of it, or
//! where the evaluation does: where it imports "embed", when the go
//! command reads all of it for its `//go:embed` patterns; where the reader
//! fails, when it reads all of it so that its parser says what is wrong;
//! where it says `//go:debug` anywhere, which the evaluation looks for
//! in the whole file (`crate::graph`); and where it holds `//go:generate`
//! anywhere, whose lines the listing tests each (`crate::generate`). A test of a package listed is read
//! whole as well, for its tests, and is no excerpt: the plugin does not
//! excerpt it (`crate::graph::excerpted`).
//!
//! The reader is go/build's, byte for byte, so that what it stops at is
//! where the go command stops: a cut anywhere else could end in a comment
//! or a string, and the go command would read another file. What is cut
//! is the bytes from where it stopped, so the go command, reading the
//! excerpt, reads to its end and parses what it parsed of the file.

/// The byte order mark the go command passes over at a file's start.
const BOM: &[u8] = &[0xef, 0xbb, 0xbf];

/// What of a Go file the go command reads where it lists packages, as
/// this module says: a prefix of it, or all of it.
pub(crate) fn excerpt(content: &[u8]) -> Vec<u8> {
    if has_directive(content) {
        return content.to_vec();
    }
    let start = if content.starts_with(BOM) {
        BOM.len()
    } else {
        0
    };
    let mut reader = Reader {
        input: &content[start..],
        at: 0,
        peek: None,
        failed: false,
        eof: false,
        embeds: false,
    };
    reader.read_keyword(b"package");
    reader.read_ident();
    while reader.peek_byte(true) == b'i' {
        reader.read_keyword(b"import");
        if reader.peek_byte(true) == b'(' {
            reader.next_byte(false);
            while reader.peek_byte(true) != b')' && !reader.failed {
                reader.read_import();
            }
            reader.next_byte(false);
        } else {
            reader.read_import();
        }
    }
    if reader.failed || reader.embeds {
        return content.to_vec();
    }
    // Where it stopped before the end, it read one byte that told it so,
    // which is not of what it parses.
    let read = if reader.eof { reader.at } else { reader.at - 1 };
    content[..start + read].to_vec()
}

/// Check both markers in one pass. Even a marker in a string keeps the
/// whole file, and overlapping slash pairs are possible.
fn has_directive(content: &[u8]) -> bool {
    for (i, &byte) in content.iter().enumerate() {
        if byte == b'/' {
            let rest = &content[i..];
            if rest.starts_with(b"//go:debug") || rest.starts_with(b"//go:generate") {
                return true;
            }
        }
    }
    false
}

/// go/build's `isIdent`: a byte of an identifier, any byte of a
/// character beyond ASCII among them.
fn is_ident(c: u8) -> bool {
    c.is_ascii_alphanumeric() || c == b'_' || c >= 0x80
}

/// go/build's `importReader` over what is in memory: `at` is how many
/// bytes it has read (its `buf`), `peek` the byte it has read and not
/// taken, `failed` that it met a syntax error or a NUL (its `err`).
struct Reader<'a> {
    input: &'a [u8],
    at: usize,
    peek: Option<u8>,
    failed: bool,
    eof: bool,
    /// Whether an import names "embed", or a path written with an escape
    /// or raw with a carriage return, which might.
    embeds: bool,
}

impl Reader<'_> {
    fn read_byte(&mut self) -> u8 {
        match self.input.get(self.at) {
            Some(&c) => {
                self.at += 1;
                if c == 0 {
                    self.failed = true;
                }
                c
            }
            None => {
                self.eof = true;
                0
            }
        }
    }

    fn peek_byte(&mut self, skip_space: bool) -> u8 {
        if self.failed {
            return 0;
        }
        let mut c = match self.peek {
            Some(c) => c,
            None => self.read_byte(),
        };
        while !self.failed && !self.eof {
            if skip_space {
                match c {
                    b' ' | b'\x0c' | b'\t' | b'\r' | b'\n' | b';' => {
                        c = self.read_byte();
                        continue;
                    }
                    b'/' => {
                        c = self.read_byte();
                        if c == b'/' {
                            while c != b'\n' && !self.failed && !self.eof {
                                c = self.read_byte();
                            }
                        } else if c == b'*' {
                            let mut c1 = 0;
                            while (c != b'*' || c1 != b'/') && !self.failed {
                                if self.eof {
                                    self.failed = true;
                                }
                                c = c1;
                                c1 = self.read_byte();
                            }
                        } else {
                            self.failed = true;
                        }
                        c = self.read_byte();
                        continue;
                    }
                    _ => {}
                }
            }
            break;
        }
        // go/build keeps 0 as "nothing peeked": a NUL or the end is read
        // again, and is again what it is.
        self.peek = (c != 0).then_some(c);
        c
    }

    fn next_byte(&mut self, skip_space: bool) -> u8 {
        let c = self.peek_byte(skip_space);
        self.peek = None;
        c
    }

    fn read_keyword(&mut self, keyword: &[u8]) {
        self.peek_byte(true);
        for &want in keyword {
            if self.next_byte(false) != want {
                self.failed = true;
                return;
            }
        }
        if is_ident(self.peek_byte(false)) {
            self.failed = true;
        }
    }

    fn read_ident(&mut self) {
        let c = self.peek_byte(true);
        if !is_ident(c) {
            self.failed = true;
            return;
        }
        while is_ident(self.peek_byte(false)) {
            self.peek = None;
        }
    }

    fn read_string(&mut self) {
        let opened = self.next_byte(true);
        let from = self.at;
        match opened {
            b'`' => {
                while !self.failed {
                    if self.next_byte(false) == b'`' {
                        break;
                    }
                    if self.eof {
                        self.failed = true;
                    }
                }
            }
            b'"' => {
                while !self.failed {
                    let c = self.next_byte(false);
                    if c == b'"' {
                        break;
                    }
                    if self.eof || c == b'\n' {
                        self.failed = true;
                    }
                    if c == b'\\' {
                        self.next_byte(false);
                    }
                }
            }
            _ => {
                self.failed = true;
                return;
            }
        }
        if self.failed {
            return;
        }
        // What is between the quotes, the closing one left out.
        let path = &self.input[from..self.at - 1];
        // A path written with an escape, or raw with a carriage return,
        // which Go drops from a raw string, may be embed.
        let written = if opened == b'"' { b'\\' } else { b'\r' };
        if path == b"embed" || path.contains(&written) {
            self.embeds = true;
        }
    }

    fn read_import(&mut self) {
        let c = self.peek_byte(true);
        if c == b'.' {
            self.peek = None;
        } else if is_ident(c) {
            self.read_ident();
        }
        self.read_string();
    }
}

#[test]
fn directive_scan_handles_overlapping_slashes_and_truncated_markers() {
    for marker in [b"//go:debug".as_slice(), b"//go:generate"] {
        for end in 0..=marker.len() {
            let input = [b"\xff///".as_slice(), &marker[..end]].concat();
            assert_eq!(has_directive(&input), end == marker.len(), "{input:?}");
        }
    }
}
