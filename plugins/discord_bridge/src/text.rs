//! Text on its way to Discord: what players typed, escaped so Discord shows it as they did, and cut
//! to the lengths it takes.

/// The longest message Discord takes.
pub const MAX_MESSAGE: usize = 2000;

/// Whether a character would hide or reorder the text around it, or do nothing but break it.
fn hidden(c: char) -> bool {
    c.is_control()
        || matches!(c, '\u{ad}' | '\u{61c}' | '\u{180e}' | '\u{200b}' | '\u{200e}' | '\u{200f}' | '\u{2028}'..='\u{202e}' | '\u{2060}'..='\u{206f}' | '\u{feff}' | '\u{fff9}'..='\u{fffb}' | '\u{e0000}'..='\u{e0fff}')
        // Letters and marks that are drawn as nothing.
        || matches!(c, '\u{34f}' | '\u{115f}' | '\u{1160}' | '\u{2800}' | '\u{3164}' | '\u{ffa0}')
        // Minecraft reads the character after a section sign as a colour, even inside a component.
        || c == '§'
}

/// `text` without characters that can't be seen, on one line.
pub fn printable(text: &str) -> String {
    text.chars().map(|c| if c == '\n' || c == '\t' { ' ' } else { c }).filter(|&c| !hidden(c)).collect()
}

/// Whether there's anything to see in `text`. The joiners and variation selectors that emoji are made
/// with can't be seen by themselves.
pub fn is_visible(text: &str) -> bool {
    text.chars().any(|c| !c.is_whitespace() && !hidden(c) && !matches!(c, '\u{200c}' | '\u{200d}' | '\u{fe00}'..='\u{fe0f}'))
}

/// As `printable`, with its line breaks kept.
pub fn printable_lines(text: &str) -> String {
    text.chars().map(|c| if c == '\t' { ' ' } else { c }).filter(|&c| c == '\n' || !hidden(c)).collect()
}

/// What of a player's message keeps its meaning in Discord.
#[derive(Clone, Copy, Default)]
pub struct Allowed {
    pub markdown: bool,
    pub everyone: bool,
    pub roles: bool,
    pub users: bool,
}

/// How long the web address `text` starts with is, or 0.
pub fn link_len(text: &str) -> usize {
    let Some(rest) = text.strip_prefix("https://").or_else(|| text.strip_prefix("http://")) else { return 0 };
    let start = text.len() - rest.len();
    if !rest.starts_with(char::is_alphanumeric) {
        return 0;
    }
    // Square brackets end it, or `https://[x](https://y)` would be sent on as a link that hides where
    // it goes.
    let end = rest.find(|c: char| !c.is_alphanumeric() && !"-._~:/?#@!$&'()*+,;=%".contains(c)).unwrap_or(rest.len());
    let mut link = &rest[..end];
    // Punctuation after an address belongs to the sentence, and so does a bracket it didn't open.
    let mut unopened = link.bytes().fold(0, |count, byte| count + i32::from(byte == b')') - i32::from(byte == b'('));
    while let Some(last) = link.chars().next_back() {
        let stray = match last {
            '.' | ',' | ':' | ';' | '!' | '?' | '\'' | '*' | '_' | '~' => true,
            ')' => unopened > 0,
            _ => false,
        };
        if !stray {
            break;
        }
        unopened -= i32::from(last == ')');
        link = &link[..link.len() - last.len_utf8()];
    }
    start + link.len()
}

/// Whether `text` starts with a mention that players may make, such as `<@123>`.
fn allowed_mention(text: &str, allowed: Allowed) -> bool {
    let Some((inside, _)) = text[1..].split_once('>') else { return false };
    let id = |id: &str| (15..=20).contains(&id.len()) && id.bytes().all(|b| b.is_ascii_digit());
    match inside.strip_prefix("@&") {
        Some(role) => allowed.roles && id(role),
        None => allowed.users && inside.strip_prefix('@').is_some_and(|user| id(user.trim_start_matches('!'))),
    }
}

/// `text` as Discord has to be sent it to show it as it is. Web addresses stay links.
pub fn escape(text: &str, allowed: Allowed) -> String {
    let text = printable_lines(text);
    let mut out = String::with_capacity(text.len() + 16);
    let mut line_start = true;
    let mut at = 0;
    while let Some(c) = text[at..].chars().next() {
        let rest = &text[at..];
        // A web address and a mention players may make are copied whole.
        let link = if c == '<' && allowed_mention(rest, allowed) { rest.find('>').map_or(0, |end| end + 1) } else { link_len(rest) };
        if link > 0 {
            out.push_str(&rest[..link]);
            at += link;
            line_start = false;
            continue;
        }
        let special = match c {
            '\\' | '*' | '_' | '~' | '`' | '|' | '>' | '[' | ']' => !allowed.markdown,
            // A `<` starts mentions, emoji and timestamps, so it's escaped even with Markdown on.
            '<' => true,
            '#' | '-' | '+' => line_start && !allowed.markdown,
            '.' | ')' => !allowed.markdown && numbers_line(&text[..at]),
            _ => false,
        };
        if special {
            out.push('\\');
        }
        out.push(c);
        if c == '@' && !allowed.everyone && (rest.starts_with("@everyone") || rest.starts_with("@here")) {
            out.push('\u{200b}');
        }
        line_start = c == '\n' || (line_start && c == ' ');
        at += c.len_utf8();
    }
    out
}

/// Whether the line `before` ends in holds only a number so far, so a dot would start a list.
fn numbers_line(before: &str) -> bool {
    let line = before.rsplit('\n').next().unwrap_or_default().trim_start();
    !line.is_empty() && line.bytes().all(|b| b.is_ascii_digit())
}

