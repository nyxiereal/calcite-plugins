"""Three protocol 779 clients on a disposable Calcite server."""

import os
import shutil
import socket
import struct
import time
from contextlib import ExitStack
from pathlib import Path

from mc import Bot, Server, plain, read_varint, varint, wait


class Player(Bot):
    def __init__(self, port, name):
        self.displays = set()
        self.blocks = set()
        self.scales = []
        self.pulls = []
        self.entity = None
        super().__init__(port, name)

    def play_packet(self, packet, body):
        if packet == 51:
            self.entity, = struct.unpack(">i", body.read(4))
        elif packet == 1:
            entity = read_varint(body)
            if entity >= 1 << 31:
                self.displays.add(entity)
        elif packet == 102:
            entity = read_varint(body)
            if entity in self.displays:
                data = body.read()
                scale = data.find(struct.pack(">ff", 0.055, 0.055))
                if scale >= 0:
                    self.scales.append(struct.unpack_from(">f", data, scale + 8)[0])
                block = data.partition(b"\x17\x0e")[2]
                if block and block[0]:
                    self.blocks.add(entity)
        elif packet == 79:
            for _ in range(read_varint(body)):
                self.displays.discard(read_varint(body))
        elif packet == 104 and read_varint(body) == self.entity:
            # LpVec3 puts the low two bytes first and packs X into bits 3 to 17.
            data = body.read()
            if data[0]:
                bits = int.from_bytes(data[:2], "little") | int.from_bytes(data[2:], "big") << 16
                self.pulls.append((((bits >> 3) & 32767) / 16383 - 1) * (bits & 3))

    def place(self, server, x):
        self.ready.clear()
        server.run(f"tp {self.name} {x} -60 0", "Teleported")
        assert self.ready.wait(5), self.kicked

    def sync(self):
        # The reply confirms the server handled this player's preceding inputs.
        self.system.clear()
        self.command("list")
        wait(lambda: any(isinstance(m, dict) and m.get("translate") == "commands.list.players"
                         for m in self.system), 3, lambda: str(self.system))

    def flood_then_crouch(self):
        # 64 sprint changes fill this tick's action queue, so the server drops sneak_start.
        frames = b""
        for n in range(64):
            body = varint(42) + varint(self.entity) + varint(1 + n % 2) + varint(0)
            frames += varint(len(body)) + body
        with self.lock:
            self.sock.sendall(frames + b"\x02\x2b\x20")

    def click(self, other, hand=0):
        self._send(26, varint(other.entity) + varint(hand) + bytes(2))

    def expect(self, message):
        wait(lambda: any(message in plain(m) for m in self.bar), 3,
             lambda: f"{self.name} expected {message}, got {self.bar}, {self.kicked}")
        self.bar.clear()


