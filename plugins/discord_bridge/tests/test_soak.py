"""Eleven minutes of many players and messages, with disconnects, limits and errors all the while."""

import random
import re
import sys
import threading
import time
from pathlib import Path

from fake_discord import shown
from lab import run, step
from mc import wait
from test_stress import Loose, bot, faults

PORT, PLAYERS, MINUTES = 25960, 80, 11


def memory(server):
    """The resident memory of the server's processes, in MB."""
    total = 0
    for status in Path("/proc").glob("[0-9]*/status"):
        try:
            if (status.parent / "cwd").resolve() == server.folder.resolve():
                total += int(re.search(r"VmRSS:\s+(\d+)", status.read_text())[1])
        except (OSError, TypeError):
            pass
    return total // 1024


def soak():
    random.seed(7)
    with Loose("soak", PORT) as lab:
        discord, server = lab.discord, lab.server
        players = [bot(PORT, f"Player{n}") for n in range(PLAYERS)]
        done, said, resets = threading.Event(), [0, 0, 0], []

        def game():
            while not done.is_set():
                random.choice(players).chat(f"soak {said[0]} **with** @everyone and some words https://example.com/{said[0]}")
                said[0] += 1
                time.sleep(0.05)

        def people():
            while not done.is_set():
                discord.say(f"sound {said[1]} **bold** <https://example.com> `code` <@{10**17}> and more words")
                said[1] += 1
                time.sleep(0.2)

        def asks():
            while not done.is_set():
                id_ = discord.new_id()
                try:
                    discord.interact("players")
                    said[2] += 1
                except AssertionError:
                    pass
                time.sleep(0.02)

        def trouble():
            while not done.wait(random.uniform(10, 25)):
                kind = random.choice(["cut", "4000", "7", "9 true", "9 false", "503", "gone", "slow limit", "global"])
                try:
                    if kind == "cut": discord.drop()
                    elif kind == "4000": discord.drop(4000, "Unknown error")
                    elif kind == "7": discord.op(7)
                    elif kind == "9 true": discord.op(9, True)
                    elif kind == "9 false":
                        resets.append(said[1])
                        discord.op(9, False)
                    elif kind == "global": discord.global_limit = 2
                    elif kind == "slow limit":
                        discord.limit = (2, 4.0)
                        time.sleep(8)
                        discord.limit = (5, 2.0)
                    else:
                        discord.fail = 503 if kind == "503" else 0
                        time.sleep(3)
                        discord.fail = None
                except Exception as error:
                    print("trouble", kind, repr(error))

        threads = [threading.Thread(target=target, daemon=True) for target in (game, people, asks, trouble)]
        [thread.start() for thread in threads]
        start = time.monotonic()
        while time.monotonic() - start < MINUTES * 60:
            time.sleep(30)
            at = len(server.lines)
            server.run("mspt")
            time.sleep(1)
            report = " ".join(line.split("]: ", 1)[-1] for line in server.lines[at:] if re.search(r"(?i)mspt|p9\d|avg|\bms\b", line) and "Player" not in line and "Discord" not in line)
            step(f"{int(time.monotonic() - start)} s: {memory(server)} MB, {len(faults(lab))} fault lines, {len(discord.identifies)} identifies, {len(discord.resumes)} resumes, sent {said}. {report[:300]}")
        done.set()
        [thread.join(10) for thread in threads]
        discord.fail = None
        time.sleep(20)
        text = "\n".join(shown(message) for message in list(discord.messages))
        got = [int(n) for n in re.findall(r"soak (\d+)", text)]
        # Many players talk at once, so the server's log has the order that counts.
        logged = [int(n) for n in re.findall(r"<Player\d+> soak (\d+)", server.log())]
        heard = [int(n) for line in players[0].texts() for n in re.findall(r"sound (\d+)", line)]
        step(f"game to Discord: {len(logged)} said, {len(set(got))} came, {len(got) - len(set(got))} twice, in order {got == logged}")
        step(f"Discord to game: {said[1]} said, {len(set(heard))} came, {len(heard) - len(set(heard))} twice, missing {sorted(set(range(said[1])) - set(heard))}, sessions lost at {resets}")
        step(f"answers {dict(discord.answers)}")
        server.run("discord status", "messages sent")
        [step(line) for line in server.lines[-4:]]
        [step(line) for line in faults(lab)[:5]]
        [player.close() for player in players]


if __name__ == "__main__":
    run(soak)
