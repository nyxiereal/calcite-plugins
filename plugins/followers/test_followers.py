"""Three players share a flat Calcite world. Keep both ends loaded for the controls."""

import os
import shutil
import socket
import struct
from contextlib import ExitStack

from mc import Bot, Server, wait


def owner(bot):
    return "[I;" + ",".join(map(str, struct.unpack(">4i", bot.uuid))) + "]"


def check(server, alice, birch, cedar):
    run = server.run
    run("gamerule spawn_mobs false", "spawn_mobs")
    for bot, x in [(alice, 0), (birch, 4), (cedar, 200)]:
        run(f"tp {bot.name} {x} -60 0", "Teleported")
    for kind, tag, x, data in [
        ("wolf", "dog", 2, f"Owner:{owner(alice)}"),
        ("cat", "rest", 3, f"Owner:{owner(alice)},Sitting:1b"),
        ("parrot", "bird", 5, f"Owner:{owner(birch)}"),
        ("wolf", "far", 53, f"Owner:{owner(alice)}"),
        ("allay", "friend", 6, 'Brain:{memories:{"minecraft:liked_player":{value:' + owner(alice) + '}}}'),
        ("horse", "ride", 1, "Tame:1b"),
    ]:
        run(f"summon {kind} {x} -60 1 {{NoAI:1b,Tags:[{tag}],{data}}}", "Summoned")
    run("ride Alice mount @e[tag=ride,limit=1]", "riding|mounted|Riding")

    def ridden():
        line = run("data get entity Alice RootVehicle.Attach", "entity data|Found no")
        return line.split("data: ")[1] if "entity data" in line else None

    before = wait(ridden)
    run("tp Alice 200 -60 0", "Teleported")

    def near(tag, x, world="overworld", y=-60):
        selector = f"@e[tag={tag},distance=..5]"
        cmd = f"execute in {world} positioned {x} {y} 0 if entity {selector}"
        wait(lambda: "Count: 1" in run(cmd, "Test passed|Test failed"), timeout=6, why=cmd)

    for tag in ("dog", "friend", "ride"):
        near(tag, 200)
    assert before == wait(ridden)
    near("rest", 3)
    near("bird", 5)
    near("far", 53)
    run("damage @e[tag=dog,limit=1] 3 generic", "invulnerable")
    run("damage @e[tag=rest,limit=1] 1 generic", "Applied")
    print("Owner, sitting, radius, allay, remount and damage checks passed")
    run("tp Birch 150 -60 0", "Teleported")
    near("bird", 150)
    run("execute in the_nether run tp Alice 32 110 0", "Teleported")
    for tag in ("dog", "friend", "ride"):
        near(tag, 32, "the_nether", 110)
    assert before == wait(ridden)
    run("damage @e[tag=dog,limit=1] 3 generic", "invulnerable")
    # Each new chunk can hide the transferred horse from commands for several ticks.
    for world, x in [("overworld", 1800), ("overworld", 6000), ("the_nether", 3200), ("overworld", 220)]:
        run(f"execute in {world} run tp Alice {x} 150 0", "Teleported Alice")
        near("ride", x, world, 150)
        assert before == wait(ridden, why=f"Missing remount in {world} at {x}")
    print("Cross-dimension round trip and remount passed")
    run("plugin reload followers", "Reloaded plugin followers")
    run("tp Birch 5080 -60 0", "Teleported")
    near("bird", 5080)
    run("tp Birch 7080 -60 0")
    run("tp Birch 10080 -60 0", "Teleported Birch to 10080")
    near("bird", 10080)
    print("Hot reload and long jumps without an observer passed")
    run("tp @e[tag=bird,limit=1] 10090 -60 0", "Teleported")
    run("setblock 10080 -60 0 end_portal", "Changed|placed|changed|Set")
    near("bird", 100, "the_end", 49)
    run("data get entity Birch Dimension", "minecraft:the_end")
    run("execute in the_nether run tp Birch 1100 130 0", "Teleported Birch")
    near("bird", 1100, "the_nether", 130)
    print("Portal and solo dimension change passed")

    config = server.folder / "plugins/followers/config.toml"
    config.write_text('stay_behind = "minecraft:cat, minecraft:wolf"\nprotection_seconds = 1\n')
    run("plugin reload followers", "Reloaded plugin followers")
    for kind in ("wolf", "parrot"):
        run(f"summon {kind} 201 -60 1 {{NoAI:1b,Tags:[{kind}],Owner:{owner(cedar)}}}", "Summoned")
    run("tp Cedar 232 -60 0", "Teleported")
    near("wolf", 201)
    near("parrot", 232)
    hit = "damage @e[tag=parrot,limit=1] 1 generic"
    run(hit, "invulnerable")
    wait(lambda: "Applied" in run(hit, "Applied|invulnerable"), timeout=4, why="Protection did not expire")
    print("Exclusions and protection expiry passed")


def main():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    flat = '{"layers":[{"block":"minecraft:stone","height":4}],"biome":"minecraft:plains"}'
    server = Server("build/lab", port, properties={"gamemode": "creative", "generator-settings": flat,
                    "generate-structures": "false", "view-distance": "5", "simulation-distance": "5"},
                    calcite={"require-trusted-plugins": "true", "trusted-plugins": "followers"})
    try:
        with server, ExitStack() as stack:
            bots = []
            for name in ("Alice", "Birch", "Cedar"):
                bot = Bot(port, name)
                stack.callback(bot.close)
                assert bot.ready.wait(20), bot.kicked
                bots.append(bot)
            shutil.copy(os.environ["BUNDLE"], server.folder / "plugins/followers.calcite")
            server.run("restart", "Loaded plugin followers", 30)
            server.run("list", "3 of a max")
            check(server, *bots)
            for bot in bots:
                assert not bot.kicked, bot.kicked
    finally:
        (server.folder / "test.log").write_text(server.log())


if __name__ == "__main__":
    main()
