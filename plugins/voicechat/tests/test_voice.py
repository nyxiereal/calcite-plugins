"""The plugin on a real server, with bots that speak the mod's protocols."""

import os
import random
import shutil
import socket
import struct
import sys
import threading
import time
import uuid
from pathlib import Path

from mc import Bot, Server, nbt, varint, wait
from plasmo import Plasmo
from svc import ALIVE, AUTHENTICATE, GROUP, MIC, PLACE, PLAYER, Voice, hears

ROOT = Path(__file__).resolve().parent.parent
LAB = Path(os.environ.get("LAB", ROOT / "build" / "lab"))
BUNDLE = Path(os.environ["BUNDLE"])
# One 20 ms Opus frame of a 440 Hz tone.
TONE = bytes.fromhex("08 84 e4 75 be cb a7 82 e9 c9 9e 01 b4 a3 be e2 f5 9f e0 14 9c 17 b3 ea 48")
PING = uuid.UUID("58bc9ae9-c7a8-45e4-a11c-efbb67199425")


class Lab:
    """A server at `port` with voice chat at the UDP port after it."""

    def __init__(self, name, port, settings="", properties=(), files=()):
        self.server, self.port = Server(LAB / name, port, properties), port
        plugins = self.server.folder / "plugins"
        self.bundle = plugins / "voicechat.calcite"
        shutil.copy(BUNDLE, self.bundle)
        self.settings = plugins / "voicechat" / "config.toml"
        self.settings.parent.mkdir()
        self.settings.write_text(f'port = {port + 1}\nbind_address = "127.0.0.1"\n{settings}\n')
        for file, text in files:
            (plugins / file).write_text(text)
        self.bots = []

    def bot(self, name, version=20, up=True, **how):
        bot = Voice(self.port, name, version, **how)
        self.bots.append(bot)
        return bot.up() if up else bot

    def plasmo(self, name):
        bot = Plasmo(self.port, name)
        self.bots.append(bot)
        return bot.up()

    def plain(self, name):
        bot = Bot(self.port, name)
        self.bots.append(bot)
        assert bot.ready.wait(20), bot.kicked
        return bot

    def place(self, **spots):
        """Puts bots at places on the x axis."""
        for name, x in spots.items():
            self.server.run(f"tp {name} {x} 0 0", f"Teleported {name}")
        time.sleep(0.15)

    def __enter__(self):
        self.server.start()
        self.server.run("gamerule minecraft:spawn_mobs false")
        return self

    def __exit__(self, kind, *_):
        for bot in self.bots:
            bot.close()
        code = self.server.stop()
        log = self.server.log()
        (LAB / f"{self.server.folder.name}.log").write_text(log)
        if kind is None:
            assert code == 0 and "SIGSEGV" not in log, f"the server ended badly, with {code}"
            for word in ["voicechat crashed", "crashed at", "Voice chat failed", "ms budget", "panicked"]:
                assert word not in log, f"{word!r} is in the log"


def said(bot, words, timeout=5):
    """Waits for a chat message with `words`."""
    return wait(lambda: next((message for message in bot.system if words in str(message)), None), timeout, lambda: f"{bot.name} wasn't told {words!r} but {bot.system[-4:]}")


