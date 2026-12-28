"""A bot with Simple Voice Chat: what the mod sends and reads, in protocol 20 or 21."""

import io
import socket
import struct
import threading
import time
import uuid

from aes import seal, unseal
from mc import Bot, bytes_of, read_varint, string, varint, wait

IN = ["secret", "state", "states", "remove_state", "add_group", "remove_group", "joined_group"]
MIC, PLAYER, GROUP, PLACE, AUTHENTICATE, ACK, PING, ALIVE, CHECK, CHECKED = range(1, 11)


class Voice(Bot):
    """Joins, and connects by itself each time the server gives it a secret."""

    def __init__(self, port, name, version=20, answers=True, early=True, silent=0):
        self.version, self.answers = version, answers
        self.payloads, self.states, self.groups = [], {}, {}
        self.persistent = set()
        self.group, self.joined, self.wrong = None, 0, 0
        self.secret = self.address = None
        self.secrets = 0
        self.connected = threading.Event()
        self.sounds, self.alive, self.refused = [], 0, 0
        self.number = 0
        self.udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.udp.bind(("127.0.0.1", 0))
        self.early, self.silent = early, silent
        super().__init__(port, name, self.payload_in)
        assert self.ready.wait(20), self.kicked
        threading.Thread(target=self.listen, daemon=True).start()
        if not early:
            self.greet()

    def in_play(self):
        if self.early:
            self.greet()

    def greet(self):
        """The mod asks for its key before Fabric has told the server which channels it reads."""
        self.ask(self.version)
        if self.silent:
            time.sleep(self.silent)
        self.payload("minecraft:register", b"\0".join(f"voicechat:{channel}".encode() for channel in IN))

    def ask(self, version):
        self.payload("voicechat:request_secret", struct.pack(">i", version))

    # ---- payloads ----

    def payload_in(self, channel, data):
        if not channel.startswith("voicechat:"):
            return
        channel = channel.removeprefix("voicechat:")
        body = io.BytesIO(data)
        self.payloads.append(channel)
        if channel == "state":
            self.state(body)
        elif channel == "states":
            self.states = {}
            for _ in range(struct.unpack(">i", body.read(4))[0]):
                self.state(body)
        elif channel == "remove_state":
            self.states.pop(uuid.UUID(bytes=body.read(16)), None)
        elif channel == "add_group":
            group = uuid.UUID(bytes=body.read(16))
            name, password, lasting, hidden = bytes_of(body).decode(), *struct.unpack("???", body.read(3))
            self.groups[group] = (name, password, struct.unpack(">h", body.read(2))[0])
            if lasting:
                self.persistent.add(group)
            else:
                self.persistent.discard(group)
        elif channel == "remove_group":
            group = uuid.UUID(bytes=body.read(16))
            self.persistent.discard(group)
            del self.groups[group]
        elif channel == "joined_group":
            self.group = uuid.UUID(bytes=body.read(16)) if body.read(1) == b"\1" else None
            self.wrong += body.read(1) == b"\1"
            self.joined += 1
        elif channel == "secret":
            self.take_secret(body)
        rest = body.read()
        assert not rest, f"{channel} has {len(rest)} bytes more than it should"

    def state(self, body):
        if self.version == 21:
            flags = body.read(1)[0]
            names = ["muted", "silenced", "disabled", "deaf", "disconnected", "grouped"]
            state = {name: bool(flags >> bit & 1) for bit, name in enumerate(names)}
        else:
            state = dict(zip(["disabled", "disconnected"], struct.unpack("??", body.read(2))))
        who, state["name"] = uuid.UUID(bytes=body.read(16)), bytes_of(body).decode()
        grouped = state.pop("grouped") if self.version == 21 else body.read(1) == b"\1"
        state["group"] = uuid.UUID(bytes=body.read(16)) if grouped else None
        self.states[who] = state

    def take_secret(self, body):
        key = body.read(16)
        session = body.read(16) if self.version == 21 else self.uuid
        port, player = struct.unpack(">i16s", body.read(20))
        assert player == self.uuid
        settings = struct.unpack(">Bidi?", body.read(18))
        self.settings = dict(zip(["codec", "mtu", "distance", "keep_alive", "groups"], settings))
        self.settings["host"], self.settings["recording"] = bytes_of(body).decode(), body.read(1) == b"\1"
        self.connected.clear()
        self.key, self.session, self.address = key, session, ("127.0.0.1", port)
        self.secrets += 1
        self.say(bytes([AUTHENTICATE]))

    # ---- voice ----

    def say(self, text):
        sealed = seal(self.key, text)
        try:
            self.udp.sendto(b"\xff" + self.session + varint(len(sealed)) + sealed, self.address)
        except OSError:
            # The receive thread may still be replying as the test closes its socket.
            if self.udp.fileno() != -1:
                raise

    def listen(self):
        while True:
            try:
                data = self.udp.recv(4096)
            except OSError:
                return
            stream = io.BytesIO(data[1:])
            assert data[0] == 255
            sealed = bytes_of(stream)
            assert not stream.read()
            try:
                body = io.BytesIO(unseal(self.key, sealed))
            except ValueError:
                self.refused += 1
                continue
            kind = body.read(1)[0]
            if kind == ACK:
                nonce = body.read()
                assert len(nonce) == (16 if self.version == 21 else 0)
                self.say(bytes([CHECK]) + nonce)
            elif kind == CHECKED:
                self.connected.set()
            elif kind == ALIVE:
                self.alive += 1
                if self.answers:
                    self.say(bytes([ALIVE]))
            elif kind == PING:
                if self.answers:
                    self.say(bytes([PING]) + body.read())
            else:
                channel, speaker = uuid.UUID(bytes=body.read(16)), uuid.UUID(bytes=body.read(16))
                assert channel == speaker
                at = struct.unpack(">ddd", body.read(24)) if kind == PLACE else None
                audio, number = bytes_of(body), struct.unpack(">q", body.read(8))[0]
                distance = struct.unpack(">f", body.read(4))[0] if kind != GROUP else None
                whispering = body.read(1) == b"\1"
                assert not body.read()
                self.sounds.append({"at": time.perf_counter(), "kind": kind, "from": self.name_of(speaker), "place": at, "audio": audio, "number": number, "distance": distance, "whispering": whispering})

    def name_of(self, player):
        return self.states.get(player, {}).get("name", str(player))

    def speak(self, audio=b"opus", whispering=False):
        self.number += 1
        self.say(bytes([MIC]) + varint(len(audio)) + audio + struct.pack(">q?", self.number, whispering))

    def set_state(self, disabled, muted=False):
        if self.version == 21:
            self.payload("voicechat:client_state", struct.pack("??", muted, disabled))
        else:
            self.payload("voicechat:update_state", struct.pack("?", disabled))

    def create(self, name, password=None, kind=0):
        words = b"\0" if password is None else b"\1" + string(password)
        self.payload("voicechat:create_group", string(name) + words + struct.pack(">h", kind))

    def join(self, group, password=None):
        self.payload("voicechat:set_group", group.bytes + (b"\0" if password is None else b"\1" + string(password)))

    def leave(self):
        self.payload("voicechat:leave_group")

    def up(self, timeout=10):
        assert self.connected.wait(timeout), f"{self.name} didn't connect: {self.payloads}, {self.kicked}"
        return self

    def close(self):
        self.udp.close()
        super().close()


def hears(speaker, *listeners, **how):
    """Has somebody speak, and gives the names of those who heard it."""
    everyone = [bot for bot in listeners if bot is not speaker]
    before = [len(bot.sounds) for bot in everyone]
    audio = f"{speaker.name} {time.monotonic()}".encode()
    speaker.speak(audio, **how)
    time.sleep(0.15)
    return {bot.name: sound for bot, start in zip(everyone, before) for sound in bot.sounds[start:] if sound["audio"] == audio}
