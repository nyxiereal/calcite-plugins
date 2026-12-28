"""A Calcite test server and the protocol 779 bots that join it, on localhost only."""

import io
import os
import re
import shutil
import signal
import socket
import struct
import subprocess
import threading
import time
from pathlib import Path


def varint(value):
    value &= 0xFFFFFFFF
    out = bytearray()
    while value > 127:
        out.append(value & 127 | 128)
        value >>= 7
    out.append(value)
    return bytes(out)


def read_varint(stream):
    value = shift = 0
    while True:
        byte = stream.read(1)
        if not byte:
            raise EOFError
        value |= (byte[0] & 127) << shift
        if byte[0] < 128:
            return value
        shift += 7


def bytes_of(stream):
    """Bytes with their length before them."""
    return stream.read(read_varint(stream))


def string(text):
    data = text.encode()
    return varint(len(data)) + data


def _utf(stream):
    raw = stream.read(struct.unpack(">H", stream.read(2))[0])
    return raw.replace(b"\xc0\x80", b"\0").decode("utf-8", "surrogatepass").encode("utf-16", "surrogatepass").decode("utf-16")


def nbt(stream, kind=None):
    """A network NBT value as plain Python data."""
    if kind is None:
        kind = stream.read(1)[0]
    if kind == 0:
        return None
    if kind in (1, 2, 3, 4, 5, 6):
        code = ">" + "bhiqfd"[kind - 1]
        return struct.unpack(code, stream.read(struct.calcsize(code)))[0]
    if kind in (7, 11, 12):
        size, code = {7: (1, "b"), 11: (4, "i"), 12: (8, "q")}[kind]
        count = struct.unpack(">i", stream.read(4))[0]
        return list(struct.unpack(f">{count}{code}", stream.read(count * size)))
    if kind == 8:
        return _utf(stream)
    if kind == 9:
        item = stream.read(1)[0]
        return [nbt(stream, item) for _ in range(struct.unpack(">i", stream.read(4))[0])]
    out = {}
    while (item := stream.read(1)[0]) != 0:
        name = _utf(stream)
        out[name] = nbt(stream, item)
    return out


def plain(part):
    if isinstance(part, str):
        return part
    if isinstance(part, list):
        return "".join(map(plain, part))
    if "" in part:
        return plain(part[""])
    text = part.get("text", "")
    if "translate" in part:
        text = part["translate"] + "(" + ", ".join(map(plain, part.get("with", []))) + ")"
    return text + plain(part.get("extra", []))


def parts(part):
    """Every component in a component, itself first."""
    if isinstance(part, str):
        yield {"text": part}
    elif isinstance(part, list):
        for item in part:
            yield from parts(item)
    else:
        yield part
        yield from parts(part.get("extra", []))
        yield from parts(part.get("with", []))


class Bot:
    def __init__(self, port, name, on_payload=None, on_message=None):
        self.name = name
        self.uuid = None
        self.system, self.bar, self.suggestions = [], [], {}
        self.kicked = None
        self.chats = 0
        self.on_payload, self.on_message = on_payload, on_message
        self.ready = threading.Event()
        self.lock = threading.Lock()
        self.sock = socket.create_connection(("127.0.0.1", port), timeout=10)
        self.sock.settimeout(None)
        self.stream = self.sock.makefile("rb")
        self._send(0, varint(779) + string("localhost") + struct.pack(">H", port) + b"\2")
        self._send(0, string(name) + bytes(16))
        self.thread = threading.Thread(target=self._run, daemon=True)
        self.thread.start()

    def in_play(self):
        """The first moment a client may send the game's packets."""

    def play_packet(self, packet, body):
        """Read a play packet the shared client does not handle."""

    def _send(self, packet, body=b""):
        data = varint(packet) + body
        with self.lock:
            self.sock.sendall(varint(len(data)) + data)

    def _run(self):
        phase = "login"
        try:
            while True:
                frame = io.BytesIO(self.stream.read(read_varint(self.stream)))
                packet, body = read_varint(frame), frame
                if phase == "login":
                    if packet == 6:
                        self._send(5)
                    elif packet == 2:
                        self.uuid = body.read(16)
                        self._send(3)
                        phase = "configuration"
                    else:
                        raise ConnectionError(f"login packet {packet}: {body.read(200)!r}")
                elif phase == "configuration":
                    if packet == 15:
                        self._send(7, b"\0")
                    elif packet == 4:
                        self._send(4, body.read())
                    elif packet == 3:
                        self._send(3)
                        phase = "play"
                        self.in_play()
                    elif packet == 2:
                        self.kicked = plain(nbt(body))
                        return
                elif packet == 74:
                    teleport = read_varint(body)
                    self._send(0, varint(teleport) + body.read(24) + bytes(8))
                    self._send(44)
                    self.ready.set()
                elif packet == 12:
                    self._send(11, struct.pack(">f", 6))
                elif packet == 46:
                    self._send(28, body.read())
                elif packet == 125:
                    message = nbt(body)
                    (self.bar if body.read(1) == b"\1" else self.system).append(message)
                    if self.on_message:
                        self.on_message(plain(message))
                elif packet == 25:
                    channel = bytes_of(body).decode()
                    if self.on_payload:
                        self.on_payload(channel, body.read())
                elif packet == 16:
                    number = read_varint(body)
                    read_varint(body), read_varint(body)
                    found = []
                    for _ in range(read_varint(body)):
                        found.append(bytes_of(body).decode())
                        assert body.read(1) == b"\0", "a tooltip"
                    self.suggestions[number] = found
                elif packet == 67:
                    self.chats += 1
                elif packet == 33:
                    self.kicked = plain(nbt(body))
                    return
                else:
                    self.play_packet(packet, body)
        except (EOFError, OSError, ValueError, IndexError) as error:
            self.kicked = self.kicked or repr(error)

    def chat(self, text):
        now = struct.pack(">qq", int(time.time() * 1000), 0)
        self._send(9, string(text) + now + b"\0" + b"\0" + bytes(3) + b"\0")

    def command(self, line):
        self._send(7, string(line))

    def payload(self, channel, data=b""):
        self._send(22, string(channel) + data)

    def respawn(self):
        self._send(12, b"\0")

    def close(self):
        try:
            self.sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.sock.close()
        self.thread.join(5)

    def texts(self):
        return [plain(message) for message in self.system]


