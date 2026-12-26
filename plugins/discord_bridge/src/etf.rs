//! Erlang's external term format, one of the gateway's two encodings, to and from JSON values.
//!
//! The host sends WebSocket messages as binary frames only. Discord takes ETF in those, and JSON in
//! text frames, so the gateway is spoken in ETF.

use eetf::{Atom, BigInteger, Binary, FixInteger, List, Map, Term};
use serde_json::{Number, Value};

pub fn decode(data: &[u8]) -> Option<Value> {
    Term::decode(data).ok().map(value)
}

pub fn encode(value: &Value) -> Vec<u8> {
    let mut out = Vec::new();
    // Writing to a `Vec` fails only for a term too large to have a length, which no payload is.
    let _ = term(value).encode(&mut out);
    out
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

fn value(term: Term) -> Value {
    match term {
        Term::Atom(atom) => match atom.name.as_str() {
            "nil" | "null" => Value::Null,
            "true" => Value::Bool(true),
            "false" => Value::Bool(false),
            _ => Value::String(atom.name),
        },
        Term::FixInteger(number) => number.value.into(),
        Term::BigInteger(number) => {
            let digits = number.value.to_string();
            digits.parse::<u64>().map(Value::from).or_else(|_| digits.parse::<i64>().map(Value::from)).unwrap_or(Value::String(digits))
        }
        Term::Float(number) => Number::from_f64(number.value).map_or(Value::Null, Value::Number),
        Term::Binary(binary) => Value::String(text(&binary.bytes)),
        // Erlang writes a list of small numbers as a string of bytes.
        Term::ByteList(list) => list.bytes.into_iter().map(Value::from).collect(),
        Term::List(list) => list.elements.into_iter().map(value).collect(),
        Term::Tuple(tuple) => tuple.elements.into_iter().map(value).collect(),
        Term::Map(map) => map
            .map
            .into_iter()
            .filter_map(|(key, item)| {
                let key = match key {
                    Term::Binary(binary) => text(&binary.bytes),
                    Term::Atom(atom) => atom.name,
                    Term::FixInteger(number) => number.value.to_string(),
                    _ => return None,
                };
                Some((key, value(item)))
            })
            .collect::<serde_json::Map<_, _>>()
            .into(),
        _ => Value::Null,
    }
}

fn binary(text: &str) -> Term {
    Binary { bytes: text.as_bytes().to_vec() }.into()
}

fn term(value: &Value) -> Term {
    match value {
        Value::Null => Atom::from("nil").into(),
        Value::Bool(flag) => Atom::from(if *flag { "true" } else { "false" }).into(),
        Value::Number(number) => match (number.as_i64(), number.as_u64(), number.as_f64()) {
            (Some(number), ..) => match i32::try_from(number) {
                Ok(small) => FixInteger::from(small).into(),
                Err(_) => BigInteger::from(number).into(),
            },
            (_, Some(number), _) => BigInteger::from(number).into(),
            (.., number) => eetf::Float { value: number.unwrap_or(0.0) }.into(),
        },
        Value::String(text) => binary(text),
        Value::Array(items) => List { elements: items.iter().map(term).collect() }.into(),
        // The keys have to be binaries: Discord refuses atoms.
        Value::Object(entries) => Map { map: entries.iter().map(|(key, item)| (binary(key), term(item))).collect() }.into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn json_survives_a_round_trip() {
        let payload = json!({"op": 2, "d": {"token": "zażółć", "seq": null, "big": 1431823199234567890u64,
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
        assert_eq!(decode(b"{\"op\":10}"), None);
        assert_eq!(decode(&[]), None);
    }
}
