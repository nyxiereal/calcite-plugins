//! Discord's Markdown, as the chat components Minecraft shows.

use time::{OffsetDateTime, macros::format_description};
use twilight_mention::{ParseMention, parse::MentionType, timestamp::TimestampStyle};

use calcite_nbt::Tag;

use crate::{
    text::{link_len, printable, printable_lines},
};

const BLUE: u32 = 0x5865F2;
const LINK: u32 = 0x559CFF;
const GRAY: u32 = 0xAAAAAA;
const DARK_GRAY: u32 = 0x777777;

/// How deep styles may nest inside each other.
const MAX_DEPTH: u32 = 8;
/// How many bytes a message's marks may be searched through before the rest is taken as plain text. The
/// host ends the plugin when a tick's work takes too long, so nobody may write a message that does.
const MAX_SEARCH: usize = 100_000;

#[derive(Clone, Debug, Default, PartialEq)]
pub struct Style {
    pub color: Option<u32>,
    pub bold: bool,
    pub italic: bool,
    pub underlined: bool,
    pub strikethrough: bool,
    pub link: Option<String>,
    pub hover: Option<String>,
}

/// A run of text in one style.
#[derive(Clone, Debug, PartialEq)]
pub struct Span {
    pub text: String,
    pub style: Style,
}

impl Span {
    pub fn new(text: impl Into<String>, style: Style) -> Span {
        Span { text: text.into(), style }
    }

    pub fn gray(text: impl Into<String>) -> Span {
        Span::new(text, Style { color: Some(GRAY), ..Style::default() })
    }

    /// Text that opens `url`, or plain text where Minecraft wouldn't take the address.
    pub fn link(text: impl Into<String>, url: &str, hover: Option<String>) -> Span {
        let link = safe_url(url);
        let underlined = link.is_some();
        let hover = hover.or_else(|| link.clone());
        Span::new(text, Style { color: Some(LINK), underlined, link, hover, ..Style::default() })
    }

    pub fn component(&self) -> Tag {
        let Style { color, bold, italic, underlined, strikethrough, link, hover } = &self.style;
        let mut entries = vec![("text".to_owned(), Tag::str(&self.text))];
        if let Some(color) = color {
            entries.push(("color".into(), Tag::Str(format!("#{color:06X}"))));
        }
        for (name, on) in [("bold", bold), ("italic", italic), ("underlined", underlined), ("strikethrough", strikethrough)] {
            if *on {
                entries.push((name.into(), Tag::Byte(1)));
            }
        }
        if let Some(url) = link {
            entries.push(("click_event".into(), Tag::map([("action", Tag::str("open_url")), ("url", Tag::str(url))])));
        }
        if let Some(text) = hover {
            let shown = Tag::map([("text", Tag::str(text))]);
            entries.push(("hover_event".into(), Tag::map([("action", Tag::str("show_text")), ("value", shown)])));
        }
        Tag::Map(entries)
    }
}