PROPERTIES = {
    "server-ip": "127.0.0.1", "online-mode": "false", "level-type": "minecraft\\:flat",
    "view-distance": "3", "simulation-distance": "3", "network-compression-threshold": "-1",
    "max-players": "200", "chat-spam-threshold-seconds": "100000", "command-spam-threshold-seconds": "100000",
    "pause-when-empty-seconds": "0", "enforce-secure-profile": "false", "spawn-protection": "0",
    "gamemode": "survival", "sync-chunk-writes": "false",
}


class Server:
    """A Calcite process in a folder of its own. Leaving the `with` block stops it."""

    def __init__(self, folder, port, properties=(), fresh=True, calcite=()):
        self.binary = Path(os.environ["SERVER"]).resolve()
        self.folder, self.port, self.lines, self.process = Path(folder), port, [], None
        if fresh:
            shutil.rmtree(self.folder, ignore_errors=True)
        (self.folder / "plugins").mkdir(parents=True, exist_ok=True)
        (self.folder / "eula.txt").write_text("eula=true\n")
        # No anonymous heartbeat and no update check: the tests send nothing out.
        (self.folder / "calcite.properties").write_text("".join(f"{k}={v}\n" for k, v in {"heartbeat": "false", "auto-update": "off", "profile-upload": "false", **dict(calcite)}.items()))
        values = PROPERTIES | {"server-port": str(port)} | dict(properties)
        (self.folder / "server.properties").write_text("".join(f"{k}={v}\n" for k, v in values.items()))

    def __enter__(self):
        return self.start()

    def __exit__(self, *_):
        self.stop()

    def start(self, timeout=90):
        self.lines.clear()
        self.process = subprocess.Popen(
            [self.binary, "--nogui"], cwd=self.folder, stdin=subprocess.PIPE,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, start_new_session=True)
        threading.Thread(target=self._read, args=(self.process,), daemon=True).start()
        self.wait_log(r"Done \(", timeout)
        return self

    def _read(self, process):
        for line in process.stdout:
            self.lines.append(re.sub(r"\x1b\[[0-9;?]*[A-Za-z]", "", line.decode(errors="replace")).rstrip())

    def log(self):
        return "\n".join(self.lines)

    def wait_log(self, pattern, timeout=15, start=0):
        def found():
            for line in self.lines[start:]:
                if re.search(pattern, line):
                    return line
            if self.process.poll() is not None:
                raise AssertionError(f"the server exited with {self.process.returncode}:\n" + "\n".join(self.lines[-40:]))
        return wait(found, timeout, lambda: f"no {pattern!r} in the log:\n" + "\n".join(self.lines[-40:]))

    def run(self, line, answer=None, timeout=15):
        start = len(self.lines)
        self.process.stdin.write((line + "\n").encode())
        self.process.stdin.flush()
        return self.wait_log(answer, timeout, start) if answer else None

    def stop(self, timeout=40):
        """Stops the server and gives its exit code."""
        if self.process is None or self.process.poll() is not None:
            return self.process and self.process.returncode
        try:
            self.run("stop")
            return self.process.wait(timeout)
        except (subprocess.TimeoutExpired, BrokenPipeError):
            os.killpg(self.process.pid, signal.SIGKILL)
            self.process.wait()
            raise


def wait(check, timeout=10, why="timed out"):
    """What `check` gives once it's true, looking every 20 ms until `timeout`."""
    end = time.monotonic() + timeout
    while True:
        value = check()
        if value:
            return value
        if time.monotonic() > end:
            raise AssertionError(why() if callable(why) else why)
        time.sleep(0.02)