/// How long Discord might say `text` is: in UTF-16 units, which is never less than in characters.
pub fn len(text: &str) -> usize {
    text.chars().map(char::len_utf16).sum()
}

/// `text` cut to `max` units, ending in an ellipsis where something is missing.
pub fn cut(text: &str, max: usize) -> String {
    if len(text) <= max {
        return text.to_owned();
    }
    format!("{}…", split(text, max - 1)[0].trim_end())
}

/// `text` in pieces of at most `max` units, broken at a space where there's one near the end.
pub fn split(text: &str, max: usize) -> Vec<String> {
    let mut pieces = Vec::new();
    let mut rest = text;
    while len(rest) > max {
        let mut units = 0;
        let fits = rest.char_indices().find(|(_, c)| {
            units += c.len_utf16();
            units > max
        });
        let mut end = fits.map_or(rest.len(), |(at, _)| at);
        let near = rest[..end].rfind(char::is_whitespace).filter(|&at| at > end / 2);
        end = near.unwrap_or(end);
        // A backslash stays with what it escapes.
        let escapes = rest[..end].bytes().rev().take_while(|&b| b == b'\\').count();
        end -= escapes % 2;
        // A single character is always taken, so this ends whatever `max` is.
        end = end.max(rest.chars().next().map_or(0, char::len_utf8));
        pieces.push(rest[..end].trim_end().to_owned());
        rest = rest[end..].trim_start();
    }
    if !rest.is_empty() || pieces.is_empty() {
        pieces.push(rest.to_owned());
    }
    pieces
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn markdown_is_shown_as_typed() {
        let show = |text| escape(text, Allowed::default());
        assert_eq!(show("**bold** _it_ ~~no~~ `x` ||s||"), r"\*\*bold\*\* \_it\_ \~\~no\~\~ \`x\` \|\|s\|\|");
        assert_eq!(show(r"\*"), r"\\\*");
        assert_eq!(show("# title"), r"\# title");
        assert_eq!(show("C# - a+b"), "C# - a+b");
        assert_eq!(show("- item"), r"\- item");
        assert_eq!(show("1. one 2. two"), r"1\. one 2. two");
        assert_eq!(show("> quote"), r"\> quote");
        assert_eq!(show("[free](https://evil.example)"), r"\[free\](https://evil.example)");
        assert_eq!(escape("**bold** <t:1>", Allowed { markdown: true, ..Allowed::default() }), r"**bold** \<t:1>");
    }

    #[test]
    fn mentions_are_defused() {
        let show = |text| escape(text, Allowed::default());
        assert_eq!(show("@everyone @here @Steve"), "@\u{200b}everyone @\u{200b}here @Steve");
        assert_eq!(show("<@123456789012345678> <@&123456789012345678>"), r"\<@123456789012345678\> \<@&123456789012345678\>");
        // An invisible character can't be used to put a mention back together.
        assert_eq!(show("@\u{200b}everyone @ev\u{2060}eryone"), "@\u{200b}everyone @\u{200b}everyone");
        let users = Allowed { users: true, markdown: true, ..Allowed::default() };
        assert_eq!(escape("<@123456789012345678> <@&123456789012345678>", users), r"<@123456789012345678> \<@&123456789012345678>");
        assert_eq!(escape("<@123456789012345678>", Allowed { users: true, ..Allowed::default() }), "<@123456789012345678>");
        assert_eq!(escape("@everyone", Allowed { everyone: true, ..Allowed::default() }), "@everyone");
    }

    #[test]
    fn links_stay_links() {
        let show = |text| escape(text, Allowed::default());
        assert_eq!(show("see https://x.org/a_b_c?d=*e, ok"), "see https://x.org/a_b_c?d=*e, ok");
        assert_eq!(show("(https://x.org/a_(b))"), r"(https://x.org/a_(b))");
        assert_eq!(show("https://x.org/|| spoiler ||"), r"https://x.org/\|\| spoiler \|\|");
        assert_eq!(show("https:// _x_"), r"https:// \_x\_");
        assert_eq!(show("https://[free](https://evil.example)"), r"https://\[free\](https://evil.example)");
        assert_eq!(show("https://x.org[free](https://evil.example)"), r"https://x.org\[free\](https://evil.example)");
        assert_eq!(show("(see https://x.org/a_(b)).)"), r"(see https://x.org/a_(b)).)");
    }

    #[test]
    fn hidden_characters_are_dropped() {
        assert_eq!(printable("a\u{202e}b\u{0}c\nd§ce\u{e0041}"), "abc dce");
        assert_eq!(printable_lines("a\r\nb"), "a\nb");
        assert_eq!(printable("a\u{3164}\u{2800}b"), "ab");
        assert!(is_visible("👩\u{200d}🚀") && !is_visible("\u{200d} \u{fe0f}\u{3164}"));
        assert_eq!(printable("👩\u{200d}🚀 zażółć"), "👩\u{200d}🚀 zażółć");
    }

    #[test]
    fn long_text_is_split_where_it_can_be() {
        assert_eq!(split("", 10), [""]);
        assert_eq!(split("one two three", 9), ["one two", "three"]);
        assert_eq!(split(&"x".repeat(25), 10), ["x".repeat(10), "x".repeat(10), "x".repeat(5)]);
        assert_eq!(split("😀😀😀", 4), ["😀😀", "😀"]);
        let escaped = escape(&"*".repeat(1500), Allowed::default());
        let pieces = split(&escaped, MAX_MESSAGE);
        assert_eq!(pieces.concat(), escaped);
        assert!(pieces.iter().all(|piece| len(piece) <= MAX_MESSAGE && piece.len() % 2 == 0));
        assert_eq!(split(&"\\".repeat(9), 3).concat(), "\\".repeat(9));
        assert_eq!(cut("one two three", 8), "one two…");
    }
}
