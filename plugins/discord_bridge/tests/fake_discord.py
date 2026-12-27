"""The parts of Discord the bridge uses, on localhost: a gateway that speaks ETF and the HTTP API.

It refuses what Discord refuses, keeps what it was sent, and can be told to fail in the ways Discord
does. Nothing here contacts the real one."""

import json
import re
import struct
import threading
import time
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from websockets.exceptions import ConnectionClosed
from websockets.sync.server import serve

from mc import wait

TOKEN = "FAKE-TOKEN.not-real.for-tests-only"
APP, BOT = 900000000000000001, 900000000000000002
GUILD, CHANNEL, EVENTS, THREAD = 100000000000000001, 200000000000000001, 200000000000000002, 200000000000000003
MODS, ADMINS, ANN = 300000000000000001, 300000000000000002, 400000000000000001


class Id(int):
    """A snowflake: a number in ETF and a string in JSON, as Discord sends them."""


def etf(value):
    if value is None or isinstance(value, bool):
        name = {None: b"nil", True: b"true", False: b"false"}[value]
        return b"s" + bytes([len(name)]) + name
    if isinstance(value, int):
        if 0 <= value < 256:
            return b"a" + bytes([value])
        if -(2**31) <= value < 2**31:
            return b"b" + struct.pack(">i", value)
        data = abs(value).to_bytes((abs(value).bit_length() + 7) // 8, "little")
        return b"n" + bytes([len(data), value < 0]) + data
    if isinstance(value, float):
        return b"F" + struct.pack(">d", value)
    if isinstance(value, str):
        data = value.encode()
        return b"m" + struct.pack(">I", len(data)) + data
    if isinstance(value, (list, tuple)):
        return b"l" + struct.pack(">I", len(value)) + b"".join(map(etf, value)) + b"j" if value else b"j"
    # Discord's keys are atoms, not strings.
    pairs = b"".join(b"s" + bytes([len(key)]) + key.encode() + etf(item) for key, item in value.items())
    return b"t" + struct.pack(">I", len(value)) + pairs


def read_etf(data):
    assert data[0] == 131, "not ETF"
    value, end = _term(data, 1)
    assert end == len(data)
    return value


def _term(data, at):
    kind, at = chr(data[at]), at + 1
    if kind == "a":
        return data[at], at + 1
    if kind == "b":
        return struct.unpack_from(">i", data, at)[0], at + 4
    if kind == "F":
        return struct.unpack_from(">d", data, at)[0], at + 8
    if kind == "n":
        size = data[at]
        number = int.from_bytes(data[at + 2 : at + 2 + size], "little")
        return -number if data[at + 1] else number, at + 2 + size
    if kind in "swdv":
        size, at = (data[at], at + 1) if kind in "sw" else (struct.unpack_from(">H", data, at)[0], at + 2)
        name = data[at : at + size].decode()
        return {"nil": None, "null": None, "true": True, "false": False}.get(name, name), at + size
    if kind == "j":
        return [], at
    count, at = struct.unpack_from(">I", data, at)[0], at + 4
    if kind == "m":
        return data[at : at + count].decode(), at + count
    if kind == "l":
        items = []
        for _ in range(count):
            item, at = _term(data, at)
            items.append(item)
        assert chr(data[at]) == "j"
        return items, at + 1
    assert kind == "t", f"ETF term {kind!r}"
    out = {}
    for _ in range(count):
        # Discord closes the connection with 4002 for a key that isn't a string.
        assert chr(data[at]) == "m", "a key isn't a binary"
        key, at = _term(data, at)
        out[key], at = _term(data, at)
    return out, at


class FakeDiscord:
    def __init__(self, port, heartbeat=1000):
        self.port, self.heartbeat = port, heartbeat
        self.api = f"http://127.0.0.1:{port}/api/v10"
        self.lock = threading.RLock()
        self.channels = {
            CHANNEL: {"id": Id(CHANNEL), "guild_id": Id(GUILD), "type": 0, "name": "game-chat", "topic": None, "parent_id": None},
            EVENTS: {"id": Id(EVENTS), "guild_id": Id(GUILD), "type": 0, "name": "events", "topic": None, "parent_id": None},
            THREAD: {"id": Id(THREAD), "guild_id": Id(GUILD), "type": 11, "name": "a thread", "parent_id": Id(CHANNEL)},
        }
        self.roles = [
            {"id": Id(GUILD), "name": "@everyone", "color": 0, "position": 0},
            {"id": Id(MODS), "name": "Mods", "color": 0xE67E22, "position": 5},
            {"id": Id(ADMINS), "name": "Admins", "color": 0, "position": 9},
        ]
        self.webhooks = {}
        self.messages, self.replies, self.requests, self.problems = [], [], [], []
        self.commands = {}
        # The accounts Mojang has, by their names in lowercase, and the status it fails with.
        self.accounts, self.accounts_fail = {}, None
        # Answers to slash commands that are still to come, by the interaction's token.
        self.pending = {}
        self.answers = Counter()
        self.manage_webhooks = self.manage_channels = self.send = True
        self.token_ok = self.intents_ok = True
        # Requests fail with this status while it's set, or go unanswered when it's 0.
        self.fail = None
        # (how many requests, in how many seconds) each webhook takes.
        self.limit = (5, 2.0)
        self.used = {}
        # The seconds a limit on the whole bot goes on for, once, from the next request.
        self.global_limit = None
        self.sessions, self.socket, self.session = {}, None, None
        # Whether the socket has a session, and so gets events as they happen.
        self.live = False
        self.identifies, self.resumes, self.beats, self.presences, self.closes = [], [], 0, [], []
        self.answer_beats = True
        self.next_id = 700000000000000000
        self.http = self.gateway = None

    # --- running -----------------------------------------------------------------------------------

    def start(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_):
                pass

            def handle_any(self):
                fake.answer(self)

            do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = handle_any

        class Http(ThreadingHTTPServer):
            allow_reuse_address = daemon_threads = True

        self.http = Http(("127.0.0.1", self.port), Handler)
        self.gateway = serve(self.connected, "127.0.0.1", self.port + 1, compression=None, max_size=4096)
        for server in (self.http, self.gateway):
            threading.Thread(target=server.serve_forever, daemon=True).start()
        return self

    def stop(self):
        self.drop()
        for server in (self.http, self.gateway):
            if server:
                server.shutdown()
        if self.http:
            self.http.server_close()
        self.http = self.gateway = None

    def __enter__(self):
        return self.start()

    def __exit__(self, *_):
        self.stop()

    def new_id(self):
        with self.lock:
            self.next_id += 1
            return self.next_id

    # --- the gateway -------------------------------------------------------------------------------

    def connected(self, socket):
        path = socket.request.path
        if path != "/?v=10&encoding=etf":
            self.problems.append(f"the gateway was opened at {path}")
        self.socket, self.live, session = socket, False, None

        def send(op, data=None, **more):
            socket.send(b"\x83" + etf({"op": op, "d": data, "s": None, "t": None} | more))

        try:
            send(10, {"heartbeat_interval": self.heartbeat, "_trace": ["fake"]})
            for frame in socket:
                if isinstance(frame, str):
                    self.problems.append("ETF came in a text frame")
                    return socket.close(4002, "Error while decoding payload.")
                payload = read_etf(frame)
                op, data = payload["op"], payload["d"]
                if op == 1:
                    self.beats += 1
                    if self.answer_beats:
                        send(11)
                elif op == 2:
                    self.identifies.append(data)
                    if data["token"] != TOKEN or not self.token_ok:
                        return socket.close(4004, "Authentication failed.")
                    shard = data.get("shard", [0, 1])
                    # Discord refuses a null too.
                    if not (isinstance(shard, list) and len(shard) == 2 and all(type(n) is int for n in shard) and 0 <= shard[0] < shard[1]):
                        self.problems.append(f"the shard was {shard}")
                        return socket.close(4010, "Invalid shard.")
                    if not self.intents_ok:
                        return socket.close(4014, "Disallowed intent(s).")
                    session = f"session-{self.new_id()}"
                    self.sessions[session] = []
                    self.session, self.live = session, True
                    ready = {
                        "v": 10, "user": {"id": Id(BOT), "username": "bridge", "bot": True}, "session_id": session, "guilds": [],
                        "resume_gateway_url": f"ws://127.0.0.1:{self.port + 1}", "application": {"id": Id(APP), "flags": 0},
                    }
                    self.dispatch("READY", ready)
                elif op == 6:
                    self.resumes.append(data)
                    if data["session_id"] not in self.sessions:
                        send(9, False)
                        continue
                    session = self.session = data["session_id"]
                    with self.lock:
                        for missed in self.sessions[session][data["seq"] :]:
                            socket.send(missed)
                        self.live = True
                        self.dispatch("RESUMED", {})
                elif op == 3:
                    self.presences.append(data)
                else:
                    self.problems.append(f"opcode {op} came")
        except ConnectionClosed:
            pass
        except AssertionError as error:
            self.problems.append(str(error))
            socket.close(4002, "Error while decoding payload.")
        finally:
            code = socket.protocol.close_rcvd.code if socket.protocol.close_rcvd else None
            self.closes.append(code)
            # A client that closes with 1000 or 1001 ends its session.
            if code in (1000, 1001):
                with self.lock:
                    # The session goes with the socket that has it, not with an older one.
                    if self.socket is socket:
                        self.sessions.pop(session, None)
            if self.socket is socket:
                self.socket = None

    def dispatch(self, name, data):
        """Sends an event, or keeps it for a resume while nothing is connected."""
        with self.lock:
            log = self.sessions.get(self.session)
            if log is None:
                return
            frame = b"\x83" + etf({"op": 0, "d": data, "s": len(log) + 1, "t": name})
            log.append(frame)
            if self.socket and self.live:
                try:
                    self.socket.send(frame)
                except ConnectionClosed:
                    pass

    def op(self, op, data=None):
        self.socket.send(b"\x83" + etf({"op": op, "d": data, "s": None, "t": None}))

    def drop(self, code=None, reason=""):
        """Ends the gateway's connection, by cutting it when there's no code."""
        socket, self.socket = self.socket, None
        if socket and code:
            socket.close(code, reason)
        elif socket:
            socket.close_socket()

    def say(self, content="", channel=CHANNEL, author=None, kind="MESSAGE_CREATE", **more):
        """Someone writes in a channel. Gives the message's ID."""
        author = {"id": Id(ANN), "username": "ann_1", "global_name": "Ann", "discriminator": "0", "avatar": None} | (author or {})
        message = {
            "id": Id(more.pop("id", None) or self.new_id()), "channel_id": Id(channel), "guild_id": Id(GUILD), "type": 0, "content": content, "tts": False,
            "pinned": False, "author": author, "timestamp": "2026-12-26T03:00:00.000000+00:00", "edited_timestamp": None,
            "mention_everyone": False, "mentions": [], "mention_roles": [], "attachments": [], "embeds": [], "components": [], "flags": 0,
            "member": {"roles": [Id(MODS)], "nick": None, "joined_at": "2024-01-01T00:00:00.000000+00:00", "deaf": False, "mute": False, "flags": 0, "premium_since": None, "pending": False, "avatar": None, "banner": None, "communication_disabled_until": None},
        } | more
        self.dispatch(kind, message)
        return message["id"]

    def interact(self, command, options=None, roles=(), guild=GUILD, permissions=0):
        """Someone uses a slash command. Gives the answer's text and whether only they see it."""
        id_, before = self.new_id(), len(self.replies)
        self.dispatch("INTERACTION_CREATE", {
            "id": Id(id_), "application_id": Id(APP), "type": 2, "token": f"interaction-{id_}", "version": 1, "guild_id": Id(guild), "channel_id": Id(CHANNEL),
            "channel": {"id": Id(CHANNEL), "type": 0}, "locale": "en-US", "guild_locale": "en-US", "app_permissions": "0", "entitlements": [],
            "authorizing_integration_owners": {}, "context": 0, "attachment_size_limit": 10485760,
            "data": {"id": Id(1000), "name": command, "type": 1, "guild_id": Id(guild), "options": [{"name": k, "type": 3, "value": v} for k, v in (options or {}).items()]},
            "member": {"user": {"id": Id(ANN), "username": "ann_1", "global_name": "Ann", "discriminator": "0", "avatar": None, "public_flags": 0}, "roles": [Id(role) for role in roles], "nick": None, "joined_at": "2024-01-01T00:00:00.000000+00:00", "deaf": False, "mute": False, "flags": 0, "permissions": str(permissions), "premium_since": None, "pending": False, "avatar": None, "communication_disabled_until": None},
        })
        reply = wait(lambda: self.replies[before:], 5, "no answer to the interaction")[0]
        return reply["data"]["content"], reply["data"].get("flags") == 64

    # --- the HTTP API ------------------------------------------------------------------------------

    def answer(self, request):
        body = request.rfile.read(int(request.headers.get("Content-Length") or 0))
        if self.fail == 0:
            request.close_connection = True
            return request.connection.close()
        path, _, query = request.path.removeprefix("/api/v10").partition("?")
        with self.lock:
            status, answer, headers = self.route(request.command, path, query, json.loads(body) if body else None, request.headers)
            self.answers[status] += 1
            self.requests.append((time.monotonic(), request.command, path, status))
        data = b"" if answer is None else json.dumps(answer, default=str).encode()
        data = re.sub(rb'": (\d{17,})(?=[,}\]])', rb'": "\1"', data)
        request.send_response(status)
        for name, value in ({"Content-Type": "application/json", "Content-Length": str(len(data))} | headers).items():
            request.send_header(name, value)
        request.end_headers()
        request.wfile.write(data)

    def route(self, method, path, query, body, headers):
        if self.fail:
            return self.fail, {"message": f"fake {self.fail}"}, {}
        agent = headers.get("User-Agent", "")
        if not re.match(r"DiscordBot \(https?://\S+, [\d.]+\)", agent):
            self.problems.append(f"the User-Agent is {agent!r}")
        public = path.startswith(("/webhooks/", "/interactions/", "/profiles/"))
        auth = headers.get("Authorization")
        if public and auth:
            self.problems.append(f"the token went to {path}")
        if not public:
            if auth != f"Bot {TOKEN}" or not self.token_ok:
                return 401, {"message": "401: Unauthorized", "code": 0}, {}
            if self.global_limit:
                wait_for, self.global_limit = self.global_limit, None
                return 429, {"message": "You are being rate limited.", "retry_after": wait_for, "global": True}, {"Retry-After": "1", "X-RateLimit-Global": "true", "X-RateLimit-Scope": "global"}
        words = path.strip("/").split("/")
        match (method, words):
            case "GET", ["gateway", "bot"]:
                return 200, {"url": f"ws://127.0.0.1:{self.port + 1}", "shards": 1, "session_start_limit": {"total": 1000, "remaining": 999, "reset_after": 0, "max_concurrency": 1}}, {}
            case "GET", ["guilds", _, "roles"]:
                return 200, self.roles, {}
            case "POST", ["applications", app, "guilds", guild, "commands"]:
                if app != str(APP) or not re.fullmatch(r"[-_\w]{1,32}", body["name"]) or not 1 <= len(body["description"]) <= 100:
                    return 400, {"message": "Invalid Form Body"}, {}
                self.commands[body["name"]] = body
                return 200, body, {}
            case "GET", ["profiles", name]:
                if self.accounts_fail:
                    return self.accounts_fail, None, {}
                found = self.accounts.get(name.lower())
                return (200, {"id": "0" * 32, "name": found}, {}) if found else (404, {"errorMessage": f"Couldn't find any profile with name {name}"}, {})
            case "POST", ["interactions", _, token, "callback"] if body["type"] == 5:
                self.pending[token] = body["data"]
                return 204, None, {}
            case "PATCH", ["webhooks", app, token, "messages", "@original"]:
                if app != str(APP) or token not in self.pending:
                    return 404, {"message": "Unknown Webhook", "code": 10015}, {}
                self.check_message(body)
                self.replies.append({"type": 4, "data": body | self.pending.pop(token)})
                return 200, {}, {}
            case "POST", ["interactions", _, _, "callback"]:
                self.check_message(body["data"])
                self.replies.append(body)
                return 204, None, {}
            case "GET", ["webhooks", id_, token]:
                hook = self.webhooks.get(int(id_))
                return (200, hook, {}) if hook and hook["token"] == token else (404, {"message": "Unknown Webhook", "code": 10015}, {})
            case "POST", ["webhooks", id_, token]:
                return self.execute(int(id_), token, query, body)
            case _, ["channels", id_, *_] if int(id_) not in self.channels:
                return 404, {"message": "Unknown Channel", "code": 10003}, {}
            case "GET", ["channels", id_]:
                return 200, self.channels[int(id_)], {}
            case "PATCH", ["channels", id_]:
                if not self.manage_channels:
                    return 403, {"message": "Missing Permissions", "code": 50013}, {}
                self.channels[int(id_)] |= body
                return 200, self.channels[int(id_)], {}
            case _, ["channels", id_, "webhooks"]:
                if not self.manage_webhooks:
                    return 403, {"message": "Missing Permissions", "code": 50013}, {}
                if self.channels[int(id_)]["type"] == 11:
                    return 400, {"message": "Cannot execute action on this channel type"}, {}
                if method == "GET":
                    return 200, [hook for hook in self.webhooks.values() if hook["channel_id"] == int(id_)], {}
                if not self.name_ok(body["name"]):
                    return 400, {"message": "Invalid Form Body"}, {}
                return 200, self.add_webhook(int(id_), APP, body["name"]), {}
            case "POST", ["channels", id_, "messages"]:
                if not self.send:
                    return 403, {"message": "Missing Permissions", "code": 50013}, {}
                if not self.check_message(body):
                    return 400, {"message": "Invalid Form Body", "code": 50035}, {}
                return 200, self.keep(int(id_), body, None), {}
        self.problems.append(f"{method} {path} isn't part of the API")
        return 404, {"message": "404: Not Found", "code": 0}, {}

    def add_webhook(self, channel, app=None, name="made by hand"):
        id_ = self.new_id()
        self.webhooks[id_] = {"id": Id(id_), "type": 1, "channel_id": Id(channel), "guild_id": Id(GUILD), "name": name, "application_id": app and Id(app), "token": f"hook-token-{id_}"}
        return self.webhooks[id_]

    @staticmethod
    def name_ok(name):
        return 1 <= len(name.strip()) <= 80 and not re.search("discord|clyde", name, re.I) and name.lower() not in ("everyone", "here")

    def check_message(self, body):
        """Whether Discord would take a message, by its documented limits."""
        content, embeds = body.get("content") or "", body.get("embeds") or []
        length = len(content.encode("utf-16-le")) // 2
        problem = None
        if length > 2000 or not (content.strip() or embeds) or len(embeds) > 10:
            problem = f"a message of {length} characters and {len(embeds)} embeds"
        for embed in embeds:
            if not 1 <= len(embed["author"]["name"]) <= 256:
                problem = "an embed's author has a bad name"
        for url in [body.get("avatar_url")] + [embed["author"].get("icon_url") for embed in embeds]:
            if url and not re.match(r"https?://\S+$", url):
                problem = f"a picture's address is {url!r}"
        if "allowed_mentions" not in body:
            problem = "a message doesn't say what it may mention"
        if problem:
            self.problems.append(problem)
        return problem is None

    def execute(self, id_, token, query, body):
        hook = self.webhooks.get(id_)
        if not hook or hook["token"] != token:
            return 404, {"message": "Unknown Webhook", "code": 10015}, {}
        count, seconds = self.limit
        now = time.monotonic()
        # A bucket fills up again all at once, when its reset comes.
        used, resets_at = self.used.get(id_, (0, 0))
        if now >= resets_at:
            used, resets_at = 0, now + seconds
        wait_for = resets_at - now
        headers = {"X-RateLimit-Bucket": "fakebucket", "X-RateLimit-Limit": str(count), "X-RateLimit-Reset-After": f"{wait_for:.3f}"}
        if used >= count:
            return 429, {"message": "You are being rate limited.", "retry_after": wait_for, "global": False}, headers | {"X-RateLimit-Remaining": "0", "Retry-After": str(int(wait_for) + 1), "X-RateLimit-Scope": "user"}
        self.used[id_] = (used + 1, resets_at)
        headers["X-RateLimit-Remaining"] = str(count - used - 1)
        if not self.name_ok(body.get("username", "ok")):
            self.problems.append(f"the name {body['username']!r}")
            return 400, {"message": "Invalid Form Body", "code": 50035}, headers
        if not self.check_message(body):
            return 400, {"message": "Invalid Form Body", "code": 50035}, headers
        thread = re.search(r"thread_id=(\d+)", query)
        if thread and (int(thread[1]) not in self.channels or self.channels[int(thread[1])]["parent_id"] != hook["channel_id"]):
            return 400, {"message": "Unknown Channel", "code": 10003}, headers
        return 200, self.keep(int(thread[1]) if thread else hook["channel_id"], body, hook), headers

    def keep(self, channel, body, hook):
        """Keeps a message and tells the gateway of it, as Discord does for the bot's own ones too."""
        author = {"id": hook["id"], "username": body.get("username", hook["name"]), "bot": True} if hook else {"id": Id(BOT), "username": "bridge", "bot": True}
        self.messages.append(body | {"channel": int(channel), "at": time.monotonic(), "by_webhook": bool(hook)})
        more = {"webhook_id": hook["id"], "application_id": hook["application_id"]} if hook else {}
        id_ = self.say(body.get("content") or "", channel=int(channel), author=author, **more)
        return {"id": id_, "channel_id": Id(channel)}

    # --- what a test looks at ----------------------------------------------------------------------

    def find(self, text, timeout=10, **fields):
        """The first message with `text` in it, waiting for it to come."""
        def look():
            for message in list(self.messages):
                if text in shown(message) and all(message.get(key) == value for key, value in fields.items()):
                    return message
        return wait(look, timeout, lambda: f"no message with {text!r} {fields} in {[(shown(m), m.get('username')) for m in self.messages[-10:]]}")

    def ready(self, timeout=15):
        wait(lambda: self.session and self.socket, timeout, "the bot didn't connect")


def shown(message):
    return "\n".join([message.get("content") or ""] + [embed["author"]["name"] for embed in message.get("embeds") or []])
