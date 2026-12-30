"""Hostile people, large servers and a Discord that misbehaves. Ports 25900 to 25999.

The host ends the plugin when a tick's work takes too long, and turns it off after five times in a minute,
so most of these check that it never does."""

import json
import re
import threading
import time

import fake_discord
from fake_discord import APP, CHANNEL, EVENTS, GUILD, THREAD, TOKEN, Id, etf, shown
from lab import CHANNELS, Lab, run, step
from mc import Bot, plain, wait

PORT = 25900


class Loose(Lab):
    """A lab that leaves the checks at its end to the scenario."""

    def __enter__(self):
        try:
            return super().__enter__()
        except BaseException as error:
            [step(line) for line in faults(self)]
            self.__exit__(type(error))
            raise

    def check(self, code, log):
        step(f"exit {code}, {len(faults(self))} faults, {len(self.discord.problems)} refusals by the fake {self.discord.problems[:3]}")


def faults(lab):
    return [line for line in lab.server.lines if re.search("(?i)fault|budget|disabled|crash", line) and "discord_bridge" in line]


def bot(port, name="Maple"):
    found = Bot(port, name)
    assert found.ready.wait(20)
    return found


def alive(lab, player, text):
    lab.discord.say(text)
    try:
        wait(lambda: any(text in line for line in player.texts()), 15)
        return True
    except AssertionError:
        return False


def slow_message():
    """Messages from one Discord user that were slow to read, each of 2000 characters."""
    with Loose("slow_message", PORT) as lab:
        maple = bot(PORT)
        assert alive(lab, maple, "before")
        texts = ["http://." * 125 + ")" * 1000, "[" * 2000, "<" * 1999 + ">", "*\\*" * 666, "<@" * 999 + ">", "[a](((" * 333, "||*a* " * 333, "*a **b __c ~~d ||e " * 105]
        for text in texts:
            lab.discord.say(text)
            time.sleep(0.5)
        # All at once, and as what a reply quotes.
        for text in texts:
            lab.discord.say(text)
        time.sleep(3)
        [step(line) for line in faults(lab)]
        step(f"{len(lab.discord.identifies)} identifies")
        ok = alive(lab, maple, "after")
        maple.chat("from the game")
        try:
            lab.discord.find("from the game")
        except AssertionError:
            ok = False
        assert ok, "the bridge is dead"
        assert not faults(lab)


def invalid_sessions():
    """Discord answers every identify with an invalid session."""
    lab = Loose("invalid_sessions", PORT + 3, online=False)
    lab.discord.start()
    original = fake_discord.FakeDiscord.dispatch
    lab.discord.dispatch = lambda name, data: lab.discord.op(9, False) if name == "READY" else original(lab.discord, name, data)
    with lab:
        time.sleep(60)
        count = len(lab.discord.identifies)
        asked = sum(path == "/gateway/bot" for _, _, path, _ in lab.discord.requests)
    step(f"{count} identifies in 60 s, {count * 1440} a day, with {asked} looks at what's left of the day's 1000")
    assert count <= 6, "no backoff"


def short_sessions():
    """Each session starts, then ends with a code that needs a new one."""
    lab = Loose("short_sessions", PORT + 6, online=False)
    lab.discord.start()
    original = fake_discord.FakeDiscord.dispatch
    def dispatch(name, data):
        original(lab.discord, name, data)
        if name == "READY":
            lab.discord.socket.close(4009, "Session timed out.")
    lab.discord.dispatch = dispatch
    with lab:
        time.sleep(60)
        count = len(lab.discord.identifies)
        asked = sum(path == "/gateway/bot" for _, _, path, _ in lab.discord.requests)
    step(f"{count} identifies in 60 s, {count * 1440} a day, with {asked} looks at what's left of the day's 1000")
    assert count <= 6, "no backoff"


