//! Erlang's external term format, one of the gateway's two encodings, to and from JSON values.
//!
//! The host sends WebSocket messages as binary frames only. Discord takes ETF in those, and JSON in
//! text frames, so the gateway is spoken in ETF. A frame that lies about its sizes or nests too deep
//! is refused, as running out of stack or memory would end the plugin.

use serde_json::{Map, Number, Value};

const VERSION: u8 = 131;
const MAX_DEPTH: u32 = 64;

pub fn decode(data: &[u8]) -> Option<Value> {
    let mut reader = Reader(data);
    (reader.byte()? == VERSION).then(|| reader.term(0))?
}

/// What's left of a frame.
struct Reader<'a>(&'a [u8]);

impl<'a> Reader<'a> {
    fn take(&mut self, len: usize) -> Option<&'a [u8]> {
        let (taken, rest) = self.0.split_at_checked(len)?;
        self.0 = rest;
        Some(taken)
    }

    fn byte(&mut self) -> Option<u8> {
        self.take(1).map(|bytes| bytes[0])
    }

    /// A size of `len` bytes.
    fn size(&mut self, len: usize) -> Option<usize> {
        Some(self.take(len)?.iter().fold(0, |size, &byte| size << 8 | usize::from(byte)))
    }

    fn text(&mut self, len: usize) -> Option<String> {
        self.take(len).map(|bytes| String::from_utf8_lossy(bytes).into_owned())
    }

    fn terms(&mut self, count: usize, depth: u32) -> Option<Value> {
        // Every term takes a byte or more, so a count that's a lie runs out of bytes.
        (0..count).map(|_| self.term(depth + 1)).collect::<Option<Vec<_>>>().map(Value::Array)
    }

    fn term(&mut self, depth: u32) -> Option<Value> {
        if depth > MAX_DEPTH {
            return None;
        }
        Some(match self.byte()? {
            b'a' => self.byte()?.into(),
            b'b' => i32::from_be_bytes(self.take(4)?.try_into().ok()?).into(),
            b'F' => Number::from_f64(f64::from_be_bytes(self.take(8)?.try_into().ok()?)).map_or(Value::Null, Value::Number),
            b'n' => {
                let len = self.size(1)?;
                let negative = self.byte()? != 0;
                let digits = self.take(len)?;
                if digits.iter().skip(8).any(|&byte| byte != 0) {
                    return None;
                }
                let number = digits.iter().take(8).rev().fold(0u64, |number, &byte| number << 8 | u64::from(byte));
                if negative { i64::try_from(-i128::from(number)).ok()?.into() } else { number.into() }
            }
            tag @ (b's' | b'w' | b'd' | b'v') => {
                let len = self.size(if matches!(tag, b's' | b'w') { 1 } else { 2 })?;
                match self.text(len)?.as_str() {
                    "nil" | "null" => Value::Null,
                    "true" => true.into(),
                    "false" => false.into(),
                    name => name.into(),
                }
            }
            b'm' => {
                let len = self.size(4)?;
                self.text(len)?.into()
            }
            // Erlang writes a list of small numbers as a string of bytes.
            b'k' => {
                let len = self.size(2)?;
                self.take(len)?.iter().copied().map(Value::from).collect()
            }
            b'j' => Value::Array(Vec::new()),
            b'l' => {
                let count = self.size(4)?;
                let items = self.terms(count, depth)?;
                // What ends a list, which is another empty one.
                self.term(depth + 1)?;
                items
            }
            b'h' => {
                let count = self.size(1)?;
                self.terms(count, depth)?
            }
            b't' => {
                let count = self.size(4)?;
                let mut entries = Map::new();
                for _ in 0..count {
                    let key = match self.term(depth + 1)? {
                        Value::String(key) => key,
                        Value::Number(key) => key.to_string(),
                        _ => return None,
                    };
                    entries.insert(key, self.term(depth + 1)?);
                }
                entries.into()
            }
            _ => return None,
        })
    }
}

