//! Requests to Discord's HTTP API: one at a time on each route, held back by the limits its answers
//! state, and tried again when it's down.

use std::collections::{HashMap, VecDeque};

use calcite_nbt::Tag;

/// The most answers to people on Discord that wait. Anyone can ask for them, any number of times.
const MAX_WAITING: usize = 200;
const MAX_BACKOFF_MS: i64 = 60_000;
const MAX_ROUTES: usize = 64;

#[derive(Clone, Debug, PartialEq)]
pub struct Request<K> {
    /// What the answer is for.
    pub kind: K,
    pub method: &'static str,
    /// The path under the API's address, with its query.
    pub path: String,
    pub body: Option<String>,
    /// Requests of one route run in order. Discord limits each on its own.
    pub route: String,
    /// Whether it needs the bot's token. A webhook's or an interaction's address holds its own.
    pub bot: bool,
    /// When there's no use in sending it any more.
    pub expires: i64,
}

#[derive(Debug, PartialEq)]
pub struct Answer {
    pub status: u16,
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}

impl Answer {
    /// The result of the host's HTTP call, or what went wrong with it.
    pub fn read(result: Option<Tag>) -> Result<Answer, String> {
        let Some(mut result) = result else { return Err("no answer".into()) };
        if result.int("ok") != Some(1) {
            return Err(result.text("error").unwrap_or("no reason given").to_owned());
        }
        let status = result.int("status").and_then(|status| u16::try_from(status).ok()).unwrap_or(0);
        let headers = match result.get("headers") {
            Some(Tag::List(items)) => items.iter().filter_map(|item| Some((item.text("name")?.to_ascii_lowercase(), item.text("value")?.to_owned()))).collect(),
            _ => Vec::new(),
        };
        let Tag::Map(entries) = &mut result else { return Err("no answer".into()) };
        let body = entries.iter_mut().find_map(|(name, value)| match value {
            Tag::Bytes(bytes) if name == "body" => Some(std::mem::take(bytes)),
            _ => None,
        });
        Ok(Answer { status, headers, body: body.unwrap_or_default() })
    }

    fn header(&self, name: &str) -> Option<&str> {
        self.headers.iter().find(|(key, _)| key == name).map(|(_, value)| value.as_str())
    }

    fn seconds(&self, name: &str) -> Option<i64> {
        milliseconds(self.header(name)?.trim().parse().ok()?)
    }

    pub fn json(&self) -> serde_json::Value {
        serde_json::from_slice(&self.body).unwrap_or_default()
    }

    /// The error in words, such as `403 Missing Permissions`.
    pub fn problem(&self) -> String {
        let json = self.json();
        format!("{} {}", self.status, json["message"].as_str().unwrap_or("with no reason")).chars().take(200).collect()
    }
}

/// A wait that an answer states in seconds, of a day at most.
fn milliseconds(seconds: f64) -> Option<i64> {
    (seconds.is_finite() && seconds >= 0.0).then(|| (seconds.min(86_400.0) * 1000.0).ceil() as i64)
}

/// What became of a request.
#[derive(Debug, PartialEq)]
pub enum Outcome<K> {
    Done(Request<K>, Answer),
    /// Discord said no, and would again.
    Failed(Request<K>, Answer),
    /// It's waiting for its next try. The reason is given for the first of a row of failures.
    Again(Option<String>),
}

#[derive(Default)]
struct Route {
    busy: bool,
    ready_at: i64,
    failures: u32,
    bucket: Option<String>,
}

/// How much of a limit is left, as an answer said.
#[derive(Default)]
struct Bucket {
    left: usize,
    resets_at: i64,
    ready_at: i64,
}

pub struct Rest<K> {
    waiting: VecDeque<Request<K>>,
    sent: HashMap<u64, Request<K>>,
    routes: HashMap<String, Route>,
    /// When each bucket, which several routes can share, has room again.
    buckets: HashMap<String, Bucket>,
    /// When the limit on all of the bot's requests ends.
    ready_at: i64,
}

impl<K> Default for Rest<K> {
    fn default() -> Self {
        Rest { waiting: VecDeque::new(), sent: HashMap::new(), routes: HashMap::new(), buckets: HashMap::new(), ready_at: 0 }
    }
}

impl<K> Rest<K> {
    /// Queues a request. Past `MAX_WAITING`, one that expires is dropped. The others are chat and what
    /// the bridge can't work without, and it limits those itself.
    pub fn push(&mut self, request: Request<K>) {
        let expires = |request: &Request<K>| request.expires != i64::MAX;
        if !expires(&request) || self.waiting.iter().filter(|request| expires(request)).count() < MAX_WAITING {
            self.waiting.push_back(request);
        }
    }