def big_guild():
    """A Discord server near its limits: 500 channels with 20 overwrites each and 250 roles."""
    lab = Loose("big_guild", PORT + 9)
    d = lab.discord
    overwrites = [{"id": str(3 * 10**17 + n), "type": 0, "allow": "1024", "deny": "2251799813685248"} for n in range(20)]
    for n in range(497):
        id_ = 21 * 10**16 + n
        d.channels[id_] = {"id": Id(id_), "guild_id": Id(GUILD), "type": 0, "name": f"channel-{n}", "topic": "some words on what this channel is for " * 3, "parent_id": None, "position": n, "nsfw": False, "last_message_id": str(id_), "rate_limit_per_user": 0, "permission_overwrites": overwrites, "flags": 0}
    for n in range(247):
        d.roles.append({"id": Id(31 * 10**16 + n), "name": f"role {n}", "description": None, "color": n, "colors": {"primary_color": n, "secondary_color": None, "tertiary_color": None}, "position": 10 + n, "hoist": False, "managed": False, "mentionable": False, "permissions": "2251799813685247", "icon": None, "unicode_emoji": None, "flags": 0})
    step(f"the channels take {len(json.dumps(list(d.channels.values())))} bytes, and the roles {len(json.dumps(d.roles))}")
    with lab:
        maple = bot(PORT + 9)
        time.sleep(12)
        [step(line) for line in faults(lab)]
        step(f"{len(d.identifies)} identifies")
        assert alive(lab, maple, "hello") and not faults(lab)


def missed_messages():
    """A resume brings what a busy channel said during a short cut."""
    for count in (50, 200, 600):
        with Loose(f"missed_{count}", PORT + 12) as lab:
            maple = bot(PORT + 12)
            assert alive(lab, maple, "before")
            port = lab.discord.port
            lab.discord.drop()
            socket_free = lab.discord.connected
            for number in range(count):
                lab.discord.say(f"missed {number} **with** some <https://example.com/{number}> words, and a few more to make it usual")
            time.sleep(10)
            step(f"{count} missed: {len(lab.discord.resumes)} resumes, {len(lab.discord.identifies)} identifies")
            [step(line) for line in faults(lab)]
            assert alive(lab, maple, "after")
            assert not faults(lab), count
            maple.close()


def thread_webhook():
    """A thread's messages with a webhook from the config, with the bot's token and without."""
    for number, token in enumerate((TOKEN, "")):
        lab = Loose(f"thread_webhook_{number}", PORT + 15 + 3 * number, token=token)
        hook = lab.discord.add_webhook(CHANNEL)
        lab.channels = f'[[channels]]\nid = "{THREAD}"\nwebhook_url = "https://discord.com/api/webhooks/{hook["id"]}/{hook["token"]}"\n'
        lab.configure()
        with lab:
            maple = bot(lab.port)
            time.sleep(3)
            maple.chat("for the thread")
            said = lab.discord.find("for the thread")
            where = {shown(m): "thread" if m["channel"] == THREAD else "parent" for m in lab.discord.messages}
            step(f"{'with' if token else 'without'} a token: {where}")
            # What's written in a thread that's gone waits for it, and no one else sees it.
            lab.discord.channels.pop(THREAD)
            maple.chat("not for the channel")
            lab.server.wait_log("messages wait|can't write in channel", 15)
            time.sleep(3)
            assert not [m for m in lab.discord.messages if "not for the channel" in shown(m)]
            maple.close()
        assert all(m["channel"] == THREAD for m in lab.discord.messages), "it went to the thread's channel"