/// `url` as Java's `URI` reads it, or none. A client disconnects over a link it can't read, so
/// everything that isn't plainly part of an address is percent-encoded.
pub fn safe_url(url: &str) -> Option<String> {
    let rest = url.strip_prefix("https://").or_else(|| url.strip_prefix("http://"))?;
    let (host, tail) = rest.split_at(rest.find(['/', '?', '#']).unwrap_or(rest.len()));
    let (name, port) = host.split_once(':').unwrap_or((host, "80"));
    let host_ok = !name.is_empty()
        && name.split('.').all(|label| !label.is_empty() && !label.starts_with('-') && !label.ends_with('-') && label.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-'))
        && port.parse::<u16>().is_ok();
    if !host_ok || url.len() > 2048 {
        return None;
    }
    let mut out = url[..url.len() - tail.len()].to_owned();
    let hash = tail.find('#');
    for (at, byte) in tail.bytes().enumerate() {
        let escape = byte == b'%' && tail.as_bytes().get(at + 1..at + 3).is_some_and(|hex| hex.iter().all(u8::is_ascii_hexdigit));
        if escape || hash == Some(at) || byte.is_ascii_alphanumeric() || b"-._~/?!$&'()*+,;=:@".contains(&byte) {
            out.push(byte.into());
        } else {
            out.push_str(&format!("%{byte:02X}"));
        }
    }
    Some(out)
}

/// Finds the names behind the IDs in a message.
pub trait Names {
    /// The name of a user, and none for one the message doesn't describe.
    fn user(&self, id: u64) -> Option<String>;
    /// The name of a role and its colour.
    fn role(&self, id: u64) -> Option<(String, Option<u32>)>;
    fn channel(&self, id: u64) -> Option<String>;
}

/// The message `content`, cut to `max_length` characters and `max_lines` lines. The flag says
/// whether anything was left out.
pub fn render(content: &str, names: &dyn Names, max_length: usize, max_lines: usize) -> (Vec<Span>, bool) {
    let content = printable_lines(content);
    let mut reader = Reader { names, out: Vec::new(), left: MAX_SEARCH };
    let mut blocks = content.split("```").peekable();
    let mut code = false;
    while let Some(block) = blocks.next() {
        // Three backticks with no others after them are only text.
        if code && blocks.peek().is_none() {
            reader.push("```", &Style::default());
            code = false;
        }
        if code {
            // The first line may name the code's language.
            let body = block.split_once('\n').filter(|(first, _)| !first.contains(' ')).map_or(block, |(_, body)| body);
            reader.push(body.trim_matches('\n'), &code_style());
        } else {
            reader.lines(block);
        }
        code = !code;
    }
    clip(reader.out, max_length, max_lines)
}

fn code_style() -> Style {
    Style { color: Some(GRAY), ..Style::default() }
}

/// Cuts the spans, and marks each line after the first, so that a message can't pass for a line of
/// someone else's chat.
fn clip(spans: Vec<Span>, max_length: usize, max_lines: usize) -> (Vec<Span>, bool) {
    let (mut length, mut lines) = (0, 1);
    let mut out: Vec<Span> = Vec::new();
    let mut pending = false;
    for span in spans {
        for (at, part) in span.text.split('\n').enumerate() {
            pending |= at > 0;
            if part.trim().is_empty() && (pending || part.is_empty()) {
                continue;
            }
            if std::mem::take(&mut pending) && !out.is_empty() {
                if lines == max_lines.max(1) {
                    return (out, true);
                }
                lines += 1;
                out.push(Span::new("\n  ", Style { color: Some(DARK_GRAY), ..Style::default() }));
            }
            let left = max_length.saturating_sub(length);
            length += part.chars().count();
            if length > max_length {
                out.push(Span::new(part.chars().take(left).collect::<String>(), span.style));
                return (out, true);
            }
            out.push(Span::new(part, span.style.clone()));
        }
    }
    (out, false)
}

struct Reader<'a> {
    names: &'a dyn Names,
    out: Vec<Span>,
    /// How many more bytes may be searched.
    left: usize,
}

