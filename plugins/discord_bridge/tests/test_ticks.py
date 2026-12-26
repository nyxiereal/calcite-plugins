"""How long ticks take under a flood of chat, with the bridge and without, and what an empty
server's pause does to it."""

import re
import threading
import time

from fake_discord import shown
from lab import Lab, run, step
from mc import Bot, wait

PORT = 25835
PLAYERS, SECONDS = 30, 15


def flood(port, bridge):
    """The /mspt figures of a server whose players all talk as Discord does."""
    lab = Lab(f"flood-{'with' if bridge else 'without'}", port, **({} if bridge else {"token": "", "online": False}))
    if not bridge:
        for file in lab.server.folder.glob("plugins/discord_bridge.*"):
            file.unlink()
        lab.discord.start()
    with lab:
        bots = [Bot(port, f"Player{number}") for number in range(PLAYERS)]
        assert all(bot.ready.wait(30) for bot in bots)
        time.sleep(3)
        end, said = time.monotonic() + SECONDS, 0
        while time.monotonic() < end:
            for bot in bots:
                bot.chat(f"flood {said} **with** _marks_ and @everyone and some more words to say")
                said += 1
            for _ in range(10):
                lab.discord.say(f"answer {said} with **bold**, <https://example.com> and `code`, over and over")
            time.sleep(0.1)
        start = len(lab.server.lines)
        lab.server.run("mspt", r"\d+(\.\d+)?.*\d")
        time.sleep(0.3)
        report = [line.split("]: ", 1)[-1] for line in lab.server.lines[start:] if re.search("(?i)ms|tick|avg|p9", line) and "flood" not in line and "answer" not in line]
        alive = wait(lambda: lab.server.run("list", "There are"), 5)
        assert f"There are {PLAYERS} of" in alive
        if bridge:
            lab.server.run("discord status", "messages sent")
            wait(lambda: any("dropped" in shown(message) for message in list(lab.discord.messages)), 10, "Discord wasn't told of dropped lines")
        for bot in bots:
            bot.close()
    return said, report


def ticks():
    results = {}
    threads = [threading.Thread(target=lambda b=b, p=p: results.__setitem__(b, flood(p, b))) for b, p in ((True, PORT), (False, PORT + 4))]
    [thread.start() for thread in threads]
    [thread.join() for thread in threads]
    assert len(results) == 2, "a flood failed"
    for bridge, (said, report) in sorted(results.items()):
        step(f"{'with' if bridge else 'without'} the bridge, {said} lines from {PLAYERS} players in {SECONDS} s:")
        for line in report:
            print("   ", line)


def paused():
    """What an empty server that has paused does with the bot."""
    with Lab("paused", PORT + 8, properties={"pause-when-empty-seconds": "3"}) as lab:
        lab.server.wait_log("(?i)paus", 20)
        time.sleep(1)
        beats, closes = lab.discord.beats, len(lab.discord.closes)
        time.sleep(6)
        step(f"{lab.discord.beats - beats} heartbeats in 6 s, {len(lab.discord.closes) - closes} connections closed")
        lab.discord.say("anyone there?")
        try:
            step(f"/players says {lab.discord.interact('players')[0]!r}")
        except AssertionError as error:
            step(str(error))


if __name__ == "__main__":
    run(ticks, paused)