def reload_in_flight():
    """/discord reload and /plugin reload while Discord hasn't answered a message yet."""
    for number, command in enumerate(("discord reload", "plugin reload discord_bridge")):
        with Loose(f"in_flight_{number}", PORT + 21 + 3 * number) as lab:
            maple = bot(lab.port)
            lab.discord.find("Maple joined")
            maple.chat("warm")
            lab.discord.find("warm")
            time.sleep(2.5)
            slow, reloaded = threading.Event(), threading.Event()
            answer = lab.discord.answer
            def wait_first(request):
                if "/webhooks/" in request.path and request.command == "POST" and not slow.is_set():
                    slow.set()
                    # Left unread, it would be taken for the connection's next request.
                    request.rfile.read(int(request.headers["Content-Length"]))
                    reloaded.wait(20)
                    request.send_response(503)
                    request.send_header("Content-Length", "0")
                    return request.end_headers()
                return answer(request)
            lab.discord.answer = wait_first
            maple.chat("under way")
            assert slow.wait(5)
            maple.chat("behind it")
            time.sleep(0.2)
            lab.server.run(command, "(?i)again|reloaded")
            reloaded.set()
            lab.discord.find("behind it", 20)
            time.sleep(3)
            text = "\n".join(map(shown, lab.discord.messages))
            step(f"{command}: 'under way' came {text.count('under way')} times, and the log says {[l for l in lab.server.lines if 'may not' in l or 'lost' in l]}")
            maple.close()
        # What's under way as the plugin itself is replaced can't be known, so it isn't sent twice.
        assert text.count("under way") == (1 if number == 0 else 0) and text.count("behind it") == 1, text


def empty_presence():
    """The status line is turned off with /discord reload."""
    with Loose("empty_presence", PORT + 27) as lab:
        wait(lambda: lab.discord.presences or lab.discord.identifies[0]["presence"], 20)
        lab.configure('[bot]\npresence = ""')
        lab.reload_config()
        before = len(lab.discord.presences)
        time.sleep(20)
        step(f"{len(lab.discord.presences) - before} updates after presence was emptied")
        lab.discord.drop(4009, "Session timed out.")
        wait(lambda: len(lab.discord.identifies) == 2, 20)
        shown_ = lab.discord.identifies[1]["presence"]
        step(f"the next session starts with {shown_ and shown_['activities'][0]['name']!r}")
        assert not shown_



def heavy_replay():
    """A resume with fewer messages, each as long as Discord takes."""
    for count in (20, 60, 100):
        with Loose(f"heavy_{count}", PORT + 33) as lab:
            maple = bot(PORT + 33)
            assert alive(lab, maple, "before")
            lab.discord.drop()
            for number in range(count):
                lab.discord.say((f"**{number}** *some* `code` <@{number + 10**17}> https://example.com/{number} ||x|| " * 40)[:2000])
            time.sleep(8)
            step(f"{count} missed: {len(lab.discord.resumes)} resumes, {len(lab.discord.identifies)} identifies, {len(faults(lab))} faults")
            maple.close()


def many_players():
    """The plugin starts while many players are on, so all their looks at advancements share ticks."""
    with Loose("many_players", PORT + 36, properties={"max-players": "400"}) as lab:
        bots = []
        for count in (100, 300):
            while len(bots) < count:
                bots.append(bot(PORT + 36, f"P{len(bots)}"))
            lab.server.run("plugin reload discord_bridge", "(?i)reloaded")
            before = len(faults(lab))
            time.sleep(12)
            step(f"{count} players: {len(faults(lab)) - before} log lines of faults in 12 s")
        [step(line) for line in faults(lab)[:7]]
        ok = alive(lab, bots[0], "still here")
        [one.close() for one in bots]
        assert ok and not faults(lab)


def odd_frames():
    """Frames from the gateway that no Discord should send."""
    frames = {"a list of 4 billion": b"\x83l\xff\xff\xff\xff", "lists 100000 deep": b"\x83" + b"l\0\0\0\1" * 100000, "a cached atom": b"\x83R\0", "nonsense": b"{}"}
    for number, (name, frame) in enumerate(frames.items()):
        with Loose(f"odd_{number}", PORT + 39) as lab:
            maple = bot(PORT + 39)
            lab.discord.socket.send(frame)
            time.sleep(4)
            step(f"{name}: {len(faults(lab))} log lines of faults, alive after: {alive(lab, maple, 'after')}")
            maple.close()