def talking():
    with Lab("talking", 26100) as lab:
        a, b, c = lab.bot("Ann"), lab.bot("Bob", 21), lab.bot("Cid")
        d = lab.plain("Dan")
        assert a.settings == {"codec": 0, "mtu": 1275, "distance": 48.0, "keep_alive": 1000, "groups": True, "host": "", "recording": True}, a.settings
        for bot in (a, b, c):
            wait(lambda: {state["name"]: state["disconnected"] for state in bot.states.values()} == {"Ann": False, "Bob": False, "Cid": False, "Dan": True}, why=lambda: str(bot.states))
        lab.place(Ann=0, Bob=10, Cid=60)
        heard = hears(a, a, b, c)
        assert list(heard) == ["Bob"] and heard["Bob"] | {"at": 0, "audio": 0} == {"at": 0, "kind": PLAYER, "from": "Ann", "place": None, "audio": 0, "number": 1, "distance": 48.0, "whispering": False}, heard
        assert not hears(c, a, b, c)
        lab.place(Cid=57)
        assert list(hears(c, a, b, c)) == ["Bob"]
        assert list(hears(b, a, b, c)) == ["Ann", "Cid"]
        whisper = hears(b, a, b, c, whispering=True)
        assert list(whisper) == ["Ann"] and whisper["Ann"]["whispering"] and whisper["Ann"]["distance"] == 24.0, whisper
        full = os.urandom(1275)
        a.speak(full)
        wait(lambda: any(sound["audio"] == full for sound in b.sounds))
        a.speak(b"")
        wait(lambda: any(sound["audio"] == b"" for sound in b.sounds), why="the end of a sentence got lost")
        # Another world is out of reach, whatever the distance.
        lab.server.run("execute in minecraft:the_nether run tp Bob 0 100 0", "Teleported Bob")
        time.sleep(0.5)
        assert not hears(a, a, b, c)
        assert not hears(b, a, b, c)
        lab.server.run("execute in minecraft:overworld run tp Bob 0 0 0", "Teleported Bob")
        time.sleep(0.5)
        assert list(hears(a, a, b, c)) == ["Bob"]
        b.set_state(disabled=True, muted=True)
        wait(lambda: a.states[uuid.UUID(bytes=b.uuid)]["disabled"])
        assert not hears(a, a, b, c)
        b.set_state(disabled=False)
        wait(lambda: not a.states[uuid.UUID(bytes=b.uuid)]["disabled"])
        assert list(hears(a, a, b, c)) == ["Bob"]
        b.close()
        wait(lambda: uuid.UUID(bytes=b.uuid) not in a.states)
        b = lab.bot("Bob", 20, early=False)
        lab.place(Bob=1)
        assert list(hears(a, a, b, c)) == ["Bob"], "after joining again"
        assert not d.kicked and not a.kicked


def spectators():
    for number, setting in enumerate(["false", "true"]):
        with Lab(f"spectators_{setting}", 26110 + number * 4, f"spectator_interaction = {setting}") as lab:
            a, b, c = lab.bot("Ann"), lab.bot("Bob"), lab.bot("Cid", 21)
            lab.place(Ann=0, Bob=1, Cid=2)
            for name in ("Ann", "Cid"):
                lab.server.run(f"gamemode spectator {name}", "Spectator")
            time.sleep(0.2)
            heard = hears(a, a, b, c)
            if setting == "false":
                assert list(heard) == ["Cid"], heard
            else:
                assert list(heard) == ["Bob", "Cid"] and heard["Bob"]["kind"] == PLACE, heard
                assert heard["Bob"]["place"] == (0.5, 1.62, 0.5), heard["Bob"]
            assert list(hears(b, a, b, c)) == ["Ann", "Cid"]


def groups():
    with Lab("groups", 26120) as lab:
        a, b, c = lab.bot("Ann"), lab.bot("Bob", 21), lab.bot("Cid")
        lab.place(Ann=0, Bob=1000, Cid=5)
        a.create("Miners", "p w", 2)
        wait(lambda: a.group)
        wait(lambda: b.groups == {a.group: ("Miners", True, 2)}, why=lambda: str(b.groups))
        b.join(a.group, "wrong")
        wait(lambda: b.wrong == 1)
        assert b.group is None
        b.join(a.group, "p w")
        wait(lambda: b.group == a.group)
        heard = hears(a, a, b, c)
        assert list(heard) == ["Bob"] and heard["Bob"]["kind"] == GROUP, heard
        assert not hears(c, a, b, c), "an isolated group hears nobody else"
        late = lab.bot("Late", 21)
        wait(lambda: a.group in late.groups and late.states[uuid.UUID(bytes=b.uuid)]["group"] == a.group)
        a.create("Open", None, 1)
        wait(lambda: a.group != b.group)
        lab.place(Late=3)
        assert sorted(hears(a, a, b, c, late)) == ["Cid", "Late"]
        b.leave()
        wait(lambda: b.group is None and len(b.groups) == 1, why="an empty group stays")
        # Names the client's own screen wouldn't let through.
        for name in ["", " x", "a\u202eb", "x" * 25]:
            c.create(name)
        c.join(uuid.uuid4())
        time.sleep(0.3)
        assert c.group is None and len(c.groups) == 1
        a.close()
        wait(lambda: not c.groups)
    with Lab("no_groups", 26124, "enable_groups = false\nallow_recording = false\nmax_voice_distance = 10.0\nwhisper_distance = 3\nvoice_host = \"voice.example.org:1\"\ncodec = \"AUDIO\"") as lab:
        a = lab.bot("Ann", 21)
        assert a.settings == {"codec": 1, "mtu": 1275, "distance": 10.0, "keep_alive": 1000, "groups": False, "host": "voice.example.org:1", "recording": False}, a.settings
        a.create("x")
        a.command("voicechat leave")
        said(a, "groups_disabled")
        assert a.group is None