def exercise(server, players):
    a, b, c = players

    def attach(hand=0):
        a.click(b, hand)
        b.expect("Piper offered")
        assert not any(p.displays for p in players)
        b.click(a)
        b.expect("attached")
        wait(lambda: all(len(p.displays & p.blocks) == 2 for p in players), 3,
             lambda: str([(p.name, p.displays, p.blocks, p.bar) for p in players]))

    def released(viewers=players):
        b.expect("released")
        wait(lambda: not any(p.displays for p in viewers), 3)

    a.click(b)
    a.sync()
    assert not b.bar
    server.run("item replace entity Piper weapon.mainhand with minecraft:lead", "Replaced")
    attach()
    assert not b.pulls
    assert 1 < c.scales[-1] < 1.5, c.scales
    a.place(server, 10)
    wait(lambda: b.pulls and c.scales[-1] > 3.9, 3, lambda: str((b.pulls, c.scales)))
    assert 0.2 < b.pulls[-1] < 0.6, b.pulls
    assert not a.pulls and not c.pulls
    server.run("item replace entity Rowan weapon.mainhand with minecraft:lead", "Replaced")
    c.click(b)
    c.sync()
    assert not b.bar
    b._send(43, b"\x20")
    released()
    b._send(43, b"\0")
    a.place(server, 0)
    attach()
    b.flood_then_crouch()
    released()
    # A pair made while crouched holds until that player stands and crouches again.
    attach()
    time.sleep(0.5)
    assert all(p.displays for p in players) and not b.bar, b.bar
    b._send(43, b"\0")
    b.sync()
    b._send(43, b"\x20")
    released()
    b._send(43, b"\0")
    attach()
    a.place(server, 15)
    released()
    a.place(server, 0)
    attach()
    a._send(54, struct.pack(">h", 1))
    released()
    server.run("item replace entity Piper weapon.offhand with minecraft:lead", "Replaced")
    attach(1)
    server.run("gamemode spectator Birch", "Spectator")
    released()
    server.run("gamemode survival Birch", "Survival")
    attach(1)
    server.run("plugin reload hitch", "Reloaded plugin")
    wait(lambda: not any(p.displays for p in players), 3)
    attach(1)
    b._send(43, b"\x20")
    released()
    b._send(43, b"\0")

    # A repeated offer is ignored while it stands, and replaced once the lead changes hands.
    server.run("item replace entity Piper weapon.mainhand with minecraft:lead", "Replaced")
    a.click(b)
    b.expect("Piper offered")
    a.click(b)
    a.sync()
    assert not b.bar, b.bar
    server.run("item replace entity Piper weapon.mainhand with minecraft:air", "Replaced")
    attach(1)
    b._send(43, b"\x20")
    released()
    b._send(43, b"\0")
    # Someone else may replace an offer whose lead is gone.
    server.run("item replace entity Rowan weapon.mainhand with minecraft:lead", "Replaced")
    a.click(b, 1)
    b.expect("Piper offered")
    server.run("item replace entity Piper weapon.offhand with minecraft:air", "Replaced")
    c.click(b)
    b.expect("Rowan offered")
    # A respawn changes the holder's entity.
    server.run("gamerule minecraft:keep_inventory true", "keep_inventory")
    server.run("item replace entity Birch weapon.mainhand with minecraft:lead", "Replaced")
    b.click(c)
    b.expect("attached")
    b._send(43, b"\x20")
    released()
    b._send(43, b"\0")
    server.run("item replace entity Piper weapon.mainhand with minecraft:lead", "Replaced")
    a.click(b)
    b.expect("Piper offered")
    a.ready.clear()
    server.run("kill Piper", "Killed")
    a.respawn()
    assert a.ready.wait(5), a.kicked
    a.place(server, 0)
    attach()

    # The new process numbers entities again. The old handles must not steer anyone.
    b.pulls.clear()
    a.place(server, 10)
    wait(lambda: b.pulls, 3)
    start = len(server.lines)
    server.run("restart")
    released()
    a.expect("released")
    for p in players:
        p.pulls.clear()
    time.sleep(0.5)
    assert not any(p.pulls for p in players), [(p.name, p.pulls) for p in players]
    assert "Plugin hitch failed" not in "\n".join(server.lines[start:]), server.log()
    a.place(server, 0)
    a.bar.clear()
    attach()
    a.close()
    released([b, c])
    assert "Plugin hitch failed" not in server.log(), server.log()
    print("Hitch passed")


def main():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    flat = '{"layers":[{"block":"minecraft:stone","height":4}],"biome":"minecraft:plains"}'
    server = Server("build/lab", port, properties={"generator-settings": flat},
                    calcite={"require-trusted-plugins": "true", "wasm-plugins": "hitch"})
    shutil.copy(os.environ["BUNDLE"], server.folder / "plugins/hitch.calcite")
    try:
        with server, ExitStack() as stack:
            players = []
            for x, name in enumerate(("Piper", "Birch", "Rowan")):
                p = Player(port, name)
                stack.callback(p.close)
                assert p.ready.wait(20), p.kicked
                p.place(server, x * 2)
                players.append(p)
            exercise(server, players)
    finally:
        Path("build/hitch.log").write_text(server.log())


if __name__ == "__main__":
    main()