impl Reader<'_> {
    fn push(&mut self, text: &str, style: &Style) {
        match self.out.last_mut() {
            _ if text.is_empty() => {}
            Some(last) if last.style == *style => last.text.push_str(text),
            _ => self.out.push(Span::new(text, style.clone())),
        }
    }

    fn lines(&mut self, text: &str) {
        let mut quoted = false;
        for (at, line) in text.split('\n').enumerate() {
            if at > 0 {
                self.push("\n", &Style::default());
            }
            let mut style = Style::default();
            let mut body = line;
            let marks = ["# ", "## ", "### "];
            if let Some(rest) = body.strip_prefix(">>> ") {
                quoted = true;
                body = rest;
            } else if let Some(rest) = body.strip_prefix("> ").filter(|_| !quoted) {
                self.push("▎ ", &Style { color: Some(DARK_GRAY), ..Style::default() });
                body = rest;
                style.color = Some(GRAY);
            }
            if quoted {
                self.push("▎ ", &Style { color: Some(DARK_GRAY), ..Style::default() });
                style.color = Some(GRAY);
            }
            if let Some(rest) = marks.iter().find_map(|mark| body.strip_prefix(mark)) {
                style.bold = true;
                body = rest;
            } else if let Some(rest) = body.strip_prefix("-# ") {
                style.color = Some(DARK_GRAY);
                body = rest;
            } else {
                let item = body.trim_start_matches(' ');
                if let Some(rest) = item.strip_prefix("- ").or_else(|| item.strip_prefix("* ")) {
                    self.push("• ", &style);
                    body = rest;
                }
            }
            self.inline(body, &style, 0);
        }
    }

    fn inline(&mut self, text: &str, style: &Style, depth: u32) {
        let mut at = 0;
        let mut plain = 0;
        // The marks nothing closes from some place on, so nothing closes them after it either.
        let mut open = Vec::new();
        while let Some(c) = text[at..].chars().next() {
            let rest = &text[at..];
            let before = text[..at].chars().next_back();
            // What a mark at this place makes, and how much of the text it takes.
            let taken = match c {
                '\\' => rest[1..].chars().next().filter(char::is_ascii_punctuation).map(|escaped| {
                    self.push(&text[plain..at], style);
                    self.push(escaped.encode_utf8(&mut [0; 4]), style);
                    2
                }),
                _ if depth >= MAX_DEPTH || self.left == 0 => None,
                '`' => between(rest, &rest[..rest.len() - rest.trim_start_matches('`').len()], &mut self.left).map(|(inside, len)| {
                    self.push(&text[plain..at], style);
                    self.push(inside.trim(), &Style { color: Some(GRAY), ..style.clone() });
                    len
                }),
                '*' | '_' | '~' | '|' => self.styled(rest, before, &text[plain..at], style, depth, &mut open),
                '[' => self.masked_link(rest, &text[plain..at], style),
                '<' => self.angled(rest, &text[plain..at], style),
                'h' if !before.is_some_and(char::is_alphanumeric) => Some(link_len(rest)).filter(|&len| len > 0).map(|len| {
                    self.push(&text[plain..at], style);
                    self.push_link(&rest[..len], &rest[..len], style);
                    len
                }),
                _ => None,
            };
            match taken {
                Some(len) => {
                    at += len;
                    plain = at;
                }
                // The whole run is passed over, so a long one isn't searched from each of its marks.
                None if "*_~|`".contains(c) => at += rest.len() - rest.trim_start_matches(c).len(),
                None => at += c.len_utf8(),
            }
        }
        self.push(&text[plain..], style);
    }

    fn styled(&mut self, rest: &str, before: Option<char>, plain: &str, style: &Style, depth: u32, open: &mut Vec<&str>) -> Option<usize> {
        let marks = ["***", "**", "__", "~~", "||", "*", "_"];
        for mark in marks.into_iter().filter(|mark| rest.starts_with(mark)) {
            if open.contains(&mark) {
                continue;
            }
            let Some((inside, len)) = between(rest, mark, &mut self.left) else {
                open.push(mark);
                continue;
            };
            let after = rest[len..].chars().next();
            let loose = match mark {
                // An underscore inside a word, as in some_file_name, is only an underscore.
                "_" => before.is_some_and(char::is_alphanumeric) || after.is_some_and(char::is_alphanumeric),
                "*" => inside.starts_with(' ') || inside.ends_with(' '),
                _ => false,
            };
            if loose {
                continue;
            }
            self.push(plain, style);
            let mut inner = style.clone();
            match mark {
                "***" => (inner.bold, inner.italic) = (true, true),
                "**" => inner.bold = true,
                "__" => inner.underlined = true,
                "~~" => inner.strikethrough = true,
                "||" => {
                    // A spoiler is shown by pointing at it.
                    let mut hidden = Reader { names: self.names, out: Vec::new(), left: self.left };
                    hidden.inline(inside, &Style::default(), depth + 1);
                    self.left = hidden.left;
                    let hover = hidden.out.into_iter().map(|span| span.text).collect();
                    self.push("[spoiler]", &Style { color: Some(DARK_GRAY), hover: Some(hover), ..Style::default() });
                    return Some(len);
                }
                _ => inner.italic = true,
            }
            self.inline(inside, &inner, depth + 1);
            return Some(len);
        }
        None
    }

    fn push_link(&mut self, text: &str, url: &str, style: &Style) {
        let link = Span::link(text, url, None).style;
        self.push(text, &Style { bold: style.bold, italic: style.italic, strikethrough: style.strikethrough, ..link });
    }

    fn masked_link(&mut self, rest: &str, plain: &str, style: &Style) -> Option<usize> {
        // Each search ends at the next `[`, so many of them don't add up.
        let label = &rest[1..1 + rest[1..].find(['[', ']', '\n'])?];
        let tail = rest[1 + label.len()..].strip_prefix("](")?;
        let mut depth = 0;
        let end = tail.find(|c| {
            depth += i32::from(c == '(') - i32::from(c == ')');
            depth < 0 || c == '[' || c == '\n'
        })?;
        let url = tail[..end].split_whitespace().next()?.trim_start_matches('<').trim_end_matches('>');
        // A label that's an address itself would say the link goes where it doesn't. Discord makes no
        // link of those either.
        if !tail[end..].starts_with(')') || label.trim().is_empty() || label.contains("://") || link_len(url) == 0 {
            return None;
        }
        self.push(plain, style);
        self.push_link(label, url, style);
        Some(1 + label.len() + 2 + end + 1)
    }

    /// A mention, an emoji, a timestamp or an address between angle brackets.
    fn angled(&mut self, rest: &str, plain: &str, base: &Style) -> Option<usize> {
        let end = 1 + rest[1..].find(['<', '>', '\n'])? + 1;
        let token = Some(&rest[..end]).filter(|token| token.ends_with('>'))?;
        let inside = &token[1..end - 1];
        let name = |text: String, color: u32| (printable(&text), Style { color: Some(color), ..base.clone() });
        let (text, style) = if inside.starts_with("http") {
            if link_len(inside) == 0 {
                return None;
            }
            self.push(plain, base);
            self.push_link(inside, inside, base);
            return Some(end);
        } else if let Some(command) = inside.strip_prefix('/') {
            name(format!("/{}", command.rsplit_once(':')?.0), BLUE)
        } else {
            // The parser doesn't know `<@!1>`, a user as older clients write one, or `<a:name:1>`,
            // an emoji that moves.
            let known = token.replacen("<@!", "<@", 1).replacen("<a:", "<:", 1);
            match MentionType::parse(&known).ok()? {
                MentionType::User(id) => name(format!("@{}", self.names.user(id.get()).unwrap_or_else(|| "someone".into())), BLUE),
                MentionType::Role(id) => {
                    let (role, color) = self.names.role(id.get()).unwrap_or_else(|| ("a role".into(), None));
                    name(format!("@{role}"), color.unwrap_or(BLUE))
                }
                MentionType::Channel(id) => name(format!("#{}", self.names.channel(id.get()).unwrap_or_else(|| "a channel".into())), BLUE),
                MentionType::Emoji(_) => (format!(":{}:", printable(inside.split(':').nth(1)?)), base.clone()),
                MentionType::Timestamp(stamp) => (date(stamp.unix(), stamp.style())?, Style { hover: Some("UTC".into()), ..base.clone() }),
                _ => return None,
            }
        };
        self.push(plain, base);
        self.push(&text, &style);
        Some(end)
    }
}

