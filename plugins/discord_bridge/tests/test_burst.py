"""Many players join within a few seconds, as after a restart, with nothing else going on."""

import re
import time

from lab import run, step
from test_stress import Loose, bot, faults


def joins():
    for number, count in enumerate((60, 120)):
        with Loose(f"joins_{count}", 25970 + 3 * number, properties={"max-players": "400"}) as lab:
            players = [bot(lab.port, f"P{n}") for n in range(count)]
            time.sleep(15)
            step(f"{count} joined: {[re.sub('; report.*', '', line) for line in faults(lab)]}")
            lab.server.run("mspt")
            time.sleep(0.5)
            [step(line.split("]: ", 1)[-1]) for line in lab.server.lines[-6:]]
            [player.close() for player in players]
            assert not faults(lab)


def mspt():
    """What the bridge costs a tick, by the server's own count, with 50 idle players."""
    with Loose("idle", 25976, properties={"max-players": "400"}) as lab:
        players = [bot(lab.port, f"P{n}") for n in range(50)]
        time.sleep(25)
        lab.server.run("mspt")
        time.sleep(0.5)
        [step(line.split("]: ", 1)[-1]) for line in lab.server.lines[-6:]]
        [player.close() for player in players]


if __name__ == "__main__":
    run(joins, mspt)
