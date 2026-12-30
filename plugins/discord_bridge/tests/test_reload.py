"""The plugin is reloaded and stopped in the middle of its work."""

import os
import random
import re
import shutil
import signal
import threading
import time

from fake_discord import CHANNEL, EVENTS, THREAD, shown
from lab import WASM, Lab, run, step
from mc import Bot, wait

PORT = 25825


def numbers(discord, word):
    return [int(number) for message in list(discord.messages) for number in re.findall(rf"{word} (\d+)", shown(message))]


def reload():
    with Lab("reload", PORT) as lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT, "Maple")
        assert maple.ready.wait(20)
        discord.find("Maple joined")
        step("chat goes on through reloads, with nothing lost")
        sent = 0
        for turn in range(4):
            for _ in range(25):
                maple.chat(f"line {sent}")
                discord.say(f"answer {sent}")
                sent += 1
                time.sleep(0.01)
            server.run("plugin reload discord_bridge", "(?i)reloaded")
            wait(lambda: len(discord.identifies) == turn + 2, 15, "it didn't connect again")
        maple.chat(f"line {sent}")
        discord.find(f"line {sent}", 40)
        got = numbers(discord, "line")
        assert sorted(set(got)) == list(range(sent + 1)), sorted(set(range(sent + 1)) - set(got))
        assert len(got) == len(set(got)), "lines came twice"

        step("a version that doesn't load leaves the old one at work")
        wasm = server.folder / "plugins" / "discord_bridge.wasm"
        maple.chat("waits 1")
        wasm.write_bytes(b"\0asm broken")
        start = len(server.lines)
        server.run("plugin reload discord_bridge", "(?i)fail|refused|couldn't|can't|isn't")
        maple.chat("waits 2")
        discord.find("waits 2", 15)
        assert numbers(discord, "waits") == [1, 2], (numbers(discord, "waits"), server.lines[start:])
        shutil.copy(WASM, wasm)

        step("it's reloaded, and the server stopped, while both sides talk")
        done, count = threading.Event(), [0]
        def talk():
            while not done.is_set():
                try:
                    maple.chat(f"busy {count[0]}")
                except OSError:
                    return
                discord.say(f"busy too {count[0]}")
                count[0] += 1
                time.sleep(0.01)
        thread = threading.Thread(target=talk, daemon=True)
        thread.start()
        before = len(discord.identifies)
        for turn in range(3):
            server.run("plugin reload discord_bridge", "Reloaded plugin")
            wait(lambda: len(discord.identifies) == before + turn + 1, 15, "it didn't connect again")
            time.sleep(0.5)
        # The new version learns what's left of Discord's limit from its first answers.
        time.sleep(2.5)
        start = time.monotonic()
        assert server.stop() == 0
        took = time.monotonic() - start
        done.set()
        thread.join(5)
        assert took < 10, took
        wait(lambda: discord.socket is None, 5, "its connection stayed open")
        # Several may go out at once then, so another may come after it.
        assert any("The server has stopped" in shown(message) for message in discord.messages)
        got = numbers(discord, "busy")
        heard = [int(number) for number in re.findall(r"<Maple> busy (\d+)", server.log())]
        lost = sorted(set(heard) - set(got))
        assert len(got) == len(set(got)), "lines came twice"
        # What Discord's limit left no room for at the stop is counted in the log.
        told = sum(int(number) for number in re.findall(r"(\d+) messages may not", server.log()))
        assert len(lost) <= told, f"{len(lost)} of {len(heard)} lines were lost, and the log says {told}: {lost[:10]}"


def backlog():
    """What waits for several channels is more than one of the host's records holds."""
    channels = [CHANNEL, EVENTS, THREAD]
    with Lab("backlog", PORT + 140, channels="".join(f'[[channels]]\nid = "{id_}"\nevents = false\n' for id_ in channels)) as lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT + 140, "Maple")
        assert maple.ready.wait(20)
        maple.chat("before")
        for id_ in channels:
            discord.find("before", channel=id_)
        discord.fail = 503
        for number in range(480):
            maple.chat(f"kept {number} " + "\u4e16" * 240)
            time.sleep(0.02)
        server.wait_log("kept 479 ", 20)
        time.sleep(1)
        server.run("plugin reload discord_bridge", "(?i)reloaded")
        discord.limit = (50, 1.0)
        discord.fail = None
        for id_ in channels:
            discord.find("kept 479 ", 40, channel=id_)
            got = [int(number) for message in list(discord.messages) if message["channel"] == id_ for number in re.findall(r"kept (\d+)", shown(message))]
            assert got == sorted(set(got)) and len(got) >= 475, (id_, len(got))
        step(f"{len(got)} of 480 lines came to each of {len(channels)} channels")
        maple.close()