def commands():
    with Lab("commands", 26130) as lab:
        a, b, c = lab.bot("Ann"), lab.bot("Bob", 21), lab.plain("Cid")
        a.command("voicechat invite Bob")
        said(a, "not_in_group")
        a.create('Say "hi"', "a\\b", 0)
        wait(lambda: a.group)
        a.command("voicechat invite Cid")
        said(a, "player_no_voicechat")
        a.command("voicechat invite Bob")
        said(a, "invite_successful")
        invite = said(b, "message.voicechat.invite")
        click = next(part["click_event"] for whole in invite["with"] for part in whole.get("extra", []) if "click_event" in part)
        assert click["action"] == "run_command", click
        b.command(click["command"].removeprefix("/"))
        said(b, "join_successful")
        wait(lambda: b.group == a.group)
        b.command("voicechat leave")
        said(b, "leave_successful")
        wait(lambda: b.group is None)
        b.command('voicechat join "Say \\"hi\\"" nope')
        said(b, "wrong_password")
        b.command('voicechat join "Say \\"hi\\"" "a\\\\b"')
        wait(lambda: b.group == a.group)
        b.command("voicechat join Nowhere")
        said(b, "group_does_not_exist")
        b._send(15, varint(5) + varint(16) + b"/voicechat join ")
        wait(lambda: 5 in b.suggestions)
        assert b.suggestions[5] == ['"Say \\"hi\\""'], b.suggestions
        c.command("voicechat")
        said(c, "/voicechat leave")
        c.command("voicechat join x")
        said(c, "player_no_voicechat")
        c.command("voicechat test Ann")
        time.sleep(0.5)
        assert "Testing" not in str(c.system), "a player without the permission ran a test"
        lab.server.run("voicechat leave", "Only players can use this command")
        lab.server.run("voicechat test Cid", "doesn't have Simple Voice Chat")
        lab.server.run("voicechat test Bob", "Testing their voice chat connection")
        lab.server.run("voicechat test Bob", "They're being tested already")
        line = lab.server.wait_log("Bob answered")
        assert "100 of 100" in line, line
        assert float(line.split(" ms on average")[0].split()[-1]) < 20, line
        d = lab.plasmo("Dan")
        lab.server.run("voicechat test Dan", "Testing their voice chat connection")
        line = lab.server.wait_log(r"Dan answered (\d+) of \1 ")
        assert float(line.split(" ms on average")[0].split()[-1]) < 20, line
        d.close()
        lab.server.run("op Ann", "operator")
        a.command("voicechat test Bob")
        said(a, "Bob answered 100 of 100", 10)
        b.answers = False
        lab.server.run("voicechat test Bob")
        lab.server.wait_log("Bob answered none of 100", 15)


def versions():
    with Lab("versions", 26150) as lab:
        a = lab.bot("Ann")
        for number, version in enumerate([18, 0, -1, 22, 2**31 - 1]):
            old = lab.bot(f"Old{number}", version, up=False)
            said(old, "incompatible_version")
            time.sleep(0.1)
            assert not old.secret and "secret" not in old.payloads, old.payloads
            assert not old.kicked
        a.ask(20)
        wait(lambda: a.secrets == 2 and a.connected.is_set())