/// The text between `mark` at the start of `rest` and the marks that close it, and the length of all
/// three. Of a longer run the last ones close it, as in `**bold *both***`. What it searches is taken
/// off `left`, and it finds nothing once that's gone.
fn between<'a>(rest: &'a str, mark: &str, left: &mut usize) -> Option<(&'a str, usize)> {
    let body = &rest[mark.len()..];
    let sign = mark.chars().next()?;
    let mut from = 0;
    while let Some(found) = body[from..].find(sign) {
        let at = from + found;
        let run = body[at..].len() - body[at..].trim_start_matches(sign).len();
        *left = left.checked_sub(found + run).unwrap_or_default();
        if *left == 0 {
            return None;
        }
        let code = sign == '`';
        let escaped = !code && body[..at].bytes().rev().take_while(|&b| b == b'\\').count() % 2 == 1;
        let closes = match mark.len() {
            _ if code => run == mark.len(),
            // Two single marks in a row are the other kind of mark.
            1 => run % 2 == 1,
            len => run >= len,
        };
        let end = at + run.saturating_sub(mark.len());
        if closes && !escaped && !body[..end].trim().is_empty() {
            return Some((&body[..end], mark.len() * 2 + end));
        }
        from = at + run;
    }
    *left = left.saturating_sub(body.len() - from);
    None
}