def lag():
    """Calcite stops plugins' calls in ticks that run late. The bridge has to work on after that."""
    with Lab("lag", PORT + 10) as lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT + 10, "Maple")
        assert maple.ready.wait(20)
        # The host's own copy of the config is from before this, and a crash brings it back.
        lab.configure(channels=f'[[channels]]\nid = "{EVENTS}"\n')
        lab.reload_config()
        done = threading.Event()
        def talk():
            count = 0
            while not done.is_set():
                maple.chat(f"laggy {count}")
                discord.say(f"laggy too {count}", channel=EVENTS)
                count += 1
                time.sleep(0.01)
        thread = threading.Thread(target=talk, daemon=True)
        thread.start()
        # The host cuts a plugin off for good at its fifth fault, so a slow machine stops short of that.
        end = time.monotonic() + 20
        while time.monotonic() < end and "(fault 3 of 5)" not in server.log():
            os.killpg(server.process.pid, signal.SIGSTOP)
            time.sleep(random.uniform(0.01, 0.12))
            os.killpg(server.process.pid, signal.SIGCONT)
            time.sleep(random.uniform(0.005, 0.1))
        done.set()
        thread.join()
        got, heard = numbers(discord, "laggy"), len(set(re.findall(r"<Maple> laggy \d+", server.log())))
        step(f"of {heard} lines said while ticks ran late, {len(set(got))} are there so far, {len(got) - len(set(got))} of them twice")
        maple.chat("steady 1")
        discord.find("steady 1", 30)
        # After three crashes the next session waits for 22 seconds, and a new session doesn't bring
        # what was said before it.
        end = time.monotonic() + 45
        while not any("steady 2" in text for text in maple.texts()):
            assert time.monotonic() < end, "Discord's chat no longer comes"
            discord.say("steady 2", channel=EVENTS)
            time.sleep(0.5)
        crashes = len(set(re.findall(r"\(fault \d+ of", server.log())))
        step(f"after {crashes} crashes, chat still goes where the newest config says")
        assert not [m for m in discord.messages if m["channel"] == CHANNEL and ("laggy" in shown(m) or "steady" in shown(m))]
        got = numbers(discord, "laggy")
        step(f"{heard - len(set(got))} never came, as the host stopped the calls that told of them")
        assert len(got) - len(set(got)) <= 5
        assert not re.search("(?i)plugin discord_bridge.*disabled", server.log()), "the bridge was cut off for good"
        maple.close()


def late(rate=1500, port=PORT + 15):
    """Calls the host stops in the middle of their work, not only where they call it. At this tick rate
    hardly any time is left in a tick, so that happens many times a second."""
    with Lab(f"late_{rate}", port) as lab:
        discord, server = lab.discord, lab.server
        maple = Bot(port, "Maple")
        assert maple.ready.wait(20)
        server.run(f"tick rate {rate}", "(?i)rate")
        end, count = time.monotonic() + 20, 0
        while time.monotonic() < end:
            maple.chat(f"hurried {count}")
            discord.say(f"hurried **too** {count} <https://example.com>")
            count += 1
            time.sleep(0.01)
        server.run("tick rate 20", "(?i)rate")
        maple.chat("steady 1")
        discord.find("steady 1", 30)
        discord.say("steady 2")
        wait(lambda: any("steady 2" in text for text in maple.texts()), 30, "Discord's chat no longer comes")
        got = numbers(discord, "hurried")
        step(f"of {count} lines said, {len(set(got))} came, {len(got) - len(set(got))} of them twice, over {len(discord.identifies)} sessions")
        log = server.log()
        assert not re.search(r"\(fault \d+ of", log), "a stopped call was made a fault"
        assert len(discord.identifies) == 1, "the bridge started over"
        maple.close()


def stop():
    """A server that stops with messages waiting sends them with its goodbye."""
    # Calcite gives a plugin little time in a tick for what one player sends, and past it the plugin
    # isn't told of their chat. All of these lines come at once, so they get longer.
    lab = Lab("stop", PORT + 5, calcite={"plugin-tick-budget-ms": 1000})
    with lab:
        discord = lab.discord
        maple = Bot(PORT + 5, "Maple")
        assert maple.ready.wait(20)
        discord.find("Maple joined")
        for number in range(150):
            maple.chat(f"last {number}")
        lab.server.run("discord status", "messages sent")
        start = time.monotonic()
    took = time.monotonic() - start
    got = numbers(discord, "last")
    assert sorted(got) == list(range(150)) and took < 8, (got, took)
    assert any("The server has stopped" in shown(message) for message in discord.messages)

    step("and one that can't reach Discord doesn't wait for it")
    lab = Lab("stop", PORT + 5)
    with lab:
        maple = Bot(PORT + 5, "Maple")
        assert maple.ready.wait(20)
        lab.discord.fail = 503
        maple.chat("never")
        lab.server.wait_log("can't be reached", 10)
        start = time.monotonic()
    assert time.monotonic() - start < 8, time.monotonic() - start
    assert re.search(r"\d+ messages may not have got to Discord", lab.server.log())


if __name__ == "__main__":
    run(reload, backlog, lag, late, stop)