def late_channels():
    """What the server sends before a client has said which channels it reads is lost."""
    with Lab("late_channels", 26155) as lab:
        a = lab.bot("Ann")
        a.create("Ours")
        wait(lambda: a.group)
        b = lab.bot("Bob", 21, silent=0.4)
        assert b.secrets == 1 and a.group in b.groups and len(b.states) == 2, b.payloads
        c = lab.bot("Cid", silent=2.2)
        assert a.group in c.groups


def timeouts():
    with Lab("timeouts", 26160, "keep_alive = 1000") as lab:
        a, b = lab.bot("Ann"), lab.bot("Bob", 21)
        lab.place(Ann=0, Bob=0)
        b.answers = False
        wait(lambda: b.secrets == 2, 16, "a silent client got no new secret")
        assert a.secrets == 1
        b.answers = True
        b.up()
        assert list(hears(a, a, b)) == ["Bob"]
        # Its address changes, as behind a router that gave its port away.
        b.udp.close()
        b.udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        b.udp.bind(("127.0.0.1", 0))
        b.connected.clear()
        threading.Thread(target=b.listen, daemon=True).start()
        wait(lambda: b.secrets == 3 and b.connected.is_set(), 16, "a client with a new address wasn't connected anew")
        assert list(hears(a, a, b)) == ["Bob"]


def reloads():
    with Lab("reloads", 26170) as lab:
        a, b = lab.bot("Ann"), lab.bot("Bob", 21)
        a.create("Kept", "pw", 2)
        wait(lambda: a.group)
        b.join(a.group, "pw")
        wait(lambda: b.group)
        group = a.group
        for count in range(2, 6):
            lab.server.run("plugin reload voicechat")
            wait(lambda: a.secrets == b.secrets == count and a.connected.is_set() and b.connected.is_set(), 10, lambda: f"no new secret: {a.secrets} {b.secrets}\n" + lab.server.log()[-1500:])
            assert list(hears(a, a, b)) == ["Bob"]
            assert a.states[uuid.UUID(bytes=b.uuid)]["group"] == group
        lab.settings.write_text(lab.settings.read_text().replace(f"{lab.port + 1}", f"{lab.port + 2}").replace("max_voice_distance = 48.0", "max_voice_distance = 20.0"))
        lab.server.run("plugin reload voicechat")
        wait(lambda: a.address[1] == lab.port + 2 and a.connected.is_set())
        assert a.settings["distance"] == 20.0
        socket.socket(socket.AF_INET, socket.SOCK_DGRAM).bind(("127.0.0.1", lab.port + 1))
        lab.settings.write_text("port = 'x'\nbind_address = \"127.0.0.1\"\n")
        lab.server.run("plugin reload voicechat", "config.toml can't be used")


def restart():
    with Lab("restart", 26180) as lab:
        a, b = lab.bot("Ann"), lab.bot("Bob", 21)
        a.create("Kept", None, 0)
        wait(lambda: a.group)
        lab.server.run("restart")
        wait(lambda: a.secrets == 2 and b.secrets == 2 and a.connected.is_set() and b.connected.is_set(), 90, lambda: f"{a.secrets} {b.secrets} {a.kicked} {b.kicked}\n" + "\n".join(lab.server.lines[-30:]))
        time.sleep(1)
        assert not a.kicked and list(hears(b, a, b)) == ["Ann"]
        assert b.states[uuid.UUID(bytes=a.uuid)]["group"] == a.group


def fresh():
    """With no config.toml there, the first start writes one, with a comment for each setting."""
    lab = Lab("fresh", 26140)
    shutil.rmtree(lab.settings.parent)
    with lab:
        lab.server.wait_log("listens on UDP port 24454|can't use UDP port 24454")
        written = lab.settings.read_text()
        assert "# Where clients connect for voice chat" in written and "port = 24454" in written, written


def port_in_use():
    taken = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    taken.bind(("127.0.0.1", 26191))
    with Lab("port_in_use", 26190) as lab:
        a = lab.bot("Ann", up=False)
        lab.server.wait_log("can't use UDP port 26191")
        wait(lambda: a.secrets)
        taken.close()
        lab.server.wait_log("listens on UDP port 26191")
        # The mod tries again by itself, each second.
        a.say(bytes([AUTHENTICATE]))
        a.up()