def hostile_text():
    """What a hostile player can put into Discord, and a hostile Discord user into the game and the log."""
    config = f'[to_discord]\nmarkdown = true\n[to_minecraft]\nformat = "<gray>{{role}} {{name}} {{channel}}:</gray> {{message}}"\n[console]\nenabled = true\nroles = ["{fake_discord.ADMINS}"]\ncommands = ["say", "time set"]\n'
    with Loose("hostile_text", PORT + 45, config) as lab:
        maple = bot(PORT + 45)
        discord, server = lab.discord, lab.server
        wait(lambda: "console" in discord.commands, 10)
        for text in ("@everyone", "@here", "@\u200beveryone", "<@&300000000000000001>", "\"}, \"tts\": true, \"x\": \"", "<t:1:R> </op:1>"):
            maple.chat(text)
        time.sleep(4)
        sent = [m for m in discord.messages if m["channel"] == CHANNEL]
        assert all(m["allowed_mentions"] == {"parse": []} and set(m) <= {"content", "username", "avatar_url", "allowed_mentions", "embeds", "channel", "at", "by_webhook"} for m in sent), sent
        assert "@everyone" not in "".join(map(shown, sent)) and "@here" not in "".join(map(shown, sent))
        hostile = "<click:run_command:'/op x'>a</click> {name} [x](javascript:alert(1)) <https://a.b/\u00a7k> \u00a7c \u2028 {\"text\":\"x\"}"
        for text in (hostile, "[spoof](https://ok.example/%0a%zz\"')", "||" + hostile + "||"):
            discord.say(text, author={"global_name": "<red>{message}</red>", "username": "ann\n[INFO] fake"})
        time.sleep(3)
        for message in maple.system:
            from mc import parts
            for part in parts(message):
                click = part.get("click_event")
                assert not click or click["action"] == "open_url" and click["url"].startswith("http"), click
                assert "\u00a7" not in part.get("text", "")
        def console(line, roles=(fake_discord.ADMINS,)):
            return discord.interact("console", {"command": line}, roles)[0]
        for line in ("op Maple", "minecraft:op Maple", "say", "say hi\nop Maple", "saying x", "time  set 5", "time set;op Maple", "SAY x", "//say x", "/ op Maple", "execute run op Maple", "say \u00a7chi", "time add 5"):
            step(f"{line!r}: {console(line)[:45]}")
        assert "aren't allowed" in console("say x", roles=()) and "aren't allowed" in console("say x", roles=(GUILD, fake_discord.MODS))
        time.sleep(1)
        assert "Made Maple a server operator" not in server.log()
        assert not any(line.startswith("[INFO] fake") for line in server.lines)
        assert not faults(lab), faults(lab)
        maple.close()



def fault_loses_queue():
    """What waits for Discord when one hostile message stops the plugin."""
    with Loose("fault_loses_queue", PORT + 51) as lab:
        maple = bot(PORT + 51)
        lab.discord.find("Maple joined")
        lab.discord.fail = 503
        for number in range(40):
            maple.chat(f"waiting {number}")
        time.sleep(1)
        lab.discord.say("http://." * 125 + ")" * 1000)
        time.sleep(1)
        lab.discord.fail = None
        maple.chat("afterwards")
        lab.discord.find("afterwards", 40)
        got = {n for m in lab.discord.messages for n in re.findall(r"waiting (\d+)", shown(m))}
        step(f"{len(got)} of 40 waiting lines came")
        maple.close()
    assert len(got) == 40



if __name__ == "__main__":
    run(slow_message, invalid_sessions, short_sessions, big_guild, missed_messages, thread_webhook, reload_in_flight, empty_presence, heavy_replay, many_players, odd_frames, hostile_text, fault_loses_queue)
