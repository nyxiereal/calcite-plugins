//! The NBT the host's calls take and give: a root without a name, strings in Java's modified UTF-8.

#[derive(Clone, Debug, PartialEq)]
pub enum Tag {
    Byte(i8),
    Short(i16),
    Int(i32),
    Long(i64),
    Float(f32),
    Double(f64),
    Bytes(Vec<u8>),
    Str(String),
    List(Vec<Tag>),
    Map(Vec<(String, Tag)>),
    Ints(Vec<i32>),
    Longs(Vec<i64>),
}

/// How deep a value may nest, so a crafted one can't use up the stack.
const MAX_DEPTH: u32 = 64;

impl Tag {
    pub fn str(text: impl Into<String>) -> Tag {
        Tag::Str(text.into())
    }

    pub fn map<const N: usize>(entries: [(&str, Tag); N]) -> Tag {
        Tag::Map(entries.into_iter().map(|(name, value)| (name.to_owned(), value)).collect())
    }

    pub fn get(&self, name: &str) -> Option<&Tag> {
        match self {
            Tag::Map(entries) => entries.iter().find(|(key, _)| key == name).map(|(_, value)| value),
            _ => None,
        }
    }

    pub fn text(&self, name: &str) -> Option<&str> {
        match self.get(name)? {
            Tag::Str(text) => Some(text),
            _ => None,
        }
    }

    pub fn int(&self, name: &str) -> Option<i64> {
        match *self.get(name)? {
            Tag::Byte(value) => Some(value.into()),
            Tag::Short(value) => Some(value.into()),
            Tag::Int(value) => Some(value.into()),
            Tag::Long(value) => Some(value),
            _ => None,
        }
    }

    /// A handle, which the host sends as a long.
    pub fn handle(&self, name: &str) -> Option<u64> {
        self.int(name).map(|value| value as u64).filter(|&value| value != 0)
    }

    pub fn encode(&self) -> Vec<u8> {
        let mut out = vec![self.kind()];
        self.write(&mut out);
        out
    }

    pub fn decode(data: &[u8]) -> Option<Tag> {
        let mut input = Input(data);
        let kind = input.take(1)?[0];
        input.tag(kind, 0)
    }

    fn kind(&self) -> u8 {
        match self {
            Tag::Byte(_) => 1,
            Tag::Short(_) => 2,
            Tag::Int(_) => 3,
            Tag::Long(_) => 4,
            Tag::Float(_) => 5,
            Tag::Double(_) => 6,
            Tag::Bytes(_) => 7,
            Tag::Str(_) => 8,
            Tag::List(_) => 9,
            Tag::Map(_) => 10,
            Tag::Ints(_) => 11,
            Tag::Longs(_) => 12,
        }
    }

    fn write(&self, out: &mut Vec<u8>) {
        match self {
            Tag::Byte(value) => out.extend(value.to_be_bytes()),
            Tag::Short(value) => out.extend(value.to_be_bytes()),
            Tag::Int(value) => out.extend(value.to_be_bytes()),
            Tag::Long(value) => out.extend(value.to_be_bytes()),
            Tag::Float(value) => out.extend(value.to_be_bytes()),
            Tag::Double(value) => out.extend(value.to_be_bytes()),
            Tag::Bytes(value) => {
                write_len(value.len(), out);
                out.extend(value);
            }
            Tag::Str(text) => write_text(text, out),
            // A list's items share one type. Every list the plugin writes holds one kind.
            Tag::List(items) => {
                out.push(items.first().map_or(0, Tag::kind));
                write_len(items.len(), out);
                items.iter().for_each(|item| item.write(out));
            }
            Tag::Map(entries) => {
                for (name, value) in entries {
                    out.push(value.kind());
                    write_text(name, out);
                    value.write(out);
                }
                out.push(0);
            }
            Tag::Ints(values) => {
                write_len(values.len(), out);
                values.iter().for_each(|value| out.extend(value.to_be_bytes()));
            }
            Tag::Longs(values) => {
                write_len(values.len(), out);
                values.iter().for_each(|value| out.extend(value.to_be_bytes()));
            }
        }
    }
}

fn write_len(len: usize, out: &mut Vec<u8>) {
    out.extend((len as i32).to_be_bytes());
}

fn write_text(text: &str, out: &mut Vec<u8>) {
    let start = out.len();
    out.extend([0, 0]);
    let mut buffer = [0; 4];
    for c in text.chars() {
        let mark = out.len();
        match c {
            '\0' => out.extend([0xC0, 0x80]),
            '\u{10000}'.. => {
                for &mut unit in c.encode_utf16(&mut [0; 2]) {
                    out.extend([0xE0 | (unit >> 12) as u8, 0x80 | (unit >> 6 & 63) as u8, 0x80 | (unit & 63) as u8]);
                }
            }
            _ => out.extend(c.encode_utf8(&mut buffer).as_bytes()),
        }
        // The length is a u16, so text that's longer ends at the last character that fits.
        if out.len() - start - 2 > usize::from(u16::MAX) {
            out.truncate(mark);
            break;
        }
    }
    let len = (out.len() - start - 2) as u16;
    out[start..start + 2].copy_from_slice(&len.to_be_bytes());
}