def hostile():
    with Lab("hostile", 26200) as lab:
        a, b = lab.bot("Ann"), lab.bot("Bob", 21)
        lab.place(Ann=0, Bob=0)
        udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        udp.settimeout(1)
        address = a.address
        body = os.urandom(16) + struct.pack(">q", 5)
        udp.sendto(b"\xff" + PING.bytes + b"\x18" + body, address)
        assert udp.recv(100) == body, "an outside ping"
        for size in (0, 23, 25, 900):
            udp.sendto(b"\xff" + PING.bytes + varint(size) + os.urandom(size), address)
        rng = random.Random(7)
        for _ in range(20000):
            head = rng.choice([b"", b"\xff", b"\xff" + a.uuid, b"\xff" + b.session, b"\xff" + a.uuid + varint(rng.randrange(80))])
            udp.sendto(head + rng.randbytes(rng.randrange(120)), address)
        for size in (0, 5000, 60000):
            udp.sendto(b"\xff" * size, address)
        udp.settimeout(0.3)
        try:
            raise AssertionError(f"garbage was answered: {udp.recv(100)!r}")
        except TimeoutError:
            pass
        # Garbage under a real key, and what's real but cut.
        for _ in range(300):
            a.say(rng.randbytes(rng.randrange(1, 60)))
        time.sleep(5)
        assert list(hears(a, a, b)) == ["Bob"], "after garbage"
        # Somebody else can't speak as Ann, nor send again what she sent.
        for channel in ["request_secret", "update_state", "client_state", "create_group", "set_group", "leave_group", "secret", "nothing"]:
            for _ in range(60):
                b.payload(f"voicechat:{channel}", rng.randbytes(rng.randrange(0, 60)))
        time.sleep(1)
        # Random state packets can be valid. Turn the microphone back on before speaking.
        b.set_state(False)
        assert not b.kicked, b.kicked
        floods = lab.bot("Flood")
        lab.place(Flood=0)
        start = len(a.sounds)
        for _ in range(4000):
            floods.speak()
        time.sleep(1)
        got = len(a.sounds) - start
        assert 300 <= got <= 700, f"{got} of 4,000 packets came through"
        assert sorted(hears(b, a, b, floods)) == ["Ann", "Flood"]
        assert a.connected.is_set()


def mixed():
    with Lab("mixed", 26220) as lab:
        a, b = lab.bot("Ann"), lab.bot("Bob", 21)
        c, d = lab.plasmo("Cid"), lab.plasmo("Dan")
        assert c.key != d.key and c.server_id == d.server_id
        assert c.activations == {"proximity", "whisper", "groups"}, c.activations
        lab.place(Ann=0, Bob=8, Cid=10, Dan=16)
        for speaker in [a, b, c, d]:
            heard = hears(speaker, a, b, c, d)
            assert len(heard) == 3, (speaker.name, heard)
            for listener in [c, d]:
                if listener != speaker:
                    source = heard[listener.name]["source"]
                    wait(lambda: source in listener.sources)
                    assert listener.sources[source][:2] == ("PLAYER", speaker.uuid)

        def state():
            return b.states[uuid.UUID(bytes=c.uuid)]

        c.payload("plasmo:voice/v2", bytes([11, 0, 1]))
        wait(lambda: state()["muted"])
        assert not hears(c, a, b, d) and hears(a, c)
        c.payload("plasmo:voice/v2", bytes([11, 1, 0]))
        wait(lambda: state()["disabled"])
        assert not hears(c, a, b, d) and not hears(a, c)
        c.payload("plasmo:voice/v2", bytes([11, 0, 0]))
        wait(lambda: not state()["disabled"])
        a.speak(TONE)
        wait(lambda: any(sound["audio"] == TONE for sound in c.sounds))
        full = os.urandom(1275)
        c.speak(full)
        wait(lambda: all(any(sound["audio"] == full for sound in bot.sounds) for bot in [a, b, d]))
        a.speak(b"")
        wait(lambda: c.ends)
        c.speak(b"")
        wait(lambda: any(sound["audio"] == b"" for sound in a.sounds))
        lab.place(Bob=70, Dan=80)
        assert not hears(c, a, b, d, distance=5)
        assert not hears(c, a, b, d, line="whisper")
        c.speak(b"update", distance=32)
        wait(lambda: any(sound["audio"] == b"update" for sound in a.sounds))
        assert hears(c, a, b, d, line="whisper")["Ann"]["distance"] == 16
        wait(lambda: c.preview == 16)
        assert not hears(c, a, b, d, line="priority", distance=128)
        assert not hears(c, a, b, d, line="broadcast")
        assert hears(a, c, whispering=True)["Cid"]["distance"] == 24
        c.command("groups create name: Miners password: rock")
        said(c, "Created voice group")
        group = wait(lambda: next(iter(a.groups), None))
        b.join(group, "no")
        wait(lambda: b.wrong)
        b.join(group, "rock")
        wait(lambda: b.group == group)
        wait(lambda: c.members == {"Bob", "Cid"})
        assert not d.members
        assert list(hears(c, a, b, d, line="groups")) == ["Bob"]
        sound = hears(b, a, c, d)["Cid"]
        wait(lambda: sound["source"] in c.sources)
        assert c.sources[sound["source"]][:2] == ("DIRECT", b.uuid)
        old = c.key
        lab.server.run("plugin reload voicechat")
        wait(lambda: c.configs == 2 and b.secrets == 2 and b.connected.is_set(), 12)
        assert old != c.key and list(hears(c, a, b, d, line="groups")) == ["Bob"]
        wait(lambda: c.members == {"Bob", "Cid"})
        c.command("groups ban Bob")
        wait(lambda: b.group is None and c.members == {"Cid"})
        assert not hears(c, a, b, d, line="groups")


