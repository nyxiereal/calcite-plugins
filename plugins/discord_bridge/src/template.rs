//! Lines of chat made from a template the operator writes, such as `<gray>{name}:</gray> {message}`.

use calcite_nbt::Tag;

/// `tag`, a component made from a template, with each `{name}` in its text replaced by components.
/// Values are put in after the markup was read, so nothing in them can be markup.
pub fn fill(tag: &Tag, values: &[(&str, Vec<Tag>)]) -> Tag {
    let entries = match tag {
        Tag::Str(text) => return fill(&Tag::map([("text", Tag::str(text))]), values),
        Tag::List(items) => return parts(items.iter().map(|item| fill(item, values)).collect()),
        Tag::Map(entries) => entries,
        _ => return parts(Vec::new()),
    };
    // A list that mixes kinds holds each item in a compound of its own, under an empty name.
    if let [(name, inner)] = &entries[..]
        && name.is_empty()
    {
        return fill(inner, values);
    }
    let mut style = Vec::new();
    let mut extra = Vec::new();
    for (name, value) in entries {
        match (name.as_str(), value) {
            ("text", Tag::Str(text)) => extra.extend(pieces(text, values)),
            ("extra", Tag::List(_)) => {}
            _ => style.push((name.clone(), value.clone())),
        }
    }
    if let Some(Tag::List(items)) = tag.get("extra") {
        extra.extend(items.iter().map(|item| fill(item, values)));
    }
    style.push(("text".into(), Tag::str("")));
    if !extra.is_empty() {
        style.push(("extra".into(), Tag::List(extra)));
    }
    Tag::Map(style)
}

fn parts(extra: Vec<Tag>) -> Tag {
    let mut entries = vec![("text".to_owned(), Tag::str(""))];
    if !extra.is_empty() {
        entries.push(("extra".into(), Tag::List(extra)));
    }
    Tag::Map(entries)
}

fn literal(text: &str) -> Option<Tag> {
    (!text.is_empty()).then(|| Tag::map([("text", Tag::str(text))]))
}

fn pieces(text: &str, values: &[(&str, Vec<Tag>)]) -> Vec<Tag> {
    let mut out = Vec::new();
    let (mut plain, mut from) = (0, 0);
    while let Some(open) = text[from..].find('{').map(|at| from + at) {
        let value = text[open..].find('}').and_then(|len| {
            let name = &text[open + 1..open + len];
            values.iter().find(|(key, _)| *key == name).map(|(_, value)| (open + len + 1, value))
        });
        match value {
            Some((end, value)) => {
                out.extend(literal(&text[plain..open]));
                out.extend(value.iter().cloned());
                (plain, from) = (end, end);
            }
            None => from = open + 1,
        }
    }
    out.extend(literal(&text[plain..]));
    out
}

/// `template` with each `{name}` replaced by plain text, all at once, so that a value with braces in
/// it is left alone.
pub fn fill_text(template: &str, values: &[(&str, &str)]) -> String {
    let values: Vec<_> = values.iter().map(|&(name, value)| (name, vec![Tag::str(value)])).collect();
    let text = |tag: Tag| match tag {
        Tag::Str(text) => text,
        tag => tag.text("text").unwrap_or_default().to_owned(),
    };
    pieces(template, &values).into_iter().map(text).collect()
}

/// A component's text, for a test.
#[cfg(test)]
pub fn plain(tag: &Tag) -> String {
    let extra = match tag.get("extra") {
        Some(Tag::List(items)) => items.iter().map(plain).collect(),
        _ => String::new(),
    };
    tag.text("text").unwrap_or_default().to_owned() + &extra
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn values_go_in_as_components() {
        let gray = Tag::map([("text", Tag::str("<{name}>")), ("color", Tag::str("gray"))]);
        let template = Tag::map([("text", Tag::str("")), ("extra", Tag::List(vec![gray, Tag::map([("", Tag::str(" {message} {odd} {"))])]))]);
        let bold = Tag::map([("text", Tag::str("{message}")), ("bold", Tag::Byte(1))]);
        let filled = fill(&template, &[("name", vec![bold.clone()]), ("message", vec![Tag::map([("text", Tag::str("hi"))])])]);
        assert_eq!(plain(&filled), "<{message}> hi {odd} {");
        let Some(Tag::List(parts)) = filled.get("extra") else { panic!() };
        assert_eq!(parts[0].text("color"), Some("gray"));
        assert!(matches!(parts[0].get("extra"), Some(Tag::List(items)) if items[1] == bold));
        assert_eq!(plain(&fill(&Tag::str("{name}!"), &[("name", vec![bold])])), "{message}!");
    }

    #[test]
    fn text_values_are_not_read_again() {
        assert_eq!(fill_text("{player}: {death} {x}", &[("player", "{death}"), ("death", "ouch")]), "{death}: ouch {x}");
        assert_eq!(fill_text("", &[("a", "b")]), "");
    }
}