fn read_text(data: &[u8]) -> String {
    if let Ok(text) = std::str::from_utf8(data) {
        return text.to_owned();
    }
    let mut units = Vec::with_capacity(data.len());
    let mut at = 0;
    while at < data.len() {
        let next = |step: usize| u16::from(data.get(at + step).copied().unwrap_or(0) & 63);
        let first = u16::from(data[at]);
        let (unit, len) = match first {
            0..0x80 => (first, 1),
            0x80..0xE0 => ((first & 31) << 6 | next(1), 2),
            _ => ((first & 15) << 12 | next(1) << 6 | next(2), 3),
        };
        units.push(unit);
        at += len;
    }
    String::from_utf16_lossy(&units)
}

struct Input<'a>(&'a [u8]);

impl<'a> Input<'a> {
    fn take(&mut self, len: usize) -> Option<&'a [u8]> {
        let (head, rest) = self.0.split_at_checked(len)?;
        self.0 = rest;
        Some(head)
    }

    fn array<const N: usize>(&mut self) -> Option<[u8; N]> {
        self.take(N)?.try_into().ok()
    }

    fn len(&mut self) -> Option<usize> {
        usize::try_from(i32::from_be_bytes(self.array()?)).ok()
    }

    fn text(&mut self) -> Option<String> {
        let len = u16::from_be_bytes(self.array()?);
        self.take(len.into()).map(read_text)
    }

    fn tag(&mut self, kind: u8, depth: u32) -> Option<Tag> {
        if depth > MAX_DEPTH {
            return None;
        }
        Some(match kind {
            1 => Tag::Byte(i8::from_be_bytes(self.array()?)),
            2 => Tag::Short(i16::from_be_bytes(self.array()?)),
            3 => Tag::Int(i32::from_be_bytes(self.array()?)),
            4 => Tag::Long(i64::from_be_bytes(self.array()?)),
            5 => Tag::Float(f32::from_be_bytes(self.array()?)),
            6 => Tag::Double(f64::from_be_bytes(self.array()?)),
            7 => {
                let len = self.len()?;
                Tag::Bytes(self.take(len)?.to_vec())
            }
            8 => Tag::Str(self.text()?),
            9 => {
                let item = self.take(1)?[0];
                let len = self.len()?;
                if item == 0 {
                    return Some(Tag::List(Vec::new()));
                }
                (0..len).map(|_| self.tag(item, depth + 1)).collect::<Option<_>>().map(Tag::List)?
            }
            10 => {
                let mut entries = Vec::new();
                loop {
                    let item = self.take(1)?[0];
                    if item == 0 {
                        return Some(Tag::Map(entries));
                    }
                    let name = self.text()?;
                    entries.push((name, self.tag(item, depth + 1)?));
                }
            }
            11 => {
                let len = self.len()?;
                Tag::Ints(self.take(len.checked_mul(4)?)?.chunks_exact(4).map(|c| i32::from_be_bytes(c.try_into().unwrap())).collect())
            }
            12 => {
                let len = self.len()?;
                Tag::Longs(self.take(len.checked_mul(8)?)?.chunks_exact(8).map(|c| i64::from_be_bytes(c.try_into().unwrap())).collect())
            }
            _ => return None,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn values_survive_a_round_trip() {
        let tag = Tag::map([
            ("text", Tag::str("zażółć 😀 \0 end")),
            ("list", Tag::List(vec![Tag::Int(1), Tag::Int(-2)])),
            ("nested", Tag::map([("bytes", Tag::Bytes(vec![0, 255]))])),
            ("long", Tag::Long(i64::MIN)),
        ]);
        assert_eq!(Tag::decode(&tag.encode()), Some(tag));
    }

    #[test]
    fn astral_characters_are_written_as_surrogates() {
        let data = Tag::str("😀").encode();
        assert_eq!(data, [8, 0, 6, 0xED, 0xA0, 0xBD, 0xED, 0xB8, 0x80]);
    }

    #[test]
    fn broken_and_deep_input_is_refused() {
        assert_eq!(Tag::decode(&[]), None);
        assert_eq!(Tag::decode(&[7, 127, 255, 255, 255]), None);
        let mut deep = vec![9];
        deep.extend([9, 0, 0, 0, 1].repeat(100));
        assert_eq!(Tag::decode(&deep), None);
    }

    #[test]
    fn text_too_long_for_its_length_is_cut_at_a_character() {
        let Some(Tag::Str(text)) = Tag::decode(&Tag::str("ż".repeat(40_000)).encode()) else { panic!() };
        assert_eq!(text, "ż".repeat(32_767));
    }
}