fn date(unix: u64, style: Option<TimestampStyle>) -> Option<String> {
    let at = OffsetDateTime::from_unix_timestamp(i64::try_from(unix).ok()?).ok()?;
    match style {
        Some(TimestampStyle::ShortTime | TimestampStyle::LongTime) => at.format(format_description!("[hour]:[minute] UTC")),
        Some(TimestampStyle::ShortDate | TimestampStyle::LongDate) => at.format(format_description!("[year]-[month]-[day]")),
        _ => at.format(format_description!("[year]-[month]-[day] [hour]:[minute] UTC")),
    }
    .ok()
}

#[cfg(test)]
mod tests {
    use super::*;

    struct Fake;

    impl Names for Fake {
        fn user(&self, id: u64) -> Option<String> {
            (id == 1).then(|| "Ann".into())
        }
        fn role(&self, id: u64) -> Option<(String, Option<u32>)> {
            (id == 2).then(|| ("Mods".into(), Some(0xFF0000)))
        }
        fn channel(&self, id: u64) -> Option<String> {
            (id == 3).then(|| "general".into())
        }
    }

    fn spans(text: &str) -> Vec<Span> {
        render(text, &Fake, 500, 6).0
    }

    fn plain(text: &str) -> String {
        spans(text).into_iter().map(|span| span.text).collect()
    }

    /// The text with a letter for each style it's in, such as `[b:bold]`.
    fn marked(text: &str) -> String {
        spans(text)
            .into_iter()
            .map(|Span { text, style }| {
                let marks: String = [(style.bold, 'b'), (style.italic, 'i'), (style.underlined, 'u'), (style.strikethrough, 's')].into_iter().filter(|(on, _)| *on).map(|(_, mark)| mark).collect();
                if marks.is_empty() { text } else { format!("[{marks}:{text}]") }
            })
            .collect()
    }

    #[test]
    fn styles_are_read() {
        assert_eq!(marked("a **b** *c* _d_ __e__ ~~f~~ ***g***"), "a [b:b] [i:c] [i:d] [u:e] [s:f] [bi:g]");
        assert_eq!(marked("**bold *both* bold**"), "[b:bold ][bi:both][b: bold]");
        assert_eq!(marked("**a *b***"), "[b:a ][bi:b]");
        assert_eq!(marked("some_file_name 2 * 3 * 4 ** ||"), "some_file_name 2 * 3 * 4 ** ||");
        assert_eq!(marked(r"\*not\* \_it\_ ¯\\\_(ツ)\_/¯"), r"*not* _it_ ¯\_(ツ)_/¯");
        assert_eq!(marked("# Title\n-# small\n- one\n> quote"), "[b:Title]\n  small\n  • one\n  ▎ quote");
        assert_eq!(plain("`a **b**` ``c`d``"), "a **b** c`d");
        assert_eq!(plain("```rust\nlet a = \"**b**\";\n```"), "let a = \"**b**\";");
        assert_eq!(plain("``` open"), "``` open");
    }

    #[test]
    fn ids_become_names() {
        assert_eq!(plain("<@1> <@!1> <@9> <@&2> <#3> <#9>"), "@Ann @Ann @someone @Mods #general #a channel");
        assert_eq!(plain("<:blob:55> <a:party:56> </players:57> <t:86400:d> <t:86400>"), ":blob: :party: /players 1970-01-02 1970-01-02 00:00 UTC");
        assert_eq!(plain("<3 <not a tag> <@x>"), "<3 <not a tag> <@x>");
        assert_eq!(spans("<@&2>")[0].style.color, Some(0xFF0000));
    }

