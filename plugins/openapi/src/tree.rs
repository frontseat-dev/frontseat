//! A document of a spec as a tree, whatever its scalars are: YAML writes
//! a response's code as a number (`200:`), which is a key all the same.
//! Each value of a map keeps the line it is written on, where the reader
//! says one: YAML's does (serde-saphyr's `Spanned`), JSON's does not.
use serde::de::{self, Deserialize, Deserializer, MapAccess, SeqAccess, Visitor};
use serde_saphyr::Spanned;
use std::fmt;
use std::marker::PhantomData;

/// A node of a document: a map, each value with its line (0 for none), a
/// list, text, or another scalar.
#[derive(Debug, PartialEq)]
pub(crate) enum Tree {
    Map(Vec<(String, Tree, i32)>),
    List(Vec<Tree>),
    Text(String),
    Other,
}

impl Tree {
    /// The value of a key of a map, and its line.
    pub(crate) fn get(&self, key: &str) -> Option<(&Tree, i32)> {
        match self {
            Tree::Map(entries) => entries
                .iter()
                .find(|(k, _, _)| k == key)
                .map(|(_, v, line)| (v, *line)),
            _ => None,
        }
    }

    /// The node a JSON Pointer names within this one (`/a/b~1c/0`), each
    /// part unescaped (`~1` is `/`, `~0` is `~`) and percent-decoded.
    pub(crate) fn at(&self, pointer: &str) -> Option<&Tree> {
        let mut node = self;
        for part in pointer.split('/').skip(1) {
            let part = decoded(&part.replace("~1", "/").replace("~0", "~"));
            node = match node {
                Tree::Map(_) => node.get(&part)?.0,
                Tree::List(items) => items.get(part.parse::<usize>().ok()?)?,
                _ => return None,
            };
        }
        Some(node)
    }
}

/// A part of a pointer, its `%XX` escapes decoded; one that decodes to
/// no text is kept as it is written.
fn decoded(part: &str) -> String {
    let bytes = part.as_bytes();
    let hex = |b: u8| char::from(b).to_digit(16);
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let (Some(high), Some(low)) = (hex(bytes[i + 1]), hex(bytes[i + 2])) {
                out.extend(u8::try_from(high * 16 + low));
                i += 3;
                continue;
            }
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8(out).unwrap_or_else(|_| part.to_string())
}

/// A YAML document's tree, the line of each value of a map said.
pub(crate) struct Yaml(pub Tree);
/// A JSON document's tree, which says no line.
pub(crate) struct Json(pub Tree);

trait Read: Sized {
    fn tree(self) -> Tree;
    /// The next value of a map, and its line.
    fn value<'de, A: MapAccess<'de>>(map: &mut A) -> Result<(Tree, i32), A::Error>;
}

impl Read for Yaml {
    fn tree(self) -> Tree {
        self.0
    }
    fn value<'de, A: MapAccess<'de>>(map: &mut A) -> Result<(Tree, i32), A::Error> {
        let spanned: Spanned<Yaml> = map.next_value()?;
        let line = i32::try_from(spanned.referenced.line()).unwrap_or(0);
        Ok((spanned.value.0, line))
    }
}

impl Read for Json {
    fn tree(self) -> Tree {
        self.0
    }
    fn value<'de, A: MapAccess<'de>>(map: &mut A) -> Result<(Tree, i32), A::Error> {
        Ok((map.next_value::<Json>()?.0, 0))
    }
}

impl<'de> Deserialize<'de> for Yaml {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer
            .deserialize_any(Nodes::<Yaml>(PhantomData))
            .map(Yaml)
    }
}

impl<'de> Deserialize<'de> for Json {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer
            .deserialize_any(Nodes::<Json>(PhantomData))
            .map(Json)
    }
}

struct Nodes<R>(PhantomData<R>);

impl<'de, R: Read + Deserialize<'de>> Visitor<'de> for Nodes<R> {
    type Value = Tree;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a document")
    }
    fn visit_bool<E: de::Error>(self, _: bool) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_i64<E: de::Error>(self, _: i64) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_u64<E: de::Error>(self, _: u64) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_f64<E: de::Error>(self, _: f64) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_unit<E: de::Error>(self) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_none<E: de::Error>(self) -> Result<Tree, E> {
        Ok(Tree::Other)
    }
    fn visit_some<D: Deserializer<'de>>(self, deserializer: D) -> Result<Tree, D::Error> {
        R::deserialize(deserializer).map(R::tree)
    }
    fn visit_str<E: de::Error>(self, text: &str) -> Result<Tree, E> {
        Ok(Tree::Text(text.into()))
    }
    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<Tree, A::Error> {
        let mut items = Vec::new();
        while let Some(item) = seq.next_element::<R>()? {
            items.push(item.tree());
        }
        Ok(Tree::List(items))
    }
    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Tree, A::Error> {
        let mut entries = Vec::new();
        while let Some(Key(key)) = map.next_key()? {
            let (value, line) = R::value(&mut map)?;
            entries.push((key, value, line));
        }
        Ok(Tree::Map(entries))
    }
}

/// A key of a map, as text: a number or a truth value is written so.
struct Key(String);

impl<'de> Deserialize<'de> for Key {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer.deserialize_any(Keys)
    }
}

struct Keys;

impl Visitor<'_> for Keys {
    type Value = Key;

    fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("a key")
    }
    fn visit_bool<E: de::Error>(self, value: bool) -> Result<Key, E> {
        Ok(Key(value.to_string()))
    }
    fn visit_i64<E: de::Error>(self, value: i64) -> Result<Key, E> {
        Ok(Key(value.to_string()))
    }
    fn visit_u64<E: de::Error>(self, value: u64) -> Result<Key, E> {
        Ok(Key(value.to_string()))
    }
    fn visit_f64<E: de::Error>(self, value: f64) -> Result<Key, E> {
        Ok(Key(value.to_string()))
    }
    fn visit_str<E: de::Error>(self, value: &str) -> Result<Key, E> {
        Ok(Key(value.into()))
    }
}

#[cfg(test)]
mod tests {
    use super::decoded;

    #[test]
    fn a_part_of_a_pointer_is_percent_decoded() {
        assert_eq!(decoded("a%20b"), "a b");
        assert_eq!(decoded("a%2"), "a%2");
        assert_eq!(decoded("%zz"), "%zz");
        assert_eq!(decoded("plain"), "plain");
    }
}
