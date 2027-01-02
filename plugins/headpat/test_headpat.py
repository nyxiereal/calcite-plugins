"""Vanilla clients and one with the PatPat mod's channels on a disposable Calcite server."""

import io
import os
import shutil
import socket
import struct
import sys
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from pathlib import Path

from mc import Bot, Server, plain, read_varint, varint, wait

HELLO_OUT = "patpat:hello_patpat_player_s2c_packet"
HELLO_IN = "patpat:hello_patpat_server_c2s_packet"
PAT_OUT = "patpat:pat_entity_s2c_packet"
PAT_IN = "patpat:pat_entity_c2s_packet"
PARTS = 7


class Player(Bot):
    def __init__(self, port, name, modded=False):
        self.modded = modded
        self.shown = {}
        self.most = 0
        self.moves = 0
        self.ids = {}
        self.entity = None
        self.pats = []
        self.hellos = 0
        self.crouched = False
        super().__init__(port, name, on_payload=self.receive)

    def receive(self, channel, data):
        if channel == HELLO_OUT:
            assert data == bytes((1, 0, 0)), data
            self.hellos += 1
            self.payload(HELLO_IN, bytes((1, 4, 0)))
        elif channel == PAT_OUT:
            self.pats.append((data[:16], data[16:]))

    def in_play(self):
        if self.modded:
            self.payload("minecraft:register", f"{HELLO_OUT}\0{PAT_OUT}".encode())

    def play_packet(self, packet, body):
        if packet == 51:
            self.entity, = struct.unpack(">i", body.read(4))
        elif packet == 1:
            entity, id_ = read_varint(body), body.read(16)
            if entity >= 1 << 31:
                read_varint(body)
                self.shown[entity] = struct.unpack(">ddd", body.read(24))
                self.most = max(self.most, len(self.shown))
            else:
                self.ids[id_] = entity
        elif packet == 79:
            for _ in range(read_varint(body)):
                self.shown.pop(read_varint(body), None)
        elif self.shown and len(data := body.read(5)) == 5 and read_varint(io.BytesIO(data)) in self.shown:
            self.moves += 1

    def crouch(self, on):
        self.crouched = on
        self._send(43, b"\x20" if on else b"\0")
        self.sync()

    def click(self, entity, hand=0):
        self._send(26, varint(entity) + varint(hand) + b"\0" + bytes([self.crouched]))

    def sync(self):
        # The reply confirms the server handled this player's preceding inputs.
        self.system.clear()
        self.command("list")
        wait(lambda: any(isinstance(m, dict) and m.get("translate") == "commands.list.players"
                         for m in self.system), 3, lambda: str(self.system))

    def place(self, server, x, z=0):
        self.ready.clear()
        server.run(f"tp {self.name} {x} -60 {z}", "Teleported")
        assert self.ready.wait(5), self.kicked


class Lab:
    """A server of its own with two vanilla players and one who has the mod."""

    def __init__(self, server, a, b, modded):
        self.server, self.a, self.b, self.modded = server, a, b, modded
        self.everyone = (a, b, modded)

    def greeted(self):
        wait(lambda: self.modded.hellos, 15, "no hello for the mod")
        assert not self.a.hellos and not self.b.hellos
    def reset(self):
        wait(lambda: not any(p.shown for p in self.everyone), 3,
             lambda: str([(p.name, p.shown, p.kicked) for p in self.everyone]))
        time.sleep(0.2)
        for p in self.everyone:
            p.most = p.moves = 0
            p.pats.clear()
            p.bar.clear()

    def nothing(self, by):
        by.sync()
        time.sleep(0.25)
        assert not any(p.most for p in self.everyone), [(p.name, p.most) for p in self.everyone]
        assert not any(p.pats for p in self.everyone)

    def patted(self, target, by):
        for p in (self.a, self.b):
            wait(lambda: p.most == PARTS and p.moves >= PARTS, 3,
                 lambda: f"{p.name} saw {p.most} parts, {p.moves} moves, {p.kicked}")
        wait(lambda: self.modded.pats, 3, "the mod heard of no pat")
        assert self.modded.pats == [(target, by.uuid)], self.modded.pats
        assert not self.modded.most, "the mod draws its own hand"
        self.reset()

    def summon(self, kind, data, x, z):
        id_ = uuid.uuid4()
        ints = ",".join(map(str, struct.unpack(">4i", id_.bytes)))
        self.server.run(f"summon minecraft:{kind} {x} -60 {z} {{NoAI:1b,PersistenceRequired:1b,UUID:[I;{ints}]{data}}}", "Summoned")
        for p in self.everyone:
            wait(lambda: id_.bytes in p.ids, 5, f"{p.name} never saw the {kind}")
        return id_

    def sitting(self, id_):
        line = self.server.run(f"data get entity {id_} Sitting", r"entity data: \d+b")
        return line.rsplit(" ", 1)[1] != "0b"


def pets(lab):
    a = lab.a
    owner = ",".join(map(str, struct.unpack(">4i", a.uuid)))
    tame = f",Owner:[I;{owner}]"
    friends = {kind: lab.summon(kind, tame, 1, z) for kind, z in (("wolf", 1), ("cat", 2), ("parrot", -1))}
    cow = lab.summon("cow", "", 1, -2)
    # Standing up, a click is the game's: the dog sits.
    a.click(a.ids[friends["wolf"].bytes])
    lab.nothing(a)
    assert lab.sitting(friends["wolf"])
    a.crouch(True)
    for id_ in friends.values():
        was = lab.sitting(id_)
        a.click(a.ids[id_.bytes])
        lab.patted(id_.bytes, a)
        a.click(a.ids[id_.bytes], 1)
        lab.nothing(a)
        assert lab.sitting(id_) == was, "a pat moved the pet"
    a.click(a.ids[cow.bytes])
    lab.nothing(a)


