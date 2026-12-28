"""Plasmo Voice v2 test client. OpenSSL checks the key exchange and each encrypted frame."""

import hashlib
import io
import os
import socket
import struct
import subprocess
import tempfile
import threading
import time
import uuid

from mc import Bot, wait

CHANNEL = "plasmo:voice/v2"
MAGIC = 0x4E9004E9


def openssl(*command, data=b""):
    return subprocess.run(["openssl", *command], input=data, capture_output=True, check=True).stdout


def utf(value):
    return struct.pack(">H", len(value)) + value.encode()


def identifier(name):
    return uuid.UUID(bytes=hashlib.md5(name.encode()).digest(), version=3).bytes


class Plasmo(Bot):
    def __init__(self, port, name):
        self.private = tempfile.NamedTemporaryFile()
        self.private.write(openssl("genrsa", "2048"))
        self.private.flush()
        self.public = openssl("rsa", "-in", self.private.name, "-pubout", "-outform", "DER")
        self.udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sounds, self.sources, self.ends, self.packets = [], {}, [], []
        self.members = set()
        self.positions = {}
        self.preview = None
        self.key = None
        self.number = self.configs = 0
        super().__init__(port, name, self.receive)
        threading.Thread(target=self.listen, daemon=True).start()

    def in_play(self):
        self.payload("minecraft:register", CHANNEL.encode())

    def up(self):
        wait(lambda: self.key, 10, lambda: f"{self.name} got {self.packets}, disconnected: {self.kicked}")
        return self

    def close(self):
        self.udp.close()
        super().close()
        self.private.close()

    def receive(self, channel, data):
        if channel != CHANNEL:
            return
        body = io.BytesIO(data)
        kind = body.read(1)[0]
        self.packets.append(kind)

        def read(fmt):
            return struct.unpack(">" + fmt, body.read(struct.calcsize(">" + fmt)))[0]

        def text():
            return body.read(read("H")).decode()

        if kind == 2:
            self.payload(CHANNEL, b"\x0a\0\0" + utf("26.4.1") + utf("2.2.2") + struct.pack(">i", len(self.public)) + self.public)
        elif kind == 1:
            self.key = None
            self.secret = body.read(16)
            assert text() == "0.0.0.0"
            self.address = ("127.0.0.1", read("i"))
            self.send(1, bytes(8) + utf("localhost") + struct.pack(">H", self.address[1]))
        elif kind == 3:
            self.server_id = body.read(16)
            assert read("i") == 48000 and read("i") <= 1275 and read("?") and text() == "opus"
            assert dict((text(), text()) for _ in range(read("i")))["mode"] == "VOIP"
            assert read("?") and text() == "AES/CBC/PKCS5Padding"
            key = openssl("pkeyutl", "-decrypt", "-inkey", self.private.name, data=body.read(read("i")))
            self.lines = set()
            for _ in range(read("i")):
                name = text()
                self.lines.add(name)
                text(), text()
                body.read(12)
                if read("?"):
                    assert name == "groups" and read("i") == 0
                    self.members = set()
            self.activations = set()
            for _ in range(read("i")):
                self.activations.add(text())
                text(), text()
                body.read(4 * read("i") + 12)
            assert body.read() == bytes(32)
            self.key = key
            self.configs += 1
            self.payload(CHANNEL, b"\x05" + utf("en_us"))
        elif kind == 25:
            assert body.read(16) == identifier("groups_line")
            members = set()
            for _ in range(read("i")):
                body.read(16)
                members.add(text())
                assert read("i") == 0
            self.members = members
        elif kind == 14:
            self.preview = read("i")
        elif kind == 16:
            source_type = text()
            text()
            source = body.read(16)
            assert body.read(3) == b"\0\0\1" and text() == "opus" and read("i") == 0
            assert not read("?")
            line = body.read(16)
            assert line in {identifier(name + "_line") for name in self.lines}
            body.read(5)
            if source_type == "DIRECT":
                assert read("?")
            self.sources[source] = (source_type, body.read(16) if source_type != "STATIC" else None, line)
            if source_type == "STATIC":
                self.positions[source] = struct.unpack(">ddd", body.read(24))
            if source_type == "DIRECT":
                text()
                assert body.read() == bytes(5) + b"\1"
        elif kind == 18:
            self.ends.append((body.read(16), read("q")))

    def send(self, kind, body):
        header = struct.pack(">iB16sq", MAGIC, kind, self.secret, int(time.time() * 1000))
        self.udp.sendto(header + body, self.address)

    def crypt(self, iv, audio, mode):
        return openssl("enc", "-aes-128-cbc", mode, "-K", self.key.hex(), "-iv", iv.hex(), data=audio)

    def speak(self, audio, line="proximity", distance=48):
        self.number += 1
        tail = identifier(line + "_activation") + struct.pack(">h", distance)
        if not audio:
            self.payload(CHANNEL, struct.pack(">Bq", 12, self.number) + tail)
            return
        iv = os.urandom(16)
        sealed = iv + self.crypt(iv, audio, "-e")
        self.send(2, struct.pack(">qi", self.number, len(sealed)) + sealed + tail + b"\0")

    def listen(self):
        while True:
            try:
                packet = self.udp.recv(4096)
            except OSError:
                return
            magic, kind, secret, _ = struct.unpack(">iB16sq", packet[:29])
            assert magic == MAGIC
            if secret != self.secret:
                continue
            if kind == 1:
                self.send(1, bytes(8))
                continue
            assert kind == 3
            number, size = struct.unpack(">qi", packet[29:41])
            source, state, distance = struct.unpack(">16sbh", packet[41 + size:])
            assert state == 0
            audio = self.crypt(packet[41:57], packet[57:41 + size], "-d")
            self.sounds.append(dict(source=source, number=number, audio=audio, distance=distance))