pub fn encode(value: &Value) -> Vec<u8> {
    let mut out = vec![VERSION];
    write(value, &mut out);
    out
}

fn sized(out: &mut Vec<u8>, tag: u8, len: usize) {
    out.push(tag);
    out.extend((len as u32).to_be_bytes());
}

fn text(out: &mut Vec<u8>, text: &str) {
    sized(out, b'm', text.len());
    out.extend(text.as_bytes());
}

fn atom(out: &mut Vec<u8>, name: &str) {
    out.extend([b's', name.len() as u8]);
    out.extend(name.as_bytes());
}

fn write(value: &Value, out: &mut Vec<u8>) {
    match value {
        Value::Null => atom(out, "nil"),
        Value::Bool(flag) => atom(out, if *flag { "true" } else { "false" }),
        Value::Number(number) => {
            let whole = number.as_i64().map(i128::from).or_else(|| number.as_u64().map(i128::from));
            match (whole, whole.and_then(|whole| i32::try_from(whole).ok())) {
                (_, Some(small)) => {
                    out.push(b'b');
                    out.extend(small.to_be_bytes());
                }
                (Some(large), None) => {
                    out.extend([b'n', 8, u8::from(large < 0)]);
                    out.extend((large.unsigned_abs() as u64).to_le_bytes());
                }
                (None, None) => {
                    out.push(b'F');
                    out.extend(number.as_f64().unwrap_or(0.0).to_be_bytes());
                }
            }
        }
        Value::String(string) => text(out, string),
        Value::Array(items) => {
            if !items.is_empty() {
                sized(out, b'l', items.len());
                items.iter().for_each(|item| write(item, out));
            }
            out.push(b'j');
        }
        // The keys have to be binaries: Discord refuses atoms.
        Value::Object(entries) => {
            sized(out, b't', entries.len());
            for (key, item) in entries {
                text(out, key);
                write(item, out);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn json_survives_a_round_trip() {
        let payload = json!({"op": 2, "d": {"token": "zażółć", "seq": null, "big": 1431823199234567890u64, "most": u64::MAX, "least": i64::MIN,
            "neg": -5_000_000_000i64, "flag": true, "list": [1, "two", false], "empty": [], "ratio": 0.5}});
        assert_eq!(decode(&encode(&payload)), Some(payload));
    }

    #[test]
    fn a_term_erlang_wrote_is_read() {
        // term_to_binary(#{op => 10, d => #{<<"list">> => [1, 2]}, s => nil}).
        let data = b"\x83t\0\0\0\x03w\x01dt\0\0\0\x01m\0\0\0\x04listk\0\x02\x01\x02w\x02opa\x0aw\x01sw\x03nil";
        assert_eq!(decode(data), Some(json!({"op": 10, "d": {"list": [1, 2]}, "s": null})));
    }

    #[test]
    fn garbage_is_refused() {
        for data in [&b"{\"op\":10}"[..], &[], b"\x83", b"\x83l\xff\xff\xff\xff", b"\x83m\xff\xff\xff\xffx", b"\x83t\xff\xff\xff\xff", b"\x83n\xff\0", b"\x83R\0"] {
            assert_eq!(decode(data), None);
        }
        let mut deep = vec![VERSION];
        (0..100_000).for_each(|_| deep.extend(b"l\0\0\0\x01"));
        assert_eq!(decode(&deep), None);
    }

    #[test]
    fn a_frame_cut_or_changed_anywhere_ends_no_call() {
        let whole = encode(&json!({"op": 0, "d": {"a": [1, {"b": "text"}, -7_000_000_000i64, 1.5]}, "s": 4}));
        for at in 0..whole.len() {
            assert_eq!(decode(&whole[..at]), None);
            for byte in 0..=255 {
                let mut changed = whole.clone();
                changed[at] = byte;
                decode(&changed);
            }
        }
    }
}