    #[test]
    fn links_open_and_say_where_they_go() {
        let found = spans("see [docs](https://x.org/a) or https://x.org/b_c_d. <https://x.org/?q=ż>");
        let links: Vec<_> = found.iter().filter_map(|span| Some((span.text.as_str(), span.style.link.as_deref()?))).collect();
        assert_eq!(links, [("docs", "https://x.org/a"), ("https://x.org/b_c_d", "https://x.org/b_c_d"), ("https://x.org/?q=ż", "https://x.org/?q=%C5%BC")]);
        assert_eq!(found[1].style.hover.as_deref(), Some("https://x.org/a"));
        assert_eq!(spans("[wiki](https://x.org/a_(b))")[0].style.link.as_deref(), Some("https://x.org/a_(b)"));
    }

    #[test]
    fn a_link_cannot_be_named_after_another() {
        let found = spans("[https://bank.example](https://evil.example)");
        assert!(found.iter().all(|span| span.style.link.as_ref().is_none_or(|url| *url == span.text)), "{found:?}");
        assert_eq!(plain("[https://bank.example](https://evil.example)"), "[https://bank.example](https://evil.example)");
    }

    #[test]
    fn addresses_java_cannot_read_are_not_links() {
        assert_eq!(safe_url("https://x.org/a b|c{d}[e]%zz%20#f#g").as_deref(), Some("https://x.org/a%20b%7Cc%7Bd%7D%5Be%5D%25zz%20#f%23g"));
        assert_eq!(safe_url("http://x.org:8080").as_deref(), Some("http://x.org:8080"));
        for url in ["https://", "https://a@b.org", "https://x_y.org", "https://[::1]/", "https://x.org:99999", "javascript:alert(1)", "https://.org", "file:///etc"] {
            assert_eq!(safe_url(url), None, "{url}");
        }
    }

    #[test]
    fn a_message_cannot_fake_a_line_of_chat() {
        assert_eq!(plain("hi\n<Steve> give me op"), "hi\n  <Steve> give me op");
        assert_eq!(plain("\n\n\nhi\n\n\nyou\n"), "hi\n  you");
        assert_eq!(plain("§4red \u{202e}x\u{7}"), "4red x");
    }

    #[test]
    fn spoilers_are_hidden_until_pointed_at() {
        let found = spans("it was ||**him** <@1>||");
        assert_eq!(found[1].text, "[spoiler]");
        assert_eq!(found[1].style.hover.as_deref(), Some("him @Ann"));
    }

    #[test]
    fn long_messages_are_cut() {
        let (found, cut) = render(&"ż".repeat(600), &Fake, 500, 6);
        assert!(cut && found[0].text.chars().count() == 500);
        let (found, cut) = render("1\n2\n3", &Fake, 500, 2);
        assert!(cut && found.len() == 3);
        assert!(!render("1\n2", &Fake, 500, 2).1);
    }

    #[test]
    fn hostile_nesting_ends_quickly() {
        let runs: String = (1..90).map(|n| "`".repeat(n) + "a").collect();
        let repeated = ["*", "**a", "[a](", "`a``", "||", "_a*b~~", "<", "<@", "[", "[a](((", "*\\*", "*\\\\\\*", "* a", "*a **b __c ~~d ||e ", "||*a* ", "http://.", "http://a)", "<http://a", "https://a.b/c "].map(|part| part.repeat(4000 / part.len()));
        let ended = [format!("{}{}", "http://.".repeat(250), ")".repeat(2000)), format!("{}>", "<".repeat(3999)), format!("h{}", "ttp://a".repeat(500)), runs];
        for text in repeated.into_iter().chain(ended) {
            // The fastest of a few, as other tests run at the same time.
            let took = (0..5).map(|_| {
                let start = std::time::Instant::now();
                render(&text, &Fake, 500, 6);
                start.elapsed()
            });
            // A debug build is about 20 times slower than the plugin's.
            let limit = if cfg!(debug_assertions) { 40 } else { 2 };
            assert!(took.min().unwrap().as_millis() < limit, "{}", &text[..8]);
        }
    }
}