    /// Queues a request in place of one for the same thing that still waits.
    pub fn renew(&mut self, request: Request<K>)
    where
        K: PartialEq,
    {
        self.waiting.retain(|waiting| waiting.kind != request.kind);
        self.waiting.push_back(request);
    }

    /// Whether a request of a kind that `wanted` picks is under way or waiting.
    pub fn any(&self, wanted: impl Fn(&K) -> bool) -> bool {
        self.waiting.iter().chain(self.sent.values()).any(|request| wanted(&request.kind))
    }

    pub fn len(&self) -> usize {
        self.waiting.len() + self.sent.len()
    }

    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }

    /// Whether nothing on `route` is under way or waiting.
    pub fn idle(&self, route: &str) -> bool {
        self.routes.get(route).is_none_or(|route| !route.busy) && !self.waiting.iter().any(|request| request.route == route)
    }

    /// Whether a request on `route` could go out now.
    pub fn ready(&self, route: &str, now: i64) -> bool {
        self.idle(route) && self.routes.get(route).is_none_or(|route| self.has_room(route, now))
    }

    fn has_room(&self, route: &Route, now: i64) -> bool {
        let bucket = route.bucket.as_ref().and_then(|bucket| self.buckets.get(bucket));
        !route.busy && now >= route.ready_at && bucket.is_none_or(|bucket| now >= bucket.ready_at)
    }

    fn open(&self, request: &Request<K>, now: i64) -> bool {
        let global = !request.bot || now >= self.ready_at;
        global && self.routes.get(&request.route).is_none_or(|route| self.has_room(route, now))
    }

    /// The next request that may go out now. `sent` or `unsent` has to follow.
    pub fn next(&mut self, now: i64) -> Option<Request<K>> {
        self.waiting.retain(|request| request.expires > now);
        let mut passed: Vec<&str> = Vec::new();
        let at = self.waiting.iter().position(|request| {
            // A route's later requests stay behind its first.
            let first = !passed.contains(&request.route.as_str());
            passed.push(&request.route);
            first && self.open(request, now)
        })?;
        self.waiting.remove(at)
    }

    pub fn sent(&mut self, op: u64, request: Request<K>) {
        self.routes.entry(request.route.clone()).or_default().busy = true;
        self.sent.insert(op, request);
    }

    /// The operations that are under way.
    pub fn under_way(&self) -> impl Iterator<Item = u64> {
        self.sent.keys().copied()
    }

    /// What the request of an operation is for.
    pub fn kind(&self, op: u64) -> Option<&K> {
        self.sent.get(&op).map(|request| &request.kind)
    }

    /// Forgets a route with what waits on it, instead of trying again.
    pub fn abandon(&mut self, route: &str) {
        self.waiting.retain(|request| request.route != route);
        self.routes.remove(route);
    }

    /// The host didn't take the request, so it waits a while.
    pub fn unsent(&mut self, request: Request<K>, now: i64) {
        self.routes.entry(request.route.clone()).or_default().ready_at = now + 1000;
        self.waiting.push_front(request);
    }

    /// Takes out the waiting requests that `wanted` picks.
    pub fn take(&mut self, wanted: impl Fn(&K) -> bool) -> Vec<Request<K>> {
        let (taken, rest): (VecDeque<_>, _) = std::mem::take(&mut self.waiting).into_iter().partition(|request| wanted(&request.kind));
        self.waiting = rest;
        taken.into()
    }

    /// Forgets what's waiting and what's under way but for the kinds that `keep` picks, and gives the
    /// operations to cancel.
    pub fn clear(&mut self, keep: impl Fn(&K) -> bool) -> Vec<u64> {
        self.waiting.retain(|request| keep(&request.kind));
        let gone: Vec<_> = self.sent.extract_if(|_, request| !keep(&request.kind)).collect();
        for (_, request) in &gone {
            self.routes.entry(request.route.clone()).or_default().busy = false;
        }
        gone.into_iter().map(|(op, _)| op).collect()
    }

    /// Forgets the routes and buckets that no longer hold anything back, once there are many. Each
    /// slash command has a route of its own.
    fn prune(&mut self, now: i64) {
        if self.routes.len() > MAX_ROUTES {
            self.buckets.retain(|_, bucket| bucket.resets_at > now);
            let buckets = &self.buckets;
            self.routes.retain(|_, route| route.busy || route.failures > 0 || route.ready_at > now || route.bucket.as_ref().is_some_and(|bucket| buckets.contains_key(bucket)));
        }
    }

    /// Takes in an answer. None for an operation that isn't one of its requests.
    pub fn answered(&mut self, op: u64, now: i64, answer: Result<Answer, String>) -> Option<Outcome<K>> {
        let request = self.sent.remove(&op)?;
        self.prune(now);
        let route = self.routes.entry(request.route.clone()).or_default();
        route.busy = false;
        let backoff = |failures: u32| (1000 << failures.min(6)).min(MAX_BACKOFF_MS);
        let answer = match answer {
            Ok(answer) => answer,
            Err(problem) => {
                route.failures += 1;
                route.ready_at = now + backoff(route.failures);
                let first = (route.failures == 1).then_some(problem);
                self.waiting.push_front(request);
                return Some(Outcome::Again(first));
            }
        };
        if let Some(bucket) = answer.header("x-ratelimit-bucket") {
            // A bucket is counted apart for each channel, server or webhook.
            let major = request.path.split(['/', '?']).skip(1).take(2).collect::<Vec<_>>().join("/");
            let key = format!("{bucket} {major}");
            let count = |name: &str| answer.header(name).and_then(|count| count.parse::<usize>().ok());
            if let Some(left) = count("x-ratelimit-remaining") {
                let resets_at = now + answer.seconds("x-ratelimit-reset-after").unwrap_or(1000);
                // The last one is kept for a server that stops, which can't wait.
                let spare = usize::from(count("x-ratelimit-limit").is_some_and(|limit| limit > 2));
                self.buckets.insert(key.clone(), Bucket { left, resets_at, ready_at: if left <= spare { resets_at } else { 0 } });
            }
            route.bucket = Some(key);
        }
        if answer.status == 429 {
            let wait = answer.seconds("retry-after").or_else(|| answer.json()["retry_after"].as_f64().and_then(milliseconds)).unwrap_or(5000);
            let global = answer.header("x-ratelimit-global").is_some() || answer.header("x-ratelimit-scope") == Some("global");
            // A little more than it asks, as its clock and the server's differ.
            let until = now + wait + 100;
            if global && request.bot { self.ready_at = until } else { route.ready_at = until }
            self.waiting.push_front(request);
            return Some(Outcome::Again(None));
        }
        if answer.status >= 500 || answer.status == 0 {
            route.failures += 1;
            route.ready_at = now + backoff(route.failures);
            let first = (route.failures == 1).then(|| answer.problem());
            self.waiting.push_front(request);
            return Some(Outcome::Again(first));
        }
        route.failures = 0;
        Some(if (200..300).contains(&answer.status) { Outcome::Done(request, answer) } else { Outcome::Failed(request, answer) })
    }

    /// How many requests `route` can take at once now, as far as is known.
    pub fn room(&self, route: &str, now: i64) -> usize {
        let Some(route) = self.routes.get(route) else { return 1 };
        let bucket = route.bucket.as_ref().and_then(|bucket| self.buckets.get(bucket));
        // Webhooks take 5 in 2 seconds. A bucket that was reset has at least that.
        let left = bucket.map_or(1, |bucket| if now >= bucket.resets_at { 5 } else { bucket.left });
        left.saturating_sub(route.busy.into())
    }

    /// Whether requests on `route` have been failing for reasons that may pass.
    pub fn failing(&self, route: &str) -> bool {
        self.routes.get(route).is_some_and(|route| route.failures > 0)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_abandoned_route_leaves_nothing_behind() {
        let mut rest = Rest::default();
        rest.push(request(1, "a"));
        rest.push(request(2, "b"));
        let sent = rest.next(0).unwrap();
        rest.sent(7, sent);
        assert_eq!((rest.kind(7), rest.kind(8)), (Some(&1), None));
        assert!(matches!(rest.answered(7, 0, answer(500, &[])), Some(Outcome::Again(_))));
        rest.abandon("a");
        assert!(rest.idle("a") && !rest.failing("a"));
        assert_eq!(rest.next(i64::MAX - 1).map(|request| request.kind), Some(2));
        assert!(rest.next(i64::MAX - 1).is_none());
    }

    fn request(kind: u32, route: &str) -> Request<u32> {
        Request { kind, method: "POST", path: format!("/channels/{route}/messages"), body: None, route: route.into(), bot: true, expires: i64::MAX }
    }

    fn answer(status: u16, headers: &[(&str, &str)]) -> Result<Answer, String> {
        Ok(Answer { status, headers: headers.iter().map(|(k, v)| (k.to_string(), v.to_string())).collect(), body: br#"{"message":"Nope"}"#.to_vec() })
    }

    fn kinds(rest: &mut Rest<u32>, now: i64) -> Vec<u32> {
        let mut kinds = Vec::new();
        while let Some(request) = rest.next(now) {
            kinds.push(request.kind);
            rest.sent(request.kind.into(), request);
        }
        kinds
    }

    #[test]
    fn a_route_sends_one_at_a_time_in_order() {
        let mut rest = Rest::default();
        for (kind, route) in [(1, "a"), (2, "a"), (3, "b")] {
            rest.push(request(kind, route));
        }
        assert_eq!(kinds(&mut rest, 0), [1, 3]);
        assert!(!rest.idle("a"));
        assert!(matches!(rest.answered(1, 10, answer(200, &[])), Some(Outcome::Done(..))));
        assert_eq!(kinds(&mut rest, 10), [2]);
        assert_eq!(rest.answered(99, 10, answer(200, &[])), None);
    }

    #[test]
    fn a_429_waits_as_long_as_it_says_and_keeps_its_place() {
        let mut rest = Rest::default();
        rest.push(request(1, "a"));
        rest.push(request(2, "a"));
        rest.push(request(3, "b"));
        assert_eq!(kinds(&mut rest, 0), [1, 3]);
        assert_eq!(rest.answered(1, 0, answer(429, &[("retry-after", "2.5")])), Some(Outcome::Again(None)));
        rest.answered(3, 0, answer(200, &[]));
        assert!(kinds(&mut rest, 2500).is_empty());
        assert_eq!(kinds(&mut rest, 2600), [1]);
    }

    #[test]
    fn a_global_limit_stops_everything_the_token_is_used_for() {
        let mut rest = Rest::default();
        rest.push(request(1, "a"));
        rest.push(request(2, "b"));
        rest.push(Request { bot: false, ..request(3, "hook") });
        let first = rest.next(0).unwrap();
        rest.sent(1, first);
        rest.answered(1, 0, answer(429, &[("retry-after", "1"), ("x-ratelimit-global", "true")]));
        assert_eq!(kinds(&mut rest, 500), [3]);
        assert_eq!(kinds(&mut rest, 1100), [1, 2]);
    }

    #[test]
    fn an_empty_bucket_is_waited_out_on_every_route_that_shares_it() {
        let mut rest = Rest::default();
        let limits = [("x-ratelimit-bucket", "abc"), ("x-ratelimit-remaining", "0"), ("x-ratelimit-reset-after", "1.5")];
        for kind in [1, 2] {
            rest.push(Request { route: format!("route {kind}"), ..request(kind, "5") });
        }
        assert_eq!(kinds(&mut rest, 0), [1, 2]);
        rest.answered(1, 0, answer(200, &limits[..1]));
        rest.answered(2, 0, answer(200, &limits));
        rest.push(Request { route: "route 1".into(), ..request(3, "5") });
        assert!(kinds(&mut rest, 1499).is_empty());
        assert_eq!(kinds(&mut rest, 1500), [3]);
    }

    #[test]
    fn the_last_of_a_bucket_is_kept_for_a_stopping_server() {
        let mut rest = Rest::default();
        let limits = |left| [("x-ratelimit-bucket", "abc"), ("x-ratelimit-limit", "5"), ("x-ratelimit-remaining", left), ("x-ratelimit-reset-after", "2")];
        for kind in [1, 2, 3] {
            rest.push(request(kind, "a"));
        }
        assert_eq!((rest.room("a", 0), kinds(&mut rest, 0)), (1, vec![1]));
        rest.answered(1, 0, answer(200, &limits("3")));
        assert_eq!((rest.room("a", 0), kinds(&mut rest, 0), rest.room("a", 0)), (3, vec![2], 2));
        rest.answered(2, 0, answer(200, &limits("1")));
        assert_eq!((rest.room("a", 1999), kinds(&mut rest, 1999)), (1, vec![]));
        assert_eq!((rest.room("a", 2000), kinds(&mut rest, 2000)), (5, vec![3]));
    }

    #[test]
    fn it_tries_again_while_discord_is_down_but_not_after_a_refusal() {
        let mut rest = Rest::default();
        rest.push(request(1, "a"));
        let mut now = 0;
        for failure in 0..10 {
            assert_eq!(kinds(&mut rest, now), [1]);
            let failed = if failure % 2 == 0 { Err("refused".into()) } else { answer(503, &[]) };
            let Some(Outcome::Again(reason)) = rest.answered(1, now, failed) else { panic!() };
            assert_eq!(reason.is_some(), failure == 0);
            assert!(kinds(&mut rest, now + 1999).is_empty());
            now += 60_000;
        }
        assert!(rest.failing("a"));
        kinds(&mut rest, now);
        let Some(Outcome::Failed(_, answer)) = rest.answered(1, now, answer(403, &[])) else { panic!() };
        assert_eq!(answer.problem(), "403 Nope");
        assert!(rest.is_empty() && !rest.failing("a"));
    }

    #[test]
    fn a_wait_of_any_size_is_read() {
        for (body, ready) in [(r#"{"retry_after": 1e300}"#, 86_400_100), (r#"{"retry_after": -1}"#, 5100), (r#"{"retry_after": 0.25}"#, 350)] {
            let mut rest = Rest::default();
            rest.push(request(1, "a"));
            kinds(&mut rest, 0);
            rest.answered(1, 0, Ok(Answer { status: 429, headers: Vec::new(), body: body.into() }));
            assert!(kinds(&mut rest, ready - 1).is_empty(), "{body}");
            assert_eq!(kinds(&mut rest, ready), [1]);
        }
    }

    #[test]
    fn routes_that_are_done_with_are_forgotten() {
        let mut rest = Rest::default();
        for kind in 0..1000 {
            rest.push(request(kind, &format!("reply {kind}")));
            kinds(&mut rest, 0);
            let limits = [("x-ratelimit-bucket", "abc"), ("x-ratelimit-remaining", "1"), ("x-ratelimit-reset-after", "1")];
            rest.answered(kind.into(), i64::from(kind) * 5000, answer(200, &limits));
        }
        assert!(rest.routes.len() <= MAX_ROUTES + 2 && rest.buckets.len() <= MAX_ROUTES + 2);
    }

    #[test]
    fn a_message_under_way_outlives_a_reload() {
        let mut rest = Rest::default();
        for (kind, route) in [(1, "a"), (1, "a"), (2, "b"), (2, "b")] {
            rest.push(request(kind, route));
        }
        assert_eq!(kinds(&mut rest, 0), [1, 2]);
        assert_eq!(rest.clear(|&kind| kind == 1), [2]);
        assert!(!rest.idle("a") && rest.idle("b"));
        rest.answered(1, 0, answer(200, &[]));
        assert_eq!(kinds(&mut rest, 0), [1]);
    }

    #[test]
    fn old_answers_and_too_many_are_dropped_but_nothing_else() {
        let mut rest = Rest::default();
        rest.push(Request { expires: 3000, ..request(1, "a") });
        assert!(kinds(&mut rest, 3000).is_empty());
        for kind in 0..300 {
            rest.push(Request { expires: 3000, ..request(kind, "a") });
            rest.push(request(1000 + kind, "b"));
        }
        assert_eq!(rest.take(|&kind| kind < 1000).len(), 200);
        assert_eq!(rest.len(), 300);
    }

    #[test]
    fn a_renewed_request_takes_the_place_of_the_one_that_waits() {
        let mut rest = Rest::default();
        rest.push(request(1, "a"));
        assert_eq!(kinds(&mut rest, 0), [1]);
        for body in ["old", "new"] {
            rest.renew(Request { body: Some(body.into()), ..request(1, "a") });
        }
        // One that's under way stays.
        assert_eq!(rest.len(), 2);
        rest.answered(1, 0, answer(200, &[]));
        assert_eq!(rest.next(0).and_then(|request| request.body).as_deref(), Some("new"));
        assert!(rest.is_empty());
    }

    #[test]
    fn the_hosts_result_is_read() {
        let header = Tag::map([("name", Tag::str("Retry-After")), ("value", Tag::str("1"))]);
        let result = Tag::map([("ok", Tag::Byte(1)), ("status", Tag::Int(429)), ("headers", Tag::List(vec![header])), ("body", Tag::Bytes(b"{}".to_vec()))]);
        assert_eq!(Answer::read(Some(result)), Ok(Answer { status: 429, headers: vec![("retry-after".into(), "1".into())], body: b"{}".to_vec() }));
        assert_eq!(Answer::read(Some(Tag::map([("ok", Tag::Byte(0)), ("error", Tag::str("refused"))]))), Err("refused".into()));
        assert_eq!(Answer::read(None), Err("no answer".into()));
    }
}