def activations():
    with Lab("activations", 26230, "spectator_interaction = true\nenable_sculk = true") as lab:
        a, b, c = lab.bot("Ann"), lab.plasmo("Bob"), lab.bot("Cid", 21)
        lab.place(Ann=0, Bob=10, Cid=100)
        lab.server.run("op Bob")
        lab.server.run("op Ann")
        wait(lambda: b.packets.count(19) == 2)
        assert sorted(hears(b, a, c, line="priority", distance=500)) == ["Ann", "Cid"]
        a.command("voicechat priority 120")
        said(a, "uses priority")
        assert hears(a, b, c)["Bob"]["distance"] == 120
        a.command("voicechat normal")
        said(a, "priority are off")
        a.command("vbc server")
        said(a, "microphone now broadcasts")
        assert hears(a, b, c)["Cid"]["kind"] == GROUP
        a.command("vbc off")
        said(a, "Broadcast and priority are off")
        a.command("vbc server")
        wait(lambda: sum("microphone now broadcasts" in str(m) for m in a.system) == 2)
        a.create("Private")
        wait(lambda: a.group)
        assert not hears(a, b, c)
        a.command("voicechat priority")
        said(a, "Leave your voice group")
        a.leave()
        wait(lambda: not a.group)
        assert list(hears(a, b, c)) == ["Bob"]
        b.command("vbc range 12")
        said(b, "Broadcast activation")
        assert list(hears(b, a, c, line="broadcast")) == ["Ann"]
        lab.server.run("execute in minecraft:the_nether run tp Cid 0 90 0", "Teleported Cid")
        b.command("vbroadcast world minecraft:the_nether")
        wait(lambda: sum("Broadcast activation" in str(m) for m in b.system) == 2, why=lambda: str(b.system))
        assert list(hears(b, a, c, line="broadcast")) == ["Cid"]
        b.command("vbc server")
        wait(lambda: sum("Broadcast activation" in str(m) for m in b.system) == 3)
        assert sorted(hears(b, a, c, line="broadcast")) == ["Ann", "Cid"]
        a.command("groups create name: Staff permissions: voicechat.admin")
        wait(lambda: a.group)
        b.command("groups join Staff")
        wait(lambda: b.members == {"Ann", "Bob"})
        lab.server.run("deop Bob")
        wait(lambda: b.packets.count(20) == 2 and not b.members)
        assert not hears(a, b, c)
        a.leave()
        wait(lambda: not a.group)
        assert not hears(b, a, c, line="broadcast")
        lab.server.run("gamemode spectator Ann", "Spectator")
        time.sleep(0.2)
        source = hears(a, b)["Bob"]["source"]
        wait(lambda: b.sources.get(source, [None])[0] == "STATIC")
        lab.server.run("spectate Bob Ann")
        lab.place(Bob=100)
        assert hears(a, b)["Bob"]["source"] == source
        wait(lambda: b.positions[source][0] == 100.5)