def people(lab):
    a, b, server = lab.a, lab.b, lab.server
    a.click(b.entity)
    lab.nothing(a)
    a.crouch(True)
    a.click(b.entity)
    wait(lambda: any("Piper pats you" in plain(m) for m in b.bar), 3, lambda: str(b.bar))
    lab.patted(b.uuid, a)

    # Neither a full hand, nor somebody who can't be seen.
    server.run("item replace entity Piper weapon.mainhand with minecraft:stick", "Replaced")
    a.click(b.entity)
    lab.nothing(a)
    server.run("item replace entity Piper weapon.mainhand with minecraft:air", "Replaced")
    server.run("effect give Birch minecraft:invisibility 60", "Applied")
    time.sleep(0.2)
    a.click(b.entity)
    lab.nothing(a)
    server.run("effect clear Birch", "Removed")
    time.sleep(0.2)

    # Clicks faster than the cooldown are one pat. A held button keeps the same hand.
    for _ in range(5):
        a.click(b.entity)
    lab.patted(b.uuid, a)
    seen = set()
    for _ in range(6):
        a.click(b.entity)
        time.sleep(0.2)
        seen |= set(b.shown)
    assert len(seen) == PARTS, f"{len(seen)} parts in one held pat"
    assert len(lab.modded.pats) >= 4, lab.modded.pats


def mod(lab):
    a, b, modded, server = lab.a, lab.b, lab.modded, lab.server
    cow = lab.summon("cow", "", 1, -2)
    # The mod sends a packet in place of a click. Its own player isn't told.
    modded.payload(PAT_IN, a.uuid)
    wait(lambda: a.most == PARTS and b.most == PARTS, 3, lambda: str((a.most, b.most)))
    assert not modded.pats and not modded.most
    lab.reset()
    for body in (b"", b"\1\2\3", bytes(16), cow.bytes, modded.uuid, a.uuid + b"\0"):
        modded.payload(PAT_IN, body)
        lab.nothing(modded)
    a.place(server, 12)
    modded.payload(PAT_IN, a.uuid)
    lab.nothing(modded)


def leaving(lab):
    a, b, server = lab.a, lab.b, lab.server
    a.crouch(True)
    a.click(b.entity)
    wait(lambda: b.shown, 3)
    server.run("execute in minecraft:the_nether run tp Birch 0 100 0", "Teleported")
    # A client forgets every entity as it changes dimension, so only the other one is told.
    wait(lambda: not a.shown, 3)
    a.place(server, 4)
    a.crouch(True)
    a.click(lab.modded.entity)
    wait(lambda: a.shown, 3)
    a.close()
    wait(lambda: not lab.modded.shown, 3)
    assert not lab.modded.kicked, lab.modded.kicked


def restarts(lab):
    a, b, server = lab.a, lab.b, lab.server
    a.crouch(True)
    server.run("plugin reload headpat", "Reloaded plugin")
    a.click(b.entity)
    lab.patted(b.uuid, a)
    # A hot restart keeps everyone in play, and what's known of their mods.
    start = len(server.lines)
    server.run("restart")
    for p in lab.everyone:
        server.wait_log(rf"{p.name}\[.*carried over", 60, start)
    for p in lab.everyone:
        assert not p.kicked, p.kicked
    a.place(server, 0)
    a.crouch(False)
    a.crouch(True)
    lab.reset()
    a.click(a.ids.get(b.uuid, b.entity))
    lab.patted(b.uuid, a)
    a.click(a.ids.get(b.uuid, b.entity))
    wait(lambda: b.shown, 3)
    a.close()
    wait(lambda: not b.shown, 3, "the hand of a player who left")


def ungranted(lab):
    """Without `modded_clients` the mod is a vanilla client like any other."""
    a, b, modded = lab.everyone
    a.crouch(True)
    a.click(b.entity)
    wait(lambda: all(p.most == PARTS for p in lab.everyone), 3, lambda: str([p.most for p in lab.everyone]))
    assert not modded.hellos and not modded.pats


def run(scenario):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    flat = '{"layers":[{"block":"minecraft:stone","height":4}],"biome":"minecraft:plains"}'
    server = Server(f"build/lab-{scenario.__name__}", port, properties={"generator-settings": flat, "spawn-monsters": "false"},
                    calcite={"require-trusted-plugins": "true", "wasm-plugins": "headpat"})
    shutil.copy(os.environ["BUNDLE"], server.folder / "plugins/headpat.calcite")
    if scenario is not ungranted:
        (server.folder / "plugins/capabilities.toml").write_text('[plugins.headpat]\ngrant = ["modded_clients"]\n')
    try:
        with server, ExitStack() as stack:
            players = []
            for x, (name, modded) in enumerate((("Piper", False), ("Birch", False), ("Rowan", True))):
                p = Player(port, name, modded)
                stack.callback(p.close)
                assert p.ready.wait(20), p.kicked
                p.place(server, x * 2)
                players.append(p)
            lab = Lab(server, *players)
            if scenario is not ungranted:
                lab.greeted()
            scenario(lab)
            assert "Plugin headpat failed" not in server.log() and "stopped a call" not in server.log(), server.log()
        print(f"Headpat {scenario.__name__} passed", flush=True)
    finally:
        Path(f"build/headpat-{scenario.__name__}.log").write_text(server.log())


def main():
    scenarios = [s for s in (pets, people, mod, leaving, restarts, ungranted) if s.__name__ in sys.argv[1:] or not sys.argv[1:]]
    with ThreadPoolExecutor(3) as pool:
        for done in [pool.submit(run, scenario) for scenario in scenarios]:
            done.result()


if __name__ == "__main__":
    main()