def vibrations():
    with Lab("vibrations", 26240, "enable_sculk = true") as lab:
        a, b = lab.bot("Ann"), lab.plasmo("Bob")
        lab.server.run("fill -10 -1 -10 10 -1 10 stone")
        lab.place(Ann=0, Bob=1)
        lab.server.run("setblock 2 0 0 minecraft:sculk_sensor")
        lab.server.run("summon minecraft:warden 4 0 2")
        time.sleep(2)
        a.create("Quiet")
        wait(lambda: a.group)
        a.speak(TONE)
        time.sleep(0.35)
        lab.server.run("execute if block 2 0 0 minecraft:sculk_sensor[sculk_sensor_phase=inactive] run say resting", "resting")
        b.speak(TONE)
        wait(lambda: any(sound["audio"] == TONE for sound in a.sounds))
        time.sleep(0.4)
        lab.server.run("execute if block 2 0 0 minecraft:sculk_sensor[sculk_sensor_phase=active] run say shaking", "shaking")
        suspects = lab.server.run("data get entity @e[type=warden,limit=1] anger", "suspects")
        assert ", ".join(map(str, struct.unpack(">4i", b.uuid))) in suspects, suspects


def persistent():
    lab = Lab("persistent", 26250)
    with lab:
        a, b = lab.bot("Ann"), lab.plasmo("Bob")
        server_id = b.server_id
        lab.server.run("groups create name: Hikers persistent: true password: rock", "Created voice group")
        group = wait(lambda: next(iter(a.persistent), None))
        b.command("groups join Hikers rock")
        said(b, "join_successful")
        a.join(group, "rock")
        wait(lambda: a.group)
    lab.bots.clear()
    with lab:
        a, b = lab.bot("Ann"), lab.plasmo("Bob")
        assert b.server_id == server_id and group in a.persistent
        lab.place(Ann=0, Bob=500)
        assert list(hears(b, a, line="groups")) == ["Ann"]
        assert list(hears(a, b)) == ["Bob"]


def switches():
    with Lab("switches", 26260, "enable_whisper = false\nenable_groups = false\nenable_priority = false\nenable_broadcast = false") as lab:
        a, b = lab.bot("Ann"), lab.plasmo("Bob")
        lab.place(Ann=0, Bob=1)
        assert b.activations == b.lines == {"proximity"}
        assert not hears(a, b, whispering=True)
        for line in ["broadcast", "priority", "whisper", "groups"]:
            assert not hears(b, a, line=line)
        assert list(hears(b, a)) == ["Ann"]
        lab.settings.write_text(lab.settings.read_text().replace("enable_plasmo = true", "enable_plasmo = false"))
        lab.server.run("plugin reload voicechat")
        wait(lambda: a.secrets == 2 and a.connected.is_set())
        assert not hears(b, a) and not hears(a, b)


def denied():
    """Without one of its capabilities nothing listens, though the server still starts the plugin."""
    with Lab("denied", 26270, files=[("capabilities.toml", '[plugins.voicechat]\ndeny = ["modded_clients"]\n')]) as lab:
        lab.server.wait_log("doesn't grant voicechat modded_clients")
        time.sleep(1)
        assert "listens on UDP port" not in lab.server.log()
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
            udp.bind(("127.0.0.1", 26271))


SCENARIOS = [vibrations, persistent, switches, mixed, activations, talking, spectators, groups, commands, versions, late_channels, timeouts, reloads, restart, fresh, port_in_use, hostile, denied]

if __name__ == "__main__":
    failed = []
    for scenario in SCENARIOS:
        if len(sys.argv) < 2 or scenario.__name__ in sys.argv[1:]:
            print(scenario.__name__, flush=True)
            started = time.monotonic()
            scenario()
            print(f"  passed in {time.monotonic() - started:.0f} s", flush=True)
